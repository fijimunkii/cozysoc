#!/usr/bin/env python3
"""Sample one controller process's CPU and resident memory over time.

The output is a JSON record to compare with the core controller targets in
docs/architecture/resource-budgets.md. It measures what it is pointed at: the
workload, hardware and settings are whatever was running, so the record says
nothing about the reference workload unless the person running it set that up
and described it with --workload.

CPU is the change in the process's cumulative CPU time over each interval,
divided by the elapsed monotonic time, as a percentage of one logical core.
Resident memory is the kernel's resident set size. Both come from ps(1).
"""

import argparse
import datetime
import json
import math
import platform
import subprocess
import sys
import time

SCHEMA_VERSION = 1

# Copied from docs/architecture/resource-budgets.md so the record carries the
# targets it was meant to be compared with.
TARGETS = {
    "idle_cpu_median_percent_max": 1.0,
    "background_cpu_p95_percent_max": 5.0,
    "resident_memory_mib_max": 128,
}


def parse_cpu_time(value):
    """Return seconds from ps cputime: [[DD-]HH:]MM:SS[.ss]."""
    value = value.strip()
    days = 0
    if "-" in value:
        day_text, value = value.split("-", 1)
        days = int(day_text)
    parts = value.split(":")
    if not 2 <= len(parts) <= 3:
        raise ValueError(f"unrecognized cputime {value!r}")
    seconds = float(parts[-1])
    minutes = int(parts[-2])
    hours = int(parts[0]) if len(parts) == 3 else 0
    if seconds < 0 or minutes < 0 or hours < 0 or days < 0:
        raise ValueError(f"negative cputime {value!r}")
    return ((days * 24 + hours) * 60 + minutes) * 60 + seconds


def read_process(pid):
    """Return (start label, cpu seconds, rss KiB), or None if the process is gone."""
    result = subprocess.run(
        ["ps", "-o", "lstart=,time=,rss=", "-p", str(pid)],
        capture_output=True, text=True, check=False,
    )
    line = result.stdout.strip()
    if result.returncode != 0 or not line:
        return None
    fields = line.split()
    # lstart is five fields on macOS and Linux, e.g. "Tue Dec  1 17:28:58 2026".
    if len(fields) != 7:
        raise ValueError(f"unexpected ps output {line!r}")
    return " ".join(fields[:5]), parse_cpu_time(fields[5]), int(fields[6])


def percentile(values, fraction):
    """Nearest-rank percentile of a non-empty list."""
    ordered = sorted(values)
    rank = max(1, math.ceil(fraction * len(ordered)))
    return ordered[rank - 1]


def median(values):
    ordered = sorted(values)
    middle = len(ordered) // 2
    if len(ordered) % 2:
        return ordered[middle]
    return (ordered[middle - 1] + ordered[middle]) / 2


def sample(pid, duration, interval, warmup, reader=read_process, clock=time.monotonic, sleep=time.sleep):
    """Collect interval samples. Stops early if the process exits or is replaced."""
    first = reader(pid)
    if first is None:
        raise ProcessLookupError(f"no process {pid}")
    start_label = first[0]
    if warmup > 0:
        sleep(warmup)
    previous = reader(pid)
    if previous is None or previous[0] != start_label:
        return start_label, [], "process-exited"
    previous_time = clock()
    deadline = previous_time + duration
    samples = []
    stopped = "completed"
    while clock() < deadline:
        sleep(interval)
        current = reader(pid)
        now = clock()
        if current is None or current[0] != start_label:
            stopped = "process-exited"
            break
        elapsed = now - previous_time
        cpu = current[1] - previous[1]
        if elapsed <= 0 or cpu < 0:
            raise ValueError("process CPU time or the monotonic clock went backwards")
        samples.append({
            "elapsed_s": round(elapsed, 3),
            "cpu_percent_one_core": round(cpu / elapsed * 100, 3),
            "resident_mib": round(current[2] / 1024, 2),
        })
        previous, previous_time = current, now
    return start_label, samples, stopped


def summarize(samples):
    if not samples:
        return None
    cpu = [s["cpu_percent_one_core"] for s in samples]
    rss = [s["resident_mib"] for s in samples]
    return {
        "samples": len(samples),
        "cpu_percent_one_core": {"median": round(median(cpu), 3), "p95": round(percentile(cpu, 0.95), 3), "max": max(cpu)},
        "resident_mib": {"median": round(median(rss), 2), "max": max(rss), "last": rss[-1]},
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--pid", type=int, required=True, help="controller process id, e.g. from `cozysoc service status`")
    parser.add_argument("--workload", required=True, help="what was running, e.g. 'idle, Device Watch enabled, 40 devices'")
    parser.add_argument("--duration", type=float, default=900, help="seconds to sample after warm-up (default 900)")
    parser.add_argument("--interval", type=float, default=5, help="seconds per sample (default 5)")
    parser.add_argument("--warmup", type=float, default=0, help="seconds to wait before sampling (default 0)")
    parser.add_argument("--out", help="write the JSON record here instead of standard output")
    args = parser.parse_args(argv)
    if args.pid <= 0 or args.duration <= 0 or args.interval <= 0 or args.warmup < 0:
        parser.error("pid, duration and interval must be positive and warmup not negative")
    if args.interval < 1:
        print("warning: ps reports CPU time to 10 ms, so intervals under 1 s are coarse", file=sys.stderr)

    began = datetime.datetime.now(datetime.timezone.utc)
    try:
        start_label, samples, stopped = sample(args.pid, args.duration, args.interval, args.warmup)
    except ProcessLookupError as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    record = {
        "schema_version": SCHEMA_VERSION,
        "began_at": began.isoformat(timespec="seconds"),
        "workload": args.workload,
        "host": {"system": platform.system(), "release": platform.release(), "machine": platform.machine(), "platform": platform.platform()},
        "process": {"pid": args.pid, "started": start_label},
        "settings": {"duration_s": args.duration, "interval_s": args.interval, "warmup_s": args.warmup},
        "stopped": stopped,
        "summary": summarize(samples),
        "targets": TARGETS,
        "note": "Measured on this host and workload only. Compare idle CPU with the idle target only when nothing else was exercised, and record hardware and settings with the result.",
        "samples": samples,
    }
    text = json.dumps(record, indent=2) + "\n"
    if args.out:
        with open(args.out, "x", encoding="utf-8") as handle:
            handle.write(text)
    else:
        sys.stdout.write(text)
    return 0 if stopped == "completed" else 2


if __name__ == "__main__":
    sys.exit(main())
