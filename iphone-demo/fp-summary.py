"""Summarize FPProbe logs, keeping background interruptions visible."""
import json
import re
import statistics as stats
import sys
from pathlib import Path


def words(s):
    return re.sub(r"[^\w\s]", "", s.lower()).split()


def describe(xs):
    if not xs:
        return None
    return [round(f(xs), 3) for f in (min, stats.median, lambda x: sorted(x)[(9*len(x)-1)//10], max)]


refs = json.loads(Path("build/BenchAudio/manifest.json").read_text())["latency"]
for name in sys.argv[1:]:
    rows = [json.loads(line) for line in Path(name).read_text().splitlines()]
    print(name, rows[0]["pid"], rows[-1]["event"])
    texts, delays, clean = [], [], []
    for row in rows:
        event = row["event"]
        if event == "before":
            spans, origin = {}, 0.0
            samples, steps, clips, times = [], [], [], {}
            print(row["mode"])
        if event in ("start", "aux", "before", "loaded", "ready", "released", "settled"):
            keys = "t foot peak rss external internal compressed neural otherNeural load warm duration".split()
            print(event, " ".join(f"{k}={row[k]:.3f}" for k in keys if k in row))
        if event == "sample":
            samples.append(row)
        if event == "clip":
            steps.extend(row["steps"])
            if not row["complete"]:
                continue
            clips.append(row["events"][-1]["text"].strip())
            ref = refs[row["n"] % len(refs)]
            spans[row["n"]] = (origin, origin + ref["dur"], row["events"][-1]["at"] - ref["dur"])
            origin += ref["dur"]
            ends = ref["ends"]
            target = [w.lower() for w, _ in ends]
            if words(clips[-1]) == target:
                for i, (_, end) in enumerate(ends, 1):
                    t = next(e["at"] for e in row["events"] if words(e["text"])[:i] == target[:i])
                    times[row["n"], i] = (t-end)*1000
        if event == "endStream":
            print("wall, max lag", row["wall"], row["maxLag"], "steps ms", describe(steps))
            print("foot", describe([s["foot"] for s in samples]), "peak", row["peak"])
            print("battery", samples[0]["battery"], samples[-1]["battery"], "power", set(s["power"] for s in samples),
                  "thermal", set(s["thermal"] for s in samples), "inactive", sum(not s["active"] for s in samples))
            if rows[0]["long"]:
                # Reject interrupted intervals and late audio that was processed in a burst.
                gaps = [(a["elapsed"], b["elapsed"]) for a, b in zip(samples, samples[1:])
                        if not a["active"] or not b["active"] or b["elapsed"] - a["elapsed"] > 2]
                clean.append({n for n, (a,b,late) in spans.items()
                              if late < 0.5 and not any(a < end and b > start for start,end in gaps)})
                print("words", len(times), "/", len(clips)*9, "delay ms", describe(list(times.values())))
            if texts:
                print("exact", sum(a == b for a,b in zip(texts[0],clips)), "/", len(clips),
                      "normalized", sum(words(a)==words(b) for a,b in zip(texts[0],clips)))
                if rows[0]["long"]:
                    keys = [k for k in times.keys() & delays[0].keys() if k[0] in clean[0] & clean[-1]]
                    print("matched uninterrupted words", len(keys))
                    for run in (delays[0], times):
                        print("delay ms", describe([run[k] for k in keys]))
                    print("paired uninterrupted ms", describe([times[k]-delays[0][k] for k in keys]))
                    print("paired ms vs first", describe([times[k]-delays[0][k] for k in times.keys() & delays[0].keys()]))
            texts.append(clips)
            delays.append(times)
