#!/usr/bin/env python3
"""
Converts Sber's streaming GigaAM v4 (`v4_rnnt`, future_context_ms=640, e2e head)
to Apple Core ML (.mlpackage -> .mlmodelc) in both FLOAT16 (~476 MB) and INT8 (~239 MB),
plus exports the exact 320-pt Hann DFT / 64-mel filterbank, RNNT LSTM+Joint weights
(`gigaam_v4_aux.bin`, 6.8 MB) and SentencePiece BPE vocabulary (`gigaam_v4_vocab.json`).
"""
import argparse, json, math, os, struct, subprocess, time, warnings
import numpy as np
import torch
import torch.nn as nn
import torch.jit._trace
import coremltools as ct
import coremltools.optimize.coreml as cto
from coremltools.converters.mil import Builder as mb
from coremltools.converters.mil.mil import types
from coremltools.converters.mil.frontend.torch.torch_op_registry import (
    register_torch_op,
    _TORCH_OPS_REGISTRY,
)
from coremltools.converters.mil.frontend.torch.ops import (
    _get_inputs,
    _get_kwinputs,
    promote_input_dtypes,
)
import gigaam
from gigaam.streaming import EncoderStreamState, ZapformerLayerStreamState

warnings.filterwarnings("ignore")

@register_torch_op(torch_alias=["floordiv"], override=True)
def floor_divide(context, node):
    inputs = _get_inputs(context, node, expected=2)
    x, y = promote_input_dtypes(inputs)
    if types.is_int(x.dtype) and types.is_int(y.dtype):
        res = mb.floor_div(x=x, y=y, name=node.name)
    else:
        res = mb.cast(x=mb.floor_div(x=x, y=y), dtype="fp32", name=node.name)
    context.add(res)

@register_torch_op(torch_alias=["truediv"], override=True)
def div(context, node):
    inputs = _get_inputs(context, node, expected=[2, 3])
    both_int = types.is_int(inputs[0].dtype) and types.is_int(inputs[1].dtype)
    rm = inputs[2].val if len(inputs) >= 3 and inputs[2] is not None else None
    rm = _get_kwinputs(context, node, "rounding_mode", default=[rm])[0]
    if rm is not None and both_int:
        x, y = promote_input_dtypes(inputs[:2])
        if rm == "floor":
            context.add(mb.floor_div(x=x, y=y, name=node.name))
            return
        elif rm == "trunc":
            z = mb.real_div(x=mb.cast(x=x, dtype="fp32"), y=mb.cast(x=y, dtype="fp32"))
            s = mb.sign(x=z)
            res_f = mb.mul(x=mb.floor(x=mb.mul(x=z, y=s)), y=s)
            context.add(mb.cast(x=res_f, dtype="int32", name=node.name))
            return
    x = mb.cast(x=inputs[0], dtype="fp32")
    y = mb.cast(x=inputs[1], dtype="fp32")
    if rm == "floor":
        res = mb.floor_div(x=x, y=y, name=node.name)
    elif rm == "trunc":
        z = mb.real_div(x=x, y=y)
        s = mb.sign(x=z)
        res = mb.mul(x=mb.floor(x=mb.mul(x=z, y=s)), y=s, name=node.name)
    else:
        res = mb.real_div(x=x, y=y, name=node.name)
    context.add(res)

def _fixed_cast(context, node, py_dtype, dtype_name):
    inputs = _get_inputs(context, node, expected=1)
    x = inputs[0]
    if x.can_be_folded_to_const():
        val = x.val.item() if hasattr(x.val, "item") else x.val
        res = mb.const(val=py_dtype(val), name=node.name)
    elif len(x.shape) > 0:
        res = mb.cast(x=mb.squeeze(x=x, name=node.name + "_item"), dtype=dtype_name, name=node.name)
    else:
        res = mb.cast(x=x, dtype=dtype_name, name=node.name)
    context.add(res, node.name)

@register_torch_op(torch_alias=["int"], override=True)
def _int(context, node):
    _fixed_cast(context, node, int, "int32")

@register_torch_op(torch_alias=["bool"], override=True)
def _bool(context, node):
    _fixed_cast(context, node, bool, "bool")

@register_torch_op(override=True)
def clamp_min(context, node):
    x, y = promote_input_dtypes(_get_inputs(context, node, expected=2))
    context.add(mb.maximum(x=x, y=y, name=node.name))

@register_torch_op(override=True)
def chunk(context, node):
    inputs = _get_inputs(context, node, expected=3)
    x = inputs[0]
    chunks = int(inputs[1].val.item() if hasattr(inputs[1].val, "item") else inputs[1].val)
    dim = int(inputs[2].val.item() if hasattr(inputs[2].val, "item") else inputs[2].val)
    context.add(mb.split(x=x, num_splits=chunks, axis=dim, name=node.name), node.name)

