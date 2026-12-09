# Device deletion

[ADR 0010](../adr/0010-device-deletion.md) defines deleting a device with the
evidence that identifies it. It is built from the command line, the native
local API and the browser: the controller previews a deletion, accepts it after
a typed confirmation, and a controller-owned worker removes the evidence in
bounded steps that survive a restart. What the v0.1 "Privacy controls and
retention" gate still needs is in the [gate
status](../architecture/v0.1-gate-status.md).

## Commands

```sh
cozysoc device delete [--state-dir PATH] [--apply] DEVICE_ID
cozysoc device deletions [--state-dir PATH]
cozysoc retired-networks [--state-dir PATH] [--network SCOPE_ID [--after DEVICE_ID]]
```

`cozysoc device delete DEVICE_ID` prints the preview and changes nothing:

- the device ID, its label, when it was first recorded, its hardware addresses
  and its current IP addresses;
- what the deletion removes: the device record and label, the observations and
  identity claims linked to it (marked "at least" when a count stopped at its
  bound), unlinked sightings in the network that carry one of its hardware
  addresses (which any other device sharing the address loses too), and the
  findings that cite a removed observation;
- each saved DNS or HTTPS check and the automatic-check authorization whose
  target is one of the device's current addresses, which the deletion keeps;
- everything the deletion leaves, from ADR 0010 section 2: audit history, saved
  and automatic checks, router neighbor reports and DNS query observations,
  other device records that share a hardware address, files outside the
  controller such as exports and backups, copies on disk, and that the device
  can come back as a new, unlabeled device while Device Watch is on; and
- any refusal instead: a device that is part of a merge or split names each
  correction and the `device-unmerge` or `device-unsplit` command that undoes
  it. A device that already has a deletion shows that deletion.

With `--apply` the command first requires normal-user foreground terminal input
and output, before it contacts the controller, exactly as `backup restore
--apply` does; pipes, redirection and unattended approval are refused, and
there is no `--yes`. It shows the same preview in the terminal and asks for the
typed word `delete`. Anything else, or no answer before the review expires,
cancels and nothing is deleted. On confirmation it prints the pending deletion
and how to check progress. If the controller answers with an error code,
nothing was deleted. If its answer is lost or unreadable after the
confirmation, for example because the controller stopped or the request timed
out, the command says the outcome is unknown and to check `cozysoc device
deletions` before trying again. The terminal check is available only on macOS,
so `--apply` is too. Every device ID, correction ID and address the command
prints passes through the same escaping as the label.

`cozysoc device deletions` lists pending and stuck deletions, then recently
completed ones:

- **pending:** accepted, with its evidence still being removed. Until it
  completes the record keeps the device's hardware addresses, and the status
  says how many.
