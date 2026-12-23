# GigaAM v4, run by giga.go. A line of JSON in: {"id", "audio": base64 of 16 kHz 16-bit PCM},
# {"id", "end": true} or {"id", "drop": true}; a line out: {"ready": true} once, then for every
# piece of audio {"id", "text": what's new, maybe nothing}, and {"id", "text", "done": true}
# after the end. What was said once is never changed. With "whole": true a piece is read on its own,
# seeing all of itself at once: more careful, for files (docs/recognition.md). It ends when its input does.
import array, base64, copy, json, os, sys

out = os.fdopen(os.dup(1), "w", buffering=1)
os.dup2(2, 1)  # whatever a library prints isn't an answer

import gigaam, torch


def say(**m):
    out.write(json.dumps(m, ensure_ascii=False) + "\n")


def tensor(pcm):
    return torch.tensor(array.array("h", pcm), dtype=torch.float32) / 32768


device = "mps" if torch.backends.mps.is_available() else "cpu"
if device == "cpu":
    torch.backends.mkldnn.enabled = False  # its LSTM fails on Apple's chips
model = gigaam.load_model("v4_rnnt", streaming=True, future_context_ms=640, device=device,
                          download_root=sys.argv[1])
# It has two heads, "raw" (bare words) and "e2e" (with capitals and full stops): only one is used.
model._decoders = {"e2e": model._decoders["e2e"]}


def start():
    s = copy.copy(model)  # the model is shared, the state is its own
    s.reset_state()
    return s


def whole(pcm):
    m, x = model.model, tensor(pcm)[None].to(device)
    n = torch.tensor([x.shape[1]], device=device)
    with torch.inference_mode():
        encoded, length = m(x, n)
        return m._decode_head(m.heads["e2e"], m.decodings["e2e"], encoded, length)[0][0]


warm = start()  # the first pass prepares the graphics chip, half a second
for _ in range(20):
    warm.transcribe_partial(torch.zeros(2400))
warm.flush()
say(ready=True)

streams = {}
for line in sys.stdin:
    m = json.loads(line)
    id = m["id"]
    try:
        if m.get("drop"):
            streams.pop(id, None)
        elif m.get("end"):
            s = streams.pop(id, None)
            say(id=id, text=s.flush()["e2e"].text if s else "", done=True)
        elif m.get("whole"):
            say(id=id, text=" " + whole(base64.b64decode(m["audio"])))
        else:
            if id not in streams:
                streams[id] = start()
            say(id=id, text=streams[id].transcribe_partial(tensor(base64.b64decode(m["audio"])))["e2e"].text)
    except Exception as e:
        streams.pop(id, None)
        say(id=id, error=repr(e)[:300])
