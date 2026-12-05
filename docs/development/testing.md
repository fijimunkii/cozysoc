# Testing and release evidence

Cozy SOC uses several different test layers. A passing fixture is not treated as proof of a hardware- or deployment-specific claim.

## Normal pull-request CI

The default GitHub Actions workflow runs native macOS jobs and Linux checks and currently includes:

- repository hygiene and conventional-commit checks;
- Go formatting, `go vet`, and package/unit/integration tests;
- frontend type checking, component tests, and a production build;
- Chromium browser setup, synthetic-demo navigation, live device-evidence, and controller-outage/recovery journeys with keyboard-focus, semantic-label/contrast, reduced-motion, narrow-viewport, and enlarged-text checks;
- a black-box controller process E2E suite;
- macOS arm64 cgo-free cross-compilation for the controller and Darwin-specific packages; and
- Foundation feasibility harness tests.

The process E2E tests live under `tests/e2e`. Ordinary `go test ./...` skips them unless `COZYSOC_E2E_BINARY` points to a built controller binary. CI builds and verifies the unsigned developer bundle with `scripts/build-dev-bundle.sh` and `scripts/dev-bundle-checksums.py`, then runs the E2E package against its executable and UI assets so the black-box step is visible as its own gate. Metadata regression checks require installed runtime packages and top-level license texts, select browser production dependencies without build tools, and parse the generated CycloneDX JSON. The checksum regression checks cover changed, missing, extra, symlinked, and corrupt-manifest cases. The web process test also launches a relocated copy without `--ui-dir` from an unrelated working directory and checks session/credential separation and controller survival when web exits.

The browser journeys use mocked typed API responses or the explicitly synthetic demo and a production Vite build. From `ui/`, run `npx playwright install --only-shell chromium` once, then `npm run test:browser`. They verify rendered setup/navigation/device-detail behavior and automated WCAG A/AA checks, but do not validate a real controller session, screen-reader use, or a usability session; process E2E and user testing own those separate claims.

## Controller process E2E boundary

The process E2E suite exercises real executable/process boundaries rather than calling controller packages for the operation under test. It currently verifies:

- fresh state-directory creation and private file/socket permissions;
- controller process startup and readiness;
- authenticated read commands over the real Unix socket;
- the `device-watch-coverage` CLI/read path and its safe unconfigured default state;
- single-instance rejection without rotating the active session secret;
- graceful interrupt shutdown and socket/session cleanup;
- clean restart with session-secret rotation;
- forced process termination and stale socket/session recovery;
- the authenticated `device-label` mutation, including restart persistence, idempotent repeat behavior, explicit clear, rejected invalid/unknown targets, and durable audit transitions;
- explicit network enrollment, including local candidate discovery, real authenticated enrollment, idempotent re-enrollment, unsafe-interface rejection, conflicting-network refusal, restart persistence, and durable audit evidence;
- a controller stopped with `SIGSTOP` for longer than the health-gap threshold and continued, with the web pause route answering 503 during the stop and every record read afterwards counting the gap (a stopped process, not a host sleep); and
- Device Watch control on the Linux reference runner, including safe rejection of unsupported enablement without persisting enabled intent and safe idempotent disable.

The device-label E2E uses a deterministic SQLite fixture only to seed one scope/device while the controller is stopped. The state-changing requests themselves travel through the built CLI, session secret, Unix socket, controller authorization, scoped storage transaction, and durable audit path. Direct database inspection occurs only after shutdown to verify audit evidence.

The network-enrollment E2E does not need a packet/network fixture. It reads the Linux CI runner's local interface/address metadata, selects an eligible interface, and exercises `network.enroll` through the real controller process. Candidate listing and enrollment capture do **not** ping, resolve, scan, or otherwise send discovery traffic. Direct SQLite inspection again occurs only after shutdown to verify the audit event.

