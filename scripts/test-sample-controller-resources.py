#!/usr/bin/env python3
"""Regression checks for the controller resource sampler."""

import contextlib
import importlib.util
import io
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).with_name("sample-controller-resources.py")
SPEC = importlib.util.spec_from_file_location("sampler", SCRIPT)
sampler = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(sampler)

Reading = sampler.Reading


class FakeProcess:
    """Replays readings against a fake clock."""

    def __init__(self, readings, read_delays=(), after_read_delays=()):
        self.readings = list(readings)
        self.read_delays = list(read_delays)
        self.after_read_delays = list(after_read_delays)
        self.now = 0.0
        self.sleeps = []

    def read(self, _pid):
        # A delay before the snapshot models a pause between the clock read
        # and the counter capture.
        if self.read_delays:
            self.now += self.read_delays.pop(0)
        reading = self.readings.pop(0) if self.readings else None
        # A delay after the snapshot models the sampler pausing before it
        # next reads the clock.
        if self.after_read_delays:
            self.now += self.after_read_delays.pop(0)
        return reading

    def clock(self):
        return self.now

    def sleep(self, seconds):
        self.sleeps.append(seconds)
        self.now += seconds


def run(fake, duration, interval=5, warmup=0):
    return sampler.sample(1, duration, interval, warmup, fake.read, clock=fake.clock, sleep=fake.sleep)


