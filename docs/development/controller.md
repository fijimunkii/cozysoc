# v0.1 controller bootstrap

Issue #7 introduced the first production-oriented Cozy SOC process: an independent Go controller with a small typed local API. Issue #84 now consolidates the user-facing command entrypoint under `cozysoc` without changing that controller's independent lifetime or authority boundary.

## Current controller slice

`cozysoc serve` provides:

- a versioned configuration file in a private state directory;
- an independent long-running process with graceful signal shutdown;
- versioned local read methods including `status`, `health`, `capabilities.list`, `devices.list`, `networks.list`, `networks.retired`, `networks.retired-devices`, and `device-watch.coverage`;
- explicitly allowlisted, controller-authorized mutations (`device.label`, `network.enroll`, `network.retire`, `device-watch.enable`, and `device-watch.disable`) rather than a generic write surface;
- a permissioned Unix-domain socket rather than a TCP/localhost controller listener;
- single-instance protection: an exclusive lock on the state directory, held from before the configuration is read until exit, and the local socket;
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

The controller locks the state directory itself with `flock` for its whole lifetime, starting before it reads `config.json` or opens the database. A second controller for the same directory exits with `controller is already running` before touching either. The lock is a no-op on platforms without `flock`, which have no supported service. The controller creates the state directory mode `0700`, `config.json` and the SQLite database mode `0600`, and `controller.sock` / `controller.auth` mode `0600` while the service is running.

## Health gaps

The health ticker runs every two seconds. A tick whose clock reading is more than three intervals (six seconds) past the latest tick's reading records a gap: `health` increments `gap_count` and sets `last_gap_at` and `last_pause`. A read of `health` is a tick too, because the controller is running when it answers: a read whose clock has advanced is recorded like a tick, and closes a gap if more than six seconds have passed. A read taken just after the host wakes therefore already counts the gap that covers the suspend, instead of answering without it and leaving the ticker's next tick to record it; and time between ticks is measured from the latest tick or read, so six seconds or less since the latest of them is never a gap. A gap is the time between two ticks, not the length of a suspend: a five-second suspend that begins a second and a half after the latest tick ends six and a half seconds after it, and is recorded as a gap of that length. A read whose clock reads the same instant as the latest tick records nothing and is not a fault, since a concurrent tick can read the same instant; a read whose clock reads before the latest tick marks the fault, as a tick would. The read answers from the same sample it ticked with. `state` is `ok` only when the controller could read its clocks as a pair, the latest tick could read an advancing clock, and no more than six seconds have passed since that tick; `degraded` therefore means the clocks could not be read or paired, or the clock has not been seen advancing since it stood still or went backwards.

Intervals are measured on a monotonic clock: `CLOCK_MONOTONIC_RAW` on macOS and `CLOCK_BOOTTIME` on Linux. Both keep advancing while the host is suspended, which Go's own monotonic clock does not do on either. macOS `CLOCK_MONOTONIC` also counts sleep but follows time adjustments, so the raw clock is used. On every other platform the controller uses Go's monotonic clock, and whether a host suspend is detected there depends on whether that clock advances during one; this has not been established here for any of them. The source is fixed per platform and never changes while the process runs. The wall clock takes no part in the decision: setting it forward or backward neither creates a gap nor hides one.

A gap means that more than six seconds passed on that clock between two consecutive ticks that could read it. The host was suspended, the process was stopped or not scheduled, or the clock could not be read for that long; the record does not say which, and it is not a measurement of the network. The record is held in memory and starts again with the process; time the controller was not running is not a recorded gap. `recorded_since` is the baseline the first interval of the current timeline was measured from; before measurement has begun, `health` is `degraded` and omits it with every other time. The monotonic reading behind it does not move once reported; like every time in `health` it is shown as a wall-clock label, which moves when the wall clock is changed. The controller keeps the bounds of its 1,024 most recent gaps and drops older ones; `gap_count` still counts every gap since `recorded_since`.