The Device Watch control E2E builds on that real enrollment. Linux intentionally does not implement the v0.1 passive runtime and the `device-watch` manifest declares no Linux target, so `device-watch-enable` must fail with `precondition_failed` before enabled intent or a capability-intent audit transition is written. CI then proves `device-watch-disable` is a safe no-op and restart keeps Device Watch disabled. Successful live start/stop semantics are covered by deterministic lifecycle-driver/controller tests and Darwin cross-compilation; they are not misrepresented as Linux runtime evidence.

The coverage-read process E2E deliberately checks only the fresh-controller `unconfigured` state on Linux. It proves the real CLI/authenticated Unix-socket/controller projection is wired without pretending Linux produced macOS ARP/NDP evidence. It now also verifies that the nested capability-independent coverage report says `device-watch`, `unconfigured`, and zero observation points, and that the legacy aggregate fields agree with the shared report.

Device Watch coverage verification is tested deterministically at the storage/evaluator/lifecycle boundary. Fixtures prove that evidence time wins over insertion order, logical expiry is respected, current evidence with both ARP/NDP sources available can verify the limited capability, a current gap in either source degrades it, both sources unavailable degrades it, a scope that enrolled only one address family expects only that family's source, old evidence becomes stale, unsupported/future/contradictory evidence fails closed, and a quiet sample with zero neighbors can still be a healthy current heartbeat.

Operational-health fixtures additionally prove that:

- a configured runtime can be distinguished as starting, current, degraded, stale, disconnected, or unavailable;
- an otherwise-fresh evidence sample does not keep coverage green after the runtime disconnects;
- queue utilization at 75% remains visible as pressure telemetry without degrading the capability when measured durable latency is current;
- actual accepted queue records are timed from synchronized channel acceptance to processing start and successful durable completion;
- an accepted pending record becomes `lagging` once its age reaches the bounded 5-second threshold;
- completed durable latency requires three consecutive recent slow completions before degrading, while one later fast successful completion resets the slow streak;
- old slow completion samples age to `idle` after the one-minute freshness window when no work is pending;
- failed writes are removed from pending timing but do not become successful durable-latency evidence;
- active ingestion backpressure/drop and storage-write failure still degrade the pipeline independently from measured latency;
- historical dropped/failed counters remain visible without permanently degrading a recovered pipeline;
- SQLite quota pressure is classified from used pages rather than raw allocated file size, with reusable free-list pages preserved as headroom;
- host-volume states distinguish current, bounded pressure, zero-available full, and unavailable capacity;
- the SQLite-full classifier uses the typed driver result code rather than matching error strings, with a compile-time assertion against the real `modernc.org/sqlite.Error` type;
- a current `SQLITE_FULL` episode clears only after a successful storage operation proves recovery;
- effective coverage prefers a current diagnosed database-quota or filesystem-full cause over the generic SQLite-full symptom while retaining both details; and
- Device Watch lifecycle verification requires the operational sensor/ingestion/storage signals in addition to scope and evidence freshness.

Controller/API projection tests additionally prove both sides of the ingestion distinction: high queue utilization with fast measured latency stays `active-limited`, while measured lag surfaces as `ingestion-latency` with bounded timing details in milliseconds. The existing storage-full projection test continues to verify that a synthetic `sqlite-full` pipeline failure plus current zero filesystem headroom is returned as `storage-filesystem-full` with the underlying cause details intact.

## Shared coverage-contract fixtures

The capability-independent coverage model has its own deterministic validation suite. It proves structural invariants such as bounded identifiers/text, configured versus verified versus expected-unverified scope, coherent evidence windows, typed directions, and cadence requirements. It also rejects impossible combinations such as one dimension being both verified and expected-unverified, observed coverage without an evidence window, a current source without an observation, or a hopping observation point with no dwell.

Representability fixtures cover:

