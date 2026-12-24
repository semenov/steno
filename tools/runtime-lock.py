#!/usr/bin/env python3
"""Writes runtime/: everything `steno setup` downloads, each file with its size and SHA-256, and the
two packages that have no wheel of their own, built here. Run it to change a version, then try the
result on the recordings (docs/install.md). Needs uv and git; `python3 tools/runtime-lock.py`."""
import hashlib, io, json, pathlib, subprocess, tarfile, tempfile, urllib.request, zipfile
from concurrent.futures import ThreadPoolExecutor

ID = "2026-12-24"  # a new one has every installation renew its runtime at its next update
PYTHON = ("20261215", "cpython-3.12.16+20261215-aarch64-apple-darwin-install_only_stripped.tar.gz")
GIGAAM = "323ca6982c2238f9a7dd728e769dce09e1bcb908"
MODELS = "https://cdn.chatwm.opensmodel.sberdevices.ru/GigaAM/"
# What gigaam and torch need to recognize. Left out: onnxruntime, onnx and theirs (gigaam asks for
# them, but only for exporting), 130 MB on the disk.
PACKAGES = """cffi==2.1.1 filelock==4.7.0 fsspec==2026.9.0 hydra-core==1.3.8 jinja2==3.1.6 markupsafe==3.0.4
mpmath==1.3.0 networkx==3.7 numpy==2.5.5 omegaconf==2.3.1 packaging==26.4 pycparser==3.12 pyyaml==6.0.5
sentencepiece==0.2.3 setuptools==84.2.1 soundfile==0.14.0 sympy==1.14.0 torch==2.16.0 torchaudio==2.11.1
tqdm==4.70.2 typing-extensions==4.16.0""".split()

out = pathlib.Path(__file__).resolve().parent.parent / "runtime"
out.mkdir(exist_ok=True)


def get(url):
    print(url)
    with urllib.request.urlopen(url) as r:
        return r.read()


def entry(kind, name, url, b):
    if kind == "model":
        unpacked = len(b)
    elif kind == "python":
        unpacked = sum(m.size for m in tarfile.open(fileobj=io.BytesIO(b)))
    else:
        unpacked = sum(i.file_size for i in zipfile.ZipFile(io.BytesIO(b)).infolist())
    return {"kind": kind, "name": name, "url": url, "size": len(b), "sha256": hashlib.sha256(b).hexdigest(), "unpacked": unpacked}


def wheel(package):
    name, version = package.split("==")
    files = json.loads(get(f"https://pypi.org/pypi/{name}/{version}/json"))["urls"]

    def rank(f):  # the lower the better; None: not for us
        n = f["filename"]
        if not n.endswith(".whl"):
            return None
        py, abi, plat = n[:-4].split("-")[-3:]
        if not ({"cp312", "py3", "py2.py3"} & {py} or "abi3" in abi) or "t" == abi[-1:]:
            return None
        if plat == "any":
            return 9
        for p in plat.split("."):
            if p.startswith("macosx_") and p.endswith(("arm64", "universal2")):
                major = int(p.split("_")[1])
                if major <= 14:  # what torch itself needs
                    return (0 if p.endswith("arm64") else 5) + (0 if py == "cp312" else 1)
        return None

    f = min((f for f in files if rank(f) is not None), key=rank)
    b = get(f["url"])
    assert hashlib.sha256(b).hexdigest() == f["digests"]["sha256"]
    return entry("wheel", name, f["url"], b)


def model(name):
    return entry("model", name, MODELS + name, get(MODELS + name))


def python():
    url = f"https://github.com/astral-sh/python-build-standalone/releases/download/{PYTHON[0]}/{PYTHON[1].replace('+', '%2B')}"
    return entry("python", "python", url, get(url))


with ThreadPoolExecutor(8) as pool:
    todo = [pool.submit(python)] + [pool.submit(wheel, p) for p in PACKAGES]
    todo += [pool.submit(model, n) for n in ("v4_rnnt.ckpt", "v4_rnnt_e2e_tokenizer.model", "v4_rnnt_raw_tokenizer.model")]
    files = [t.result() for t in todo]

for old in out.glob("*.whl"):
    old.unlink()
with tempfile.TemporaryDirectory() as t:
    for src in (f"git+https://github.com/salute-developers/GigaAM@{GIGAAM}", "antlr4-python3-runtime==4.9.3"):
        subprocess.run(["uvx", "-p", "3.12", "pip", "wheel", "--no-deps", "-w", str(out), src], check=True, cwd=t)

(out / "runtime.json").write_text(json.dumps({"id": ID, "macos": 14, "files": files}, indent=1) + "\n")
print("download", sum(f["size"] for f in files), "unpacked", sum(f["unpacked"] for f in files))
