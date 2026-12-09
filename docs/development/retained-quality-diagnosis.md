# Retained network-quality diagnosis

Related issues: #14 and #29. The controller now supplies retained local audit
records to the [corroboration assessor](quality-corroboration.md) through:

```sh
cozysoc network-quality-diagnosis [--state-dir PATH]
```

The authenticated native method is `network-quality.diagnosis`. It accepts no
parameters, including scope, run, time, target, policy or approval overrides. The
CLI may run without a foreground terminal and its escaped JSON may be redirected.
The controller requires verified OS peer identity, the session secret and the API
version. Errors never repeat raw audit/database diagnostics. The browser also shows
a historical comparison through the typed browser route described below.

## One bounded historical read

The controller selects the sole active enrolled LAN from storage. It reads
gateway, resolver and HTTPS histories in one SQLite snapshot on the existing separate
`mode=ro` history pool, with a one-second total deadline including connection
queueing. The pinned writer and schema are unchanged. Each layer retains its
24-hour list window, 20-run bound, 256 indexed audit-row scan and up to three exact
phase lookups per candidate. The combined worst-case bounds are three times these
individual limits, not an unbounded audit search. All three reads see the same active
scope and retention cutoff. Enrollment is rechecked before publication.

`ReadQualityHistoryWithHTTPS` supplies this shared snapshot. Each layer retains
its own completeness flags; any corrupt included history rejects the entire read.
Empty HTTPS history remains explicit. The older two-layer storage method remains
available, but diagnosis now uses the three-layer method. The native diagnosis
schema is version 4: version 3 added the controller continuity conclusions and
`controller_gap` described below, and version 4 adds the comparison `basis`
and `cycle`. The browser projection validates that version before publishing
its minimized shape. Older diagnosis responses fail closed.

## Comparison basis

A diagnosis compares either one-shot runs or one automatic cycle
([automatic checks](automatic-checks.md), ADR 0008 §5); `basis` says which.

- **`automatic-cycle`** is used when automatic checks are on with a DNS check
  included and their latest cycle started in the 24-hour window. In a separate
  read-only snapshot, the controller reads the active authorization, its
  latest cycle by commit order, and the gateway and resolver runs whose every
  phase names that authorization and cycle, from at most 64 audit rows per
  layer in the two minutes after the cycle started. Those runs, and only those,
  are compared; HTTPS is not part of automatic cycles. `cycle` gives the
  cycle's ID, start, and what its summary recorded for each layer (`ran`,
  `skipped` or `disabled`). A cycle without a summary is unfinished: both
  layers are `unknown`, and a missing run is never replaced by an earlier
  cycle's or a one-shot run. More than one run of a layer in a cycle fails the
  read. While automatic checks are paused (for example, the Mac is off the
  approved network), no new cycle is recorded, so the last cycle stays the
  basis for up to 24 hours and newer one-shot runs are not compared; the card
  shows the cycle's start time. A run whose final audit was written more than
  two minutes after its cycle started, for example across sleep, is read as
  missing its final record.
- **`one-shot`** is used otherwise, including for gateway-only automatic
  checks, which have nothing to compare with. Automatic runs are removed
  before each layer's latest run is chosen. Because each layer's list is
  newest first, a layer's latest one-shot run is known whenever one is listed,
  even if the list was cut short, so that layer's truncation flags are
  cleared; a cut-short layer with no one-shot run listed stays incomplete.

The newest retained run in each layer is selected by its last audit timestamp.
Tied latest runs are rejected as ambiguous. The adapter does not search for a
convenient older success or aggregate every saved target into a network verdict.
Any remaining run/scan truncation suppresses comparison and remains explicit. At least two
layers must be available. A newer missing terminal, execution-only
record, incomplete sample or stale sample in any selected layer keeps comparison
unknown while exposing the selected run references and execution
outcomes. Matched DNS and HTTPS responses retained after failed cleanup remain evidence.
Retired resolver or HTTPS configuration does not change its original expectation.
The adapter selects all available latest layers before testing comparability; it
does not choose a convenient two-layer subset around incompatible or stale HTTPS
evidence. An entirely absent layer can still leave a comparable pair.

