# One-shot resolver run control and durable audit

Related work: #14 and #29. `internal/controller/resolverrun` coordinates the
selected-resolver review and evidence contracts with trusted, compiled preflight,
executor and auditor collaborators. `storage.Store` implements its auditor using
the existing pinned SQLite writer, audit retention (standard for an automatic run)
and quota controls. No schema
migration, product controller instance, CLI/browser execution endpoint or
background worker is added. Missing collaborators leave admission unavailable.
The native UDP candidate is exercised through this controller in the isolated lab.

## Admission and consent

Construct exactly one control per controller lifetime. Startup imposes a full
quiet minute; a new process never restores tickets from audit rows. Prepare takes
an opaque configured selection ID, performs bounded local metadata preflight and
returns one process-local random ticket plus the immutable plan for explicit
review. Only one operation or pending review can exist. Prepare records no consent
and performs no network probe. A transport must discard a declined or abandoned
review and never expose or persist the ticket in diagnostics.

Run requires the ticket and explicit one-shot consent. It consumes the ticket and
reserves the controller-wide cooldown under a mutex before calling collaborators.
Wrong tickets cannot revoke a different pending review. Consumed, expired,
canceled, failed or indeterminate runs never regain authority or retry silently.

The durable sequence is:

1. `authorized`: consent was consumed; no send is implied.
2. Fresh preflight re-reads configuration/enrollment and route metadata. Route
   evidence must be acquired during this operation, before the source-bound plan
   is constructed. All pinned plan values must match the reviewed selection.
3. `admitted`: durable permission to invoke the narrow trusted executor. The
   executor must still revalidate the actual route/socket source and interface
   before sending, and enforce every traffic/deadline bound itself.
4. `finished`: normalized measurement or an explicit blocked, canceled, failed or
   indeterminate outcome. Missing terminal evidence remains incomplete history.

Audit latency is followed by a fresh clock/cancellation check before execution.
Fresh preflight cannot extend original consent: the entire run remains inside
both the original wall/monotonic review deadline and a five-second operation
ceiling. Clock rollback or an unrepresentable clock permanently locks the control.
A clock failure does not invent a terminal timestamp.

## DNS evidence and failures

A completed run means a validated DNS response or a completed accepted-request
timeout, plus confirmed terminal audit. SERVFAIL, REFUSED, NXDOMAIN, truncation,
referral and NODATA retain their own evidence semantics; they do not become
transport failures or internet-down claims. The selected expectation is preserved.
An uncertain send or incomplete exchange remains incomplete and cannot become a
timeout. A completed timeout requires at least the fixed two-second exchange
window. Classic-UDP response codes are limited to 0–15; matched response timing is
required, including measured zero, and remains below the exchange timeout.

Executor evidence must match the admitted observer, selection and generated
measurement ID, start inside the execution/original-review window and satisfy the
normalized contract. Completed replies/timeouts must finish before original review
expiry. Incomplete cleanup may finish afterward, without extending send authority.
Invalid evidence is omitted from the result and audit.
Valid partial evidence can accompany execution failure or cancellation. A cleanup
failure can retain a valid response without claiming clean run completion.
Returned samples, terminal audit attachments and sender-owned samples are copied
independently. No result is published until terminal audit is confirmed.

Unknown errors and collaborator panics are normalized without retaining private
exception text. Any uncertain audit, including cancellation during a write, locks
the instance and suppresses its result. Ordinary execution failure consumes
consent and starts cooldown but does not imply a permanent audit fault.

## Persistence, privacy and shutdown

Audit rows use the `resolver-run` kind with a unique run/phase ID. They contain the
profile, immutable resolver/query configuration references, observer and normalized
DNS evidence. Version 3 events, written today, carry an optional `automatic`
block on every phase of an automatic run (`RunAutomatic`; see
[ADR 0008](../adr/0008-automatic-network-quality-checks.md)), naming its
authorization and cycle; such a run's `authorized` row's actor is `controller`.
`RunAutomatic` requires a guard, checked after the fresh preflight (a failure
blocks the run before admission) and at every route check in
[the sender](resolver-udp-sender.md#automatic-run-guard).
Version 2 and 3 events also carry an optional `controller`
stamp: the controller's lifetime, monotonic
reading, gap count, paused time and gap threshold described under
[health gaps](controller.md#health-gaps). Each event's wall-clock read is bracketed by two stamps: an `authorized` or `admitted` event carries the one before it and a `finished` event the one after, so a suspend around any event's wall-clock read is counted between the run's first and last stamps. If the two stamps are of different lifetimes or more than 100 ms apart (`runstamp.MaxStampBracket`), the event carries no stamp. It is absent when no stamp source is
installed or the controller refuses one. Version 2 events remain readable and never carry an `automatic` block, and
version 1 events never carry a stamp; the outer row version matches the payload. They contain no selected endpoint, queried name, raw answer/packet,
ticket or arbitrary diagnostic text. Configuration owners must preserve immutable
reference attribution separately; these rows cannot reconstruct deleted
configuration or establish that a reference was never reused. Persistent
configuration ownership is still required before production integration.

SQLite tests verify commit-before-execution, durable reopen, duplicate rejection,
retention assignment and failure at each phase. The adapter uses the existing
audit retention/quota transaction (standard retention for an automatic run) and
adds no observations or coverage samples.
The separate read-only history connection is unchanged. The [resolver history reader](resolver-history.md) now uses it for bounded
native reads; frontend history remains pending.

Close invalidates pending reviews and cancels active work without releasing its
reservation early. Shutdown joins active preflight, execution and terminal audit
before their storage dependencies may be closed. A timed-out shutdown wait does
not detach work or reopen admission. Terminal audit uses a separate one-second
cleanup context after caller cancellation; it never continues sending.
Collaborators must honor bounded contexts; no goroutine is detached to pretend a
hung collaborator stopped. Do not call Shutdown from a collaborator itself.

Synthetic unit/race and real SQLite tests cover replay/concurrency, changed
selection, stale route evidence, original deadlines, clock rollback, malformed
measurements, uncertain sends, panics, cancellation, shutdown joining and storage
failure. They prove no physical DNS traffic, native routing/socket behavior,
production consent UI or resolver reachability. Separate native route and UDP
lab tests provide their own bounded evidence. Immutable persisted configuration and controller lifecycle now accompany this
contract; the native consent integration has its own lab gate. #14 and #29 stay open.

The [native route inspector](resolver-route-inspection.md) now produces fresh
source-bound plan selections on macOS. The [bounded UDP candidate](resolver-udp-sender.md)
now executes through this controller in the isolated lab. The
[native consent adapter](resolver-consent.md) also drives the actual controller
and interactive CLI under separate experimental opt-in.

The [controller owner](resolver-controller.md) now installs this coordinator once
following socket acquisition and drains it before storage shutdown. Internal
preflight resolves durable configuration and enrollment around route collection.
Native settings and preview commands remain separate from execution consent.
