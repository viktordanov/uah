"""Helpers for baseline.sh. Run with python3 -I.

  parse.py bench  REV ROUND GROUP LOAD < go-test-bench-output   -> CSV rows
  parse.py perf   REV ROUND LOAD REPORT.json                    -> CSV rows
  parse.py json   REV ROUND GROUP LOAD FILE.json                -> CSV rows
  parse.py kv     REV ROUND GROUP LOAD FILE                     -> CSV rows ("name value" lines)
  parse.py hyper  REV ROUND GROUP LOAD NAME FILE.json           -> CSV rows (hyperfine export)
  parse.py summary RESULTS.csv                                   -> Markdown medians by rev
"""
import csv
import json
import re
import statistics
import sys

def row(rev, rnd, group, metric, value, unit, load):
    csv.writer(sys.stdout).writerow([rev, rnd, group, metric, f"{float(value):.4g}", unit, load])

BENCH = re.compile(r"^(Benchmark\S+?)(?:-\d+)?\s+\d+\s+(.*)$")
PERF_KEYS = {"first_frame_ms": "ms", "first_paint_ms": "ms", "cpu_ms": "ms", "alloc_mb": "MB",
             "peak_heap_mb": "MB", "cache_ms": "ms", "wall_ms": "ms", "view_p95_ms": "ms"}

def bench(rev, rnd, group, load):
    for line in sys.stdin:
        m = BENCH.match(line.strip())
        if not m:
            continue
        name, rest = m.groups()
        parts = rest.split()
        for value, unit in zip(parts[0::2], parts[1::2]):
            if unit == "ns/op":
                row(rev, rnd, group, name, float(value) / 1e6, "ms/op", load)
            else:
                row(rev, rnd, group, name + ":" + unit, value, unit, load)

def perf(rev, rnd, load, path):
    report = json.load(open(path))
    for r in report["results"]:
        for key, value in sorted(r["metrics"].items()):
            if key in PERF_KEYS:
                row(rev, rnd, "perf", r["name"] + ":" + key, value, PERF_KEYS[key], load)

def jsonfile(rev, rnd, group, load, path):
    for key, value in sorted(json.load(open(path)).items()):
        if isinstance(value, bool):
            value = int(value)
        row(rev, rnd, group, key, value, "", load)

def kv(rev, rnd, group, load, path):
    for line in open(path):
        parts = line.split()
        if len(parts) == 2:
            row(rev, rnd, group, parts[0], parts[1], "", load)

def hyper(rev, rnd, group, load, name, path):
    r = json.load(open(path))["results"][0]
    if "median" in r:  # hyperfine 1.x
        row(rev, rnd, group, name + ":wall_median", r["median"] * 1000, "ms", load)
        return
    s = r["summary"]  # hyperfine 2.x
    row(rev, rnd, group, name + ":wall_median", s["time_wall_clock"]["median"] * 1000, "ms", load)
    row(rev, rnd, group, name + ":cpu_median", s["time_cpu"]["median"] * 1000, "ms", load)
    row(rev, rnd, group, name + ":peak_rss", s["memory_peak_resident"]["median"] / (1 << 20), "MiB", load)

def summary(path):
    data, loads, revs = {}, {}, []
    for rev, rnd, group, metric, value, unit, load in csv.reader(open(path)):
        if rev == "rev":
            continue
        if rev not in revs:
            revs.append(rev)
        key = (group, metric, unit)
        data.setdefault(key, {}).setdefault(rev, []).append(float(value))
        loads.setdefault(rev, []).append(float(load))
    print("| Group | Metric | Unit | " + " | ".join(f"{r} median (n)" for r in revs) + " |")
    print("|---|---|---|" + "---:|" * len(revs))
    for (group, metric, unit), by in sorted(data.items()):
        cells = [f"{statistics.median(by[r]):.4g} ({len(by[r])})" if r in by else "" for r in revs]
        print(f"| {group} | {metric} | {unit} | " + " | ".join(cells) + " |")
    print()
    for r in revs:
        print(f"- {r}: 1-minute load average while measuring, median {statistics.median(loads[r]):.2f}, range {min(loads[r]):.2f}–{max(loads[r]):.2f}")

if __name__ == "__main__":
    cmd, args = sys.argv[1], sys.argv[2:]
    {"bench": bench, "perf": perf, "json": jsonfile, "kv": kv, "hyper": hyper, "summary": summary}[cmd](*args)
