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
(clock-tick CPU time, usually 10 ms) and /proc/PID/smaps_rollup (exact RSS).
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

    def __init__(self, identity, cpu_seconds, resident_bytes, exited, resident_exact=True):
        self.identity = identity
        self.cpu_seconds = cpu_seconds
        self.resident_bytes = resident_bytes
        self.exited = exited
        self.resident_exact = resident_exact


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
        # Under Rosetta the timebase this process sees is 1:1 while the kernel
        # still reports native ticks, which would undercount CPU about 42 times.
        translated = ctypes.c_int(0)
        size = ctypes.c_size_t(ctypes.sizeof(translated))
        if self.lib.sysctlbyname(b"sysctl.proc_translated", ctypes.byref(translated), ctypes.byref(size), None, ctypes.c_size_t(0)) != 0:
            # ENOENT: a macOS without Rosetta, so not translated. Anything else
            # leaves it unknown, and an unknown answer is refused.
            if ctypes.get_errno() != 2:
                raise OSError("cannot tell whether this Python runs under Rosetta, which misreports CPU time")
        elif translated.value == 1:
            raise OSError("this Python runs under Rosetta, which misreports CPU time; run the sampler with a native arm64 Python")
        timebase = _TimebaseInfo()
        if self.lib.mach_timebase_info(ctypes.byref(timebase)) != 0 or timebase.denom == 0:
            raise OSError("mach_timebase_info failed")
        self.seen = False
        self.ns_per_tick = timebase.numer / timebase.denom
        self.cpu_resolution_s = self.ns_per_tick / 1e9

    def __call__(self, pid):
        info = _RusageInfoV0()
        if self.lib.proc_pid_rusage(ctypes.c_int(pid), ctypes.c_int(0), ctypes.byref(info)) != 0:
            error = ctypes.get_errno()
            if error == 3:  # ESRCH: no such process.
                return None
            if error == 1 and self.seen:
                # EPERM after a successful read: the PID now belongs to a
                # process of another user, so the one being sampled is gone.
                return None
            raise OSError(error, os.strerror(error))
        self.seen = True
        ticks = info.ri_user_time + info.ri_system_time
        return Reading(info.ri_proc_start_abstime, ticks * self.ns_per_tick / 1e9, info.ri_resident_size, info.ri_proc_exit_abstime != 0)


class LinuxReader:
    def __init__(self, proc="/proc"):
        self.proc = proc
        self.ticks = os.sysconf("SC_CLK_TCK")
        self.page = os.sysconf("SC_PAGE_SIZE")
        # User and system time are each truncated to a tick, so a reading can
        # be off by up to two ticks.
        self.cpu_resolution_s = 2 / self.ticks

    def _stat(self, pid):
        try:
            with open(f"{self.proc}/{pid}/stat", encoding="ascii", errors="replace") as handle:
                return parse_linux_stat(handle.read(), self.ticks, self.page)
        except (FileNotFoundError, ProcessLookupError):
            # ProcessLookupError (ESRCH): reaped between open and read.
            return None

    def __call__(self, pid):
        before = self._stat(pid)
        if before is None:
            return None
        # The stat RSS is a fast approximate counter that can lag by a few MiB on
        # hosts with many CPUs; smaps_rollup walks the page tables and is exact.
        # It is absent on kernels without page monitoring and may be denied.
        try:
            with open(f"{self.proc}/{pid}/smaps_rollup", encoding="ascii", errors="replace") as handle:
                exact = parse_smaps_rollup_rss(handle.read())
        except ProcessLookupError:
            return None  # ESRCH: the process is exiting and its memory is gone.
        except (FileNotFoundError, PermissionError):
            exact = None  # No page monitoring in this kernel, or access denied.
        # Read stat again: the process may have exited, or its PID been reused,
        # while smaps_rollup was read. Only a match keeps the exact RSS.
        after = self._stat(pid)
        if after is None or after.identity != before.identity:
            # The process read first is gone; whatever has its PID now is not it.
            return None
        if after.exited:
            return after
        if exact is None:
            after.resident_exact = False
        else:
            after.resident_bytes = exact
        return after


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


def parse_smaps_rollup_rss(text):
    """Return the Rss line of /proc/PID/smaps_rollup in bytes, or None."""
    for line in text.splitlines():
        fields = line.split()
        if len(fields) == 3 and fields[0] == "Rss:" and fields[2] == "kB":
            return int(fields[1]) * 1024
    return None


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


# Each reading is timed at the midpoint of the clock reads taken just before and
# just after it, so a pause around a read is visible as timing uncertainty
# rather than hidden. Samples whose uncertainty exceeds this share of their
# interval are kept in the record but left out of the summary.
MAX_UNCERTAINTY_SHARE = 0.05
# An interval shorter than this share of the planned one, such as a final tail,
# is too short for coarse CPU counters; one longer than the maximum share, after
# the sampler was paused, averages away bursts the planned interval would show.
# Both are left out of the CPU summary.
MIN_INTERVAL_SHARE = 0.5
MAX_INTERVAL_SHARE = 1.5
# The CPU counter's resolution is at most this share of an interval, so its
# rounding moves a sample by no more than half a percent of one core. Each
# sample also records its own bound, cpu_error_percent_one_core.
MAX_RESOLUTION_SHARE = 0.005


