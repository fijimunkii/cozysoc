# ADR 0008: Allow one standing approval for recurring network-quality checks

- **Status:** Accepted
- **Date:** 2026-12-02
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #14, #29
- **Requirements:** [SEC-023](../security/security-requirements.md), [SEC-034](../security/security-requirements.md)

## Context

The gateway, resolver and HTTPS checks each run only after a one-shot review
and approval. In Terminal the user types `check` followed by the gateway
address or the saved selection ID; in the browser they approve the displayed
review. A review lasts at most 30 seconds from its route evidence, so the user
often has less time once the prompt appears. Every run needs the user present.

That is too manual to be useful. The retained diagnosis compares at least two
layers measured within 30 seconds of each other, and nobody will approve three
checks every 15 minutes. The installed alpha has the checks enabled, but almost
no comparable history.

SEC-023 requires active operations to run only against an explicitly
authorized `NetworkScope`, with route, interface, VPN and address changes
revalidated immediately before or during the operation, and cancellation
possible. It does not require a person to approve each run. Per-run approval
was a stricter implementation choice; the security requirements' change
control asks for the tradeoff to be stated when it is relaxed.

## Decision

Add **automatic checks**: one explicit, revocable standing authorization lets
the controller run a fixed set of checks every 15 minutes while the Mac is
attached to the network the user approved. The first version runs the gateway
check and, if the user includes one, a saved resolver check; HTTPS is deferred
(section 4). Every run goes through the same
coordinators, limits and audits as an approved one-shot run.

### 1. Network attachment (best effort)