## Original observation context

The result is always `retained-comparison`. `read_at` and `since` describe the
history read. `assessment_at` is the latest selected audit timestamp, independent
of read time. The adapter assesses original samples at that historical anchor with
a fixed 30-second freshness and completion-skew policy. Re-reading does not make
samples current or repeat a check. Supporting run references and the original
combined evidence interval are returned only when a comparison is available.

The gateway profile supplies IPv4 evidence. Every selected run must match scope,
interface name/index and transport family, independently of a DNS question's A or
AAAA type. DNS/HTTPS pairs can compare over IPv6 when no gateway run is selected.
A selected IPv4 gateway and IPv6 resolver or HTTPS run produce context mismatch;
an older same-family success cannot replace the latest run.

Only complete ICMP samples become request/reply counts. DNS response, error,
timeout, transport failure and expected negative-reply semantics remain intact.
HTTPS retains its method, expected and actual HTTP status, expectation match,
connection/TLS/request stage, request state, original timing and retained phase
flags. HTTP 503 is still a response and may match an explicitly recorded 503
expectation. A TLS failure is distinct from HTTP rejection or a protocol failure.
A response surviving failed cleanup remains evidence, with the failed execution
outcome visible alongside it. Missing or incomplete exchanges remain unknown.

No source address, resolver or HTTPS endpoint, TLS identity, request path, query
name, raw answer or approval material is exposed by diagnosis. Opaque references
identify original immutable configurations. Individual history commands remain
available for more detailed retained evidence; references never restore consent.

The locally owned audit store supplies a stable local-controller observation-device
reference to the assessor; no client may supply another device reference. The
fixed gateway audit sensor reference describes this adapter's source, not a new
hardware measurement. Historical interface fields do not prove an unchanged route
or network. Controller stamps, below, show controller pauses and restarts between
the selected runs only; run audits are not a binding-change timeline, and the
adapter cannot invent missing gaps. It does not add current
local-link observations or infer route continuity from
the historical samples. HTTPS contributes only its recorded endpoint/request
evidence, without resolving DNS, following redirects or reading response bodies.

## Controller continuity