def timed_read(reader, pid, clock):
    """Return a reading, the midpoint of the clock reads around it, and the
    width of that window."""
    before = clock()
    reading = reader(pid)
    after = clock()
    return reading, (before + after) / 2, after - before


def sample(pid, duration, interval, warmup, reader, clock=time.monotonic, sleep=time.sleep):
    """Collect interval samples. Stops early if the process exits or is replaced.
    Every reading is the next interval's baseline, so no CPU time between the
    first and last reading is left out."""
    first = reader(pid)
    if first is None or first.exited:
        raise ProcessLookupError(f"no running process {pid}")
    if warmup > 0:
        sleep(warmup)
    previous, previous_time, previous_window = timed_read(reader, pid, clock)
    if previous is None or previous.exited or previous.identity != first.identity:
        return [], "process-exited"
    previous_cpu = previous.cpu_seconds
    # Count the duration from the latest moment the baseline could have been
    # captured, and finish only on a reading that started after the deadline,
    # so the measured span is never shorter than the duration.
    deadline = previous_time + previous_window / 2 + duration
    planned = min(interval, duration)
    resolution = getattr(reader, "cpu_resolution_s", 0) or 0
    samples = []
    while True:
        # Complete only once a reading reaches the deadline, so a pause in the
        # sampler cannot leave the end of the run unmeasured.
        # Use the start of the last reading's window: a pause after the snapshot
        # moves the midpoint later than the counters were actually read.
        if samples and previous_time - previous_window / 2 >= deadline:
            return samples, "completed"
        if samples:
            sleep(max(0.0, min(interval, deadline - clock())))
        else:
            # The first interval is never cut to nothing, and is at most the
            # duration, so a short run stays short.
            sleep(planned)
        current, now, window = timed_read(reader, pid, clock)
        if current is None or current.exited or current.identity != first.identity:
            return samples, "process-exited"
        elapsed = now - previous_time
        cpu = current.cpu_seconds - previous_cpu
        if elapsed <= 0:
            raise ValueError("the monotonic clock did not advance")
        uncertainty = (previous_window + window) / 2
        samples.append({
            "elapsed_s": round(elapsed, 3),
            # A small backward step in reported CPU time counts as none.
            "cpu_percent_one_core": round(max(cpu, 0) / elapsed * 100, 3),
            # Four places keep a single 4 KiB page visible against a MiB target.
            "resident_mib": round(current.resident_bytes / 2**20, 4),
            # Each end of the interval is known to within half its read window.
            "timing_uncertainty_s": round(uncertainty, 4),
            # The CPU counter's rounding can move this sample by up to this much.
            "cpu_error_percent_one_core": round(resolution / elapsed * 100, 3),
            "resident_exact": current.resident_exact,
            "reliable": uncertainty <= MAX_UNCERTAINTY_SHARE * elapsed
            and MIN_INTERVAL_SHARE * planned <= elapsed <= MAX_INTERVAL_SHARE * planned
            and resolution <= MAX_RESOLUTION_SHARE * elapsed,
        })
        # A reading that steps back is not a new baseline, or the next interval
        # would count the same CPU time twice.
        previous_cpu, previous_time, previous_window = max(previous_cpu, current.cpu_seconds), now, window


def summarize(samples):
    """Summarize CPU over the reliable samples and memory over all of them, since
    a memory reading does not depend on the interval's timing. CPU is None when
    no sample is reliable; the whole summary is None with no samples at all."""
    if not samples:
        return None
    reliable = [s for s in samples if s["reliable"]]
    cpu = [s["cpu_percent_one_core"] for s in reliable]
    rss = [s["resident_mib"] for s in samples]
    return {
        "samples": len(reliable),
        "unreliable_samples_excluded": len(samples) - len(reliable),
        "cpu_percent_one_core": {"median": round(median(cpu), 3), "p95": round(percentile(cpu, 0.95), 3), "max": max(cpu)} if cpu else None,
        # A figure within this distance of a target is not on either side of it.
        "max_cpu_error_percent_one_core": max(s["cpu_error_percent_one_core"] for s in reliable) if reliable else None,
        "resident_mib": {"samples": len(samples), "median": round(median(rss), 4), "max": max(rss), "last": rss[-1]},
        # False when Linux could not read smaps_rollup and the approximate stat
        # counter was used, which can be a few MiB low.
        "resident_exact": all(s["resident_exact"] for s in samples),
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
        reader = reader or default_reader()
        samples, stopped = sample(args.pid, args.duration, args.interval, args.warmup, reader)
    except (ProcessLookupError, OSError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    summary = summarize(samples)
    if stopped == "completed" and (summary is None or summary["cpu_percent_one_core"] is None):
        stopped = "no-reliable-samples"
    record = {
        "schema_version": SCHEMA_VERSION,
        "began_at": began.isoformat(timespec="seconds"),
        "workload": args.workload,
        "host": {"system": platform.system(), "release": platform.release(), "machine": platform.machine(), "platform": platform.platform()},
        "pid": args.pid,
        "settings": {"duration_s": args.duration, "interval_s": args.interval, "warmup_s": args.warmup},
        "cpu_resolution_s": getattr(reader, "cpu_resolution_s", None),
        "stopped": stopped,
        "summary": summary,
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
