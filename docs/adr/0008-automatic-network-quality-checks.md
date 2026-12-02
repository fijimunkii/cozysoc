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

### 1. Network attachment

Interface and prefix matching cannot tell two home networks apart: many reuse
192.168.1.0/24. Automatic checks are therefore bound to the router as macOS
identifies it, and only while that identification is known to be current.

**Signature.** For a DHCP-configured IPv4 service, macOS's IP configuration
agent learns the router's MAC address and publishes a network signature,
`IPv4.Router=<address>;IPv4.RouterHardwareAddress=<MAC>`, in the service's
dynamic-store state (`State:/Network/Service/<id>/IPv4`, key
`NetworkSignature`). The controller reads that state, the service's DHCP state
and the interface's link state with a typed dynamic-store read, or the system
`scutil` with fixed read-only arguments, no shell, and bounded time and
output. All of it is untrusted input: malformed, duplicate or ambiguous values
are rejected.

**Current attachment.** A signature counts only when all of these hold:

- exactly one IPv4 service has the enrolled interface as both its
  `InterfaceName` and `ConfirmedInterfaceName`; none, or more than one, is
  ambiguous;
- the service is configured by DHCP, its interface link is active, and its
  `LeaseStartTime` is later than the kernel's last wake time
  (`kern.waketime`) and than any time the scheduler has seen the link
  inactive. The agent acquires or renews the lease after every wake and link
  change, so a lease from before them may describe a network the Mac has left.
  Static IPv4 configurations cannot use automatic checks; and
- the signature's router is a private IPv4 address in an enrolled prefix.

**Routes.** Each layer's destination must route through the enrolled
interface. The gateway must be on-link. A destination off the enrolled
prefixes must have the signature's router as its next hop, so a VPN or another
route that takes the destination is detected. The route evidence the executors
already check before each send gains the next hop, so a route change during a
run is detected too.

**Approval** requires a current attachment. The gateway target is the
signature's router; automatic checks do not take another target. The
authorization stores a keyed digest of the signature, not the MAC address.

**Before every layer**, the scheduler establishes the current attachment again
and requires the same digest. Anything missing, stale, changed or ambiguous
stops the cycle before any further send; nothing is sent to learn or refresh
the evidence. A replaced router changes the signature, so the user must
approve again. Networks without a DHCP IPv4 router, including IPv6-only
networks, cannot use automatic checks.

This adds to SEC-023's route revalidation; it does not replace it.

### 2. What the user approves

Approval is a two-step, controller-owned exchange, like a one-shot review:

1. The user asks for an automatic-checks review, from a foreground-terminal
   command or from the authenticated browser with its CSRF and same-origin
   protections. The controller establishes the current attachment, prepares
   the plans the cycle would run, and returns a disclosure with a review
   token that expires after 60 seconds.
2. The user confirms by typing the displayed gateway address in Terminal, or
   with an explicit browser approval, which presents the token. The controller
   establishes the attachment and plans again and commits the authorization
   only if their fingerprint equals the reviewed one.

The disclosure shows:

- the enrolled network, interface and prefixes, and that checks run only
  while this router's signature is current;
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
gateway's address family.

The **fingerprint** is a digest of every stable field the user reviewed:
scope ID, interface name and index, enrolled prefixes as each profile uses
them, gateway address, selection IDs and their immutable settings, profiles,
budgets, HTTPS TLS policy, request and privacy fields, and the interval. The
authorization stores it. If anything in it changes, including a default that
a newer build changes, the fresh plans no longer match and the schedule pauses
until the user approves again.

Enrollment, Device Watch, saving a target and one-shot approvals still
authorize nothing on a schedule.

### 3. Persistence and revocation

- The authorization is a controller-owned SQLite row: scope ID, signature
  digest, fingerprint, gateway address, optional resolver and HTTPS selection
  IDs, interval, creation time and a one-way `revoked_at`. Triggers write its
  `created` and `revoked` audits in the same statement. No authority is
  reconstructed from run history. At most one is active.
- It survives controller restarts and has no fixed lifetime.
- The user revokes it in the browser or with a command. Retiring its scope or
  either selection revokes it in the same transaction, by trigger.
