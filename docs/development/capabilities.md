# Capability catalog v2

Issue #9 introduces a declarative catalog for user-facing capabilities such as Device Watch, DNS Protection, Traffic Watch, and Wireless Watch.

The catalog is deliberately **not a plugin execution format**. A manifest describes a vetted capability that is implemented by first-party code or a separately reviewed adapter. It cannot contain shell commands, executable paths, container arguments, downloaded scripts, or arbitrary lifecycle hooks.

## Manifest contract

Schema version `2` records:

- stable capability ID, display name, summary, and intended release line;
- supported ownership modes (`builtin`, `external`, `managed-local`, `managed-remote`);
- explicit OS/architecture targets and their evidence level (`candidate`, `planned`, `tested`, `limited`);
- required inputs, privilege/consent prerequisites, and dependencies;
- a small typed configuration schema where secret-bearing fields use `secret-ref` rather than raw credentials;
- measured or explicitly **unmeasured** resource budget status;
- provenance, license, source, and version policy;
- health verification signals that remain separate from process state;
- a bounded data-handling explanation covering activation, sources, locally stored categories, and excluded collection;
- normalized output contract identifiers;
- optional deep-link contexts; and
- supported lifecycle actions.

Manifest input is capped at 64 KiB, unknown JSON fields are rejected, duplicate identifiers are rejected, and builtin capabilities cannot declare installer/process/upgrade actions. Adding an executable-shaped field such as `command` therefore fails decoding rather than becoming an implicit extension point.

Every v2 manifest must supply nonempty, bounded data-handling claims. Device Watch describes the separate enrollment and enablement decisions, its local ARP/NDP neighbor-cache source, retained addresses/associations/labels and operational records, and the absence of packet payload capture or Device Watch discovery probes. These are capability-specific collection boundaries, not a promise that optional future capabilities will collect the same data. The browser receives only this display contract, not configuration values or live household identifiers.

## Support honesty

Catalog target matching means only that the manifest contains an entry for an OS/architecture/version. The target also carries its evidence level. A `candidate` match is **not** converted into a `tested` support claim.

The lifecycle engine uses the same match as an admission gate, not as evidence. A host without a matching target cannot activate the capability; a host with one is only allowed to proceed to the driver's own preflight. A match is never reported as a passing check and never changes the target's evidence level or the capability's verification state.

The initial `device-watch` manifest therefore records macOS 13+ Apple Silicon as `candidate`, matching the architecture support matrix. Its resource profile remains `unmeasured` until the real Foundation measurements are recorded.

## State model

Capability state has three independent dimensions:

1. **Desired** — what the user asked for (`enabled` or `disabled`).
2. **Process** — whether a separate process is applicable/stopped/starting/running/failed.
3. **Verification** — whether expected evidence is unverified/verifying/verified/degraded/stale.

This prevents `enabled` or `running` from becoming a synonym for observed coverage. Device Watch is builtin, so its independent process state is `not-applicable`; it still requires explicit verification signals before coverage can be represented as verified.

## Configured instances

Controller config schema `2` persists only durable capability intent: the capability ID, selected allowed ownership mode, desired state, and typed configuration values. Secret-bearing fields accept only opaque `secret-ref` identifiers; raw secret bytes remain in the secret store.

A valid schema `1` controller config is migrated atomically to schema `2`. Unknown config fields, duplicate capability entries, oversized configuration, invalid ownership, unknown settings, and wrong setting types fail closed rather than being ignored.

Runtime process and verification states are **not** restored from config. Every controller start reconstructs them from current runtime/evidence, beginning unverified. Historical operational and verification state belongs in the bounded controller-owned persistence introduced by #10 rather than in durable configuration.

The controller now has a serialized configuration manager for explicitly reviewed live intent updates. `config.json` remains the durable source of truth; in-memory capability state is updated only after the atomic config write succeeds. Proposed configuration can be preflighted without mutating current desired state.

The authenticated local API exposes the read-only `capabilities.list` method. It returns catalog metadata, whether an instance was explicitly configured, selected ownership, and desired/process/verification state. It deliberately does not return configured values or secret references.

## Lifecycle execution contract

Lifecycle execution is a controller reconciliation boundary. Drivers are compiled-in Go implementations registered by capability ID; a manifest cannot supply executable code, a command line, a dynamic hook, or an environment block.

Before an action executes, the lifecycle engine checks that:

- the action is declared by the capability manifest;
- the selected ownership mode permits it;
- the action agrees with the already-persisted desired state;
- for an activating action, the manifest declares a target for the running OS, architecture, and OS version; and
- the registered driver's action-specific preflight has no unresolved blocking checks.

The target check runs before any driver call. The controller reads its platform from the Go runtime's OS and architecture and, on macOS, the kernel-reported product version (`kern.osproductversion`); it runs no external command. When no target matches, preflight returns the single blocking `catalog-target` check with a bounded reason (`no target for <os>/<arch>`, `requires <os> <version> or newer`, or `OS version is missing or invalid`) and the driver is not consulted. An unreadable or malformed OS version fails closed against any target that declares a minimum version. Withdrawing actions (`disable`, `stop`, `disconnect`, `uninstall`) are exempt, so intent can always be withdrawn on a host the manifest does not target; `verify` is not gated.

