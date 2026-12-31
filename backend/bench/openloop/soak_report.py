#!/usr/bin/env python3
"""Report of a long run (soak.sh). Usage: soak_report.py DIRECTORY mem|pg"""

import collections
import datetime
import gzip
import json
import pathlib
import sys

# After a fault, an attempt can wait for a new connection. A missed attempt in this time belongs to the fault.
AFTER = 5.0


def seconds(text):
    whole, _, fraction = text.removesuffix("Z").partition(".")  # Go writes 0 to 9 digits, and the shell writes 3
    return datetime.datetime.fromisoformat(whole + "+00:00").timestamp() + float("0." + (fraction or "0"))


def main(root, storage):
    root = pathlib.Path(root)
    result = json.loads(next((root / storage).glob("rate-*.json")).read_text())
    start = seconds(result["started"])
    faults = root / "faults.jsonl"
    faults = [json.loads(line) for line in faults.read_text().splitlines()] if faults.exists() else []
    windows = [(seconds(f["start"]) - start, seconds(f["end"]) - start, f["kind"]) for f in faults]
    raw = root / storage / "attempts.jsonl"
    stream = open(raw, encoding="utf-8") if raw.exists() else gzip.open(str(raw) + ".gz", "rt", encoding="utf-8")
    inside, outside, wrong, recovery, latency = (collections.Counter(), collections.Counter(), [], {}, {})
    count = 0
    with stream:
        for line in stream:
            a = json.loads(line)
            count += 1
            begin, end = a["scheduled_ms"] / 1000, a.get("end_ms", a["scheduled_ms"]) / 1000
            if a["expected"]:
                latency.setdefault(int(begin // 3600), []).append(a["latency_ms"])
                continue
            if a["outcome"] in ("incorrect", "lost_publication", "unstarted"):
                wrong.append(a)
            hit = next((i for i, (b, e, _) in enumerate(windows) if end >= b and begin <= e + AFTER), None)
            key = f"{a['operation']}:{a['outcome']}:{a.get('code', '')}"
            if hit is None:
                outside[key] += 1
            else:
                inside[key] += 1
                recovery[hit] = max(recovery.get(hit, 0), begin - windows[hit][1])
    hours = {}
    for hour, values in sorted(latency.items()):
        values.sort()
        hours[hour] = {q: round(values[min(len(values) - 1, int(len(values) * p))], 1)
                       for q, p in (("p50", 0.5), ("p95", 0.95), ("p99", 0.99))}
    samples = [json.loads(line) for line in (root / storage / "resources.jsonl").read_text().splitlines()]
    step = max(1, len(samples) // 12)
    print(json.dumps({
        "attempts": count, "outcomes": result["summary"]["outcomes"], "faults": len(windows),
        "wrong": len(wrong), "wrong_samples": wrong[:5],
        "missed_outside_faults": dict(outside), "missed_in_faults": dict(inside),
        "last_miss_after_fault_end_s": round(max(recovery.values()), 2) if recovery else None,
        "latency_ms_by_hour": hours,
        "heap_mib": [s["heap_bytes"] >> 20 for s in samples[::step]],
        "goroutines": [s["goroutines"] for s in samples[::step]],
        "peak_rss_mib": samples[-1]["process_peak_rss_bytes"] >> 20,
    }, indent=1))
    return 1 if wrong or outside else 0


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
