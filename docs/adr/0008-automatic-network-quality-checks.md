# ADR 0008: Allow one standing approval for recurring network-quality checks

- **Status:** Accepted
- **Date:** 2026-12-02
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #14, #29
- **Requirements:** [SEC-023](../security/security-requirements.md), [SEC-034](../security/security-requirements.md)

## Context

The gateway, resolver and HTTPS checks each run only after a one-shot review
and approval: the user types `check TARGET` in Terminal, or approves a review in
the browser, within 30 seconds. Every run needs the user present.

That is too manual to be useful in practice. The retained diagnosis needs at
least two comparable layers measured close together, and a person will not
type three approvals every 15 minutes. With per-run approval the installed
alpha has the checks available but almost no history to compare.

SEC-023 requires active operations to run only against an explicitly
authorized network scope, revalidated immediately before and during each run,
and cancellable. It does not require a person to approve each run. Per-run
approval was a stricter implementation choice, and the security requirements
say a change that relaxes it must state the tradeoff.

## Decision

Add **automatic checks**: one explicit, revocable approval lets the controller
run a fixed set of checks every 15 minutes on the enrolled network, through the
same coordinators and limits as an approved one-shot run.

### 1. What the user approves

One standing authorization record, created only by a deliberate local action:
the foreground-terminal command or the authenticated browser flow, each with a
full disclosure and an affirmative confirmation, like a one-shot review. It
names exactly:

- the enrolled network scope;
- the gateway target, a private IPv4 address in an enrolled prefix, and the
  gateway's link-layer (MAC) address read from the neighbor cache when the
  user approves;
- one saved resolver selection and one saved HTTPS selection, if the user
  includes them; the checks run with their saved, immutable settings;
- the fixed profiles and traffic limits of each check; and
- the interval, 15 minutes.

Nothing else is implied. Enrollment, Device Watch and saving a target still do
not authorize traffic.

### 2. When an automatic run may send

Each cycle runs the gateway, resolver and HTTPS checks back to back, in that
order, so that they fall inside the diagnosis comparison window. Each check:

- starts only when the controller was started with that check's flag;
- goes through the coordinator's own review and run, with its route and scope
  revalidation, cooldown, budgets, durable audits and executor route checks;
- runs only if the fresh review matches the authorization exactly (scope,
  interface, prefixes, target or selection, profile and limits); and
- for the gateway, also requires the neighbor cache to show the approved MAC
  address for the target on the enrolled interface.

Any mismatch, missing evidence, cooldown, busy coordinator or error skips that
check for this cycle. There is no retry and no catch-up after sleep. An audit
or clock fault that locks a coordinator also stops the schedule until the
controller restarts.

### 3. Revocation

The user can turn automatic checks off at any time, in the browser or with a
command. Turning off cancels a run in progress. Retiring the network scope or
either saved selection revokes the authorization. A revoked authorization is
never revived; turning checks on again creates a new one.

### 4. Audit and visibility

Creating and revoking the authorization are audited. Every automatic run's
`authorized` audit names the authorization instead of a person's approval, so
history and the diagnosis can tell the two apart. The UI shows whether
automatic checks are on, for which network and targets, when the last cycle
ran, and why a check was skipped.

## Security tradeoff

What is relaxed: a person no longer confirms each run. The controller sends a
bounded sample on a schedule.

What limits it:

- **Scope.** Runs stay on the enrolled interface and prefixes, revalidated
  before and during each send, as SEC-023 requires.
- **Another network with the same addresses.** Home networks commonly reuse
  prefixes such as 192.168.1.0/24, which interface and prefix matching alone
  cannot tell apart. The gateway's MAC address binds the authorization to one
  router. A MAC address can be spoofed, but only by someone already on that
  network. When it does not match, or the neighbor cache has no entry, the
  gateway check is skipped and the cycle stops before the resolver and HTTPS
  checks, as SEC-034 requires on uncertain scope.
- **Volume.** At most three 40-byte ICMP requests, one DNS query and one
  bounded HTTPS exchange per 15 minutes, all within the existing per-check
  limits.
- **Attention.** A one-shot approval was already not proof of an attentive
  person: same-user automation can drive the terminal prompt. The standing
  approval removes per-run attention, not a stronger guarantee.

What stays the same: the checks, their limits and the network they may reach.
An HTTPS selection that targets the internet still reaches only its saved
endpoint.

## Consequences

- The coordinators gain a second caller: a controller-owned scheduler, which
  uses only the gated controls the native consent sessions use.
- Audits gain an authorization reference. The event schema version is bumped,
  and history readers accept both kinds of run.
- History and diagnosis reads must not stop comparing after a few hours of
  scheduled runs. They read the latest run per layer directly instead of
  scanning a bounded recent window.
- About 96 cycles a day add roughly 860 audit rows a day, within the storage
  quota and retention.
- The documents that say the checks have no scheduler or unattended mode
  change to describe this path. One-shot approval remains available.

## Alternatives considered

- **Keep per-run approval.** Rejected: too manual to produce comparable
  history.
- **Faster per-run approval.** A one-click browser approval still needs the
  user present every 15 minutes.
- **Bind to the Wi-Fi network name.** On macOS, reading the SSID needs
  Location permission, and a name is easier to copy than a router's MAC
  address.
