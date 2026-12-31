"""Compare two retained runs of one frozen workload (#348)."""

import argparse
import collections
import hashlib
import json
import math
from pathlib import Path


def load_run(directory):
    """Account for scheduled attempts, including records absent after a stop."""
    path = Path(directory)
    manifest_bytes = (path / "manifest.json").read_bytes()
    manifest = json.loads(manifest_bytes)
    meta = json.loads((path / "run.json").read_text())
    digest = hashlib.sha256(manifest_bytes).hexdigest()
    if meta["manifest_sha256"] != digest:
        raise ValueError(f"{path}: manifest digest differs")
    planned = {}
    for cell in manifest["cells"]:
        for index in range(cell["attempts"]):
            op = manifest["schedule"][index % len(manifest["schedule"])]
            if op == "negative":
                op = "dependency" if index // len(manifest["schedule"]) % 2 == 0 else "missing"
            planned[cell["rate"], index] = op
    events = {}
    event_path = path / "attempts.jsonl"
    if event_path.exists():
        lines = event_path.read_text().splitlines()
        for line in lines:
            try:
                row = json.loads(line)
            except json.JSONDecodeError:
                raise ValueError(f"{path}: damaged attempt record") from None
            identity = row["rate"], row["index"]
            if identity in events or planned.get(identity) != row["operation"]:
                raise ValueError(f"{path}: duplicate or unexpected attempt {identity}")
            events[identity] = row
    result = collections.defaultdict(list)
    for identity, op in planned.items():
        row = events.get(identity)
        if row is None:
            row = {"outcome": "unrecorded", "started": False, "expected": False}
        result[identity[0], op].append(row)
        result[identity[0], "all"].append(row)
    return digest, manifest, meta, result


def percentile(values, fraction):
    if not values:
        return None
    values = sorted(values)
    rank = math.ceil(len(values) * fraction)
    return values[rank - 1]


def describe(rows):
    success = [
        row["latency_ms"] for row in rows
        if row["outcome"] == "ok" and row["expected"]
    ]
    unexpected = sum(not row["expected"] for row in rows)
    outcomes = collections.Counter(row["outcome"] for row in rows)
    counts = ", ".join(f"{key}={outcomes[key]}" for key in sorted(outcomes))
    return len(rows), len(success), unexpected, counts, [
        percentile(success, p) for p in (0.5, 0.95, 0.99)
    ]


def times(values):
    return " / ".join("n/a" if value is None else f"{value:.3f}" for value in values)


def compare(baseline_dir, candidate_dir):
    baseline_digest, manifest, baseline, before = load_run(baseline_dir)
    candidate_digest, _, candidate, after = load_run(candidate_dir)
    if baseline_digest != candidate_digest:
        raise ValueError("The workload manifests differ.")
    if baseline["machine"] != candidate["machine"] or baseline["storage"] != candidate["storage"]:
        raise ValueError("The machine or storage differs.")

    print(f"Baseline: {baseline['source']}")
    print(f"Candidate: {candidate['source']}")
    print(f"Workload: {baseline_digest}")
    print()
    print("Milliseconds, from scheduled arrival to the verified result. "
          "The success sample excludes each negative outcome. "
          "The complete attempt counts and the outcomes stay in the table.")
    print()
    print("| Rate | Operation | Baseline n / verified | Candidate n / verified | "
          "Baseline p50 / p95 / p99 | Candidate p50 / p95 / p99 | p95 change |")
    print("|---:|---|---:|---:|---:|---:|---:|")
    for key in sorted(before):
        rate, operation = key
        n0, verified0, unexpected0, _, p0 = describe(before[key])
        n1, verified1, unexpected1, _, p1 = describe(after[key])
        change = "n/a"
        if min(verified0, verified1) >= 200 and not (unexpected0 or unexpected1) and p0[1]:
            change = f"{(p1[1] / p0[1] - 1) * 100:+.1f}%"
        print(f"| {rate} | {operation} | {n0} / {verified0} | {n1} / {verified1} | "
              f"{times(p0)} | {times(p1)} | {change} |")
    print()
    print("| Rate | Operation | Baseline outcomes | Candidate outcomes |")
    print("|---:|---|---|---|")
    for key in sorted(before):
        print(f"| {key[0]} | {key[1]} | {describe(before[key])[3]} | {describe(after[key])[3]} |")
    print()
    print("A p95 comparison requires 200 verified attempts on each run and no unexpected outcomes. "
          "A p99 with fewer than 1,000 verified attempts has a small sample. "
          "A single pair gives no measure of run-to-run variation.")
    print()
    print("| Rate | Completed rate, baseline / candidate | Process CPU seconds, baseline / candidate | "
          "Process mutex wait seconds, baseline / candidate |")
    print("|---:|---:|---:|---:|")
    for cell in manifest["cells"]:
        rate = cell["rate"]
        data = []
        for directory in (baseline_dir, candidate_dir):
            path = Path(directory) / f"rate-{rate}.json"
            data.append(json.loads(path.read_text()) if path.exists() else None)
        if not all(data):
            print(f"| {rate} | incomplete | incomplete | incomplete |")
            continue
        achieved = [d["achieved_rate"] for d in data]
        cpu = [d["After"]["cpu_seconds"] - d["Before"]["cpu_seconds"] for d in data]
        mutex = [d["After"]["process_mutex_wait_seconds"] - d["Before"]["process_mutex_wait_seconds"] for d in data]
        print(f"| {rate} | {times(achieved)} | {times(cpu)} | {times(mutex)} |")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline")
    parser.add_argument("candidate")
    args = parser.parse_args()
    compare(args.baseline, args.candidate)