The gate applies to driver-backed lifecycle execution and proposed-configuration preflight. The externally owned AdGuard Home and OPNsense connections have no lifecycle driver; their connection configuration does not pass through this gate.

Preflight is side-effect-free and returns bounded typed checks (`pass`, `fail`, or `unknown`). A blocked preflight prevents the mutating driver call. Retryable driver errors use a controller-owned bounded retry policy; cancellation interrupts both calls and retry waits. Operations and live configuration changes for the same capability share a per-capability lock so execution cannot race a stale configuration snapshot.

External ownership is protected independently of the manifest: external services cannot be installed, started, stopped, upgraded, or uninstalled through this engine. A future explicit ownership transition must occur before Cozy SOC gains those management rights.

Process state and verification remain separate after execution. Any mutating lifecycle action invalidates prior verification. `verify` only becomes `verified` when **every** verification signal declared by the manifest is reported fresh; missing signals remain unverified, stale signals become stale, and failed signals become degraded. A running producer by itself can never produce verified coverage.

## First real driver: Device Watch

Device Watch is the first capability with a production lifecycle driver rather than only a catalog contract. The driver owns its passive runtime and implements `preflight`, `enable`, `verify`, and `disable`.

The public `device-watch.enable` and `device-watch.disable` methods are deliberately capability-specific. Cozy SOC does **not** expose a generic `capability.run` or arbitrary lifecycle RPC.

Enablement requires exactly one enrolled Device Watch network scope. A proposed enabled configuration is preflighted before durable intent changes; that preflight includes the catalog target check, so a host outside the manifest's macOS 13+ Apple Silicon target is refused with `precondition_failed` before intent or a transition audit is written. The same check refuses startup reconciliation of an already-enabled configuration on such a host. If preflight passes, the controller records the requested transition, writes `config.json` atomically, updates the lifecycle engine's configuration view, and executes normal lifecycle enable. If runtime enable fails, the runtime is stopped and the previous durable configuration is restored.

Disable is safety-biased. The desired state is durably changed to `disabled` before runtime stop executes, and disable preflight never depends on the enrolled network still being reachable/present. If runtime stop fails, the durable state stays disabled so a restart cannot resurrect monitoring the user asked to stop; an emergency stop is attempted as containment.

Device Watch verification requires five independent signals: `network-scope-enrolled`, `observation-freshness`, `sensor-operational`, `ingestion-health`, and `storage-health`. Fresh retained evidence is therefore insufficient by itself: the current sensor runtime, ingestion path, controller-database quota, and supported host-volume capacity evidence must also be healthy.

`observation-freshness` is derived from the newest Device Watch sample by its evidence timestamp. Fresh evidence with every neighbor source the enrolled scope expects available satisfies the declared **limited passive neighbor-cache evidence** check; a current gap in an expected source degrades it, while a source whose address family has no enrolled prefix is not expected; old evidence becomes stale; and no evidence remains unverified. A quiet but current sample with zero neighbors can still be fresh because the heartbeat proves collection ran. Historical replay cannot refresh health because ordering and freshness use `CoverageSample.EndedAt` rather than insertion time.

`sensor-operational` separately proves that the configured runtime is still running and completing collections. `ingestion-health` fails on measured accepted-to-durable lag, active backpressure/drop episodes, generic write failures, or typed SQLite-full episodes that have not yet demonstrated a successful recovery write. Queue utilization at 75% remains visible as pressure telemetry but does not fail verification by itself when measured durable latency is current. `storage-health` keeps the controller SQLite quota separate from host-volume capacity and fails on quota pressure/reached, supported filesystem pressure/full, or an expected filesystem-capacity probe that is currently unavailable. A recent evidence sample therefore cannot keep Device Watch verified after its producer disconnects or its write/capacity path fails.

The controller periodically reconciles those signals while durable Device Watch intent is enabled. `capabilities.list` remains a read-only projection of the resulting state. `verified` is therefore scoped to the capability's declared evidence and operational path and never means whole-network visibility or a global protection score.

The manifest reserves `device-observation` and `coverage-sample` output contracts established by the completed #10 data contract; #12 owns the broader current-evidence and sensor/operational-health semantics built on top of them.

## What remains in #9

The catalog, configured-instance model, live configuration reconciliation, internal lifecycle engine, first real Device Watch driver, and initial #12-backed evidence/operational verification are established. Issue #9 remains open for:

- safe managed-versus-external ownership transitions; and
- demonstration against a real external service integration before generalizing managed service lifecycle behavior.

v0.1 has no managed engine. Its catalog holds the built-in Device Watch and two externally owned connections, AdGuard Home and OPNsense; no shipped manifest uses the `managed-local` or `managed-remote` ownership modes. Artifact download, integrity and provenance checks, renewed consent when required privileges change, missing-runtime and port-conflict handling, upgrade and uninstall apply only to managed engines. Those acceptance criteria moved from #9 to #16, whose managed AdGuard Home deployment is the first managed engine.