Interface and prefix matching cannot tell two home networks apart: many reuse
192.168.1.0/24. Automatic checks are therefore bound to the router as macOS
reports it. This is a **best-effort match, not proof**: an unprivileged
process on macOS has no passive evidence that is both current and specific to
the router (see [Residual risk](#residual-risk) and
[Future work](#future-work)). The maintainers accepted this limitation for
automatic checks.

**Evidence read.** All of it is read passively and treated as untrusted input:
malformed, duplicate or ambiguous values are rejected. Nothing is sent to
learn or refresh it.

- The network signature that macOS's IP configuration agent publishes for an
  IPv4 service, `IPv4.Router=<address>;IPv4.RouterHardwareAddress=<MAC>`
  (`State:/Network/Service/<id>/IPv4`, key `NetworkSignature`), with the
  service's interface names and the interface's link state. It is read with a
  typed dynamic-store read, or the system `scutil` with fixed read-only
  arguments, no shell, and bounded time and output.
- The kernel's link-layer entry for the router on the enrolled interface, read
  with a routing-socket `RTM_GET` as route inspection already does.

**Match.** The attachment matches only when:

- exactly one IPv4 service has the enrolled interface as both its
  `InterfaceName` and `ConfirmedInterfaceName`; none means the Mac is not
  attached, and more than one is ambiguous;
- the interface link is active;
- the signature's router is a private IPv4 address in an enrolled prefix, and
  the keyed digest of the signature equals the authorization's; and
- the kernel's link-layer entry for that router exists and has the same MAC
  address as the signature.

**Routes.** Each layer's plan carries a route requirement: the gateway must be
on-link; another destination inside the enrolled prefixes must be on-link or
have the approved router as its next hop; a destination outside them must
have the approved router as its next hop. A VPN or another route that takes
the destination fails it. Both the unscoped route and the route for the
interface-bound socket are checked.

**Where it is checked.** The attachment match and the route requirement are
checked by the scheduler before each layer, by the coordinator's preflight in
`Prepare`, again by the fresh preflight in `Run`, and at every send boundary
the executors already guard: before each ICMP or DNS datagram is sent. A failure at a send boundary cancels the run, closes
its transport and marks its sample incomplete. An automatic run also checks
the attachment match, the route requirement and the cycle deadline once more
after its last receive and before it records any result as usable, including
a timeout, so a measurement is never attributed to the enrolled network after
the match was lost. The kernel can still send between the last check and a
socket operation (see [Residual risk](#residual-risk)).

**Approval** requires a match. The gateway target is the signature's router;
automatic checks do not take another target. The authorization stores a keyed
digest of the signature, not the MAC address. A replaced router changes the
signature, so the user must approve again. Networks without an IPv4 router,
including IPv6-only networks, cannot use automatic checks.

This adds to SEC-023's route revalidation; it does not replace it.

### 2. What the user approves

Approval is a two-step, controller-owned exchange, like a one-shot review:

1. The user asks for an automatic-checks review, from a foreground-terminal
   command or from the authenticated browser with its CSRF and same-origin
   protections. The controller establishes the current attachment, prepares
   the plans the cycle would run, and returns a disclosure with a review
   token that expires after 60 seconds. The token is bound, on the controller
   side, to the reviewed fingerprint and signature digest.
2. The user confirms by typing the displayed gateway address in Terminal, or
   with an explicit browser approval, which presents the token. The controller
   establishes the attachment and plans again and commits the authorization
   only if both the fingerprint and the signature digest equal the reviewed
   ones, in the same transaction that checks every referenced scope and
   selection is still active. A token is consumed atomically when it is
   presented, whatever the outcome. Committing an authorization, stopping or
   revoking one, and retiring a scope or selection are serialized under one
   controller lock, and each stop or retirement advances a stop counter that
   every review records. A confirmation whose review was created before the
   latest stop is rejected, even if its token was consumed first.

The disclosure shows:

- the enrolled network, interface and prefixes, and that checks run only
  while macOS reports this router's address and MAC address, which is a
  best-effort match (the disclosure states the residual risk in plain
  words);
- the gateway address and the ICMP sample limits;
- if included, the saved resolver selection: its numeric endpoint (which may
  be outside the enrolled prefixes when saved as `exact-endpoint`), the exact
  question, and that the resolver may forward the question upstream;
- that each of these is sent **every 15 minutes** until turned off, and that
  actual traffic also includes neighbor resolution, protocol overhead and
  retransmissions; and
- how to turn it off.

A resolver selection must be IPv4, so every layer shares the
gateway's address family.

The **fingerprint** is a digest of every stable field the user reviewed:
scope ID, interface name and index, enrolled prefixes as each profile uses
them, gateway address, selection IDs and their immutable settings, profiles,
budgets and the interval. The
authorization stores it. If anything in it changes, including a default that
a newer build changes, the fresh plans no longer match and the schedule pauses
until the user approves again.

Enrollment, Device Watch, saving a target and one-shot approvals still
authorize nothing on a schedule.

### 3. Persistence and revocation

- The authorization is a controller-owned SQLite row: scope ID, signature
  digest, fingerprint, gateway address, an optional resolver selection ID,
  interval, creation time and a one-way `revoked_at`. Triggers write its
  `created` and `revoked` audits in the same statement. No authority is
  reconstructed from run history. At most one is active.
- It survives controller restarts and has no fixed lifetime.
- The user revokes it in the browser or with a command. Retiring its scope or
  its resolver selection revokes it in the same transaction, by trigger.
- Stopping comes before persistence. A revocation, or a scope or selection
  retirement that revokes, first sets the scheduler's stop state under its
  admission lock so that no further layer is admitted, invalidates
  outstanding review tokens, and cancels any automatic run in progress. Only
  then does it write to the database. It reports success once the revocation
  has committed and the cancelled run has drained.
- The scheduler re-reads the active authorization immediately before each
  coordinator run while holding the admission lock.
- Before the database write, the controller writes a durable stop marker,
  naming the authorization, in its state directory. The scheduler never starts
  a cycle for that authorization while the marker exists, including after a
  restart. The marker is removed once the revocation commits; at startup a
  marker whose authorization is already revoked, or no longer exists, is
  removed, so a crash between the two never blocks a later authorization.
- If the database write fails, the command says that automatic checks are
  stopped but not yet revoked and asks the user to retry. If even the marker
  cannot be written, the command fails and says that checks are stopped only
  until the controller restarts.
- A revoked authorization is never revived. Turning checks on again creates a
  new one.

### 4. Running a cycle

- One scheduler goroutine, owned by the controller, runs at most one cycle at
  a time.
- Timing uses the controller's suspend-aware clock. The first cycle is due
  after the coordinators' startup quiet minute, and each later one 15 minutes
  after the previous cycle's recorded start. Each start record carries the
  boot session and a suspend-aware uptime reading. After a restart in the same
  boot session the elapsed time is computed from those; otherwise, or when it
  cannot be established, the next cycle waits a full interval. Wall-clock time
  is never used for spacing. After sleep the next due cycle runs once; missed
  cycles are not caught up.
- A cycle commits a start record, with its cycle ID, before its first send.
  If that write fails, the cycle does not run.
- A cycle has a 30-second deadline on the suspend-aware clock, passed to every
  read, `Prepare` and `Run`, and checked at every send boundary as well,
  because ordinary timers stop during sleep. A layer is admitted only if the
  time left covers that check's operation timeout; otherwise it is skipped.
  Terminal audits may finish after the deadline.
- Each cycle runs the gateway check, then the resolver check if the
  authorization includes a resolver selection.
- **HTTPS is not part of automatic cycles yet.** The HTTPS check verifies
  certificates with the macOS platform verifier, whose SSL policy may fetch
  missing intermediate certificates through the system, outside the check's
  socket, route guards and byte budget. That is acceptable for a one-shot run
  the user watches, not for one every 15 minutes. Verifying offline, for
  example with Go's verifier against the system root bundle, changes which
  certificates are trusted: it ignores Keychain trust settings, so it could
  reject an endpoint the Mac trusts or accept one it distrusts, and the macOS
  lab's fixture is trusted through Keychain. Adding HTTPS needs its own
  decision: a distinct, disclosed verification policy that is part of the
  fingerprint, and an updated lab test.
- For each layer the scheduler uses the gated accessor the native consent
  sessions use, so a layer whose `--experimental-*` flag is off is skipped and
  reported. The installed service passes all three flags.
- It calls the coordinator's `Prepare` and checks that the fresh plan's
  fingerprint fields equal the authorization's. The source address may change
  between cycles (for example after a DHCP renewal); each run's own preflight
  still requires it to belong to the enrolled prefixes and to stay fixed for
  that run.
- If they match it calls `Run` with the fresh ticket. On every other path
  after `Prepare` (a mismatch, cancellation, the deadline, a stop) it releases
  its own reservation at once with the coordinator's ticket-specific
  `Discard`. It never discards or waits for an interactive user's
  ticket. A coordinator that is busy, or cooling down after another run, is
  skipped for this cycle. A pending browser preview holds no coordinator
  ticket, so the browser's approval can still find the coordinator busy. There
  is no retry.
- Storage pressure detected before admission skips the cycle; cycles resume
  when writes succeed. An audit failure during a run locks that coordinator,
  as it does for one-shot runs, until the controller restarts. An audit or
  clock fault that locks a coordinator pauses the schedule until then.

### 5. Audits, history and diagnosis

- An automatic run's `authorized` audit is attributed to the controller and
  carries the authorization ID and the cycle ID, under a new audit event
  version for each layer. The history readers accept all supported one-shot
  versions and the new one, require the same provenance on every phase of a
  run, and treat a run with missing or inconsistent phases as incomplete. The
  native and browser projections show which runs were automatic.
- Each cycle's start record is completed by a summary of which layers ran or
  were skipped, and why.
- **Automatic comparisons** start from the latest committed cycle start
  record for the enrolled scope and the active authorization, found through an
  index, and read that cycle's runs (by validated
  authorization and cycle ID) and its summary in the same read transaction. A
  cycle without a summary, for example after a crash, is unfinished: its
  missing layers are unknown, not replaced by an earlier cycle's. A layer the
  cycle skipped is reported as not measured; a layer it attempted without a
  terminal audit is unknown.
- **One-shot comparisons** keep the existing rule over one-shot runs only:
  automatic runs are filtered out before each layer's latest run is chosen,
  through an indexed lookup by scope and layer (by any retained phase, with
  phase validation and tie rejection) instead of a bounded recent window. The
  multi-run history view keeps its limits.
- Automatic run audits and cycle records are kept for 30 days, not the
  180-day audit retention: about 96 cycles a day, or roughly 20,000 rows in 30
  days.

### 6. Visibility

The browser and CLI show whether automatic checks are off, on, paused (with
the reason: not attached to the approved network, evidence not current,
re-approval needed, a coordinator fault, storage pressure, a layer disabled)
or revoked; the network and targets; the last cycle and what it did; and the
last usable measurement for each layer.

## Security tradeoff

What is relaxed: a person no longer confirms each run. The controller sends a
bounded sample on a schedule.

What limits it:

- **Scope.** Each run leaves through the enrolled interface, to the router, to
  on-link destinations in the enrolled prefixes, or through the approved
  router to a saved endpoint, which may be outside the enrolled prefixes when
  the user saved it as an exact endpoint. This is revalidated before and
  during each send, as SEC-023 requires.
- **Another network with the same addresses.** The router's address and MAC,
  as both macOS's signature and the kernel's neighbor entry report them, must
  match before every layer and at every send. Someone already on a network
  could spoof its router's MAC address, but that only lets them receive these
  few requests on their own network.
- **Fail closed.** Missing, changed or ambiguous evidence stops sending, as
  SEC-034 requires.
- **Volume.** Per cycle, at most three 40-byte ICMP echo requests and one DNS
  question, within the existing per-check limits. These count application
  requests; the kernel also sends ARP, and the resolver may forward the
  question upstream.
- **Attention.** A one-shot approval was already not proof of an attentive
  person: same-user automation can drive the terminal prompt. The standing
  authorization removes per-run attention, not a stronger guarantee.

### Residual risk

The match is best effort. macOS can keep reporting the previous router's MAC
address after the Mac joins another network that reuses the router's address:
the IP configuration agent keeps the cached MAC when the router address is
unchanged, and a neighbor entry can be refreshed by traffic that does not come
from the router. Nothing in this design bounds how long such a false match
lasts. While it lasts, **every cycle, every 15 minutes, for as long as the
authorization is active,** can send to the other network: three ICMP echo
requests to its router and one DNS question to the saved resolver, which that
network may forward upstream, plus the kernel's own ARP. If HTTPS is added
later, the same applies to a TLS handshake, which reveals the server name even
if no request follows, one HTTPS request, and TCP control segments and
retransmissions.
Those runs' results are recorded as measurements of the enrolled network.

The kernel can also send between the last check and a socket operation, and
can release queued packets after a route changes.

The maintainers accepted this risk. It is listed in the threat model (TM-029)
and in SEC-023's status, and the approval disclosure states it.

## Future work

A stronger freshness check would send an ARP request to the router and
compare the MAC address in its reply before every cycle. That gives fresh
evidence of the MAC address claimed at that moment, though ARP itself does not
authenticate the responder. On macOS it needs raw link-layer access (BPF),
which only root has, so it would need a privileged helper with its own narrow,
audited interface. That is out of scope for the alpha. If a privileged helper
is added for another reason, revisit this ADR and make the probe a
precondition for automatic checks.

## Consequences

- The coordinators gain a second caller. They also gain audit provenance, a
  route requirement checked in both preflights and at every send, a
  suspend-aware send deadline, and a final check before an automatic result
  is recorded as usable.
- New storage: the authorization table and its triggers, cycle records, an
  index for the latest-run lookup, and a retention class for automatic runs
  (implemented with the existing 30-day `standard` class).
- The documents that say the checks have no scheduler or unattended mode
  change to describe this path. One-shot approval remains available.

## Alternatives considered

- **Keep per-run approval.** Too manual to produce comparable history.
- **Faster per-run approval.** A one-click browser approval still needs the
  user present every 15 minutes.
- **Date the evidence.** Use the DHCP lease start or the neighbor entry's
  expiry as proof that the router was seen recently. Neither is specific to
  the router, and the expiry is reported in wall-clock time.
- **Bind to the Wi-Fi network name.** Reading the SSID needs Location
  permission on macOS, and a name is easier to copy than a router's signature.
