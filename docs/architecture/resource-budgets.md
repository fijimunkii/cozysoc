# Architecture resource budgets

These values are **acceptance targets to measure**, not benchmark results or product claims. Issue #5 establishes the first measurements; issue #29 turns applicable budgets into release gates.

The budgets intentionally separate the core product from optional engines such as Suricata or Kismet. An optional engine cannot hide its resource cost inside the base-app number.

## Reference workload for core measurements

Unless a test says otherwise, the initial core workload should model:

- one enrolled home network;
- up to 100 represented devices/identity records;
- Device Watch enabled;
- coverage/health samples active;
- no Suricata, Kismet, Wazuh, OpenCanary, or managed DNS engine;
- no full packet capture retention; and
- enough synthetic/owned-lab observations to exercise normal persistence and UI queries.

The actual reference hardware and OS are recorded by #5.

## Core controller targets

| Metric | Initial target | Measurement notes |
| --- | ---: | --- |
| Idle CPU after warm-up | median <= 1% of one logical core over 15 minutes | No UI interaction; normal health/discovery schedule |
| Background CPU p95 | <= 5% of one logical core under the reference discovery workload | Short startup/migration spikes measured separately |
| Resident memory | <= 128 MiB steady-state | Controller + embedded DB library; excludes desktop WebView and optional engines |
| Process start to local API healthy | <= 2 seconds | Begins after OS service manager starts the process; OS approval/install time excluded |
| Recovery after ordinary controller crash | <= 10 seconds target | Subject to platform service-manager backoff policy; crash loop must remain bounded |
| Unbounded goroutine/thread/queue growth | 0 tolerated | Sustained tests must reach steady state |

### Measuring CPU and memory

`scripts/sample-controller-resources.py` samples one controller process on macOS
or Linux and writes a JSON record with median, p95 and maximum CPU (percent of
one logical core) and median, maximum and last resident memory:

```bash
python3 scripts/sample-controller-resources.py --pid PID --workload "DESCRIPTION" --warmup 300 --duration 900 --out record.json
```

Take the PID from the `pid` field of `cozysoc status --state-dir DIR`. CPU is the
change in the process's cumulative user and system CPU time over each interval,
divided by the elapsed monotonic time; each reading is the next interval's
baseline, so no CPU time is left out. On macOS the times come from
`proc_pid_rusage` at nanosecond resolution; on Linux from `/proc/PID/stat` in
clock ticks, usually 10 ms, so keep the default 5-second interval there. User
and system time are each rounded down to a tick, so a Linux reading can be off
by up to two ticks: 0.4% of one core over 5 seconds. Every sample records this
bound as `cpu_error_percent_one_core`, the summary its maximum, and a sample
whose bound exceeds half a percent (on Linux, an interval under 4 seconds) is
left out of the CPU summary. A figure within that bound of a target is on
neither side of it. The bound covers the counters' rounding only: both kernels
also credit a running thread's CPU time a little late, by up to a few
milliseconds per thread on Linux, so a sample can lag the true figure by more
than its bound when many threads are busy. This affects any tool that reads
these counters; for a close call, repeat the run with a longer interval.
Resident memory is `proc_pid_rusage`'s resident size on macOS and the exact
`Rss` of `/proc/PID/smaps_rollup` on Linux; when Linux denies or lacks that
file, the approximate `stat` counter is used and the record's `resident_exact`
is false. On macOS, run it with a native arm64 Python: under Rosetta CPU time is
misreported, so the sampler refuses to run, and it also refuses when it cannot
tell. Each reading is timed at the
midpoint of the clock reads just before and after it; every sample records that
timing uncertainty, and a sample whose uncertainty exceeds 5% of its interval,
or whose interval is under half the planned one (such as a short final tail) or
over one and a half times it (after the sampler was paused, which averages away
bursts),
is kept in the record but left out of the CPU summary, which counts it; memory
is summarized over every sample, and still reported when no CPU sample is
reliable. The duration is counted from the latest moment the baseline could have
been read, and the run completes only once a reading starts after it ends, so
the measured span is never shorter than requested. A run with
no reliable sample reports `no-reliable-samples` and exits non-zero, as does a
run that stops early because the process exits, becomes a zombie or its PID is
reused (its kernel start time changes). The record carries the host, the
`--workload` description and the targets above, but it does not set up the
reference workload or check that it was running: a record is evidence for a
target only when the described workload, hardware and settings match it. The
idle target needs a run with no UI or check activity. No reference-workload
record exists yet.