- Device Watch with configured network/interface/address families, no observed traffic directions, and explicit traffic-direction gaps;
- DNS resolver evidence where clients A/B/C are verified while expected client D remains unverified and resolver bypass remains a gap;
- a gateway packet observation point that sees ingress/egress while east-west remains explicitly unobserved;
- a wireless radio that samples channels 1/6/11 with finite hopping dwell plus encrypted-content limitations; and
- a producer that can explicitly establish `permission-required` rather than conflating that state with generic source unavailability.

These fixtures validate the **schema vocabulary only** for DNS, packet, and wireless examples. They do not run those engines, inspect household traffic, validate router APIs, certify mirror directionality, or certify monitor-mode hardware. They therefore do not promote any corresponding support-matrix entry.

Device Watch has a producer-specific mapper test showing that its current evidence and operational state project into the shared contract without losing facts: a current IPv4 source can remain verified while IPv6 is expected-unverified, operational ingestion lag can degrade the point without erasing current address-family evidence, and Device Watch continues to declare no observed packet directions.

The authenticated local API test round-trips the nested shared contract as JSON. The controller handler tests additionally require the legacy Device Watch aggregate state/reason/next-step to equal the validated shared report so the compatibility surface cannot silently diverge from the new contract.

## What this does not prove

The dedicated disposable macOS network lab runs the actual controller on a hosted Mac, enrolls its isolated `feth42` interface, and confirms that the approved gateway check leaves Device Watch disabled and writes no monitoring evidence. It then enables Device Watch, reads a synthetic peer from the host ARP cache through the passive runtime, checks arrival activity, device presence and source provenance, saves a label, checks limited coverage with no traffic directions, disables the runtime, and verifies canonical batch evidence after shutdown. This establishes that one IPv4 native path works in that lab; it does not establish broader household visibility or the remaining #11 network and lifecycle scenarios.

`cozysoc service` has two layers of coverage. Unit tests in `cmd/cozysoc` run on every platform against an in-memory launchd model and cover the definition format, refusals, rollback and uninstall ordering. `TestServiceLaunchdLifecycle` in `tests/e2e` registers the real per-user agent, opens and closes `cozysoc web` against it twice and checks the same controller keeps answering, kills the controller, waits for launchd to restart it, reads coverage through a new `web` process and uninstalls; it runs only on macOS with `COZYSOC_E2E_BINARY` and `COZYSOC_E2E_LAUNCHD=1`, refuses to replace an existing registration, and runs in both hosted macOS CI jobs. CI runs it from the controller app nested in the stamped, ad-hoc signed developer bundle that `scripts/build-dev-bundle.sh` builds in the same job, whose `Cozy SOC.app` has the menu-bar app as its main executable and `Cozy SOC Controller.app` in `Contents/Helpers`, and the test checks that the definition runs that controller app's `cozysoc`, names its bundle identifier and enables the gateway, resolver and HTTPS checks. The test uses the developer `service install` path, not the app's `SMAppService` registration. Neither layer covers reboot, login, sleep/resume, a registration denied in System Settings, the Local Network prompt or closing a real browser window; the `web` checks use a placeholder page and a scripted session.

