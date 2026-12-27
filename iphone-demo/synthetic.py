"""Build only synthetic, mono PCM test clips with local macOS voices."""
import json, subprocess, wave
from pathlib import Path

out = Path("build/BenchAudio")
out.mkdir(parents=True, exist_ok=True)
clips = []
def render(text, voice="Milena"):
    tmp = "build/voice.wav"
    subprocess.run(["say", "-v", voice, "-o", tmp, "--data-format=LEI16@16000", text], check=True)
    with wave.open(tmp) as f:
        assert (f.getnchannels(), f.getframerate(), f.getsampwidth()) == (1, 16000, 2)
        data = f.readframes(f.getnframes())
    assert len(data) > 2000
    return data

for i, words in enumerate([
    "Сегодня утром поезд прибыл на станцию точно по расписанию",
    "Открой GitHub затем проверь Docker и запусти Python снова",
    "На улице дождь но вечером будет солнечно и тепло",
    "Проверь Bluetooth затем включи WiFi и открой Safari пожалуйста",
]):
    pcm = bytearray(6400)
    ends = []
    for word in words.split():
        data = render(word, "Samantha" if word.isascii() else "Milena")
        samples = memoryview(data).cast("h")
        end = max(j for j, x in enumerate(samples) if abs(x) > 103) + 1
        pcm.extend(data[:end*2])
        ends.append([word, len(pcm)/32000])
        pcm.extend(bytes(3840))
    pcm.extend(bytes(22400))
    name = f"words{i}.wav"
    with wave.open(str(out/name), "wb") as f:
        f.setparams((1, 2, 16000, 0, "NONE", ""))
        f.writeframes(pcm)
    clips.append(dict(id=str(i), file=name, dur=len(pcm)/32000, ends=ends, has_latin=bool(i%2)))
    print(name, len(pcm)/32000)
(out/"manifest.json").write_text(json.dumps(dict(accuracy=clips, latency=clips)))