If the implementation cannot meet a target on reasonable reference hardware, adjust the architecture or record a deliberate budget revision with measurements. Do not silently redefine the workload.

## Desktop shell/UI targets

v0.1 has no desktop shell, so the shell memory and launch targets have nothing to
measure until one is adopted. The lifetime-coupling target already applies to
`cozysoc web`: closing it must not stop the controller.

| Metric | Initial target | Notes |
| --- | ---: | --- |
| Shell + WebView incremental resident memory | <= 256 MiB steady-state | Excludes controller and optional engines |
| Launch to usable cached UI when controller is already healthy | <= 3 seconds | Includes initial API handshake and first view render |
| Controller lifetime coupling | 0 | Closing/crashing UI must not stop controller |

The UI is allowed to consume more resources while visibly open than the background controller, but it should disappear from the background budget when closed.

## Core storage targets

Storage policy will be finalized by #30; these are architecture envelopes for #10/#5 to test.

| Metric | Initial target | Notes |
| --- | ---: | --- |
| Discovery-only normalized data growth | <= 30 MiB/day for the reference workload | Excludes optional DNS/flow/IDS/wireless data |
| Default core managed-data quota | <= 1 GiB before pressure policy must act | Exact per-class retention is #30 |
| Full packet payload retention | 0 by default | Diagnostic captures, if introduced later, are explicit and separately bounded |
| Database access | controller only | UI/engines/sensors do not open the DB file directly |

Storage pressure must degrade explicitly: retention/compaction should run before writes fail, and data loss/expiry must be represented rather than turning old data into current evidence.

### Discovery growth budget decision

The discovery target is revised from **25 to 30 MiB/day** by maintainer decision.
The [sparse replay adapter measurement](../development/device-watch-batch-adapter-workload.md#sparse-replay-index-september-13-2026)
uses 100 devices and 1,440 one-minute collections after warm-up on an Apple M4
Mac16,13 (10 logical CPUs, 24 GiB RAM), macOS 26.6.2 and APFS. It completed in
484,099 ms and grew by 28.508 MiB, leaving **1.492 MiB** under the revised target.
The 20% increase accepts this measured component footprint and prioritizes live
integration over further compaction solely to meet 25 MiB. It does not establish
that the original target was impossible.

The workload, collection cadence, evidence fidelity, durability, retention and
1 GiB quota are unchanged. The canonical batch writer and read view are now the
live Device Watch path. Its [full workload result](../development/device-watch-storage-workload.md#recorded-canonical-result-november-29-2026)
on the same hardware model under macOS 27.2.1 grew by **28.730 MiB**, 1.270 MiB
under the target; the earlier writer measured 474.50 MiB/day. This is a Device
Watch component result. Other stored data shares the same envelope and is not
measured by that workload, so the whole-controller storage budget remains
unverified. Historical evidence retains the target used when it was recorded.

## Optional capability budgets

Every managed engine/capability added after the core must publish its own measured envelope:

- idle and active CPU;
- resident memory;
- disk growth and retained data classes;
- network egress/update behavior;
- expected event throughput and drop behavior; and
- hardware assumptions.

Examples: a Suricata sensor budget depends on link throughput and rules; Kismet depends on radios/channel plan. Those numbers must come from named test hardware/settings rather than generic marketing requirements.

## Network activity budget principles

The base app has no continuous product telemetry requirement.

- LAN discovery/probes are rate/concurrency bounded and scoped to enrolled networks.
- External quality probes are explicit, low-rate, and disable-able.
- Update/feed checks identify their outbound destination and cadence. The
  macOS app's Sparkle check is the first: it requests one signed feed from
  GitHub Releases, automatically only after the person agrees and otherwise by
  hand, and sends no household data ([macOS updates](../development/macos-app.md#when-checks-run-and-what-they-send)).
- Offline operation remains functional with visibly stale updates where applicable.
- Bulk speed tests and diagnostic uploads are opt-in, not background defaults.

## Revising budgets

A budget revision should include:

1. old and new values;
2. reference hardware/OS;
3. exact workload and test duration;
4. why the original target was unrealistic or no longer representative; and
5. whether the change affects installation recommendations or release claims.