The groundwork for [ADR 0012](../adr/0012-macos-installer-and-updates.md) is covered without launchd. On macOS with Xcode, `TestStampedBuildAndAdHocAppBundle` builds `cozysoc` with a version stamp, runs `scripts/make-macos-app.sh` on the ad-hoc path (which builds the Swift menu-bar app), and checks the nested layout, that the script renders the same bytes as the controller for both `Info.plist`s, that the outer app, the controller app and both main executables are signed ad hoc without the hardened runtime under `com.cozysoc.app` and `com.cozysoc.controller`, that the bundled controller reports the stamp, that invalid stamps are refused, and that install accepts the app, from the top-level `cozysoc` or from the nested one, only from the matching build. It is skipped without `xcrun swift`. The macOS CI jobs also build the full developer bundle ad hoc and check its layout, signatures, versions, SBOM entry and checksums ([macOS menu-bar app](macos-app.md#tests)). They then run `scripts/test-release-macos.sh`, which checks the release script's refusals and runs it end to end with `--dry-run`, signed ad hoc, and checks the `.dmg` it writes ([macOS release](release.md#tests)). Nothing there signs with a Developer ID or contacts Apple's notarization or Gatekeeper services. `TestServeLaunchdUsesDefaultPathsKeepsStoredOptInsAndRestarts` runs `serve --launchd` in a temporary home with no paths, checks the default log, stores the check opt-ins from flags, restarts through `controller.restart` and finds the opt-ins in a run without flags. The executable watch is tested against fake Mach-O files. No test runs a real launchd restart after an executable is replaced, or signs with a real identity.

A Linux process E2E suite does not certify macOS service lifetime, macOS permissions, real ARP/NDP observation behavior, sleep/resume, switched-network visibility, mirror/TAP capture, or USB Wi-Fi behavior. Darwin cross-compilation proves only that the current macOS code path builds; the hosted macOS lab covers the specific isolated native scenario above.

Network-enrollment/control/coverage-read E2E proves authorization and control/read-plane behavior on the Linux runner; it does not prove that Linux provides useful Device Watch presence evidence. The v0.1 passive observation source remains macOS-first until real platform evidence says otherwise.

The deterministic 5-second ingestion threshold proves state transitions, not that 5 seconds is the correct production SLO for named hardware or workloads. It is currently anchored to half of the controller's existing 10-second storage-operation timeout. #29 must measure normal and overload latency on named systems before the threshold is promoted beyond provisional operational guidance.

Deterministic filesystem-capacity tests prove classification semantics, not that a particular APFS/ext4 volume will exhibit a specific failure sequence under exhaustion. The Linux CI runner's real `statfs` result proves only that the code can read that runner's current capacity. Darwin cross-compilation proves the macOS implementation compiles, not real APFS low-disk/full-disk behavior.

Likewise, typed `SQLITE_FULL` fixtures and compile-time driver conformance prove classification/recovery logic, but do not replace an owned-lab test that intentionally exhausts a disposable volume and observes actual recovery. That remains #29 evidence and must not be inferred from CI fixtures.

Those hardware/filesystem/performance-dependent claims require the named real-hardware evidence tracked by the Foundation feasibility work and issue #29. Hardware-unavailable remains `untested`; CI fixture success must not promote it to tested support.

## Growth model

Add deterministic black-box scenarios as product surfaces become real. Next useful expansions include real source-specific permission transitions, the first non-Device-Watch coverage producer, multi-observation-point aggregation once real evidence exists, named-workload latency/overload calibration, real disposable-volume low-disk/full-disk lab evidence, identity correction flows, and installation/service lifecycle once those product flows exist.

Keep the normal PR E2E suite deterministic, isolated, and reasonably fast. Longer sustained runs, deliberately exhausted filesystems, packet labs, and hardware matrices belong in dedicated release/lab jobs rather than making routine PR CI depend on physical devices or household traffic.

## Process fixture ownership

History and diagnosis process tests allocate short private directories through
`shortProcessTempDir`. This leaves space for the Unix socket beneath a short,
canonical `TMPDIR` (use `/private/tmp` on macOS). The helper owns the original
path in its cleanup callback, so a caller cannot redirect cleanup by reusing a
variable for a browser URL. Later controller/web/storage cleanup callbacks run
first; removal errors fail the test instead of being silently ignored.

The regression checks directory privacy, nested state cleanup, resource-close
ordering and preservation of unrelated fixtures. The resolver browser test
previously passed while leaving its database directory behind because the
captured filesystem variable had become the HTTP root URL; gateway history had
the same defect. Repeated real resolver, HTTPS and diagnosis process reads now
leave an isolated temporary parent empty on macOS; Linux CI also runs the gateway
case. This is fixture ownership evidence, not a CPU, memory, disk-growth or
sustained-run budget result. Existing leftovers are not searched for or removed.