A check is comparable with another only if the controller recorded no pause between them:
a host sleep or a stalled controller during the checks leaves time in which nothing
was observed, and that missing time must not read as ICMP loss, a DNS failure or a
match. The gateway, resolver and HTTPS run audits written today carry the writing
controller's stamp on each phase, unless the controller refused one or the two
stamps around the phase's wall-clock read were more than 100 ms apart or of
different lifetimes (see
[health gaps](controller.md#health-gaps)):
its random lifetime, its suspend-aware monotonic reading, the number of health
gaps it had recorded, the time inside them and its gap threshold. A lifetime is one
unbroken run of the monotonic clock: it is new with every process and again
whenever the controller sees that clock go backwards or stand still, and counts
start from zero in each new lifetime. A stamp is a health tick, so
no gap is open at a stamp, and between two stamps of one lifetime the gaps are
exactly the difference of their counts, each longer than the threshold.

After the selection, history-completeness and observation-context preconditions
above pass, and before any comparison, every selected run has a terminal record
and a recorded sample. The diagnosis then checks, in order:

1. Every selected run needs admission and terminal stamps. Legacy audits (gateway
   version 2 or earlier, resolver and HTTPS version 1) and phases whose stamp the
   controller refused have none. Without them the result is
   `controller-continuity-unknown`: these saved checks cannot show whether the
   controller recorded a gap in its health checks, restarted or had its clock reset between them, and the next step is to run the
   checks again. Authorization stamps are optional.
2. If the stamps of the selected runs do not all share one lifetime, the controller
   restarted, or its monotonic clock was reset or stopped, between the checks, and
   they were not observed in one continuous controller run. This includes a run
   whose own phases span two lifetimes, which its history keeps readable: `controller-observation-gap` with
   `controller_gap.kind` `restarted`.
3. All stamps of the selected runs, ordered by monotonic reading, must agree as one
   controller timeline. The span runs from `first`, the earliest stamp of any
   phase, normally an authorization, to `last`, the latest, a terminal stamp. Contradicting stamps (counts that go back,
   paused time longer than elapsed time, gaps that could not each be longer than
   the threshold, different thresholds, or two readings of one instant with
   different counts) make the history corrupt, and the read fails without a partial
   result. If the controller recorded any gap between `first` and `last`, the checks
   are not comparable, and the missing time is not network loss. The record does
   not say why: the computer may have slept, or the controller was held up or
   could not read its clock (`kind` `paused` names the record, not a cause):
   `controller-observation-gap` with `kind` `paused`, `gap_count` gaps and
   `paused_ms`, the time inside them rounded up to whole milliseconds. The run
   controls read each event's wall time between two stamps and keep the one
   before the read for an `authorized` or `admitted` event and the one after for a
   `finished` event, so a suspend just outside an event's bracket closes at a
   stamp inside the span and is reported here as a pause, not later as a clock
   change. If the two stamps are of different lifetimes or more than 100 ms apart
   (`runstamp.MaxStampBracket`), the controller stalled or was suspended around
   the read, and the event is saved without a stamp; a selected run whose
   admission or terminal record lacks one makes the result
   `controller-continuity-unknown`.
4. Otherwise the controller recorded no gap between the checks, so the wall clock and its own clock
   should have advanced together. For every pair of stamped events of the
   selected runs, `authorized`, `admitted` and `finished`, within one run and
   across runs, the difference of their wall-clock event times is compared with
   the difference of their stamps' monotonic readings. If any pair disagrees by
   more than one second, the result is `controller-clock-changed`: the saved times
   disagree with the controller's own clock, because the computer's clock was
   changed or the controller stalled while saving them, so the checks are not
   compared. This catches a wall clock set back or forward, which the wall-clock
   policy cannot see, including a forward step inside one run: the run controls
   lock on a rollback they see and block an overlong run, but a forward step that
   leaves the run within its limit shifts all of its later records alike, so only
   comparing its own phases reveals it. Exactly one second of disagreement is
   still compared. A slow run, such as an HTTPS timeout, is not a clock change.
   The check is bounded by the delay between an event's stamp and its wall-clock
   read, which the bracket keeps to at most 100 ms: a longer stall there,
   including several suspends shorter than the gap threshold, leaves the event
   unstamped instead. Two events can each be off by up to the bracket in
   opposite directions, so a wall-clock change of up to about the tolerance plus
   twice the bracket, about 1.2 seconds, can go unnoticed; larger changes are
   caught. A wall-clock change that is undone within a single check, between
   the stamped events around it, is not seen by this check at all. In checks
   saved by this version, a step forward does not lengthen a DNS or HTTPS
   response time beyond its monotonic duration, which is timed on Go's
   monotonic clock (see [the resolver sender](resolver-udp-sender.md) and
   [HTTPS TCP](https-native-tcp.md)); a step back can shorten it by up to the
   step, as wall-clock timing did. Checks saved by earlier versions timed
   responses on the wall clock, and their history keeps those times.
5. Otherwise the comparison proceeds, and its limitations add that the controller
   recorded no pause, restart or clock reset between the earliest and latest
   stamped records of the compared checks. Pauses are recorded when more than six seconds
   pass between the controller's health ticks, so a shorter interruption may not
   be, and this says nothing about time outside the checks.

All three continuity conclusions keep `unknown` confidence, an empty `compared`
list, no evidence interval and the populated `selected` runs, as the other unknown
conclusions do. `controller_gap` is present exactly when the conclusion is
`controller-observation-gap`. Kind `paused` has `gap_count` ≥ 1 and `paused_ms`
≥ 1; kind `restarted` has neither, and an explicit zero or null count is
rejected rather than read as absent, by the native decoder and the browser alike.
An explicit null `controller_gap` is read as absent by both, and a field repeated
inside it takes its last value in both, as `JSON.parse` does; the final values are
then validated. The browser also cannot tell a fractional count token such as
`1.0000000000000001` from the integer it rounds to, which the native decoder
rejects; the Go projection only writes integers, so this does not arise from the
controller.
The counts describe the controller, never the network.

What a stamp proves is narrow. Two stamps of one lifetime with equal counts show
that the controller ran without a recorded gap from one to the other. They say
nothing about time before the earliest stamp or after the latest terminal
record, about a controller that is not running, or about the network. Stamps are
not cryptographic: a same-user database editor could write consistent false ones.
A gap is recorded when more than six seconds pass on the controller's monotonic
clock between its health ticks, so a shorter interruption may not be.

Conclusions keep unknown/limited confidence, evidence and safe next steps. They do
not establish internet availability, a captive portal, an ISP/root-cause diagnosis,
security or monitoring coverage. A DNS error reply is a response, and the selected
ICMP target's gateway role remains unverified. New measurements still require
separate experimental startup opt-in and deliberate one-shot review and approval
through the native command or authenticated local browser.

## Read-only browser presentation

The **What earlier checks suggest** card reads
`GET /api/network-quality/diagnosis` using the authenticated local browser session,
when it is shown and again with the page's refresh (once a minute while the tab
is visible, or when the user refreshes the page's evidence). The read sends no
traffic and renews no approval.
The route accepts no query or body, uses a bounded controller request and returns
`Cache-Control: no-store`. The card has no timer of its own, does not read on focus, and
cancels reads on timeout or departure. Demo mode never requests live diagnosis.

The minimized projection carries its own `schema_version`, 4, and the browser refuses
a projection without it: one from an older web process never checked controller
continuity or said which runs it compared, so its comparisons must not be shown
as if it had. It carries the `basis`, and for an automatic cycle its start and
per-layer record but not its ID; the card says which runs were compared. It includes original timestamps, selected run references,
interface context, execution outcomes, DNS and HTTPS expectations, comparison references
and unknown/limited confidence. It excludes scope identifiers, native prose,
private destinations/query names and approval material. Go and TypeScript validate
the bounded shape, original-time policy, context, evidence references and confidence.
They preserve the authoritative controller interpretation rather than recomputing
raw measurements. Stamps are not projected, so the browser cannot recompute
continuity: it accepts a continuity conclusion only where every other precondition
passes, and checks `controller_gap`'s presence and shape, rejecting unknown kinds,
missing, zero or out-of-range counts, and counts on a restart. The card shows a
fixed explanation for each continuity conclusion, for example "The controller
paused 3 times (12 min) while these checks were taken." The HTTPS detail reuses the retained-history validator; its
run reference, interface, sample times and execution outcome must agree with the
selected comparison record. Fixed UI explanations provide safe next steps for each supported
conclusion. Expandable records separate execution outcomes from measurement results.
The diagnosis read grants no execution authority; the separate
[browser gateway flow](browser-gateway-check.md) requires a fresh review and approval.

Tests cover a shared read snapshot across a concurrent writer, read-only transaction
rollback without losing an acknowledged audit, corruption without partial success,
scope/queue bounds, original-time stability, latest unknowns, context mismatches,
DNS/HTTP expectations, TLS failures, two- and three-layer comparisons, protected IPC and hostile parameters.
Continuity tests cover unstamped runs and single unstamped phases, restarts, exact
pause counts and rounding, gaps outside the selected span, contradicting stamps,
wall and controller time disagreeing between runs at the one-second boundary,
a forward wall-clock step inside one check, a run whose phases span two
lifetimes, a real controller suspended inside a terminal record's stamp bracket,
once or twice below the gap threshold,
a wall-clock rollback and a forward step between runs, a slow HTTPS timeout that is
not a clock change, impossibly short gaps, and a real controller driven on injected clocks through a
simulated suspend between two saved checks, with the stamps taken from it. A real controller/CLI
process regression on macOS and Linux uses synthetic stamped audits from one
lifetime with active checks disabled and confirms stable retained interpretation
with no observations added.
With the built UI configured, it also launches the real web process and verifies
authenticated reads preserve the native comparison and original timestamps.
Boundary and component tests cover malformed/contradictory results, authentication,
forbidden parameters, cancellation, retries and demo isolation.
This is process/storage evidence, not a physical-network or packaging claim.
