# v0.1 controller bootstrap

Issue #7 introduced the first production-oriented Cozy SOC process: an independent Go controller with a small typed local API. Issue #84 now consolidates the user-facing command entrypoint under `cozysoc` without changing that controller's independent lifetime or authority boundary.

## Current controller slice

`cozysoc serve` provides:

- a versioned configuration file in a private state directory;
- an independent long-running process with graceful signal shutdown;
- versioned local read methods including `status`, `health`, `capabilities.list`, `devices.list`, `networks.list`, and `device-watch.coverage`;
- explicitly allowlisted, controller-authorized mutations (`device.label`, `network.enroll`, `network.retire`, `device-watch.enable`, and `device-watch.disable`) rather than a generic write surface;
- a permissioned Unix-domain socket rather than a TCP/localhost controller listener;
- single-instance protection through the local socket;
- bounded request size, deadline, and concurrent-client count;
- strict top-level request decoding and typed per-method parameters;
- atomic live capability-intent persistence through `config.json`;
- JSON structured logs that do not log request payloads, written to stderr or, with `--log-file PATH`, to a file capped at 4 MiB with one previous file kept and fatal traces in a crash file beside it;
- a health ticker that records long scheduling/sleep gaps (see [Health gaps](#health-gaps)); and
- typed CLI clients in the same `cozysoc` executable using the same protected IPC path.

`cozysoc service` registers this process as a per-user launchd agent on macOS; see the [service guide](service.md). That is an unsigned developer path. Reboot, sleep/resume, denied-registration and sustained-run evidence remain gated by #5/#56, and signed packaging by #28.

## Run locally

Start the controller:

```bash
go run ./cmd/cozysoc serve --state-dir /tmp/cozysoc-dev
```

From another terminal:

```bash
go run ./cmd/cozysoc status --state-dir /tmp/cozysoc-dev
go run ./cmd/cozysoc health --state-dir /tmp/cozysoc-dev
go run ./cmd/cozysoc capabilities --state-dir /tmp/cozysoc-dev
go run ./cmd/cozysoc networks --state-dir /tmp/cozysoc-dev
```

`networks` lists local interfaces that are eligible to become an explicit Device Watch authorization scope. Candidate enumeration reads only local interface/address metadata; it does not ping, resolve, scan, or otherwise probe the network.

To authorize one of those interfaces:

```bash
go run ./cmd/cozysoc network-enroll --state-dir /tmp/cozysoc-dev INTERFACE
```

Enrollment captures the interface name, interface index, and current usable IPv4/IPv6 prefixes at execution time. Loopback, down, and point-to-point/tunnel interfaces fail closed. v0.1 permits one active Device Watch network scope: re-enrolling the exact same binding is an idempotent no-op, while trying to enroll a different network returns a conflict instead of silently replacing authorization.

To change networks, disable Device Watch and then retire the current authorization using the scope ID from `cozysoc networks`:

```bash
go run ./cmd/cozysoc device-watch-disable --state-dir /tmp/cozysoc-dev
go run ./cmd/cozysoc network-retire --state-dir /tmp/cozysoc-dev SCOPE_ID
```

Retirement keeps historical evidence and writes an audit event. Enrolling a replacement and enabling Device Watch are separate steps.

**Enrollment does not enable Device Watch.** To request passive observation after enrollment:

```bash
go run ./cmd/cozysoc device-watch-enable --state-dir /tmp/cozysoc-dev
```

To inspect detailed current Device Watch evidence, source health, and known blind spots:

```bash
go run ./cmd/cozysoc device-watch-coverage --state-dir /tmp/cozysoc-dev
```

To inspect only the capability-independent coverage envelope used by the UI:

```bash
go run ./cmd/cozysoc coverage --state-dir /tmp/cozysoc-dev
```

To stop Device Watch:

```bash
go run ./cmd/cozysoc device-watch-disable --state-dir /tmp/cozysoc-dev
```

Enable preflights the current platform and enrolled scope before writing enabled intent. Disable does not require the network to remain available. Enablement by itself remains unverified; the controller independently advances verification only from current retained coverage evidence.

`device-watch-coverage` is read-only and parameterless. It reports the current durable Device Watch scope only; callers cannot request another scope, sensor, arbitrary historical time, or raw stored evidence. The response separates aggregate state from ARP/NDP source state and includes curated blind spots/next steps. `coverage` projects only the nested shared coverage contract plus its evaluation time; it does not expose Device-Watch-specific queue/storage/operational details. See `docs/development/coverage.md` for the contract.

Once Device Watch is enabled and a device exists in its scope, its user label can be changed through the narrow mutation surface:

```bash
go run ./cmd/cozysoc device-label --state-dir /tmp/cozysoc-dev DEVICE_ID "Living Room TV"
```

An empty label argument clears the user label.

The controller creates the state directory mode `0700`, `config.json` and the SQLite database mode `0600`, and `controller.sock` / `controller.auth` mode `0600` while the service is running.

## Health gaps

The health ticker runs every two seconds. A tick whose clock reading is more than three intervals (six seconds) past the latest tick's reading records a gap: `health` increments `gap_count` and sets `last_gap_at` and `last_pause`. A read of `health` is a tick too, because the controller is running when it answers: a read whose clock has advanced is recorded like a tick, and closes a gap if more than six seconds have passed. A read taken just after the host wakes therefore already counts the gap that covers the suspend, instead of answering without it and leaving the ticker's next tick to record it; and an interruption shorter than six seconds that a read falls after is never recorded as a gap. A read whose clock has not advanced records nothing and is not a fault, since a concurrent tick can read the same instant. The read answers from the same sample it ticked with. `state` is `ok` only when the controller could read its clocks as a pair, the latest tick could read the clock, and no more than six seconds have passed since that tick; after a read that could read its clock, only the pairing can fail, so `degraded` means the clocks could not be read or paired.

Intervals are measured on a monotonic clock: `CLOCK_MONOTONIC_RAW` on macOS and `CLOCK_BOOTTIME` on Linux. Both keep advancing while the host is suspended, which Go's own monotonic clock does not do on either. macOS `CLOCK_MONOTONIC` also counts sleep but follows time adjustments, so the raw clock is used. On every other platform the controller uses Go's monotonic clock, and whether a host suspend is detected there depends on whether that clock advances during one; this has not been established here for any of them. The source is fixed per platform and never changes while the process runs. The wall clock takes no part in the decision: setting it forward or backward neither creates a gap nor hides one.

A gap means that more than six seconds passed on that clock between two consecutive ticks that could read it. The host was suspended, the process was stopped or not scheduled, or the clock could not be read for that long; the record does not say which, and it is not a measurement of the network. The record is held in memory and starts again with the process; time the controller was not running is not a recorded gap. `recorded_since` is the baseline the first interval was measured from. The monotonic reading behind it does not move once reported; like every time in `health` it is shown as a wall-clock label, which moves when the wall clock is changed. The controller keeps the bounds of its 1,024 most recent gaps and drops older ones; `gap_count` still counts every gap.

A tick whose clock read fails, or whose reading has not advanced past the latest tick, is not counted as a tick and is not taken to mean that no time passed. `state` is `degraded` from then until a tick can read the clock again. That tick is measured against the latest readable one, so a run of unreadable ticks longer than six seconds is recorded as one gap and a shorter run is not. The controller cannot show that it ran without a suspend during such a run and does not assume that it did. If the clock cannot be read when the controller starts, the first readable tick becomes the baseline and nothing before it is recorded.

The first interval is measured from `Start`, not from construction, and `Start` takes effect once per controller. If ticks were recorded by hand before `Start`, as tests do, measurement has run on from the construction reading and `Start` only starts the ticker. The ticker is created and then the baseline is taken, so a delay between those two steps shortens the first measured interval and is not recorded. A ticker that then does not get to run for more than six seconds is recorded as a gap like any other stall. If the clock cannot be read at `Start`, or its reading has not advanced past the one taken at construction, a baseline read at construction is dropped and the first readable tick becomes the baseline, so startup time is not later counted as a gap.

A sleeping host can wake briefly for maintenance and sleep again, so one sleep can be recorded as several gaps. `last_pause` groups the most recent gap with the gaps before it for as long as no more than five minutes of running separates two neighbours. It gives `started_at`, the last tick before the first of those gaps; `ended_at`, the first tick after the last, which equals `last_gap_at`; `gap_count`, the number of gaps grouped; and `paused_ms`, the time inside the gaps without the running time between them. Health ticks or reads were recorded between the grouped gaps, at least one between each pair, so `last_pause` is a period in which the controller ran at most intermittently, not one in which it never ran. `truncated` is set when the group reaches the oldest gap still kept after older ones were dropped: the pause may then have started earlier. A gap is grouped only once its closing tick has run.

`last_tick_at`, `last_gap_at`, `recorded_since` and the times in `last_pause` are labels computed when `health` is read. The controller reads the wall clock between two readings of the monotonic clock and accepts the three as one sample only if both readings succeeded, the second is not before the first, and they are at most one millisecond apart. It tries three times. A label is the sample's wall time minus the time elapsed since the tick it labels, so it is never later than that wall time, and it moves when the wall clock is adjusted; two reads can differ by the resolution of the clocks. If no sample could be taken, the sample is before the latest tick, or the latest tick could not read an advancing clock, `state` is `degraded` and every time is omitted rather than derived from a clock known to be unreliable. After a clock step the labels no longer line up with timestamps that other records took from the wall clock before the step.

Callers inside the controller that compare gaps with stored timestamps use the observation record instead of these labels. Each tick reads the clocks as one paired sample and decides the gap from that sample's own monotonic reading. For each kept gap the record gives the wall clock as the last tick before the gap read it, the wall clock as the first tick after the gap read it, and the gap's measured length. A wall-clock change after a gap therefore does not move it relative to records written near it. A wall-clock change while the controller was paused leaves the two readings further apart or closer together than the length, or out of order; a timestamp stored before the gap is on the first reading's clock and one stored after it on the second's, so a caller places the gap both ways, from the first reading for its length and for its length up to the second. Gaps recorded either side of a change are not in wall-clock order.

Placing a gap both ways is sound for one wall-clock change between its two ticks. After two or more, a timestamp stored between them is on a clock neither reading was taken from, and neither placement need reach it. A change that lands inside a tick's own sample, within the millisecond its two monotonic readings may differ by, leaves that tick's reading on the old clock while timestamps stored from then on are on the new one. Outside those cases each time is accurate to within that millisecond.

The controller also notices wall-clock changes. Every paired sample is compared with a reference sample: if the wall clock moved by more or less than the monotonic time between them, beyond a tolerance of half a second plus 200 parts per million of that time, a change of that size is recorded, with the tolerance it was tested against, and the sample becomes the new reference. The recorded size is net of any drift since the reference, so the change itself may have been larger or smaller by up to that tolerance. The allowance for drift is needed because the monotonic clock is not disciplined and parts from the wall clock across a long suspend. The reference is otherwise kept until the first paired sample at least an hour after it was taken, which is later than an hour if the host was suspended then, so a run of changes that are each within the tolerance is noticed once they add up to more than it; drift is forgotten at each replacement. A change made while the controller runs is noticed at the next paired sample, and one made while it was paused at the tick that closes the gap. A read of the record is a paired sample too, whether or not the record is then available: it notices and records a change that no tick has seen yet, so the change is kept even if the clock moves back before the next tick, and later ticks that cannot pair the clocks reckon from it. The record lists the 64 most recent changes, each with its size and how long before the read, on the monotonic clock, it was noticed, the total size of older ones, and the wall clock as the read's own sample read it.

A caller that compares stored timestamps asks the record whether the wall clock may have changed since a given timestamp was stored. The timestamp's age is taken against the read's own sample, the one the ages of the changes are measured from, so a suspend before or after the read does not enter the comparison. That age is off by every change since the timestamp was stored, noticed or not, so the answer errs towards yes: by the total size of all noticed changes and the tolerance each was tested against, by the most the wall clock could have moved unnoticed since the change being tested, which is the drift allowance for that time plus half a second for every reference kept in it, and by ten seconds. Changes that cancel out between two consecutive paired samples, and changes that add up to less than the tolerance within an hour, are not noticed. What the record knows about the wall clock begins with measurement: nothing is carried over from a reading taken before `Start`. On a host whose wall clock is slewed hard against the monotonic clock, or after a suspend of many hours, a difference beyond the tolerance is recorded as a change although nothing set the clock; the effect is that evidence saved before it is not compared. How far the two clocks part across real suspends has not been measured.

A tick that can read the monotonic clock but cannot pair it with the wall clock is placed by reckoning from the latest paired sample, which is then as accurate as the drift between the clocks since that sample allows. A wall-clock change in between is noticed by the next paired tick, or by a read of the record that arrives first.

The record begins where gaps are measured from: the baseline taken at `Start`, or the first readable tick if there was no usable baseline. It says nothing about earlier time, including time after the process was constructed, and is unavailable until measurement has begun. A gap whose closing tick has not run yet is reported separately as pending, in the same shape as a kept gap with the read standing in for the closing tick: its end and its length come from the one sample that read took. It never displaces a kept gap. Once older gaps were dropped the record also carries the latest wall-clock time at which any dropped gap can be placed, and cannot answer for anything before that time; that is a time and not a position in the record because of the ordering above.

The record is unavailable, never empty, when it cannot be placed in wall-clock time:

- before `Start`, or a first tick, has begun measurement;
- whenever `health` would omit its times;
- while its beginning has no wall-clock time, because the baseline could read the monotonic clock but not pair it with the wall clock. While no gap has been recorded, the first tick that can pair the clocks becomes the record's beginning instead; `recorded_since` stays at the baseline;
- while no paired sample has been taken at all, so the latest tick cannot be placed; and
- for the rest of the process's life once a gap was recorded when the tick on either side of it could not be placed, or when the record had no placed beginning. `health` keeps counting and grouping gaps regardless.

Unit tests drive the ticker with an injected clock through the threshold boundary for both a tick and a health read, suspends, wall-clock steps in both directions, clock reads that fail across several ticks and then recover, readings that do not advance, and samples that cannot be paired. They also cover the gap record's bound and what it reports as dropped across a backward clock change, its wall-clock times across later clock changes and a change during a gap, a pending gap across a clock change, a read before `Start`, `Start` after ticks recorded by hand, where the record begins after a delayed or unreadable start or one whose reading had not advanced, a gap or a beginning that could not be placed, ticks without a wall time with and without an earlier paired sample, wall-clock changes while running, during a gap, within the tolerance, adding up across ticks, as drift across a long gap and over many hours, before measurement begins, noticed by a read and then undone, and noticed by a read during a clock fault, ticks reckoned from a read, the bound on recorded changes, the stored-timestamp test including sizes too large to add, reads concurrent with inserting and dropping gaps, and the grouping of gaps into `last_pause` at the five-minute boundary.

Sleep evidence, 2026-11-30, macOS 27.2.1 on Apple Silicon, controller running as the per-user LaunchAgent on AC power: after one user-initiated sleep the system power log listed eight sleep periods of 14 to 901 seconds over 94 minutes, separated by maintenance wakes of 11 to 128 seconds. The controller reported `gap_count` 8 and a `last_gap_at` one second after the last logged wake, returned to `ok`, and kept the same process with an empty crash log. Only the count and the latest gap were compared with the log; `health` did not report the other gaps at that build. Sleep on battery, a lid close and other macOS releases were not exercised; the remaining real-machine evidence is tracked by #56.

Clock evidence, 2026-11-30, macOS 27.2.1 on Apple Silicon: `CLOCK_MONOTONIC_RAW` read 398h17m18s, `CLOCK_MONOTONIC` 398h17m09s and `CLOCK_UPTIME_RAW`, the source of Go's monotonic clock, 168h50m03s. The raw clock is 229h27m ahead of the uptime clock, the host's sleep since boot, and 9.3 seconds ahead of `CLOCK_MONOTONIC`. Over an eight-second interval that contained a five-second `SIGSTOP` of a test process, all three clocks and Go's monotonic clock advanced by the same 8.002 seconds. The effect of a wall-clock step on either macOS clock was not measured.

## Local web UI

Build the shared frontend first:

```bash
cd ui
npm ci --ignore-scripts --no-audit --no-fund
npm run build
cd ..
```

Then, while `cozysoc serve` remains running independently:

```bash
go run ./cmd/cozysoc web --state-dir /tmp/cozysoc-dev --ui-dir ui/dist
```

`cozysoc web` prints an authenticated loopback URL. Open that exact URL so the browser can exchange its one-time fragment bootstrap for a separate HttpOnly local web-session cookie. The browser session is **not** the controller UDS session secret.

The web mode exposes narrowly typed authenticated read routes and guarded mutation routes; see the [frontend contract](frontend.md). It binds to a literal loopback IP, enforces exact Host/origin rules, has no generic controller method proxy, and does not start, stop, supervise, or own the controller. Stopping the web process leaves `cozysoc serve` running.

`cozysoc dev` orchestrates controller and web for development, reusing an existing controller or owning only the temporary controller it starts. It is not production lifecycle evidence.

## Security boundary

The local controller API is not a generic controller RPC or database API. Write operations must be individually defined, authenticated, authorized, bounded, and audited.

`network.enroll`:

- accepts one validated local interface name rather than arbitrary prefixes or a caller-supplied scope;
- re-reads the interface at execution time and derives the exact binding itself;
- rejects loopback, point-to-point/tunnel, down, or otherwise unusable interfaces;
- serializes concurrent enrollment attempts and refuses silent replacement of a different active scope;
- commits the new authorization scope and durable `network-scope-enroll` audit event in one SQLite transaction; and
- does not start discovery, change routes, change DNS, or send network packets.

Device Watch lifecycle control:

- exposes only two capability-specific, parameterless operations; there is no generic lifecycle RPC;
- derives its `network_scope_id` from the single enrolled authorization scope rather than caller input;
- preflights a proposed enabled configuration before durable intent changes;
- records a durable requested transition before writing enabled/disabled intent;
- uses the same compiled-in lifecycle driver for live operations and startup reconciliation;
- compensates failed enable by stopping runtime side effects and restoring previous durable intent; and
- persists disabled intent before stop, so a failed disable or restart cannot silently resurrect monitoring.

Device Watch coverage detail:

- is an authenticated UDS read only;
- accepts no parameters and cannot widen scope;
- strictly validates retained coverage evidence before projecting it;
- never returns raw evidence JSON or stored free-form limitation text;
- reports ARP and NDP source state independently without inventing a permission diagnosis; and
- preserves explicit blind spots including no whole-network traffic visibility.

`device.label`:

- is authenticated through the same per-controller session secret and OS peer-identity checks as reads;
- accepts strict typed parameters only;
- is pinned to the current durable Device Watch scope;
- independently revalidates the target's retained scope evidence in storage;
- validates the user label before persistence; and
- commits the device change and durable audit event in one SQLite transaction.

**Controller mode (`cozysoc serve`) does not expose HTTP/TCP management.** Its management boundary remains the authenticated Unix socket. **Web mode (`cozysoc web`) is a different process** with a narrowly scoped loopback HTTP surface and its own ephemeral browser session. The web process receives no generic command runner, direct database access, service-manager commands, capture commands, router credentials, Docker control, or general controller executor.

## API framing

Each local UDS connection sends one newline-terminated JSON request and receives one JSON response. The API version is independent from the `cozysoc` binary version.

Read example:

```json
{"version":1,"id":"example","method":"networks.list","auth":"..."}
```

Coverage read example:

```json
{"version":1,"id":"example","method":"device-watch.coverage","auth":"..."}
```

Typed enrollment example:

```json
{"version":1,"id":"example","method":"network.enroll","auth":"...","params":{"interface_name":"en0"}}
```

Parameterless Device Watch enable example:

```json
{"version":1,"id":"example","method":"device-watch.enable","auth":"..."}
```

Typed label example:

```json
{"version":1,"id":"example","method":"device.label","auth":"...","params":{"device_id":"device.example","label":"Living Room TV"}}
```

Unknown top-level fields, unexpected parameters on parameterless/read methods, unknown mutation parameters, unknown methods, and API-version mismatches fail with typed errors. Requests are capped at 64 KiB and connections have a five-second deadline.

This framing is intentionally small and replaceable; the controller-side authorization and domain contracts matter more than the transport serialization choice.
