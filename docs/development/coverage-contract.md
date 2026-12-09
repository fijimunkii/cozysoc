# Shared coverage and observation-point contract

Issue #12 requires Cozy SOC to explain exactly what each capability can and cannot observe without inventing a universal protection score. Device Watch is the first live producer, but the read-model vocabulary is now capability-independent so later DNS, router, packet, and wireless observation points can describe their own evidence honestly.

This contract is a **derived read model** over configured intent, retained `CoverageSample` evidence, and current operational health. It is not a second evidence store and it is not a security finding.

## Contract shape

A coverage report contains:

- one `capability_id`;
- whether that capability is configured;
- an aggregate state/reason and one actionable next step; and
- zero or more explicit observation points.

Each observation point contains:

- stable point identity and kind;
- the source sensor when known;
- point state/reason and one next step;
- configured, verified, and expected-but-unverified scope dimensions (the
  browser lists each dimension once, marked verified or not, and names a
  network scope "Your enrolled network" rather than by its identifier);
- source state;
- directions actually observed;
- the evidence time window and freshness boundary;
- observation cadence; and
- explicit known gaps.

The model contains no percentage field and no implicit denominator for unknown devices, networks, VLANs, channels, or traffic paths.

## Aggregate states

The shared capability/observation-point state vocabulary is:

- `unconfigured`;
- `unavailable`;
- `permission-required`;
- `unverified`;
- `active-limited`;
- `degraded`;
- `stale`; and
- `disconnected`.

A producer may use `permission-required` only when its own evidence can distinguish a permission requirement from a generic source failure. Device Watch does **not** currently make that distinction for ARP/NDP table access, so it continues to report the narrower facts it can prove.

## Scope dimensions

Coverage scope is expressed with typed dimensions rather than a single broad label. The initial vocabulary is:

- `network`;
- `interface`;
- `vlan`;
- `device`;
- `address-family`;
- `wireless-band`; and
- `wireless-channel`.

Every observation point keeps three lists separate:

1. `configured` — scope the user/configuration expects this point to cover;
2. `verified` — dimensions for which current evidence actually establishes coverage; and
3. `expected_unverified` — configured dimensions that are still expected but not currently verified.

An expected-but-unverified dimension must also be configured, and a dimension cannot simultaneously be verified and expected-unverified.

Verified dimensions may also be learned from evidence rather than pre-enumerated. For example, a resolver integration may observe clients that were not individually named when the resolver itself was configured. A producer must still avoid turning that observed set into a claim about every client on the network.

## Source states

A point can report multiple expected sources independently. The shared source states are:

- `expected-unverified`;
- `current`;
- `permission-required`;
- `unavailable`;
- `degraded`;
- `stale`;
- `disconnected`; and
- `unknown`.

`Expected` and `Observed` remain separate facts. This preserves the difference between “we expected this source but have no current evidence” and “the latest trusted evidence explicitly came from this source.”
`current` requires an observed source and a dated evidence window. An observed
source may later become stale or degraded, but cannot appear without its
underlying evidence window.

## Directions

Traffic- or service-oriented observation points may declare only directions they actually observe:

- `ingress`;
- `egress`;
- `east-west`;
- `client-to-service`; and
- `service-to-client`.

An empty directions list is meaningful. Device Watch deliberately reports no observed traffic directions because ARP/NDP neighbor-cache evidence does not establish packet or flow visibility.
Verified scope dimensions and observed directions require a dated evidence
window; configured intent alone cannot establish either.

Missing directions belong in explicit gaps. A gateway packet sensor can therefore report ingress/egress while retaining `east-west` as `direction-not-observed` when local traffic can bypass the gateway.

## Evidence window and cadence

Every point can carry a time-scoped evidence window:

- `started_at`;
- `ended_at`;
- `fresh_until`; and
- an explicit `has_evidence` flag.

No timestamps are present when no evidence exists. When evidence exists, start/end/freshness must be internally ordered.

Cadence is separate from the evidence window:

- `unknown`;
- `continuous`;
- `periodic` with a positive interval;
- `event-driven`; and
- `hopping` with a positive dwell period.

This distinction is important for wireless monitoring: a radio that hops across channels must report dwell behavior instead of being represented as continuously watching every configured channel.

## Known gaps

Each gap contains:

- stable ID and kind;
- summary and detail;
- one actionable next step;
- optional affected scope dimensions; and
- optional missing directions.

Gaps are first-class because an otherwise current observation point can still be intrinsically limited. `active-limited` is therefore not a synonym for incomplete health; it can mean the point is working exactly as designed while known observation boundaries remain.

## Current live producer: Device Watch

Device Watch is currently the only production producer of this shared contract.

The existing authenticated `device-watch.coverage` response remains backward compatible and keeps its Device-Watch-specific fields. It also includes a nested canonical `coverage` report built from the same evidence and operational evaluators. The top-level aggregate state/reason/next step are copied from that validated shared report so there is one aggregate evaluation.

The Device Watch observation point is:

- ID: `device-watch.local-neighbor-cache`;
- kind: `host-neighbor-cache`;
- configured network plus one address-family dimension per family present in the enrolled prefixes;
- one expected source per enrolled family (`arp-cache` for IPv4, `ndp-cache` for IPv6, link-local included);
- enrolled interface when that fact is present in the trusted Device Watch report;
- IPv4/IPv6 verified independently from current ARP/NDP source evidence;
- periodic one-minute cadence;
- no observed traffic directions;
- curated gaps for host-neighbor-cache incompleteness, isolated segments, restricted broadcast/multicast, and absent traffic visibility; and
- for a scope that enrolled only one address family, an `address-family-not-enrolled` gap naming the other family, in place of a source or scope dimension for it.

