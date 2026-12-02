#!/usr/bin/env python3
"""Sample one controller process's CPU and resident memory over time.

The output is a JSON record to compare with the core controller targets in
docs/architecture/resource-budgets.md. It measures what it is pointed at: the
workload, hardware and settings are whatever was running, so the record says
nothing about the reference workload unless the person running it set that up
and described it with --workload.

CPU is the change in the process's cumulative user and system CPU time over
each interval, divided by the elapsed monotonic time, as a percentage of one
logical core. Resident memory is the kernel's resident set size. On macOS both
come from proc_pid_rusage (nanosecond CPU time); on Linux from /proc/PID/stat
(clock-tick CPU time, usually 10 ms).
"""

import argparse
import ctypes
import datetime
import json
import math
import os
import platform
import sys
import time

SCHEMA_VERSION = 2

# Copied from docs/architecture/resource-budgets.md so the record carries the
# targets it was meant to be compared with.
TARGETS = {
    "idle_cpu_median_percent_max": 1.0,
    "background_cpu_p95_percent_max": 5.0,
    "resident_memory_mib_max": 128,
}


class Reading:
    """One snapshot: identity is fixed for a process's life; exited is true for
    a process that has ended but not been reaped."""

    def __init__(self, identity, cpu_seconds, resident_bytes, exited):
        self.identity = identity
        self.cpu_seconds = cpu_seconds
        self.resident_bytes = resident_bytes
        self.exited = exited


class _RusageInfoV0(ctypes.Structure):
    _fields_ = [("ri_uuid", ctypes.c_uint8 * 16)] + [(name, ctypes.c_uint64) for name in (
        "ri_user_time", "ri_system_time", "ri_pkg_idle_wkups", "ri_interrupt_wkups",
        "ri_pageins", "ri_wired_size", "ri_resident_size", "ri_phys_footprint",
        "ri_proc_start_abstime", "ri_proc_exit_abstime")]


class _TimebaseInfo(ctypes.Structure):
    _fields_ = [("numer", ctypes.c_uint32), ("denom", ctypes.c_uint32)]


class DarwinReader:
    """proc_pid_rusage reports CPU time in mach absolute-time units."""

    def __init__(self):
        self.lib = ctypes.CDLL("/usr/lib/libSystem.B.dylib", use_errno=True)
        timebase = _TimebaseInfo()
        if self.lib.mach_timebase_info(ctypes.byref(timebase)) != 0 or timebase.denom == 0:
            raise OSError("mach_timebase_info failed")
        self.ns_per_tick = timebase.numer / timebase.denom

    def __call__(self, pid):
        info = _RusageInfoV0()
        if self.lib.proc_pid_rusage(ctypes.c_int(pid), ctypes.c_int(0), ctypes.byref(info)) != 0:
            error = ctypes.get_errno()
            if error == 3:  # ESRCH: no such process.
                return None
            raise OSError(error, os.strerror(error))
        ticks = info.ri_user_time + info.ri_system_time
        return Reading(info.ri_proc_start_abstime, ticks * self.ns_per_tick / 1e9, info.ri_resident_size, info.ri_proc_exit_abstime != 0)


class LinuxReader:
    def __init__(self, proc="/proc"):
        self.proc = proc
        self.ticks = os.sysconf("SC_CLK_TCK")
        self.page = os.sysconf("SC_PAGE_SIZE")

    def __call__(self, pid):
        try:
            with open(f"{self.proc}/{pid}/stat", encoding="ascii", errors="replace") as handle:
                text = handle.read()
        except (FileNotFoundError, ProcessLookupError):
            # ProcessLookupError (ESRCH): reaped between open and read.
            return None
        return parse_linux_stat(text, self.ticks, self.page)


def parse_linux_stat(text, ticks_per_second, page_size):
    """Parse /proc/PID/stat. The command name may contain spaces and ')'."""
    end = text.rfind(")")
    if end < 0:
        raise ValueError("unrecognized /proc stat")
    fields = text[end + 2:].split()
    # fields[0] is field 3 (state); utime and stime are fields 14 and 15,
    # starttime 22 and rss 24 in proc(5) numbering.
    if len(fields) < 22:
        raise ValueError("short /proc stat")
    state = fields[0]
    cpu = (int(fields[11]) + int(fields[12])) / ticks_per_second
    return Reading(int(fields[19]), cpu, int(fields[21]) * page_size, state in ("Z", "X", "x"))


def default_reader():
    system = platform.system()
    if system == "Darwin":
        return DarwinReader()
    if system == "Linux":
        return LinuxReader()
    raise OSError(f"sampling is not implemented on {system}")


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


# A reading is timed by the clock read just before and just after it. If the
# sampler is paused for longer than this between the two, the reading is taken
# again, so a pause cannot shift CPU time into a shorter interval.
MAX_READ_WINDOW = 0.05
READ_ATTEMPTS = 3


