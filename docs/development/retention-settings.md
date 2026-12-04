# Retention settings

[ADR 0011](../adr/0011-retention-settings.md) lets a household change how long
Cozy SOC keeps **standard** evidence. The setting can be read and changed from
the command line, the native local API and the browser's Tools storage
section. Each change is previewed first and confirmed through a single-use
review. How storage saves the setting, clamps stored records and reports a
change still being applied is in [storage](storage.md#retention-settings).
What the v0.1 "Privacy controls and retention" gate still needs is in the
[gate status](../architecture/v0.1-gate-status.md).

## What can change

The standard duration is one of the presets 7, 14, 30, 60 or 90 days; the
default is 30. Standard retention covers Device Watch neighbor observations,
IP and hardware-address identity claims, arrival findings, and automatic-check
runs and cycles.

The other classes are fixed in this version, and every interface says why:

- **Ephemeral (24 hours)** is already the shortest class, and the router
  neighbor and DNS query views that read it cover exactly 24 hours.
- **Short (7 days).** Coverage reads the newest Device Watch sample and says
  "no collection yet" once it has expired, so a shorter setting would turn a
  weekend asleep into a false claim. A coverage marker that never expires has
  to come first.
- **Audit (180 days)** records approvals, revocations and identity
  corrections, and the automatic-check authorization schema derives
  revocation-audit expiry from it.

A **shorter** duration applies to records already stored: each standard record
expires at the earlier of its current expiry and its own time plus the new
duration. The preview counts the visible records that are already past that
and would expire now; they disappear from views as the change is applied in
bounded steps, and lengthening later does not bring them back. A **longer**
duration applies only to records written from now on: stored records are never
given a later expiry, and nothing already expired or removed comes back. Its
preview shows database use against the database limit (1 GiB by default),
because longer retention uses more of it. Records already clamped to an
earlier, shorter setting keep that shorter expiry. A change made while an
earlier one is still being applied, stuck or not, replaces it, and the preview
says so. The clamp then starts again at the new target, so a lengthening that
replaces a shortening still being applied still shortens stored standard
records the clamp has not reached yet: each expires at the earlier of its
current expiry and its own time plus the new duration. The preview of such a
lengthening says this instead of "applies only to records written from now
on", and the browser asks for the same acknowledgement as for a shortening.

## Commands

```sh
cozysoc storage retention [--state-dir PATH]
cozysoc storage retention set [--state-dir PATH] [--apply] standard DAYS
```

`cozysoc storage retention` shows the standard duration in force, whether it is
the default or when it was set and what it replaced, the presets, any change
in progress, and each fixed class with its duration and reason. A change in
progress is either being applied, with its phase and change time, or stopped
and not complete, with its fixed error class, failed attempts and next retry
time; the new setting is in force for new records either way.

`cozysoc storage retention set standard DAYS` prints the preview and changes
nothing. `DAYS` is a whole number; a duration that is not a preset is refused
by the controller with `invalid_duration`. Naming `ephemeral`, `short` or
`audit` is refused before the controller is contacted, with the reason that
class is fixed. A preview of the duration already in force says there is
nothing to change.

With `--apply` the command first requires normal-user foreground terminal input
and output, before it contacts the controller, exactly as `device delete
--apply` does; pipes, redirection and unattended approval are refused, and
there is no `--yes`. It shows the same preview in the terminal and asks for the
number of days to be typed, for example `14`. The number confirms the
duration the person reviewed; anything else, or no answer before the review
expires, cancels and nothing is changed. On confirmation it prints the new and
previous durations, whether stored records are being clamped, and the change in
progress. If the controller answers with an error code, nothing was changed.
If its answer is lost or unreadable after the confirmation, for example because
the controller stopped or the request timed out, the command says the outcome
is unknown and to check `cozysoc storage retention` before trying again. The
terminal check is available only on macOS, so `--apply` is too. Every value the
controller returns as text passes through the same escaping as device deletion
output.

## Native methods

Each method requires a verified OS peer, the session secret and exact
parameters, and runs under a 15-second bound.

- `storage.retention {}` returns `standard_seconds`, `saved` (false while the
  controller default is in force), `default_days`, `preset_days`,
  `previous_seconds` and `changed_at` once changed, `fixed` (ephemeral, short
  and audit with their durations) and `apply`, the same summary the storage
  overview carries.
- `storage.retention-preview {"standard_days": N}` takes a whole number from 1
  to 3,650; anything else is `invalid_request`, and a number that is not a
  preset is `invalid_duration`. It returns `current_seconds`, `target_days`,
  `direction` (`shorter`, `longer` or `same`) and `replaces_applying`. A
  shortening carries `expiring`: per-kind counts of visible standard records
  that would expire now, with `batch_counts_at_least` set when the batch counts
  stopped at storage's preview bound. A lengthening carries `database`: used
  bytes, the limit and the quota state. Any direction but `same` carries a
  `review_id` and `expires_at`. The review ID is 32 random bytes in hex, held
  only in controller memory, valid for two minutes of host elapsed time (which
  keeps counting while the Mac sleeps), and at most eight are kept. It is bound
  to a digest of the standard duration in force, whether it was saved and when
  it last changed, the apply state (whether a change is being applied, and
  whether it is stuck), and the target. Counts, which move with time, are not
  in the digest, so a stuck apply that a retry moves on, or an apply that
  finishes, between preview and confirmation needs a new preview.
- `storage.retention-apply {"review_id": ID}` consumes the review whatever
  happens next. It re-reads the setting and refuses with `review_changed` if
  the digest differs, then applies the change in one storage transaction.
  Applies are serialized in the controller, so no other change can commit
  between the check and the commit. It returns `outcome`, the
  previous and new durations, `shortened`, `replaced`, `clamping` and the
  setting after the change. `outcome` is `changed`, or `unchanged` if the
  duration was already in force; a review is issued only for a different
  duration and the setting is re-checked under the lock, so `unchanged` is not
  expected in practice. Once the change has committed the method always
  returns a result; if the fresh read fails, the result reports the change and
  marks the apply state unavailable.

Error codes are allowlisted: `review_expired` (unknown, used or expired
review), `review_changed`, `invalid_duration` and `unavailable`. Any other
handler error is reported as `unavailable` without its text. Every handler
error leaves the setting unchanged: the only write is one transaction that
either commits, after which the method succeeds, or rolls back.

## Browser

The Tools storage section shows the control once the storage overview has been
read, in live mode only. It reads `GET /api/storage/retention` on its own and
shows the setting, the change in progress, the fixed classes with their
reasons, and the presets as radio buttons. "Applying…" means stored records are
being brought within the setting in bounded steps; "Stopped, not complete" shows the error class
and next retry time. Choosing a preset other than the current one and
selecting **Preview change** posts `/api/storage/retention/preview`, which
shows the same preview as the command. A shortening, or a lengthening that
replaces a change still being applied, must be acknowledged with a checkbox
before **Set standard retention to N days** is enabled; any other lengthening
needs only that button. **Cancel** sends nothing.

Confirming posts `/api/storage/retention/apply` with the browser's review ID.
Both posts go through the authenticated mutation path (session cookie, exact
origin, CSRF header and JSON body). The web process keeps the controller's
review ID and gives the browser its own random 43-character review ID, which
one confirmation consumes before the controller is called. A new preview
withdraws any pending one. The web process validates every controller answer
against what the controller could have sent, and writes only its own fixed
error messages.

After a confirmation, `review_expired`, `review_changed`, `invalid_duration`,
`unavailable` and other refusals (4xx) mean nothing was changed. Anything else,
including `status_unknown`, a lost connection or an unreadable answer, is
reported as an unknown outcome: the panel clears the setting it showed, reads
it again, and asks the storage overview to refresh. A confirmed change also
refreshes the overview. Once shown, the control stays in the storage section
even if that overview re-read fails, so its result or unknown-outcome notice
remains visible beside the overview's unavailable notice.

## Limits

- Only the standard class can change in this version; the reasons are above.
- Restore does not carry the setting ([ADR 0009](../adr/0009-settings-and-label-backup.md)).
- The interfaces are tested against real storage through the local API
  server; they have not been run on the reference Mac.
