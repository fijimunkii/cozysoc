# Network-quality assessment contract

Related work: #14 and #29. The assessment contract began as a fixture-first
slice, not a completed connectivity-diagnosis feature.

## What exists

`internal/controller/networkquality` validates and assesses bounded, already
collected measurements. `Assess` is a pure function: it has no network, process,
filesystem, controller, storage, coverage, or finding dependencies. The controller's
separate [local-interface read](local-network-quality.md) now supplies real OS
metadata through typed UDS/CLI and browser projections. It adds no background
checks, DNS queries, external requests, or speed tests.

The contract separates local interface state, a selected gateway's ICMP checks,
a selected resolver's DNS checks, and a selected external target's ICMP or HTTPS
checks. These method names describe evidence; they are not executable adapters.
Targets are opaque configuration references, not URLs, addresses, or commands.

Every measurement identifies the observing scope, sensor, interface name/index,
target, method/address family through its target, and measurement start/end time.
The assessment retains the selected evidence ID and times, a bounded conclusion,
limited/unknown confidence, and a plain-language next step. There is deliberately
no global score, `internet-down` verdict, security finding, or coverage state.

## Evidence and uncertainty

| Evidence | Assessment boundary |
| --- | --- |
| Interface reports up/down | Describes this local interface, not internet reachability or other household devices. |
| Gateway does not answer ICMP | Reports an unanswered gateway check; filtering is an alternative to gateway failure. |
| DNS check fails | Reports failure of this selected resolver/query check, not all DNS or an ISP outage. |
| One external target fails | Remains target/protocol/family-specific, never a blanket internet-down claim. |
| Some ICMP probes lack replies | Shows **probe reply loss**, not proof of where actual network packet loss occurred. |
| Some DNS/HTTPS checks fail | Shows partial check failure; these counts are not interpreted as packet loss. |
| Permission denied or unsupported source | Not measured, rather than a measured network failure. |
| Recorded sleep/offline/network-change gap | Not measured; never inferred merely from missing data. |
| No measurement | Unknown, with no invented timestamp, latency, loss, or gap cause. |
| Old measurement | Historical/stale at the exact freshness boundary, even when replayed recently. |

Confidence is about how far the quality conclusion can extend, not a claim that
input evidence is authenticated. This first slice does not corroborate root
causes or assign numerical confidence. In particular, HTTPS success is not
assumed independent of DNS, and IPv4 results are never promoted to IPv6 results.

## Selection and limits

`Snapshot` is an assessment input, **not** a history store or probe schedule.
The latest measurement by completion time is selected for each target, regardless
of input order. A newer explicit gap supersedes an earlier success. A newer
success recovers that check, but does not claim all checks in the history window
succeeded. Target order follows the caller's configured presentation order.

Freshness uses measurement time only. The interval is half-open: evidence is
historical when `CompletedAt + Freshness == AsOf`. Historical evidence keeps its
ID, timestamps, gap reason, and counts for explanation, but does not populate
current latency or reply-loss metrics. Optional measured zero is distinct from
unknown. Output latency values do not alias caller-owned input pointers.

The caller explicitly selects a window of at most 24 hours and freshness between
one second and fifteen minutes. Input contains at most 16 targets and 128
measurements. Measured checks describe at most ten attempts over at most thirty
seconds; explicit gap records may span longer downtime within the input window.
These are initial representation/safety bounds, not measured hardware SLOs,
collection frequency, bandwidth enforcement, or production scheduler guarantees.

Validation rejects unknown layer/method/family/outcome combinations, malformed
or oversized IDs, mismatched observer/scope/interface context, unknown targets,
duplicate target/evidence IDs, simultaneous ambiguous results for one target,
future/inverted/out-of-window timestamps, inconsistent success counts, impossible
latency, and metrics attached to an unmeasured check. Validation errors do not
copy source-controlled identifiers into diagnostics. Callers must bound retrieval
and serialization separately; this function does not ingest untrusted JSON.

## Tests and support claims

The in-package fixture matrices are wholly synthetic; they contain no real host
destinations, household traffic, or credentials. Normal `go test ./...` includes
them without a CI workflow change. They exercise protocol-specific results,
IPv4/IPv6 separation, explicit gaps, empty inputs, freshness boundaries,
replay/order independence, recovery, bounds, invalid inputs, and pointer isolation.

These tests do not certify macOS interface behavior, ICMP permissions, resolver
selection, HTTPS response validation, captive portals, VPN routing, metered
connections, or physical network quality. They do not complete #14 or #29.

## Current integration boundary

The narrow [local-interface evidence producer and native read projection](local-network-quality.md)
now revalidates the enrolled interface/prefix binding before attributing local OS
metadata. A [shared frontend projection](browser-network-quality.md) is also available. Equality of the contract's
observer fields alone remains neither authorization nor proof that the laptop
stayed on the same network.

Gateway, resolver and selected-HTTPS checks now have separate experimental
native one-shot paths. Each requires its own saved or reviewed target, bounded
run and deliberate foreground consent; none is enabled by Device Watch
enrollment or treated as a browser approval. The separate
[browser gateway flow](browser-gateway-check.md) has its own review and consent
boundary. Retained results are available
through bounded read-only history, while local interface evidence remains a
separate passive read. The app continues to work offline with these active
paths disabled.

