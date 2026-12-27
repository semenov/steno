"""Run the synthetic stream through a private instance of the Mac recognizer."""
import base64, json, subprocess, sys, time
from pathlib import Path
import numpy as np
import math
class VoiceGate:
    GATE_FRAME, GATE_CLICK, GATE_LEAD, GATE_TAIL, GATE_HUSH = 3200, 6400, 9600, 8, 10
    def __init__(self, level=-50.0):
        self.level, self.at, self.sent, self.quiet, self.opened, self.buf = level, 0, 0, 8, False, bytearray()
    @staticmethod
    def loudness(b):
        n = len(b) // 2
        if not n: return -120.0
        a = np.frombuffer(b, dtype="<i2").astype(np.float64) / 32768.0
        return 10.0 * math.log10(float(np.mean(a * a)) + 1e-12)
    def feed(self, chunk, last=False):
        self.buf.extend(chunk)
        pcm, out = self.buf, bytearray()
        while self.at < len(pcm):
            end = self.at + self.GATE_FRAME
            if end > len(pcm):
                if not last: break
                end = len(pcm)
            if self.at >= self.GATE_CLICK and self.loudness(pcm[self.at:end]) >= self.level:
                self.opened, self.quiet = True, 0
                out.extend(pcm[max(self.sent, self.at - self.GATE_LEAD):end])
                self.sent = end
            else:
                self.quiet += 1
                if self.quiet <= self.GATE_TAIL and self.opened:
                    out.extend(pcm[self.sent:end])
                    self.sent = end
                elif self.opened and (not last) and self.quiet <= self.GATE_TAIL + self.GATE_HUSH:
                    out.extend(bytes(self.GATE_FRAME))
            self.at = end
        if last and not self.opened:
            out.extend(pcm)
        return bytes(out)

root = Path.home() / "Library/Application Support/steno/gigaam"
folder = Path("build/BenchAudio")
clock = time.monotonic
start = clock()
with subprocess.Popen([sys.executable, "../giga.py", root/"models"], text=True,
                      stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
    assert json.loads(proc.stdout.readline())["ready"]
    report = dict(load=clock()-start, clips=[])
    print("Ready", report["load"])
    def send(**args):
        print(json.dumps(dict(id="test", **args)), file=proc.stdin, flush=True)
        delta = json.loads(proc.stdout.readline())["text"]
        if delta:
            events.append(dict(atSec=clock()-t, text=(events[-1]["text"] if events else "")+delta))

    for clip in json.loads((folder/"manifest.json").read_text())["latency"]:
        pcm = (folder/clip["file"]).read_bytes()[44:]
        gate, events = VoiceGate(), []
        t = clock()
        for offset in range(0, len(pcm), 4800):
            chunk = pcm[offset:offset+4800]
            time.sleep(max(0, t+(offset+len(chunk))/32000-clock()))
            if data := gate.feed(chunk):
                send(audio=base64.b64encode(data).decode())
        stop = clock()
        if data := gate.feed(b"", True):
            send(audio=base64.b64encode(data).decode())
        send(end=True)
        report["clips"].append(dict(id=clip["id"], events=events, stopWaitSec=clock()-stop))
        print(clip["id"], events[-1]["text"])
    proc.stdin.close()
Path("build/mac.json").write_text(json.dumps(report))
