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
attached to the network the user approved. Every run goes through the same
coordinators, limits and audits as an approved one-shot run.

### 1. Network anchor

Interface and prefix matching cannot tell two home networks apart: many reuse
192.168.1.0/24. Automatic checks are therefore bound to the router as macOS
itself identifies it.

macOS records a network signature for each IPv4 attachment,
`IPv4.Router=<address>;IPv4.RouterHardwareAddress=<MAC>`, in the dynamic store
(`State:/Network/Service/<id>/IPv4`, key `NetworkSignature`). The IP
configuration agent learns the router's MAC address when it configures the
interface on that network and recomputes the signature on every new
attachment. The controller reads it passively with the system `scutil`; this
sends no traffic and needs no permission. It is untrusted input and is parsed
strictly.

- **Approval** requires a signature for the enrolled interface (the service
  whose `InterfaceName` and `ConfirmedInterfaceName` match it). The gateway
  target is the signature's router address, which must be a private IPv4
  address in an enrolled prefix and the next hop of the route the checks use.
  The user does not choose a different target for automatic checks.
- The authorization stores a keyed digest of the signature, not the MAC
  address itself.
- **Before every layer**, the scheduler reads the signature again and requires
  the same digest. A missing, changed or unparsable signature stops the cycle
  before any send; nothing is sent to learn or refresh it.
- A replaced router changes the signature, so the authorization no longer
  matches. The user must approve again.
- Networks without an IPv4 router, including IPv6-only networks, cannot use
  automatic checks.

This adds to SEC-023's route revalidation; it does not replace it. Each
coordinator still revalidates scope and route in its own preflight and at its
executor's send boundaries.

### 2. What the user approves

The authorization is created only by a deliberate local action: a
foreground-terminal command with a typed confirmation, or the authenticated
browser flow with its CSRF and same-origin protections and an explicit
approval. Both show a full disclosure first:

- the enrolled network, interface and prefixes, and that the checks run only
  while this router's signature is present;
- the gateway address and the ICMP sample limits;
- if included, the saved resolver selection: its numeric endpoint (which may
  be outside the enrolled prefixes when saved as `exact-endpoint`), the exact
  question, and that the resolver may forward the question upstream;
- if included, the saved HTTPS selection: endpoint, TLS identity and policy,
  the exact request and its limits;
- that each of these is sent **every 15 minutes** until turned off, and that
  actual traffic also includes neighbor resolution, protocol overhead and
  retransmissions; and
- how to turn it off.

Resolver and HTTPS selections must be IPv4, so every layer shares the
gateway's address family. Saved selections are immutable, so what was
disclosed is what runs.

Enrollment, Device Watch, saving a target and one-shot approvals still
authorize nothing on a schedule.

### 3. Persistence and revocation

- The authorization is a controller-owned SQLite row: scope ID, signature
  digest, gateway address, optional resolver and HTTPS selection IDs, profiles,
  interval, creation time and a one-way `revoked_at`. Triggers write its
  `created` and `revoked` audits in the same statement. No authority is
  reconstructed from run history.
- It survives controller restarts and has no fixed lifetime. At most one is
  active.
- It is revoked by the user (browser or command), and automatically when its
  scope or either selection is retired.
- Revocation is serialized with admission. The scheduler re-reads the active
  authorization immediately before each coordinator run while holding its
  lock; a revocation marks the row first, then cancels the scheduler's pending
  ticket and any run in progress, and returns once that run has drained. If
  revocation cannot be confirmed, the scheduler stops sending and reports it.
- A revoked authorization is never revived. Turning checks on again creates a
  new one.

### 4. Running a cycle

- One scheduler goroutine, owned by the controller, runs at most one cycle at
  a time.
- The first cycle is due after the coordinators' startup quiet minute. Later
  cycles are due 15 minutes after the previous cycle started, by monotonic
  time. The last cycle's start is recorded, so a restart or re-enable does not
  shorten the interval. After sleep the next due cycle runs once; missed
  cycles are not caught up.
- Each cycle runs gateway, then resolver, then HTTPS, back to back, and stops
  if the network anchor no longer matches. A cycle lasts at most 30 seconds;
  a layer that would start later is skipped.
