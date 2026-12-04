# Device deletion

[ADR 0010](../adr/0010-device-deletion.md) defines deleting a device with the
evidence that identifies it. It is built from the command line and the native
local API: the controller previews a deletion, accepts it after a typed
confirmation, and a controller-owned worker removes the evidence in bounded
steps that survive a restart. There is no browser action yet. What the v0.1
"Privacy controls and retention" gate still needs is in the [gate
status](../architecture/v0.1-gate-status.md).

## Commands

```sh
cozysoc device delete [--state-dir PATH] [--apply] DEVICE_ID
cozysoc device deletions [--state-dir PATH]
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
and how to check progress. The terminal check is available only on macOS, so
`--apply` is too.

`cozysoc device deletions` lists pending and stuck deletions, then recently
completed ones:

- **pending:** accepted, with its evidence still being removed. Until it
  completes the record keeps the device's hardware addresses, and the status
  says how many.
- **stuck:** a step found corrupt evidence or exhausted its work budget. The
  status names the error class (`corrupt-evidence`, `work-budget` or
  `storage`), the number of failed attempts and the next retry. A stuck
  deletion is never reported as complete.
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
| `not_found` | No network is enrolled, or the device is not in the corrected device view of the enrolled network |
| `review_expired` | The review ID is unknown, already used, superseded or expired |
| `review_changed` | The device's label, first-recorded time or hardware addresses, the settings that keep its current address, or the enrolled network changed since the preview |
| `refused` | The device became part of a merge or split, or has more hardware addresses than a deletion records (64) |
| `unavailable` | Storage failed or is busy |

### Review IDs

A review ID is 32 random bytes in hex, kept only in controller memory, and is
forgotten on restart. It is bound to the enrolled network, the device and a
SHA-256 digest of what the preview showed and what decides what the deletion
removes: the label, first-recorded time, hardware addresses, the matching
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
  retried after five seconds, doubling up to 30, and is never marked stuck. A
  step that found corrupt evidence or exhausted its budget is marked stuck by
  storage, and the worker moves on to the next due deletion.
- A pending deletion left by a crash or restart resumes on the next start.
- Logs carry counts and error classes only, never device IDs, labels or
  addresses.

Storage health and the browser do not report stuck deletions yet; `cozysoc
device deletions` does.