class SamplerTests(unittest.TestCase):
    def test_parses_linux_stat_with_awkward_command_names(self):
        rest = "S 1 1 1 0 -1 4194560 100 0 0 0 250 50 0 0 20 0 3 0 777 123456 4096"
        reading = sampler.parse_linux_stat("42 (co) zy (soc)) " + rest + " 0 0", 100, 4096)
        self.assertEqual((reading.identity, reading.cpu_seconds, reading.resident_bytes, reading.exited), (777, 3.0, 4096 * 4096, False))
        zombie = sampler.parse_linux_stat("42 (cozysoc) Z" + rest[1:], 100, 4096)
        self.assertTrue(zombie.exited)
        with self.assertRaises(ValueError):
            sampler.parse_linux_stat("42 (cozysoc) S 1 2", 100, 4096)

    def test_percentile_and_median(self):
        values = list(range(1, 21))
        self.assertEqual(sampler.percentile(values, 0.95), 19)
        self.assertEqual(sampler.percentile([7], 0.95), 7)
        self.assertEqual(sampler.median([3, 1, 2]), 2)
        self.assertEqual(sampler.median([4, 1, 2, 3]), 2.5)

    def test_cpu_is_interval_time_over_monotonic_elapsed(self):
        fake = FakeProcess([
            Reading("a", 10.0, 2**20, False),  # identity
            Reading("a", 10.0, 2**20, False),  # baseline
            Reading("a", 10.05, 2 * 2**20, False),  # 0.05 s over 5 s: 1%
            Reading("a", 10.30, 3 * 2**20, False),  # 0.25 s over 5 s: 5%
        ])
        samples, stopped = run(fake, 10)
        self.assertEqual(stopped, "completed")
        self.assertEqual([s["cpu_percent_one_core"] for s in samples], [1.0, 5.0])
        self.assertEqual([s["resident_mib"] for s in samples], [2.0, 3.0])
        self.assertEqual(sampler.summarize(samples)["cpu_percent_one_core"]["median"], 3.0)

    def test_last_interval_is_cut_to_the_requested_duration(self):
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 4)
        samples, stopped = run(fake, 7)
        self.assertEqual(stopped, "completed")
        self.assertEqual(fake.sleeps, [5, 2])
        self.assertEqual(len(samples), 2)

    def test_takes_one_interval_even_if_the_duration_has_passed(self):
        # The baseline read itself takes longer than the whole duration.
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 3, read_delays=[0, 0.01])
        samples, stopped = run(fake, 1e-3)
        self.assertEqual((stopped, len(samples), fake.sleeps), ("completed", 1, [1e-3]))

    def test_a_paused_read_is_kept_out_of_the_summary_without_losing_cpu(self):
        # Identity, baseline, a read paused 1 s around its snapshot, then a
        # prompt one. CPU grows 0.05 s per 5 s interval throughout.
        fake = FakeProcess(
            [Reading("a", 10.0, 1, False), Reading("a", 10.0, 1, False), Reading("a", 10.05, 1, False), Reading("a", 10.10, 1, False)],
            read_delays=[0, 0, 1.0, 0],
        )
        samples, stopped = run(fake, 10)
        self.assertEqual(stopped, "completed")
        self.assertEqual([s["reliable"] for s in samples], [False, False])
        self.assertIsNone(sampler.summarize(samples)["cpu_percent_one_core"])
        self.assertEqual(sampler.summarize(samples)["resident_mib"]["samples"], 2)
        # Every interval is baselined on the previous reading: none is skipped.
        self.assertAlmostEqual(sum(s["cpu_percent_one_core"] * s["elapsed_s"] / 100 for s in samples), 0.10, places=3)

    def test_summary_uses_reliable_samples_and_counts_the_rest(self):
        samples = [
            {"cpu_percent_one_core": 1.0, "cpu_error_percent_one_core": 0.4, "resident_mib": 10.0, "resident_exact": True, "reliable": True},
            {"cpu_percent_one_core": 50.0, "cpu_error_percent_one_core": 4.0, "resident_mib": 99.0, "resident_exact": False, "reliable": False},
        ]
        summary = sampler.summarize(samples)
        self.assertEqual((summary["samples"], summary["unreliable_samples_excluded"], summary["cpu_percent_one_core"]["max"]), (1, 1, 1.0))
        self.assertEqual(summary["max_cpu_error_percent_one_core"], 0.4)
        # Memory does not depend on interval timing, so every reading counts.
        self.assertEqual((summary["resident_mib"]["max"], summary["resident_mib"]["last"], summary["resident_exact"]), (99.0, 99.0, False))

    def test_a_pause_past_the_deadline_still_reads_at_the_end(self):
        # The sampler is paused after its first interval until past the
        # deadline; it must read again rather than complete with a gap.
        fake = FakeProcess(
            [Reading("a", 1.0, 1, False), Reading("a", 1.0, 1, False), Reading("a", 1.05, 1, False), Reading("a", 1.3, 1, False)],
            after_read_delays=[0, 0, 6],  # Paused after the first interval read, until second 11.
        )
        samples, stopped = run(fake, 10)
        self.assertEqual(stopped, "completed")
        self.assertEqual(len(samples), 2)
        self.assertGreaterEqual(sum(s["elapsed_s"] for s in samples), 10)

    def test_a_short_tail_interval_is_left_out_of_the_summary(self):
        fake = FakeProcess([Reading("a", 1.0, 1, False), Reading("a", 1.0, 1, False), Reading("a", 1.05, 1, False), Reading("a", 1.06, 1, False)])
        samples, _ = run(fake, 5.02)
        self.assertEqual([s["reliable"] for s in samples], [True, False])
        self.assertEqual(sampler.summarize(samples)["samples"], 1)

    def test_linux_reader_falls_back_without_smaps_and_rechecks_identity(self):
        def write_stat(proc, start):
            os.makedirs(os.path.join(proc, "7"), exist_ok=True)
            rest = f"S 1 1 1 0 -1 0 0 0 0 0 100 0 0 0 20 0 1 0 {start} 1 10"
            with open(os.path.join(proc, "7", "stat"), "w") as handle:
                handle.write("7 (cozysoc) " + rest + "\n")

        with tempfile.TemporaryDirectory() as proc:
            write_stat(proc, 555)
            reader = sampler.LinuxReader(proc)
            # No smaps_rollup, as on a kernel without page monitoring: still live.
            reading = reader(7)
            self.assertEqual((reading.identity, reading.resident_exact), (555, False))
            with open(os.path.join(proc, "7", "smaps_rollup"), "w") as handle:
                handle.write("Rss: 2048 kB\n")
            reading = reader(7)
            self.assertEqual((reading.resident_bytes, reading.resident_exact), (2048 * 1024, True))

            # The PID is reused while smaps_rollup is read: the new identity is
            # returned, without the old process's exact RSS.
            real_open = open
            def reuse(path, *args, **kwargs):
                handle = real_open(path, *args, **kwargs)
                if path.endswith("smaps_rollup"):
                    write_stat(proc, 999)
                return handle
            sampler.open = reuse
            try:
                reading = reader(7)
            finally:
                del sampler.open
            self.assertIsNone(reading, "the process read first is gone")

            # The process is exiting: its memory is gone but stat still reads.
            def exiting(path, *args, **kwargs):
                if path.endswith("smaps_rollup"):
                    raise ProcessLookupError(3, "No such process")
                return real_open(path, *args, **kwargs)
            sampler.open = exiting
            try:
                self.assertIsNone(reader(7))
            finally:
                del sampler.open

            os.remove(os.path.join(proc, "7", "stat"))
            self.assertIsNone(reader(7))

    def test_a_pause_after_the_last_snapshot_does_not_end_the_run_early(self):
        # The interval read's snapshot is at 0.41 of a 1 s run, then the sampler
        # pauses 1.2 s, pushing the window's midpoint (1.01) past the deadline.
        fake = FakeProcess(
            [Reading("a", 1.0, 1, False)] * 2 + [Reading("a", 1.01, 1, False), Reading("a", 1.02, 1, False)],
            after_read_delays=[0, 0, 1.2, 0],
        )
        original = fake.sleep
        samples, stopped = sampler.sample(1, 1, 0.41, 0, fake.read, clock=fake.clock, sleep=original)
        self.assertEqual(stopped, "completed")
        self.assertEqual(len(samples), 2)

    def test_a_delayed_baseline_does_not_shorten_the_run(self):
        # The baseline read takes 0.4 s; the measured span must still cover the
        # whole duration from the latest moment the baseline was captured.
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 6, read_delays=[0, 0.4])
        samples, stopped = run(fake, 15)
        self.assertEqual(stopped, "completed")
        self.assertGreaterEqual(sum(s["elapsed_s"] for s in samples), 15 - 0.2)
        self.assertGreaterEqual(fake.now, 0.4 + 15)

    def test_a_long_gap_after_a_pause_is_left_out_of_the_cpu_summary(self):
        # The sampler is paused for two minutes during a 5 s interval; that
        # interval would average away a burst, so it is not reliable.
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 2 + [Reading("a", 1.05, 1, False), Reading("a", 8.25, 1, False), Reading("a", 8.30, 1, False)])
        original = fake.sleep
        def sleep(seconds):
            original(seconds)
            if len(fake.sleeps) == 2:
                fake.now += 120
        samples, _ = sampler.sample(1, 15, 5, 0, fake.read, clock=fake.clock, sleep=sleep)
        self.assertEqual([s["reliable"] for s in samples], [True, False])  # The pause also ran past the deadline.
        self.assertEqual(sampler.summarize(samples)["unreliable_samples_excluded"], 1)

    def test_a_stretched_short_run_is_not_reliable(self):
        # A 2 s run plans a 2 s interval; a pause stretches it to 5 s.
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 2 + [Reading("a", 1.24, 1, False)])
        original = fake.sleep
        def sleep(seconds):
            original(seconds)
            fake.now += 3
        samples, stopped = sampler.sample(1, 2, 5, 0, fake.read, clock=fake.clock, sleep=sleep)
        self.assertEqual((stopped, [s["reliable"] for s in samples]), ("completed", [False]))
        self.assertIsNone(sampler.summarize(samples)["cpu_percent_one_core"])

    def test_intervals_too_short_for_the_cpu_counter_are_not_reliable(self):
        class TickReader:
            cpu_resolution_s = 0.01
            def __init__(self, fake):
                self.fake = fake
            def __call__(self, pid):
                return self.fake.read(pid)
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 4)
        samples, _ = sampler.sample(1, 0.5, 0.25, 0, TickReader(fake), clock=fake.clock, sleep=fake.sleep)
        self.assertEqual([s["reliable"] for s in samples], [False, False])
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 3)
        samples, _ = sampler.sample(1, 5, 5, 0, TickReader(fake), clock=fake.clock, sleep=fake.sleep)
        self.assertEqual([s["reliable"] for s in samples], [True])
        self.assertEqual(samples[0]["cpu_error_percent_one_core"], 0.2)

    def test_short_runs_stay_short(self):
        fake = FakeProcess([Reading("a", 1.0, 1, False)] * 3)
        samples, stopped = run(fake, 1)
        self.assertEqual((stopped, len(samples), fake.sleeps), ("completed", 1, [1]))

    def test_parses_exact_rss_from_smaps_rollup(self):
        text = "55d0-7ff [rollup]\nRss:              133120 kB\nPss:              120000 kB\n"
        self.assertEqual(sampler.parse_smaps_rollup_rss(text), 133120 * 1024)
        self.assertIsNone(sampler.parse_smaps_rollup_rss("Pss: 1 kB\n"))

    def test_refuses_an_existing_output_file_before_sampling(self):
        with tempfile.NamedTemporaryFile() as existing, contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            sampler.main(["--pid", "1", "--workload", "x", "--out", existing.name], reader=lambda _pid: self.fail("sampled"))

    def test_stops_when_the_process_exits_is_a_zombie_or_is_replaced(self):
        for last in (None, Reading("a", 1.2, 1, True), Reading("b", 0.0, 1, False)):
            fake = FakeProcess([Reading("a", 1.0, 1, False), Reading("a", 1.0, 1, False), Reading("a", 1.1, 1, False), last])
            samples, stopped = run(fake, 60)
            self.assertEqual(stopped, "process-exited")
            self.assertEqual(len(samples), 1)

    def test_cpu_time_stepping_back_is_not_counted_twice(self):
        fake = FakeProcess([Reading("a", 5.0, 1, False), Reading("a", 5.0, 1, False), Reading("a", 4.9, 1, False), Reading("a", 5.0, 1, False)])
        samples, _ = run(fake, 10)
        self.assertEqual([s["cpu_percent_one_core"] for s in samples], [0, 0])

    def test_linux_reader_treats_a_reaped_process_as_gone(self):
        reader = sampler.LinuxReader.__new__(sampler.LinuxReader)
        reader.proc, reader.ticks, reader.page = "/nonexistent-proc", 100, 4096
        self.assertIsNone(reader(1))
        original = sampler.open if hasattr(sampler, "open") else None
        try:
            def reaped(*_args, **_kwargs):
                raise ProcessLookupError(3, "No such process")
            sampler.open = reaped
            self.assertIsNone(reader(1))
        finally:
            if original is None:
                del sampler.open
            else:
                sampler.open = original

    def test_rejects_out_of_range_pids(self):
        for pid in ("0", str(2**32 + 1)):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                sampler.main(["--pid", pid, "--workload", "x"])

    def test_rejects_non_finite_settings(self):
        for flag in ("--duration", "--interval", "--warmup"):
            with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                sampler.main(["--pid", "1", "--workload", "x", flag, "nan"])

    def test_missing_or_exited_process_fails(self):
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(sampler.main(["--pid", "1", "--workload", "gone"], reader=lambda _pid: None), 1)
            self.assertEqual(sampler.main(["--pid", "1", "--workload", "zombie"], reader=lambda _pid: Reading("a", 0, 0, True)), 1)

    def test_samples_a_real_process_with_the_platform_reader(self):
        child = subprocess.Popen([sys.executable, "-c", "import time\nwhile True: time.sleep(0.05)"])
        try:
            with tempfile.TemporaryDirectory() as temporary:
                out = os.path.join(temporary, "record.json")
                code = sampler.main(["--pid", str(child.pid), "--workload", "test sleeper", "--duration", "4", "--interval", "4", "--out", out])
                self.assertEqual(code, 0)
                with open(out, encoding="utf-8") as handle:
                    record = json.load(handle)
            self.assertEqual(record["schema_version"], 2)
            self.assertEqual(record["stopped"], "completed")
            self.assertIsNotNone(record["summary"], "no interval completed; the runner was paused for the whole run")
            self.assertGreaterEqual(record["summary"]["samples"], 1)
            self.assertGreater(record["summary"]["resident_mib"]["max"], 0)
            self.assertEqual(record["targets"]["resident_memory_mib_max"], 128)
        finally:
            child.kill()
            child.wait()

    def test_platform_reader_sees_its_own_cpu(self):
        reader = sampler.default_reader()
        before = reader(os.getpid())
        # Driven by CPU time, so a descheduled runner only makes it take longer.
        start = sampler.time.process_time()
        while sampler.time.process_time() - start < 0.3:
            pass
        after = reader(os.getpid())
        self.assertEqual(before.identity, after.identity)
        self.assertFalse(after.exited)
        # 0.3 s of busy work, allowing for clock-tick rounding and scheduling.
        self.assertGreater(after.cpu_seconds - before.cpu_seconds, 0.15)
        self.assertLess(after.cpu_seconds - before.cpu_seconds, 1.0)


if __name__ == "__main__":
    unittest.main()
