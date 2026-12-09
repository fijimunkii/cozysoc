# Automatic network-quality checks

Automatic checks run the gateway check, and optionally one saved resolver
check, every 15 minutes under one standing approval instead of a typed
approval per run. The decision, its security tradeoff and its residual risk
are in [ADR 0008](../adr/0008-automatic-network-quality-checks.md). This page
describes how to use them and what the controller does.

They are available on macOS, in a controller that has the checks opted in. The
[stored opt-ins](service.md#check-opt-ins) apply to every controller started on
that state directory, plain `serve` and `cozysoc dev` included; the developer
`service install` definition's flags store them on its first run, and `cozysoc controller checks set
gateway|resolver on|off` changes them. While automatic checks are on, any such
controller runs cycles under the standing approval. HTTPS checks are not part
of automatic cycles yet (ADR 0008 §4).

## Commands

```text
cozysoc automatic-checks status [--state-dir PATH]
cozysoc automatic-checks on [--state-dir PATH] [--resolver SELECTION_ID] [--names]
cozysoc automatic-checks off [--state-dir PATH]
```

- `on` needs a foreground terminal, like the one-shot check. It asks the
  controller for a review, shows exactly what would be sent every 15 minutes,
  including the residual risk, and asks you to type the gateway address. Any
  other input, end of input or the review's 60-second expiry declines. There
  is no `--yes`.
- `--resolver` adds one saved IPv4 resolver selection (see `resolver-save`).
- `--names` adds [router names](router-names.md): up to eight reverse DNS
  questions to the router per cycle, each device about once a day.
- `off` stops automatic checks and revokes the approval. It cancels a run in
  progress and returns once that run has finished.
- `status` reports `off`, `on`, `paused` (with a reason such as `not-attached`
  or `storage-unavailable`) or `stopped`, the approved gateway and resolver,
  and what the last cycle did. It reports the schedule, not network coverage.

The same four operations are native local API methods:
`network-quality.automatic-review`, `-confirm`, `-revoke` and `-status`. They
require the verified OS identity and the session secret, take only exact
fields, and accept no target, budget, interval or attachment evidence from the
caller. Approval needs the single-use token of a review the controller
issued. Failures carry a stable code (`review_expired`, `review_changed`,
`already_on`, `not_on`, `stop_incomplete`, `not_attached`, `inactive`,
`unsupported` or `unavailable`) beside a message.

## In the browser

The **Automatic checks** card reads `GET /api/network-quality/automatic`
when it is shown and again with the page's refresh (once a minute while the
tab is visible, or when the user refreshes the page's evidence). Reading the
status sends no traffic and renews no approval. The route takes no query or body. It returns
the state (`off`, `on`, `paused` or `stopped`), a fixed reason code
(`unavailable`, `not-attached`, `clock-unavailable`, `storage-unavailable` or
`stop-incomplete`), the approved gateway, whether a DNS check is included, and
the last cycle's time and per-layer result (`ran` for a run that completed,
`skipped` for one that did not, `disabled` or `not-included`). It carries no authorization, scope or selection identifier.
The web process validates the controller's answer against these values and
reports the card unavailable for anything else. The last cycle is kept in
memory and reported only for the authorization whose cycle it was, so it is
absent after the controller restarts, or after checks are approved again,
until the next cycle.
It reports the schedule, not network health or coverage.

The card can also turn checks on and off, through three POST routes with the
browser's session, CSRF token and same-origin checks and an exact JSON body:

- `POST /api/network-quality/automatic/review` (`{}`) asks the controller for
  a review of the gateway check, with [router names](router-names.md) if the
  device-names setting is on. With `{"router_names": true|false}` it asks for a
  review that includes [router names](router-names.md) or not; while an
  approval is active, the web process reads the status itself and asks for a
  review that replaces it and keeps its DNS check. It accepts only a review
  that matches what it asked for. The web process keeps the controller's token and
  returns a random review ID with the gateway, interface, prefixes, interval
  and expiry, from which the card writes the disclosure, including the
  residual risk. It accepts only a review the controller could have issued
  (a private gateway inside the prefixes, the 15-minute interval, an expiry
  within 60 seconds) and holds one pending review at a time.
- `POST /api/network-quality/automatic/confirm`
  (`{"review_id": …, "approve": true|false}`) consumes the review before any
  controller call. Declining sends nothing; approving presents the token and
  returns the new status.
- `POST /api/network-quality/automatic/off` (`{}`) turns checks off and
  returns the new status.

Controller failures become fixed codes. When an approval or turning off may
or may not have taken effect, the answer is `status_unknown`: the card
withdraws the status it showed, offers no action from it, and reads the status
again by itself. It does the same when the controller contradicts the status
shown (`already_on`, `not_on`), after `stop_incomplete`, and after an approval
answered without a status. A DNS check can be added only with
`cozysoc automatic-checks on --resolver`.

## What the controller checks

At approval, the controller reads the network attachment
([attachment evidence](attachment-evidence.md)): the enrolled interface's
single IPv4 service, the router's address and MAC address as macOS's network
signature and the kernel's neighbor entry report them. The gateway target is
that router. The authorization stores a keyed digest of the attachment and a
fingerprint of every reviewed field (scope, interface, prefixes, target,
resolver settings, profiles, limits and interval). Approving commits only if
the attachment and fingerprint are still the reviewed ones and nothing was
stopped or retired since the review.

Every 15 minutes, by the suspend-aware clock:

1. The controller re-establishes the attachment. If this Mac is not on the
   approved network, nothing is sent and the status is `paused`.
2. It commits a cycle start record before anything is sent.
3. It prepares the gateway check through the same gated coordinator a
   one-shot check uses, checks the fresh plan against the fingerprint, and
   runs it with the authorization and cycle recorded on every audit. The
   check must be opted in for this run, by its stored opt-in or its serve
   flag; otherwise the layer is reported `disabled`.
4. If the gateway check completed, it does the same for the resolver check.
5. If the approval includes router names and the gateway check completed, it
   asks the router for the names of up to eight devices
   ([router names](router-names.md)). Replacing an approval to add or remove
   them keeps the schedule: the next cycle is due when it already was.
6. It records which layers ran or were skipped, and why.

Before every datagram, and once more before a result counts, each run checks
the cycle's 30-second deadline, the attachment digest, and its route: the
gateway must be on-link, and a resolver must be on-link or reached through
the approved router, on both the unscoped and the interface-scoped route.
A failure ends the run with no usable result. There is no retry; a cycle due
during sleep runs once after wake.

Turning checks off, or retiring the network or the resolver selection, stops
admission and cancels a run in progress before anything is written. During a
retirement, no layer or cycle is admitted until the retiring write is done; if
it fails, checks resume at the next due cycle. If the
revocation cannot be saved, a stop marker in the state directory keeps checks
stopped across restarts until `off` succeeds.

## Diagnosis

When the approval includes a DNS check, the quality diagnosis compares the
latest cycle's gateway and DNS runs as a unit; otherwise it compares one-shot
runs and leaves automatic runs out. See
[retained quality diagnosis](retained-quality-diagnosis.md#comparison-basis).

## Storage and audits

Authorizations and cycle records are described in
[storage](storage.md#automatic-check-authorizations). Automatic runs write the
same three audits as one-shot runs, with an `automatic` block naming the
authorization and cycle, and the controller as the approving actor. They and
the cycle records are kept for the standard 30 days rather than the 180-day
audit retention (about 96 cycles a day); automatic runs saved before this
change keep the audit retention; see
[gateway run control](gateway-run-control.md) and
[resolver run control](resolver-run-control.md). The native history commands
show that block on each automatic run, and the browser history marks the run
`automatic` without its identifiers.

## Not yet covered

- The browser cannot add a DNS check to an approval; it only keeps one when
  it replaces an approval to add or remove router names.
- One-shot comparisons still find each layer's latest one-shot run in the
  bounded 24-hour list, not through an index (ADR 0008 §5). With automatic
  checks on, a one-shot run older than the newest 20 runs of its layer is not
  found, and that layer is reported incomplete.

## Evidence

One manual run on a macOS 27 MacBook Air (2026-12-02), not certification:
the Developer ID-signed `Cozy SOC.app` installed as the user's launchd
service, with Wi-Fi enrolled. `automatic-checks on` showed the review from
the installed controller, which identified the router through the attachment
reader, and approval by typing the gateway turned checks on. The first cycle
ran about a minute later with no further prompt: a Local Network permission
granted earlier to the same bundle identifier still applied to the rebuilt,
re-signed app. The gateway run completed with three replies, and history
retained it with the audit schema that records automatic provenance. The next
day, `automatic-checks off` against that installed controller returned `off`,
and `status` then reported `off`. Later that day, approving again with a DNS
check against the router (`A example.com.` to the router on port 53) showed the
resolver line and its upstream-forwarding note in the review; the first cycle
ran both layers, both completed, and the quality diagnosis compared that cycle
as a unit ("selected checks matched"). This says nothing about other Macs,
network types, sleep and wake, or a network that reuses the router's address.