A tick whose clock read fails is not counted as a tick and is not taken to mean that no time passed. `state` is `degraded` from then until a tick can read an advancing clock again. That tick is measured against the latest readable one, so a run of unreadable ticks longer than six seconds is recorded as one gap and a shorter run is not. The controller cannot show that it ran without a suspend during such a run and does not assume that it did. If the clock cannot be read when the controller starts, the first readable tick, or read of `health` or stamp, becomes the baseline and nothing before it is recorded. A negative monotonic reading is treated as a failed read: the host clocks count up from boot, and keeping readings non-negative keeps every difference and total exact.

A reading before the latest tick's, taken by a tick, a read of `health` or a stamp, means the monotonic clock was reset or is faulty, and the time between that reading and the latest tick is unknown. So does a reading equal to the latest tick's that is taken more than 100 milliseconds after it, as measured by Go's own monotonic clock from the process start, read on both sides of every reading so that a stall around a reading can only make a stop pass for one instant, never the reverse: a working clock does not read one instant twice that far apart. A reading at `Start` that goes backwards also takes a new lifetime. Equal readings closer together than that are one instant read twice on a coarse clock, and change nothing. Go's clock is used for nothing else, is never compared with the controller's monotonic clock, and is unaffected by wall-clock changes. The controller then treats its timeline as broken: it takes a new lifetime, starts the counts that stamps carry again, drops the gaps it kept for `last_pause`, whose readings belong to the old timeline, and measures again from the first tick, read or stamp whose reading is after the latest reading taken since the break, which becomes the new `recorded_since`. The clock must be seen advancing again, so a clock that stays stopped is not taken up, and a reset clock is taken up as soon as it advances, whatever it read before. Until then `state` is `degraded`. A break before `Start` counts as measurement having begun, so `Start` does not take a baseline over it. `gap_count` starts again from zero with it, so every count and time `health` reports belongs to one timeline. A read of `health` or a stamp can take several readings while it retries pairing the clocks; each one is recorded in order exactly as a tick taking it would be, so a read records the same gaps, faults and breaks as a run of ticks, and no reading the controller has taken is forgotten. With one clock to go on, some faults cannot be seen. A clock that stops advancing is normally noticed at the next tick, two seconds later, and a stamp taken before then reads as no time passing; if the process also stalls while taking a reading, the stop can be noticed later or, if the clock resumes first, not at all. A clock that runs on at the wrong rate, or jumps forward, is taken at its word: a jump forward of more than six seconds is recorded as a gap, a smaller one is not. These are faults of the clock itself, which counts up from boot on the supported hosts; the controller does not try to detect them with a second clock.

The first interval is measured from `Start`, not from construction, and `Start` takes effect once per controller. If ticks were recorded by hand before `Start`, as tests do, measurement has run on from the construction reading and `Start` only starts the ticker. The ticker is created and then the baseline is taken, so a delay between those two steps shortens the first measured interval and is not recorded. A ticker that then does not get to run for more than six seconds is recorded as a gap like any other stall. If the clock cannot be read at `Start`, or its reading has not advanced past the one taken at construction and is not the same instant read again, a baseline read at construction is dropped and the first readable tick, read of `health` or stamp becomes the baseline, so startup time is not later counted as a gap.

