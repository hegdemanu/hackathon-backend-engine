#!/usr/bin/env python3
"""Prints one Markdown table row per endpoint from a load tool's raw output.

  summarize.py jmeter results/jmeter.jtl
  summarize.py vegeta results/vegeta-*.json

k6 prints its own per-endpoint table (lat_*, err_*, req_* metrics).
"""
import csv
import json
import statistics
import sys
from collections import defaultdict
from pathlib import Path

PERCENTILES = (50, 95, 99)
NANOS_PER_MILLI = 1e6
MILLIS_PER_SECOND = 1000
HEADER = "| tool | endpoint | requests | rps | p50 ms | p95 ms | p99 ms | errors |"
RULE = "|---|---|---:|---:|---:|---:|---:|---:|"


def percentile(sorted_values, pct):
    index = min(len(sorted_values) - 1, round(pct / 100 * (len(sorted_values) - 1)))
    return sorted_values[index]


def row(tool, endpoint, count, rps, p50, p95, p99, error_rate):
    return f"| {tool} | {endpoint} | {count} | {rps:.1f} | {p50:.0f} | {p95:.0f} | {p99:.0f} | {error_rate:.2%} |"


def jmeter_rows(path):
    samples = defaultdict(list)
    with open(path, newline="") as f:
        for rec in csv.DictReader(f):
            samples[rec["label"]].append(rec)
    for label, recs in sorted(samples.items()):
        elapsed = sorted(int(r["elapsed"]) for r in recs)
        starts = [int(r["timeStamp"]) for r in recs]
        window_s = max(1, (max(starts) - min(starts)) / MILLIS_PER_SECOND)
        failures = sum(r["success"] != "true" for r in recs)
        yield row("jmeter", label, len(recs), len(recs) / window_s,
                  *(percentile(elapsed, p) for p in PERCENTILES), failures / len(recs))


def vegeta_rows(paths):
    for path in paths:
        report = json.loads(Path(path).read_text())
        lat = report["latencies"]
        name = Path(path).stem.removeprefix("vegeta-")
        yield row("vegeta", name, report["requests"], report["throughput"],
                  *(lat[f"{p}th"] / NANOS_PER_MILLI for p in PERCENTILES), 1 - report["success"])


def main():
    tool, *paths = sys.argv[1:]
    rows = jmeter_rows(paths[0]) if tool == "jmeter" else vegeta_rows(paths)
    print(HEADER)
    print(RULE)
    for line in rows:
        print(line)


if __name__ == "__main__":
    main()