A family outside the enrolled prefixes is therefore a known limit, never an `expected-unverified` dimension or an unavailable source. This uses the existing gap vocabulary; the shared source states are unchanged.

For current Device Watch coverage samples the shared window uses the trusted snapshot time as both start and end. This is intentionally narrower than inventing an observation interval the source did not establish.

Operational degradation does not erase evidence facts. For example, if current ARP/NDP evidence verifies IPv4/IPv6 but durable ingestion becomes measurably lagging, the point becomes `degraded` while those latest verified scope dimensions remain visible underneath.

## Representability fixtures are not support claims

The shared contract has deterministic fixtures for future observation patterns solely to prove that the schema can express #12 requirements before those capabilities exist.

The fixtures cover:

- **DNS resolver:** configured clients A/B/C/D, observed/verified clients A/B/C, client D expected-unverified, `client-to-service` direction, and an alternate/encrypted-resolver bypass gap;
- **gateway packet sensor:** network/interface/VLAN scope with ingress and egress observed while east-west remains an explicit gap;
- **wireless radio:** band plus channels 1/6/11, hopping cadence with explicit dwell, intermittent channel gaps, and encrypted-content limitations; and
- **permission-required source:** a producer that can explicitly prove permission is the blocker.

These fixtures do **not** mean DNS Protection, Traffic Watch, router visibility, or Wireless Watch are implemented or supported. Actual producers still require their roadmap implementation, integration validation, failure tests, and #29 hardware/workload evidence.

## Transition matrix

The deterministic transition matrix drives the same read path as `device-watch.coverage`: coverage samples retained in a temporary SQLite store, the Device Watch evidence evaluator, and the projection into the shared report. It uses the real existing domain boundaries instead of a synthetic global-status type:

- `coverage.Report` answers **what this capability can currently observe and what remains a gap**;
- `devicewatch.OperationalHealth` answers **whether the current sensor, ingestion path, and storage path are operational**;
- a normalized `domain.Observation` with kind `network-quality` records **a quality measurement** such as gateway latency; and
- `domain.Finding` records **a detector assessment** derived from security evidence.

Each row states the coverage expected before an event and after it: the aggregate state and reason, each source's state, the verified and expected-unverified address families, the evidence timestamp, and the aggregate next step where the row's operational input supplies one. The expected states, source states, and scope are written out per row from this contract and [`coverage.md`](coverage.md); none is read back from a fixture or computed by the evaluators under test. Reason tokens are pinned as the values the API reports. Every evaluation must also keep the declared Device Watch limitations: no observed traffic directions, and the three curated gaps, each with a next step.

The rows cover:

- a first collection, one source becoming unavailable or permission-denied, both sources unavailable, source recovery, and a quiet collection with zero neighbors, which remains valid limited coverage;
- the three-minute freshness boundary, stale evidence, recovery by a new collection, and replayed historical samples, which neither make missing evidence current nor mask a newer source gap;
- future-dated evidence and evidence claiming whole-network traffic visibility, both of which fail closed as degraded; and
- a starting, disconnected, stale, or failing sensor, a closed ingestion path, measured ingestion lag, backpressure, queue pressure alone, database quota, and the SQLite-full cases, with the latest evidence still visible under an operational cause.

Operational health is an input to these rows. Its derivation from runtime, ingestion, and storage state is tested in the `devicewatch` package.

Operational health is intentionally allowed to affect the **coverage state** because stale/disconnected/lagging producers cannot establish current visibility. That relationship still does not make operational failure a `Finding`, and it does not reclassify a quality measurement as security evidence.

Coverage evaluation takes neither findings nor network-quality observations as input and writes no records. That separation is structural; no fixture demonstrates it. The matrix adds the part that can be executed: a security finding stored with its own security observation, or a network-quality observation, retained in the same scope and store leaves the coverage result where this contract puts it:

- a retained finding neither degrades otherwise-current coverage nor clears an ARP/NDP source gap;
- poor gateway latency is not a visibility failure, and good latency does not restore a source gap; and
- with ingestion lag, poor network quality, and a finding present together, coverage reports only the ingestion cause.

This matrix uses deterministic fixtures only. It performs no live network probing and does not claim detector efficacy, gateway-quality thresholds, or hardware behavior.

## Validation and trust boundary

The shared internal contract validates bounded counts and text, known state/dimension/direction/cadence vocabularies, unique point/source/gap identities, coherent evidence windows, and configured/verified/expected-unverified invariants. A point cannot report verified scope, observed directions, or an observed/current source without a dated evidence window; a source cannot be `current` unless it was observed.

Observation-point, source, gap, and reason identifiers are bounded token strings so reviewed future producers can introduce precise kinds without making arbitrary executable behavior part of the contract.

The contract carries no commands, executable hooks, arbitrary filesystem queries, credentials, enforcement authority, or mutation surface. Stored free-form evidence text does not become authoritative UI guidance merely because it exists in a `CoverageSample`; each producer remains responsible for validating source-specific evidence and emitting curated gaps/next steps.

## What remains

This shared vocabulary and transition matrix do not complete #12. Remaining work includes:

- real DNS/router/traffic/wireless producers and their source-specific validation;
- source-specific permission evidence where a producer can prove it;
- aggregation rules once a capability has more than one real observation point;
- named-workload calibration for operational thresholds; and
- #29 owned-lab/hardware evidence for observation and failure behavior that deterministic fixtures cannot certify.