A sleeping host can wake briefly for maintenance and sleep again, so one sleep can be recorded as several gaps. `last_pause` groups the most recent gap with the gaps before it for as long as no more than five minutes of running separates two neighbours. It gives `started_at`, the last tick before the first of those gaps; `ended_at`, the first tick after the last, which equals `last_gap_at`; `gap_count`, the number of gaps grouped; and `paused_ms`, the time inside the gaps without the running time between them. Health ticks or reads were recorded between the grouped gaps, at least one between each pair, so `last_pause` is a period in which the controller ran at most intermittently, not one in which it never ran. `truncated` is set when the group reaches the oldest gap still kept after older ones were dropped: the pause may then have started earlier. A gap is grouped only once its closing tick has run. The browser shows `last_pause` through the narrow [controller pause notice](frontend.md#controller-pause-notice).

`last_tick_at`, `last_gap_at`, `recorded_since` and the times in `last_pause` are labels computed when `health` is read. The controller reads the wall clock between two readings of the monotonic clock and accepts the three as one sample only if both readings succeeded, the second is not before the first, and they are at most one millisecond apart. It tries three times. A label is the sample's wall time minus the time elapsed since the tick it labels, so it is never later than that wall time, and it moves when the wall clock is adjusted; two reads can differ by the resolution of the clocks. If no sample could be taken, the sample is before the latest tick, or the latest tick could not read an advancing clock, `state` is `degraded` and every time is omitted rather than derived from a clock known to be unreliable. After a clock step the labels no longer line up with timestamps that other records took from the wall clock before the step.

Records the controller saves and later compares with its own pauses carry a stamp instead of these labels. A stamp names the controller that took it and where it was on that controller's monotonic clock, and takes no part from the wall clock: the controller's lifetime, a reading of the monotonic clock, the number of gaps recorded so far, the total time inside them, and the gap threshold. The lifetime is 128 random bits chosen when the controller is created and again whenever it breaks its timeline, never stored and new with every process, because monotonic readings have an arbitrary origin and start again with the host. Readings and counts are comparable only between stamps of one lifetime. A stamp from another lifetime says only that it was taken after a restart or a clock reset, and nothing about what happened between the two. Every gap is longer than the threshold, so a stamp, or a pair of stamps, whose count and paused time could not both be true is rejected as invalid.

A stamp is a tick, as a read of `health` is. No gap is therefore open at a stamp: a gap that ended before it is closed and counted at the stamp, so work stamped just after the host wakes is stamped after the gap the wake ended, not inside it. The gaps between two stamps of one lifetime are then exactly the difference of their counts, and the time inside them the difference of their totals. The counts include gaps no longer kept for `last_pause`, and a saved stamp keeps them after the process exits.

The controller refuses a stamp before `Start` or a first tick has begun measurement, when the monotonic clock cannot be read or reads before the latest tick, and while the latest tick or read could not read an advancing clock. A record is then saved without a stamp, and nothing can be said later about pauses around it. A stamp never needs the wall clock to be readable or paired.

The gateway, resolver and HTTPS run audits that `serve` writes are the records stamped today: each `authorized`, `admitted` and `finished` event carries its stamp, when the controller gave one and the stamps around its wall-clock read were close enough together, in a `controller` object with the fields `lifetime`, `elapsed_ns`, `gap_count`, `paused_ns` and `threshold_ns`. The [retained quality diagnosis](retained-quality-diagnosis.md) compares those stamps.

`status` reports `uptime_ms` on the same monotonic clock, measured from construction, so it includes time the host was suspended and does not move when the wall clock is changed. `started_at`, the first baseline and the start of that measurement come from one paired sample, so a suspend or a clock reset at construction cannot set them apart; after a later wall-clock change `started_at` and `uptime_ms` need not add up to the current time. Once measurement has begun, a read of `status` is a tick like a read of `health`, and `uptime_ms` counts only readings the timeline accepted: each timeline counts from its first tick to its latest, nothing is counted across a break, if the clock cannot be read the count holds at the latest accepted reading, and when a baseline is dropped, because the clock could not be read or had not advanced at `Start`, the count starts a new segment at the next accepted reading, counting on from no less than what `status` had reported. Before measurement has begun, a read of `status` counts uptime from the one reading it takes. A read of `status` is a tick however uptime is counted. Without a paired sample at construction, `uptime_ms` is the wall-clock difference from `started_at`. In every case it never goes below what `status` last reported. `status` reads the clock under the controller's lock.

Unit tests drive the ticker with an injected clock through the threshold boundary for both a tick and a health read, suspends, wall-clock steps in both directions, clock reads that fail across several ticks and then recover, readings that do not advance, and samples that cannot be paired. They also cover counting gaps between stamps, including gaps no longer kept, a stamp closing a gap that has ended, stamps across wall-clock changes and without paired samples, a stamp before `Start`, `Start` after ticks recorded by hand, where measurement begins after an unreadable start or one whose reading had not advanced, separate lifetimes, stamps that are refused, a failed or backward reading inside a health read's pairing retries, a clock reset by a tick and then carried past the latest tick, new lifetimes after a backward reading, stamps that could not be true for the threshold, stamps concurrent with ticks recording gaps, and the grouping of gaps into `last_pause` at the five-minute boundary.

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
