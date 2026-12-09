# Native selected-HTTPS settings

Related issues: #14 and #29. The running controller exposes four authenticated
native commands for [durable HTTPS settings](https-configuration.md). Saving uses
the sole active enrolled LAN binding from storage. It does not inspect the current
route, resolve names, send traffic, enable Device Watch or grant execution consent.

## Local commands

With an enrolled network and a running controller:

```sh
cozysoc https-save --endpoint 198.51.100.20:443 --server-name check.example \
  --request-target '/check?test=1' --family ipv4 --method HEAD \
  --expected-status 204 --destination-policy exact-endpoint
cozysoc https-list
cozysoc https-plan SELECTION_ID
cozysoc https-retire SELECTION_ID
```

The endpoint and name above are documentation fixtures, not default destinations.
The authenticated local browser offers the same explicit save and retire settings
operations through fixed routes. It lists the saved selections in the authenticated
local page without a click, and neither that read nor a save starts the
separately reviewed HTTPS check.
All seven settings are required. Endpoints use canonical numeric IPv4 or bracketed
IPv6 with port 443; family must agree. Methods are GET or HEAD. The server name is
an explicit DNS identity, stored lowercase, and the request target is an exact
origin-form path with optional query. The [review validator](https-review-plan.md)
defines the remaining addressing, identity, status and request bounds. No implicit
endpoint, DNS lookup, path, status or destination policy is supplied.

Each command accepts `--state-dir PATH` before positional arguments. The CLI talks
to the existing controller over its protected Unix socket; it does not open SQLite
or start a second controller. Save/list deliberately print private local settings
as escaped JSON, including endpoint, TLS name, request target, scope and immutable
references. Their result says `mode: configuration-only` and `consent_granted: false`.
Treat terminal output and shell history as private when using sensitive targets.

Retirement takes the exact opaque `https-selection` reference returned by save/list.
It is one-way and remains available after enrollment or route loss. It preserves
the record for attribution and does not free a lifetime slot. Saving identical
settings creates a new reference. After an uncertain mutation response, reload
settings before retrying; a lost response does not mean the write failed.

## Native review

`https-plan SELECTION_ID` reads the saved selection and sole enrolled binding,
inspects current native route/interface metadata, then reloads both durable
inputs. Retirement, changed enrollment, missing storage, mismatched inspection,
cancellation or stale/reversed clocks produces no review. The entire operation
has a five-second deadline. Link-local enrollment prefixes are excluded from the
routable prefix comparison; source and target retain the HTTPS plan restrictions.

The escaped JSON output deliberately includes the exact HTTP/1.1 request bytes,
endpoint, TLS identity, scope/interface/source, privacy notes, TLS policy and all
request, header, transport-byte, call-count and timing ceilings. Durations use
explicit millisecond fields. These are the executor's requirements, not
measurements of transmitted data or approval to execute. The route observation
and expiry timestamps remain separate from review creation and expiry. Reloading
settings does not refresh route evidence.

Preview returns `mode: preview-only`, `execution_available: false` and
`consent_granted: false`. It sends no HTTPS request, creates no ticket, reserves no
run slot and records no observation. Native preview currently requires macOS and
an inspectable route; Linux settings remain available while preview fails closed.

## Native boundary and evidence

The `network-quality.https-save`, `network-quality.https-list`,
`network-quality.https-plan` and `network-quality.https-retire` methods require verified kernel peer identity, the
rotating session secret and the matching API version. Requests use exact, unique,
bounded JSON fields; list requires an empty object. Caller-supplied scope, source,
interface, references on save, budgets and approval fields are rejected. Errors
return normalized messages without database details or private settings.

These commands are available on supported Unix controller platforms, including
macOS and Linux. Settings and preview expose no execution ticket or collector.
Enrollment and saved settings cannot establish
current route validity or network reachability. The [route inspector](https-route-inspection.md)
is used for native preview. A [native TCP candidate](https-native-tcp.md) combines
socket verification and the bounded exchange internally. Internal
[audited run control](https-run-control.md) now enforces one-shot admission and
cooldown. The controller installs one coordinator after acquiring the protected
Unix socket and drains active work before storage closes. Execution separately
requires the experimental macOS opt-in and foreground one-shot consent described
in [the consent protocol](https-consent.md).

Tests cover exact-field and authority rejection, authenticated socket/CLI round
trips, unavailable enrollment, retirement, and rejection of generic browser routes. A real
controller-process test saves settings, restarts, lists and retires them while
checking that no observation or gateway/resolver run audit was created and no
private settings reached controller logs. Review tests additionally exercise
retirement and enrollment changes during inspection, wrong selections, clock
limits, exact reference/authority rejection and the full socket/CLI disclosure.
The required macOS 15/26 native-process lab saves a selection and runs the real
`https-plan` command against its isolated network without a TLS server. Synthetic enrollment is sufficient:
this evidence does not certify actual HTTPS traffic, TLS or packaged permissions.

## Controller run ownership

The HTTPS coordinator is shared across all settings and requests, independent of
Device Watch enablement. Construction performs no lookup or probe. Duplicate
installation and replacement during/after shutdown fail closed; restart starts a
new quiet minute without recovering tickets from audits. Native settings and
preview never prepare a run ticket or reset cooldown.

Internal run preflight uses the same bounded settings/enrollment reload around
route collection as preview. Retirement or changed scope between review and run
blocks admission. The TCP candidate and SQLite auditor are compiled dependencies,
not caller-supplied transports. The foreground `https-check` client reaches this
owner only when a macOS controller was started with `--experimental-https-checks`
or the HTTPS check's stored [opt-in](service.md#check-opt-ins).
Ordinary controllers leave the typed session unavailable before preparing a review.
No browser route exposes execution.

Lifecycle tests cover inert startup/preview, singleton ownership, retirement after
review and shutdown joining a canceled executor before storage closes. The real
settings process test verifies the HTTPS owner drains on shutdown and restart
while ordinary controllers leave execution unavailable.

The [HTTPS consent protocol](https-consent.md) defines the authenticated
review/decision/result exchange. Its required isolated native session exercises
the real controller, terminal consent, trusted HEAD/204 exchange and persisted
audits. This evidence permits the default-off experimental macOS flag; it does
not establish physical-network or packaged permission support.
