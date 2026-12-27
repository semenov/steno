"""Compare first complete word events on identical synthetic audio."""
import json
import re
import statistics
from pathlib import Path


def read(name):
    return json.loads((Path("build") / name).read_text())


def words(text):
    return re.sub(r"[^\w\s]", "", text.casefold()).split()


def summarize(name, clips, refs):
    delays = []
    total = 0
    for clip in clips:
        ends = refs[clip["id"]]["ends"]
        total += len(ends)
        expected = [w.casefold() for w, _ in ends]
        events = [(e["atSec"], words(e["text"])) for e in clip["events"]]
        # Avoid pairing a different word with a timestamp after insertions or omissions.
        if not events or events[-1][1] != expected:
            print(name, "unmatched clip", clip["id"])
            continue
        for i, (_, end) in enumerate(ends, 1):
            at = next(t for t, ws in events if ws[:i] == expected[:i])
            delays.append(at - end)
    if delays:
        stop = statistics.median(c["stopWaitSec"] for c in clips)
        p90 = sorted(delays)[(9 * len(delays) - 1) // 10]
        print(f"{name} {len(delays)}/{total} words, median {statistics.median(delays)*1000:.0f} ms, "
              f"p90 {p90*1000:.0f} ms, stop {stop*1000:.0f} ms")


refs = {c["id"]: c for c in read("BenchAudio/manifest.json")["latency"]}
mac = read("mac.json")
phone = read("phone.json")
print("Mac startup", mac["load"])
summarize("Mac", mac["clips"], refs)
texts = {c["id"]: c["events"][-1]["text"].strip() for c in mac["clips"]}
for variant in ["INT8", "FP16"]:
    summarize(variant, phone["latency"+variant], refs)
    clips = phone["accuracy"+variant]
    same = sum(c["rawE2E"] == texts[c["id"]] for c in clips)
    speed = sum(c["durationSec"] for c in clips) / sum(c["wallSec"] for c in clips)
    print(f"{variant} {same}/{len(clips)} exact matches, {speed:.1f}x real time")
    for load in phone["loads"]:
        if load["variant"].upper() == variant and load["compute"] == "all":
            print("load + warmup", load["loadSec"] + load["warmupSec"], "s,", load["memoryAfterLoadMB"], "MiB")
for s in phone["stress"]["realtimeSamples"]:
    print(round(s["timestampSec"]), round(s["memoryMB"]), s["thermalState"], s["batteryState"], round(100*s["batteryLevel"]))

# A suspended app can deliver a clip after its entire audio was due.
# Compare exactly the same clips on all three engines, also reporting the full run above.
runs = {"Mac": mac["clips"], "INT8": phone["latencyINT8"], "FP16": phone["latencyFP16"]}
common = set(refs)
for clips in runs.values():
    common.intersection_update(c["id"] for c in clips if c["events"]
                               and c["events"][-1]["atSec"] < refs[c["id"]]["dur"] + 1)
if common and common != set(refs):
    print("Common clips with final text within 1 s of end:", sorted(common))
    for name, clips in runs.items():
        summarize(name, [c for c in clips if c["id"] in common], refs)