- **stuck:** a step found corrupt evidence or exhausted its work budget, or the
  database stayed busy for it (see [Worker](#worker)). The status names the
  error class (`corrupt-evidence`, `work-budget` or `storage`), the number of
  failed attempts and the next retry. A stuck deletion is never reported as
  complete.
- **complete:** the device row is gone and the addresses are cleared; the record
  keeps the device ID and the counts of observations, identity claims, links
  and findings removed, until the audit retention expires.

## Native methods

All three require a verified OS peer as well as the session secret, like the
backup methods, because the preview names the device's label and hardware
addresses. Params are exact: a missing, repeated, `null` or unknown field is
refused as `invalid_request` before the controller reads anything. Requests are
bounded at 15 seconds.

- `device.delete-preview {"device_id": ID}` returns the preview
  (`api.DeviceDeletionPreview`): the device, its addresses, `removes` with
  counts and fixed text, `remains` as stable reason codes (`audit-history`,
  `saved-checks`, `other-sources`, `other-device-records`,
  `files-outside-controller`, `disk-contents`, `can-reappear`) each with the
  text the CLI shows, `settings` that keep a current address, and a single-use
  `review_id` with `expires_at`. A refused preview has `refusal` (`corrected`
  with the corrections, or `address-limit`) and no review ID; a device with a
  deletion already has `pending` and no review ID.
- `device.delete {"review_id": ID}` consumes the review ID, re-reads the preview,
  accepts the deletion in one storage transaction, wakes the worker and returns
  `{"outcome": "accepted", "deletion": ...}`. If the device already has a
  deletion it returns `{"outcome": "already_pending", "deletion": ...}` with
  that record.
- `device.deletions {}` returns the status list, at most 64 records, with
  `truncated` when more exist.

Errors carry a fixed message and one of these codes; any other failure is
`unavailable` and nothing is changed:

| Code | Meaning |
| --- | --- |
| `not_found` | The device is not in the corrected device view of the enrolled network, and no single retired network names it (see [Retired networks](#retired-networks)) |
| `review_expired` | The review ID is unknown, already used, superseded or expired |
| `review_changed` | The device's label, first-recorded time or hardware addresses, whether unlinked sightings carry one of its addresses, the settings that keep its current address, or the network the device was found in, or whether that network is retired, changed since the preview |
| `refused` | The device became part of a merge or split, or has more hardware addresses than a deletion records (64) |
| `unavailable` | Storage failed or is busy; the message says nothing was changed |

### Review IDs

A review ID is 32 random bytes in hex, kept only in controller memory, and is
forgotten on restart. It is bound to the network the device was found in
(the enrolled one, or a [retired one](#retired-networks)), whether that network
is retired, the device and a
SHA-256 digest of what the preview showed and what decides what the deletion
removes: the label, first-recorded time, hardware addresses, whether any
unlinked sightings carry one of those addresses (the preview warns that other
devices sharing the address lose them only when some exist), the matching
settings and the corrections. Evidence counts and current IP addresses, which
change with every sighting, are left out. A review expires two minutes after it
is issued, measured on the host's suspend-aware clock like automatic-check
reviews, and is consumed by the first `device.delete` that names it, whatever
the outcome. The controller keeps the eight most recent reviews.

Deletion follows the enrolled network, not Device Watch: a device can be
deleted after Device Watch is turned off.

## Worker

The controller starts the worker after it acquires its socket, beside retention
pruning, and stops it before storage closes. It asks storage for one bounded
step of the next due deletion at a time:

- `device.delete` wakes it at once. Otherwise it looks for due deletions every
  30 seconds, which is how a stuck deletion gets its retries; storage sets each
  retry time (`next_attempt_at`, backing off from one minute to six hours) and
  only hands out due deletions.
- Steps run 100 ms apart, so ingestion and retention pruning get the database
  between them. Each step and each pruning pass uses its own pinned writer with
  an immediate transaction and a five-second busy timeout.
- A step that cannot get the database within the busy timeout, because another
  writer or a reader holds it, is rolled back and recorded nothing: it is
  retried after five seconds, doubling up to 30. A step that found corrupt
  evidence or exhausted its budget is marked stuck by storage, and the worker
  moves on to the next due deletion.
- A deletion whose steps are busy 20 times in a row (about nine minutes) is
  marked stuck with the `storage` error class and the normal backoff, so it
  stops holding up the deletions behind it. The count is kept in the worker's
  memory and starts over when the controller restarts; recording it would need
  a write while the database is busy. Busy attempts that fail before a
  deletion is picked name none and count against none. The schema limits error
  classes to the three above, so contention is reported as `storage`, not as a
  separate `busy` class.
- Read-only snapshots, such as previews and status, wait up to five seconds for
  a commit in progress rather than failing at once.
- A pending deletion left by a crash or restart resumes on the next start.
- Logs carry counts and error classes only, never device IDs, labels or
  addresses.

## Browser

A live device's evidence view on Devices has a **Delete this device** card.
`cozysoc web` serves three routes for it, backed by the three native methods
above. The two POST routes use the same authenticated mutation path as the
other browser changes: the web-session cookie, the exact local `Origin` and the
`X-Cozy-CSRF` token, each exactly once, JSON with no unknown or trailing
fields and no query ([frontend](frontend.md#separate-browser-session)).

- `POST /api/devices/delete/preview {"device_id": ID}` calls
  `device.delete-preview` and returns a browser projection with `state`:
  - `ready`: the device, its label, first-recorded time, hardware and current
    IP addresses, `removes` (counts and lines), `remains` (each reason code with
    its text, all seven in order), `settings` that keep a current address, and a
    browser `review_id` with `expires_at`;
  - `refused`: `refusal` with `code` (`corrected` or `address-limit`), a fixed
    message and, for `corrected`, each merge or split; or
  - `pending`: the deletion the device already has.
- `POST /api/devices/delete/confirm {"review_id": ID, "device_id": ID}` calls
  `device.delete` and returns `{"outcome": "accepted" | "already_pending",
  "deletion": RECORD}`.
- `GET /api/devices/deletions` calls `device.deletions` and returns
  `{"deletions": [RECORD, ...], "truncated": BOOL}`. It is a read: it needs the
  web session but no CSRF token.

The web process validates every value before projecting it and rebuilds every
line of text from codes and counts, with the same wording as the CLI; no
controller message or error text reaches the browser. An unknown remainder,
setting kind, refusal code, correction kind, record state or error class, a
missing remainder, an address that is not in its normalized form, or a review
that expires more than two minutes ahead makes the preview or status
unavailable rather than partly shown.

### Browser review IDs

The controller's review ID never leaves the web process. A `ready` preview
stores it with the device ID and its expiry and gives the browser a separate
random 32-byte ID. The web process keeps one: a newer preview replaces it. A
confirmation removes it before calling the controller, whatever happens next,
so it is used at most once. An unknown, replaced, expired or already used ID,
or one sent with another device ID, is refused as `review_expired` without
contacting the controller. A refused or pending preview issues no ID.

### Outcomes

The browser receives fixed codes. On confirmation:

| Code | HTTP | Meaning |
| --- | --- | --- |
| `review_expired` | 409 | The browser or controller review is unknown, used, replaced or expired. Nothing was deleted |
| `review_changed` | 409 | The device or what its deletion would leave changed. Nothing was deleted |
| `refused` | 409 | The device became part of a merge or split, or has too many hardware addresses. Nothing was deleted |
| `not_found` | 404 | The device is not in the current device view. Nothing was deleted |
| `unavailable` | 503 | The controller answered with `unavailable` or another error code it decides before committing. Nothing was deleted |
| `status_unknown` | 503 | No controller answer, an `internal_error` answer, a timeout, or an answer that does not decode or does not match the reviewed device. The deletion may have been accepted |

A preview answers `not_found` (404) or `unavailable` (503). The web process
waits up to 21 seconds for each controller call, covering the controller's
15-second bound.

The UI treats only a failure before the request was sent (including a failed
read of the session token), a 4xx answer and `unavailable` as "nothing was
deleted". It then says so and needs a fresh preview. Anything
else, including `status_unknown`, a lost connection or an answer it cannot
read, is an unknown outcome, as in the CLI.

### What the UI shows

- **Preview deletion** reads the preview. Nothing changes until the person
  confirms.
- A `ready` preview lists what the deletion removes (including, when there are
  any, the unlinked sightings that any other device sharing the address loses
  too), the saved and automatic checks that keep one of the device's current
  addresses, everything the deletion leaves, and when the review expires.
- **Delete device** is enabled only after the person types `delete` exactly in
  the labelled confirmation field. **Cancel** leaves without sending anything.
- A `refused` preview names each merge or split, where to undo it on the
  Devices page ("Group duplicate devices" or "Separate an observation") and the
  `cozysoc device-unmerge` or `device-unsplit` command, and offers no
  confirmation. A `pending` preview shows that deletion's status instead.
- On `accepted` or `already_pending`, that device's evidence view closes (an
  evidence view the person opened for another device meanwhile stays open),
  the device list is read again, and a **Deletion in progress** notice takes
  focus. It says the controller hides the device and it is left out of the
  list, that its hardware addresses are kept until the deletion completes, and
  that it can come back as a new device while Device Watch is on. Below it, the
  deletion status is read once. Until a device list read after the deletion
  arrives, the device is left out of the list shown, even if the new read
  fails.
- On an unknown outcome that device's evidence view also closes and the list is
  read again. A **Deletion result unknown** notice says whether the device was
  deleted is unknown and to read the status before trying again, and the status
  is read once. Until a list read after the deletion arrives, the device stays
  listed, marked "Deletion may be in progress".
- The app keeps the last eight outcomes while the page is open, so an outcome
  that settles after the person leaves Devices is shown when they return. A
  reload of the page forgets them; the Tools status still lists the deletion.
- **Device deletions** on the Tools page reads the same status when the page
  is opened and again with each refresh of the page (once a minute while it is
  visible, or when the person refreshes).
  Each record is shown as in progress, stuck with a plain-language reason
  (evidence it could not safely read, its work budget ran out, or the database
  stayed busy or could not be written), its failed attempts and next retry, or
  complete with the counts it removed. A stuck deletion is never shown as
  complete.

Labels, IDs and addresses are rendered as text. The synthetic demo has no
delete action.

## Storage overview

`storage.overview`, and the browser Tools page through `/api/storage`, report
`device_deletions`: the number pending, the number stuck, when the oldest stuck
deletion was accepted, and the distinct error classes among stuck deletions.
They name no device and no address. The Tools page shows this as display text
only, for example "2 stuck, not complete, oldest requested ... (work budget
exhausted) · 1 in progress". The per-deletion list is the separate [browser
status read](#browser). If the summary cannot be read, `device_deletions` is
`{"unavailable": true}` with zero counts and the page says "Status
unavailable"; the rest of the overview, including the retention change
summary, is still shown.

## Retired networks

Retiring a network keeps its evidence until retention expires it, but a device
row and its label never expire. Such a device can be deleted the same way:

- `cozysoc retired-networks` (native `networks.retired`, which needs the
  session secret like `networks.list`) lists retired Device Watch networks,
  most recently retired first: ID, interface, and when each was enrolled and
  retired, at most 200, with `truncated` when more exist.
- `cozysoc retired-networks --network SCOPE_ID [--after DEVICE_ID]` (native
  `networks.retired-devices {"scope_id", "after_id"}`, both fields required,
  `after_id` empty for the first page) lists one page of up to 200 devices
  still recorded in that retired network, by device ID: ID, label, and when
  each was first and last recorded. `next_id`, when set, is the `--after` of
  the next page. A network that is not a retired Device Watch network is
  `not_found`.
- The browser does not show retired networks, and its preview answers
  `not_found` for a device the controller finds only in one, or whose pending
  deletion is in one.
- `device.delete-preview` looks for the device in the enrolled network first.
  If that network does not have it, or none is enrolled, it looks for the
  networks that name the device: through its evidence in either format, a
  merge or split, or a deletion that is not complete. Exactly one network may
  name it, and it must be retired; otherwise the answer is `not_found`. The
  preview then carries `network_retired_at`, and the CLI says `network:
  retired TIME; the device is recorded only there`.
- In either network, a device that another network also names is
  `not_found`: the worker removes a device's evidence by its ID in every
  network, so the preview could not show what the deletion would reach.
- The review ID is bound to that network and to whether it was retired.
  `device.delete` re-reads the preview inside the write transaction that
  accepts it and compares it with the review there, so a network retired
  after the preview, or any other reviewed change, is `review_changed`.
- The saved DNS and HTTPS checks the preview names in a retired network are
  those not retired themselves, and the automatic-check authorization that
  the network's retirement revoked: they are no longer run, but they keep the
  device's address.
- Accepting, the worker and completion are unchanged: unlinked sightings are
  removed in the deleted device's own network.
- A device that a merge or split in a retired network names is refused as
  `corrected`, like one in the enrolled network, with the same undo commands.
  `device-unmerge` and `device-unsplit` act on the enrolled network first,
  whether or not Device Watch is on; when it has no such merge or split, they
  undo the one in the single retired network that has it. Merging and
  splitting still need the enrolled network.

## Gaps

- **Devices with no evidence left.** Once all of a device's evidence has
  expired, and no merge, split or deletion names it, no network names it, so
  it is in no device view, `cozysoc retired-networks` does not list it and its
  preview is `not_found`. Its device row and label stay, in an enrolled or a
  retired network alike.

- **Reference Mac.** The flow has not been run on the reference Mac.