`cozysoc serve` enables these paths only with its `--experimental-*` flags or
the [check opt-ins](service.md#check-opt-ins) stored from them or by
`cozysoc controller checks set`. Stored opt-ins apply to every controller
started on that state directory, plain `serve` and `cozysoc dev` included. The
developer `service install` definition passes all three flags. The service the
menu-bar app registers passes none and uses the stored opt-ins, so on a fresh
app install the checks stay off until `cozysoc controller checks set` turns them
on. An available check's runs each need their own approval, unless the user
turns on [automatic checks](automatic-checks.md) under one standing approval. To reach the gateway or a
local resolver, the service also needs the user's macOS Local Network
permission, which it can receive only when it runs from `Cozy SOC.app`; see
[Local Network access](service.md#local-network-access). Automatic checks under
one standing approval are designed in [ADR 0008](../adr/0008-automatic-network-quality-checks.md)
and described in [automatic checks](automatic-checks.md). Physical-network, VPN,
sleep/resume and sustained resource gates remain open before broader support
claims.

Do not infer permission to send traffic from Device Watch enrollment or from a
fixture. Do not automatically tune network settings. Preserve the separation of
network quality, operational health, security findings, and monitoring coverage.

## Gateway review boundary

The [native gateway-check preview](gateway-check-preview.md) now reviews one
explicitly selected private IPv4 target and fixed proposed traffic limits. It
sends no probes, grants no execution consent, and does not verify gateway role
or grant send authority. A [macOS route/source preflight](gateway-route-preflight.md)
now checks sampled route/interface-address consistency; actual socket binding and
active execution remain separately gated.

## One-shot run control

The [internal gateway run control](gateway-run-control.md) now provides bounded,
one-shot review consumption and durable execution-state audits. It is wired to the [experimental native consent protocol](gateway-consent-session.md)
only after explicit macOS controller opt-in. Ordinary startup does not gain active checks.
The [interactive native command](interactive-gateway-check.md) requires a foreground
terminal and deliberate approval; the [local browser flow](browser-gateway-check.md)
requires a separate on-screen review and approval. Packaged-context validation
still precedes broad user-facing controls.

## Explicitly gated ICMP candidate

The [bounded macOS ICMP sender candidate](gateway-icmp-sender.md) now implements
a small internal sample with per-send route/socket checks and strict reply
matching. In addition to packet-free unit tests, the separate
[native macOS lab](macos-network-lab.md) now exercises real kernel networking on
an isolated virtual Ethernet pair. Its evidence is scoped to the tested runner
and Terminal launch context, not physical hardware or a packaged permission flow.
A [coordinator adapter](gateway-run-measurements.md) now preserves
validated complete/partial samples and commits their terminal measurement audit.
It is exercised by the virtual lab and now owned by the
[controller lifecycle](gateway-controller-lifecycle.md), with safe collaborator drain.
The [connection-bound native consent API](gateway-consent-session.md) requires
explicit experimental startup opt-in and one-shot approval. Ownership, enrollment
and Device Watch enablement still do not grant probe consent.

## Retained gateway history

The [read-only history API and command](gateway-history.md) now provide bounded
recent runs and exact run-reference lookup under the current stored enrollment.
Historical sample summaries preserve missing/legacy/incomplete evidence and
original timestamps. No OS collection, active-check opt-in, renewed consent,
monitoring mutation or browser execution endpoint is involved.

## Selected-resolver evidence

The [resolver evidence contract](resolver-evidence.md) now preserves request and
transport state separately from matched DNS response codes and query expectations.
It distinguishes negative replies, refusal, server errors, truncation, referrals,
incomplete work and timeouts without DNS traffic or automatic fallback. This is
pure normalized-evidence assessment. The separately gated [native resolver path](resolver-consent.md) now collects one explicitly approved query, and [retained resolver history](resolver-history.md) makes its original evidence available through the native command and shared frontend.

## Cross-layer comparison

The [corroboration contract](quality-corroboration.md) now compares bounded,
already-collected evidence from matching device/scope/interface/time contexts.
It preserves DNS expectations and explicit collection discontinuities, keeps
address families separate, and explains selected-check associations without an
internet-wide or root-cause verdict. The [native retained diagnosis](retained-quality-diagnosis.md)
now selects gateway, resolver and HTTPS runs from one read-only snapshot. The browser
shows that historical comparison in a typed read-only card that reads by itself. At
least two comparable layers are required; selected HTTPS evidence remains
endpoint-specific, not an internet-wide verdict.

The [selected HTTPS evidence contract](external-https-evidence.md) now preserves
external connection/TLS/HTTP stages and expected-status semantics for pure
assessment and comparison. This pure contract sends no traffic. The separately
gated [native HTTPS consent path](https-consent.md) now performs one explicitly
approved check on macOS; [retained history](https-history.md) and the shared
frontend expose its historical evidence without adding browser execution.
