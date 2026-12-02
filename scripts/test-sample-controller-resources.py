#!/usr/bin/env python3
"""Regression checks for the controller resource sampler."""

import importlib.util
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


class FakeProcess:
    """Replays (start label, cpu seconds, rss KiB) readings against a fake clock."""

    def __init__(self, readings):
        self.readings = list(readings)
        self.now = 0.0

    def read(self, _pid):
        return self.readings.pop(0) if self.readings else None

    def clock(self):
        return self.now

    def sleep(self, seconds):
        self.now += seconds


class SamplerTests(unittest.TestCase):
    def test_parses_ps_cpu_time_forms(self):
        self.assertEqual(sampler.parse_cpu_time("0:01.25"), 1.25)
        self.assertEqual(sampler.parse_cpu_time("12:03.50"), 723.5)
        self.assertEqual(sampler.parse_cpu_time("01:02:03"), 3723)
        self.assertEqual(sampler.parse_cpu_time("2-00:00:01"), 172801)
        for bad in ("", "5", "1:2:3:4", "x:01"):
            with self.assertRaises(ValueError):
                sampler.parse_cpu_time(bad)

    def test_percentile_and_median(self):
        values = list(range(1, 21))
        self.assertEqual(sampler.percentile(values, 0.95), 19)
        self.assertEqual(sampler.percentile([7], 0.95), 7)
        self.assertEqual(sampler.median([3, 1, 2]), 2)
        self.assertEqual(sampler.median([4, 1, 2, 3]), 2.5)

    def test_cpu_is_interval_time_over_monotonic_elapsed(self):
        fake = FakeProcess([
            ("start", 10.0, 1024),  # identity read
            ("start", 10.0, 1024),  # baseline after warm-up
            ("start", 10.05, 2048),  # 0.05 s over 5 s: 1%
            ("start", 10.30, 3072),  # 0.25 s over 5 s: 5%
        ])
        label, samples, stopped = sampler.sample(1, 10, 5, 0, reader=fake.read, clock=fake.clock, sleep=fake.sleep)
        self.assertEqual((label, stopped), ("start", "completed"))
        self.assertEqual([s["cpu_percent_one_core"] for s in samples], [1.0, 5.0])
        self.assertEqual([s["resident_mib"] for s in samples], [2.0, 3.0])
        summary = sampler.summarize(samples)
        self.assertEqual(summary["cpu_percent_one_core"]["median"], 3.0)
        self.assertEqual(summary["resident_mib"]["max"], 3.0)

    def test_stops_when_the_process_exits_or_is_replaced(self):
        for replacement in (None, ("other start", 0.0, 1)):
            fake = FakeProcess([("start", 1.0, 1024), ("start", 1.0, 1024), ("start", 1.1, 1024), replacement])
            _, samples, stopped = sampler.sample(1, 60, 5, 0, reader=fake.read, clock=fake.clock, sleep=fake.sleep)
            self.assertEqual(stopped, "process-exited")
            self.assertEqual(len(samples), 1)

    def test_rejects_cpu_time_going_backwards(self):
        fake = FakeProcess([("start", 5.0, 1), ("start", 5.0, 1), ("start", 4.0, 1)])
        with self.assertRaises(ValueError):
            sampler.sample(1, 10, 5, 0, reader=fake.read, clock=fake.clock, sleep=fake.sleep)

    def test_samples_a_real_process(self):
        child = subprocess.Popen([sys.executable, "-c", "import time\nwhile True: time.sleep(0.05)"])
        try:
            with tempfile.TemporaryDirectory() as temporary:
                out = os.path.join(temporary, "record.json")
                code = sampler.main(["--pid", str(child.pid), "--workload", "test sleeper", "--duration", "2", "--interval", "1", "--out", out])
                self.assertEqual(code, 0)
                with open(out, encoding="utf-8") as handle:
                    record = json.load(handle)
            self.assertEqual(record["schema_version"], 1)
            self.assertEqual(record["stopped"], "completed")
            self.assertGreaterEqual(record["summary"]["samples"], 1)
            self.assertGreater(record["summary"]["resident_mib"]["max"], 0)
            self.assertLess(record["summary"]["cpu_percent_one_core"]["max"], 100)
            self.assertEqual(record["targets"]["resident_memory_mib_max"], 128)
        finally:
            child.kill()
            child.wait()

    def test_missing_process_fails(self):
        child = subprocess.Popen([sys.executable, "-c", "pass"])
        child.wait()
        self.assertEqual(sampler.main(["--pid", str(child.pid), "--workload", "gone", "--duration", "1"]), 1)


if __name__ == "__main__":
    unittest.main()