def _dunder_and(context, node):
    inputs = _get_inputs(context, node, expected=2)
    x = mb.cast(x=inputs[0], dtype="bool") if not types.is_bool(inputs[0].dtype) else inputs[0]
    y = mb.cast(x=inputs[1], dtype="bool") if not types.is_bool(inputs[1].dtype) else inputs[1]
    context.add(mb.logical_and(x=x, y=y, name=node.name))

def _dunder_or(context, node):
    inputs = _get_inputs(context, node, expected=2)
    x = mb.cast(x=inputs[0], dtype="bool") if not types.is_bool(inputs[0].dtype) else inputs[0]
    y = mb.cast(x=inputs[1], dtype="bool") if not types.is_bool(inputs[1].dtype) else inputs[1]
    context.add(mb.logical_or(x=x, y=y, name=node.name))

for _k in ("__and__", "__and_", "__and", "and"):
    _TORCH_OPS_REGISTRY.set_func_by_name(_dunder_and, _k)
for _k in ("__or__", "__or_", "__or", "or"):
    _TORCH_OPS_REGISTRY.set_func_by_name(_dunder_or, _k)


class GigaAMStepExport(nn.Module):
    def __init__(self, model):
        super().__init__()
        self.encoder = model.encoder
        self.enc_proj = model.heads["e2e"].joint.enc
        self.chunk = 16
        self.left = 32

    def forward(self, mel, mel_length, position, cache_valid, f0, f1, f2, f3, outer_qvm, outer_conv, mid_qv):
        mel_len64 = mel_length.to(torch.long)
        pos64 = position.to(torch.long)[0]
        val64 = cache_valid.to(torch.long)[0]

        layers = []
        outer_idx, mid_idx = 0, 0
        for stack_i, count in enumerate((4, 11, 4)):
            for _ in range(count):
                if stack_i != 1:
                    layers.append(ZapformerLayerStreamState(
                        outer_qvm[outer_idx, 0:1],
                        outer_qvm[outer_idx, 1:2],
                        outer_qvm[outer_idx, 2:3],
                        outer_conv[outer_idx:outer_idx+1],
                        has_convolution=True,
                    ))
                    outer_idx += 1
                else:
                    layers.append(ZapformerLayerStreamState(
                        mid_qv[mid_idx, 0:1],
                        mid_qv[mid_idx, 1:2],
                        None, None, has_convolution=False,
                    ))
                    mid_idx += 1

        st = EncoderStreamState(
            position=pos64, valid=val64, chunk_size=self.chunk, left_context=self.left,
            frontend=[f0, f1, f2, f3], layers=layers,
        )
        x, enc_len = self.encoder.frontend(mel.transpose(1, 2), mel_len64, st)
        encoded = self.encoder._forward_chunk(x, enc_len, st)
        proj = self.enc_proj(encoded)

        next_pos = (pos64 + enc_len[0]).reshape(1).to(torch.int32)
        next_val = (val64 + enc_len[0]).clamp_max(self.left).reshape(1).to(torch.int32)
        enc_len32 = enc_len.to(torch.int32)

        next_outer_qvm, next_outer_conv, next_mid_qv = [], [], []
        for l in st.layers:
            if l.has_convolution:
                next_outer_qvm.append(torch.cat((l.query, l.value, l.mean), dim=0))
                next_outer_conv.append(l.convolution[0])
            else:
                next_mid_qv.append(torch.cat((l.query, l.value), dim=0))

        return (
            proj, enc_len32, next_pos, next_val,
            st.frontend[0], st.frontend[1], st.frontend[2], st.frontend[3],
            torch.stack(next_outer_qvm, dim=0),
            torch.stack(next_outer_conv, dim=0),
            torch.stack(next_mid_qv, dim=0),
        )


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--models-dir", default=os.path.expanduser("~/Library/Application Support/steno/gigaam/models"))
    ap.add_argument("--out-dir", default="Resources")
    args = ap.parse_args()

    os.makedirs(args.out_dir, exist_ok=True)
    stream_m = gigaam.load_model("v4_rnnt", streaming=True, future_context_ms=640, device="cpu", download_root=args.models_dir)
    model = stream_m.model.eval().float()

    mel_mod = model.preprocessor.featurizer[0]
    window = mel_mod.spectrogram.window.detach().float().numpy()
    fb = np.ascontiguousarray(mel_mod.mel_scale.fb.detach().float().numpy())
    n_fft = 320
    n_freqs = n_fft // 2 + 1
    angles = 2.0 * math.pi * np.arange(n_freqs, dtype=np.float64)[None, :] * np.arange(n_fft, dtype=np.float64)[:, None] / n_fft
    w_cos = np.ascontiguousarray((window[:, None] * np.cos(angles)).astype(np.float32))
    w_sin = np.ascontiguousarray((-window[:, None] * np.sin(angles)).astype(np.float32))

    head = model.heads["e2e"]
    dec, joint = head.decoder, head.joint
    arrays = [
        w_cos, w_sin, fb,
        np.ascontiguousarray(dec.embed.weight.detach().float().numpy()),
        np.ascontiguousarray(dec.lstm.weight_ih_l0.detach().float().numpy()),
        np.ascontiguousarray(dec.lstm.weight_hh_l0.detach().float().numpy()),
        np.ascontiguousarray((dec.lstm.bias_ih_l0 + dec.lstm.bias_hh_l0).detach().float().numpy()),
        np.ascontiguousarray(joint.pred.weight.detach().float().numpy()),
        np.ascontiguousarray(joint.pred.bias.detach().float().numpy()),
        np.ascontiguousarray(joint.joint_net[1].weight.detach().float().numpy()),
        np.ascontiguousarray(joint.joint_net[1].bias.detach().float().numpy()),
    ]
    with open(os.path.join(args.out_dir, "gigaam_v4_aux.bin"), "wb") as f:
        f.write(b"GIGA4AUX")
        f.write(struct.pack("<I", len(arrays)))
        for arr in arrays:
            f.write(struct.pack("<I", arr.ndim))
            for d in arr.shape:
                f.write(struct.pack("<I", d))
            f.write(arr.tobytes())

    tok = model.decodings["e2e"].tokenizer
    with open(os.path.join(args.out_dir, "gigaam_v4_vocab.json"), "w", encoding="utf-8") as f:
        json.dump({
            "vocab": [tok.id_to_str(i) for i in range(len(tok))],
            "blank_id": int(model.decodings["e2e"].blank_id),
            "max_symbols": int(model.decodings["e2e"].max_symbols),
        }, f, ensure_ascii=False)

    wrapper = GigaAMStepExport(model).eval()
    for mod in wrapper.modules():
        if hasattr(mod, "torch_sdpa_attn"):
            mod.torch_sdpa_attn = False

    ex = (
        torch.zeros(1, 64, 64, dtype=torch.float32),
        torch.tensor([64], dtype=torch.int32),
        torch.tensor([0], dtype=torch.int32),
        torch.tensor([0], dtype=torch.int32),
        torch.zeros(1, 1, 2, 64, dtype=torch.float32),
        torch.zeros(1, 16, 1, 64, dtype=torch.float32),
        torch.zeros(1, 32, 1, 31, dtype=torch.float32),
        torch.zeros(1, 64, 2, 15, dtype=torch.float32),
        torch.zeros(8, 3, 32, 768, dtype=torch.float32),
        torch.zeros(8, 768, 2, dtype=torch.float32),
        torch.zeros(11, 2, 16, 1024, dtype=torch.float32),
    )
    with torch.no_grad():
        traced = torch.jit._trace.trace(wrapper, ex, check_trace=False)

    in_names = ["mel", "mel_length", "position", "cache_valid", "f0", "f1", "f2", "f3", "outer_qvm", "outer_conv", "mid_qv"]
    out_names = ["enc_proj", "enc_len", "next_position", "next_cache_valid", "next_f0", "next_f1", "next_f2", "next_f3", "next_outer_qvm", "next_outer_conv", "next_mid_qv"]

    ml_fp16 = ct.convert(
        traced,
        inputs=[ct.TensorType(name=n, shape=t.shape, dtype=np.int32 if t.dtype == torch.int32 else np.float32) for n, t in zip(in_names, ex)],
        outputs=[ct.TensorType(name=n, dtype=np.int32 if n in ("enc_len", "next_position", "next_cache_valid") else np.float32) for n in out_names],
        minimum_deployment_target=ct.target.iOS18,
        compute_precision=ct.precision.FLOAT16,
    )
    fp16_pkg = os.path.join(args.out_dir, "GigaAMv4Step_fp16.mlpackage")
    ml_fp16.save(fp16_pkg)

    cfg_int8 = cto.OptimizationConfig(global_config=cto.OpLinearQuantizerConfig(mode="linear_symmetric", dtype="int8", weight_threshold=512))
    ml_int8 = cto.linear_quantize_weights(ml_fp16, config=cfg_int8)
    int8_pkg = os.path.join(args.out_dir, "GigaAMv4Step_int8.mlpackage")
    ml_int8.save(int8_pkg)

    for pkg in (fp16_pkg, int8_pkg):
        subprocess.run(["xcrun", "coremlcompiler", "compile", pkg, args.out_dir], check=True)
    print("Done! Compiled .mlmodelc models into", args.out_dir)


if __name__ == "__main__":
    main()