def timed_read(reader, pid, clock):
    """Return a reading, the midpoint of the clock reads around it, and the
    width of that window. A retry that finds the process gone, exited or
    replaced is returned at once: a later sign of exit always wins."""
    best = None
    for _ in range(READ_ATTEMPTS):
        before = clock()
        reading = reader(pid)
        after = clock()
        window = after - before
        attempt = (reading, (before + after) / 2, window)
        if reading is None or reading.exited or (best is not None and reading.identity != best[0].identity):
            return attempt
        if best is None or window < best[2]:
            best = attempt
        if window <= MAX_READ_WINDOW:
            break
    return best


def sample(pid, duration, interval, warmup, reader, clock=time.monotonic, sleep=time.sleep):
    """Collect interval samples. Stops early if the process exits or is replaced."""
    first = reader(pid)
    if first is None or first.exited:
        raise ProcessLookupError(f"no running process {pid}")
    if warmup > 0:
        sleep(warmup)
    previous, previous_time, previous_window = timed_read(reader, pid, clock)
    if previous is None or previous.exited or previous.identity != first.identity:
        return [], "process-exited"
    previous_cpu = previous.cpu_seconds
    deadline = previous_time + duration
    samples = []
    while True:
        remaining = deadline - clock()
        if remaining <= 0 and samples:
            return samples, "completed"
        # Always take at least one full interval, even if the duration has
        # already passed, so a completed run has a summary.
        sleep(min(interval, remaining) if samples else interval)
        current, now, window = timed_read(reader, pid, clock)
        if current is None or current.exited or current.identity != first.identity:
            return samples, "process-exited"
        elapsed = now - previous_time
        cpu = current.cpu_seconds - previous_cpu
        if elapsed <= 0:
            raise ValueError("the monotonic clock did not advance")
        samples.append({
            "elapsed_s": round(elapsed, 3),
            # A small backward step in reported CPU time counts as none.
            "cpu_percent_one_core": round(max(cpu, 0) / elapsed * 100, 3),
            "resident_mib": round(current.resident_bytes / 2**20, 2),
            # Each end of the interval is known to within half its read window.
            "timing_uncertainty_s": round((previous_window + window) / 2, 4),
        })
        # A reading that steps back is not a new baseline, or the next interval
        # would count the same CPU time twice.
        previous_cpu, previous_time, previous_window = max(previous_cpu, current.cpu_seconds), now, window


def summarize(samples):
    if not samples:
        return None
    cpu = [s["cpu_percent_one_core"] for s in samples]
    rss = [s["resident_mib"] for s in samples]
    return {
        "samples": len(samples),
        "cpu_percent_one_core": {"median": round(median(cpu), 3), "p95": round(percentile(cpu, 0.95), 3), "max": max(cpu)},
        "resident_mib": {"median": round(median(rss), 2), "max": max(rss), "last": rss[-1]},
        "max_timing_uncertainty_s": max(s["timing_uncertainty_s"] for s in samples),
    }


def positive_finite(text):
    value = float(text)
    if not math.isfinite(value) or value <= 0:
        raise argparse.ArgumentTypeError("must be a positive number")
    return value


def non_negative_finite(text):
    value = float(text)
    if not math.isfinite(value) or value < 0:
        raise argparse.ArgumentTypeError("must be zero or a positive number")
    return value


def main(argv=None, reader=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--pid", type=int, required=True, help="controller process id, e.g. from `cozysoc status`")
    parser.add_argument("--workload", required=True, help="what was running, e.g. 'idle, Device Watch enabled, 40 devices'")
    parser.add_argument("--duration", type=positive_finite, default=900, help="seconds to sample after warm-up (default 900)")
    parser.add_argument("--interval", type=positive_finite, default=5, help="seconds per sample (default 5)")
    parser.add_argument("--warmup", type=non_negative_finite, default=0, help="seconds to wait before sampling (default 0)")
    parser.add_argument("--out", help="write the JSON record here instead of standard output")
    args = parser.parse_args(argv)
    if not 0 < args.pid <= 2**31 - 1:
        parser.error("pid must be a positive 32-bit process id")

    if args.out and os.path.lexists(args.out):
        parser.error(f"{args.out} already exists")

    began = datetime.datetime.now(datetime.timezone.utc)
    try:
        samples, stopped = sample(args.pid, args.duration, args.interval, args.warmup, reader or default_reader())
    except (ProcessLookupError, OSError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    record = {
        "schema_version": SCHEMA_VERSION,
        "began_at": began.isoformat(timespec="seconds"),
        "workload": args.workload,
        "host": {"system": platform.system(), "release": platform.release(), "machine": platform.machine(), "platform": platform.platform()},
        "pid": args.pid,
        "settings": {"duration_s": args.duration, "interval_s": args.interval, "warmup_s": args.warmup},
        "stopped": stopped,
        "summary": summarize(samples),
        "targets": TARGETS,
        "note": "Measured on this host and workload only. Compare idle CPU with the idle target only when nothing else was exercised, and record hardware and settings with the result.",
        "samples": samples,
    }
    text = json.dumps(record, indent=2, allow_nan=False) + "\n"
    if args.out:
        with open(args.out, "x", encoding="utf-8") as handle:
            handle.write(text)
    else:
        sys.stdout.write(text)
    return 0 if stopped == "completed" else 2


if __name__ == "__main__":
    sys.exit(main())