- Revocation and admission are serialized. The scheduler re-reads the active
  authorization immediately before each coordinator run while holding its
  lock. A revocation commits first, then cancels the scheduler's ticket and
  any run in progress, and returns once that run has drained.
- A revocation is confirmed only when its row and audit commit. If they do
  not, the command fails and says that automatic checks are still authorized;
  the scheduler stops for the rest of that controller's lifetime, and the
  user is asked to retry. Because every cycle must first commit its start
  record (section 4), a store that cannot write also cannot start a cycle
  after a restart.
- A revoked authorization is never revived. Turning checks on again creates a
  new one.

### 4. Running a cycle

- One scheduler goroutine, owned by the controller, runs at most one cycle at
  a time.
- Timing uses the controller's suspend-aware clock. The first cycle is due
  after the coordinators' startup quiet minute, and each later one 15 minutes
  after the previous cycle's recorded start. After a restart the previous
  start is read from storage; if the wall clock is earlier than it, or the
  elapsed time cannot otherwise be established, the next cycle waits a full
  interval. After sleep the next due cycle runs once; missed cycles are not
  caught up.
- A cycle commits a start record, with its cycle ID, before its first send.
  If that write fails, the cycle does not run.
- A cycle has a 30-second deadline, passed to every read, `Prepare` and `Run`.
  A layer is admitted only if the time left covers that check's operation
  timeout; otherwise it is skipped. Terminal audits may finish after the
  deadline.
- Each cycle runs gateway, then resolver, then HTTPS.
- For each layer the scheduler uses the gated accessor the native consent
  sessions use, so a layer whose `--experimental-*` flag is off is skipped and
  reported. The installed service passes all three flags.
- It calls the coordinator's `Prepare` and checks that the fresh plan's
  fingerprint fields equal the authorization's. The source address may change
  between cycles (for example after a DHCP renewal); each run's own preflight
  still requires it to belong to the enrolled prefixes and to stay fixed for
  that run.
- If they match it calls `Run` with the fresh ticket; otherwise it discards
  its own ticket. It never discards or waits for an interactive user's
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
- The diagnosis finds each layer's latest run, by any retained phase, through
  an indexed lookup by scope and layer in one read transaction, then validates
  that run's phases and rejects ties. It no longer scans a bounded recent
  window, so a schedule does not make it `history-incomplete`. The multi-run
  history view keeps its limits.
- **Automatic comparisons** use only the runs of one cycle, identified by a
  validated authorization and cycle ID. **One-shot comparisons** keep the
  existing rule and do not include automatic runs. A layer the cycle skipped
  is reported as not measured; a layer it attempted without a terminal audit
  is reported as unknown.
- Automatic run audits and cycle records are kept for 30 days, not the
  180-day audit retention: about 96 cycles a day, or roughly 30,000 rows in 30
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

- **Scope.** Each run stays on the enrolled interface and prefixes, and on
  routes through the approved router to its saved endpoints, revalidated
  before and during each send as SEC-023 requires.
- **Another network with the same addresses.** The router signature must be
  current and match before every layer. Someone already on a network could
  spoof its router's MAC address, but that only lets them receive these few
  requests on their own network.
- **Residual.** A change of network that keeps the interface, the source
  address, the prefixes and the route, between the last attachment check and
  a send a few seconds later, is not detected.
- **Fail closed.** Missing, stale or uncertain evidence stops sending, as
  SEC-034 requires.
- **Volume.** Per cycle, at most three 40-byte ICMP requests, one DNS question
  and one bounded HTTPS exchange, within the existing per-check limits.
- **Attention.** A one-shot approval was already not proof of an attentive
  person: same-user automation can drive the terminal prompt. The standing
  authorization removes per-run attention, not a stronger guarantee.

The threat model (TM-029) and SEC-023's status record this decision.

## Consequences

- The coordinators gain a second caller. Apart from audit provenance and the
  next hop in route evidence, they are unchanged.
- New storage: the authorization table and its triggers, cycle records, an
  index for the latest-run lookup, and a retention class for automatic runs.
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