- For each layer the scheduler uses the gated accessor the native consent
  sessions use, so a layer whose `--experimental-*` flag is off is skipped and
  reported. The installed service passes all three flags.
- It calls the coordinator's `Prepare` and compares the fresh review with the
  authorization on the stable, controller-derived fields: scope ID, interface
  name and index, enrolled prefixes as each profile uses them, target or
  selection ID, profile, budgets, and for HTTPS the TLS policy, request and
  privacy fields. The source address may change between cycles (for example
  after a DHCP renewal); each run's own preflight still requires it to belong
  to the enrolled prefixes and to stay fixed for that run.
- If they match it calls `Run` with the fresh ticket; otherwise it discards
  its own ticket. It never discards or waits for an interactive user's ticket.
  A busy coordinator or one cooling down after another run is skipped for this
  cycle. There is no retry.
- An audit or clock fault that locks a coordinator pauses the schedule until
  the controller restarts.
- Storage pressure that refuses writes pauses the schedule; it resumes when
  writes succeed again.

### 5. Audits, history and diagnosis

- An automatic run's `authorized` audit is attributed to the controller, with
  the authorization ID and a cycle ID, under a new audit event version for each
  layer. The history readers accept the existing one-shot version and the new
  one, validate the provenance across a run's phases, and treat a run with
  missing or inconsistent phases as incomplete. The native and browser
  projections show which runs were automatic.
- Each cycle writes one summary audit: when it started, which layers ran or
  were skipped, and why.
- The diagnosis reads the latest run per layer through an indexed lookup by
  scope and layer in one read transaction, instead of scanning a bounded
  recent window, so a schedule does not make it `history-incomplete`. It keeps
  phase validation, expiry and tie rejection. The multi-run history view keeps
  its existing limits.
- The diagnosis compares only layers whose latest run completed within 30
  seconds of the newest one. An older run of a skipped layer is reported as not
  measured in this comparison instead of blocking it. One-shot and automatic
  runs both count.
- Automatic run audits and cycle summaries are kept for 30 days, not the
  180-day audit retention: about 96 cycles a day, or roughly 30,000 rows in 30
  days.

### 6. Visibility

The browser and CLI show whether automatic checks are off, on, paused (with
the reason: off this network, a coordinator fault, storage pressure, a layer
disabled) or revoked; the network and targets; the last cycle and what it did;
and the last usable measurement for each layer.

## Security tradeoff

What is relaxed: a person no longer confirms each run. The controller sends a
bounded sample on a schedule.

What limits it:

- **Scope.** Each run stays on the enrolled interface and prefixes (for the
  resolver and HTTPS, on routes through them to their saved endpoints),
  revalidated before and during each send as SEC-023 requires.
- **Another network with the same addresses.** The router signature must
  match before every layer. Someone already on a network could spoof its
  router's MAC address, but that only lets them receive these few requests on
  their own network. A network switch that keeps the interface, source address
  and prefixes within the few seconds of a single run is not detected by the
  signature; the executors' route checks still apply.
- **Fail closed.** Missing or uncertain evidence stops sending, as SEC-034
  requires.
- **Volume.** Per cycle, at most three 40-byte ICMP requests, one DNS question
  and one bounded HTTPS exchange, within the existing per-check limits.
- **Attention.** A one-shot approval was already not proof of an attentive
  person: same-user automation can drive the terminal prompt. The standing
  authorization removes per-run attention, not a stronger guarantee.

The threat model and SEC-023's status are updated with this decision.

## Consequences

- The coordinators gain a second caller. They are unchanged apart from audit
  provenance.
- New storage: the authorization table and its triggers, an index for the
  latest-run lookup, and a retention class for automatic run audits.
- The documents that say the checks have no scheduler or unattended mode
  change to describe this path. One-shot approval remains available.

## Alternatives considered

- **Keep per-run approval.** Too manual to produce comparable history.
- **Faster per-run approval.** A one-click browser approval still needs the
  user present every 15 minutes.
- **Bind to the gateway's ARP cache entry.** The neighbor cache has no
  per-entry age or proxy status and can outlive a move to another network.
- **Bind to the Wi-Fi network name.** Reading the SSID needs Location
  permission on macOS, and a name is easier to copy than a router's signature.
