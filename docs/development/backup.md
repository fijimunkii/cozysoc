# Settings and device-label backup

[ADR 0009](../adr/0009-settings-and-label-backup.md) defines a versioned backup
of device labels and saved checks. Both halves are built from the command line:
the controller writes a `cozysoc-backup` file on request, and restores device
labels and saved checks from one after a preview and a typed confirmation.
There is no browser view yet. What the v0.1 "Backup and restore" gate still
needs is in the [gate status](../architecture/v0.1-gate-status.md).

## Export command

```sh
cozysoc backup export [--state-dir PATH] FILE
```

The command asks the running controller for a backup, checks the reply with the
same strict decoder restore uses, and writes it to `FILE`:

- `FILE` is created with mode `0600` and exclusive create: an existing file, or
  a symbolic link at that path (even a dangling one), is refused before the
  controller is contacted and again at create time. Nothing is ever overwritten.
- A failed write removes the partial file.
- It prints the number of device labels and saved DNS and HTTPS checks, the
  enrolled network as information, and a privacy note: the file contains device
  names and hardware (MAC) addresses, contains no passwords, keys or other
  credentials, and is not encrypted. Labels and addresses are not printed.

Export changes nothing in the controller and writes no audit event.

## Export native method

`backup.export` is a native-only local API method. Like the saved-check methods
it requires a verified OS peer as well as the session secret, and its params
must be exactly `{}`: absent params, `null`, any field or a repeated field is
refused before the controller reads anything. The result is the complete file
document. Errors are reported as `unavailable` without household values. The
browser has no route to it.

## What a backup contains

The controller reads everything from one read-only SQLite transaction on the
read-only pool, so a concurrent label change, merge, split, batch rewrite or
settings change cannot split one backup across database states.

- **Provenance:** the read time (UTC), the controller version and the storage
  schema version (`PRAGMA user_version` in the same snapshot).
- **Enrollment, as information:** the active Device Watch scope's interface name
  and prefixes. The interface index, scope ID and enrollment time are left out.
  Without an enrollment the backup has no `enrollment`, no devices and no checks.
- **Device labels:** each labeled, unretired device that the corrected identity
  view shows in the enrolled scope. Devices are read through the same
  `GetDeviceEvidenceDetail` projection that authorizes a label change, so merges,
  splits and batch evidence are applied: a merge source is left out and its
  target keeps its own label and gains the source's addresses; a device whose
  retained evidence has expired, or lies only in another scope, is left out.
- **Hardware addresses:** up to eight distinct MAC claims linked to the device in
  its retained evidence as of the read, most recently observed first, read from
  the device's latest 100 evidence entries. An empty list is valid.
- **Saved checks:** each active DNS and HTTPS selection in the enrolled scope, in
  exactly the shape `resolver-save` and `https-save` accept (names and server
  names as stored, in lowercase). Selection, resolver, query, endpoint and request
  references are left out; a restore will allocate new ones.

A backup never contains credentials or Keychain items, evidence, observations,
findings, audit history, automatic-check authorizations, Device Watch
enablement, sensors, scope IDs, the browser session or the controller secret.
The format has no field for any of them, and the decoder rejects unknown fields.

## File format, version 1

```json
{
  "format": "cozysoc-backup",
  "version": 1,
  "digest": "sha256:<64 hex digits>",
  "content": {
    "provenance": {"written_at": "...Z", "controller_version": "...", "storage_schema_version": 8},
    "enrollment": {"interface_name": "en0", "prefixes": ["192.0.2.0/24"]},
    "devices": [{"device_id": "...", "label": "...", "hardware_addresses": ["02:00:00:00:00:01"]}],
    "dns_checks": [{"endpoint": "...", "name": "...", "family": "...", "transport": "...", "query_type": "...", "expect": "...", "destination_scope": "..."}],
    "https_checks": [{"endpoint": "...", "server_name": "...", "request_target": "...", "family": "...", "method": "...", "expected_status": 204, "destination_policy": "..."}]
  }
}
```

The encoder (`internal/controller/backup`) is canonical: devices are sorted by ID,
the file is indented with two spaces and ends in a newline, and the same content
always produces the same bytes. The digest is the SHA-256 of the compact Go
`encoding/json` encoding of `content`, fields in declared order. It detects
corruption and truncation, not tampering: anyone who can edit the file can
recompute it.

### Bounds

| Item | Bound |
| --- | --- |
| File | 4 MiB |
| Devices | At most 1024; export fails, rather than writing part, above that or above 4096 labeled device rows |
| Addresses per device | 8 |
| DNS checks, HTTPS checks | 16 each, the active-selection bounds in storage |
| Device ID | `^[a-z][a-z0-9._:-]{0,127}$` |
| Label | 1–160 bytes, trimmed, no control characters (the label rules) |
| Controller version | 1–128 printable ASCII bytes |
| Storage schema version | 1–9999 |
| Written-at | UTC, from 2000 to before 2200 |
| Nesting | 6 levels |

A device or saved check must pass the same validation as a label change,
`resolver-save` or `https-save`; addresses must be canonical lowercase MACs
without repeats; prefixes must be canonical, masked and distinct.

### Decoding

The decoder is strict and refuses, in this order: a file over 4 MiB (read
through a bounded reader); invalid UTF-8 or any `\uD800`–`\uDFFF` escape, which
the encoder never writes; malformed JSON, trailing data, a `null` anywhere,
excessive nesting or a repeated key in any object; a file that is not a
`cozysoc-backup` object or has no version; a version below 1 or above 1 (a newer
version is refused before any of its other fields are interpreted); any unknown
field, including a field name that differs only in case or by Unicode folding;
a missing, malformed or mismatched digest; then any out-of-bounds or invalid
value. The export CLI applies it to the controller's reply before writing; the
restore CLI applies it to the file before contacting the controller, and the
controller applies it again to the bytes it receives.

## Restore command

```sh
cozysoc backup restore [--state-dir PATH] [--apply] FILE
```

`FILE` must be a regular file; at most 4 MiB plus one byte is read. The CLI
decodes it with the strict decoder and refuses a bad file with the decoder's
reason before the controller is contacted. It then sends the exact bytes to the
controller, which decodes them again and never trusts the CLI's parse.

- **Without `--apply`** it prints the preview and changes nothing: the file's
  provenance; the file's enrolled network (information only, never applied) and
  the current one, with a note when they differ; then counts and lists for
  device labels (to restore, unchanged, conflicts, ambiguous, unmatched) and
  for saved DNS and HTTPS checks (to restore, already saved, repeated in the
  file, skipped). Labels are printed quoted, with the device IDs and hardware
  addresses involved: this is the user's own file in their own terminal.
- **With `--apply`** it first requires normal-user foreground terminal input
  and output, the same check `automatic-checks on` uses; pipes, redirection and
  a missing terminal are refused before the controller is contacted, and there
  is no `--yes`. The check exists only on macOS, so apply is macOS-only. It
  shows the preview on the terminal, discards type-ahead, and asks for the word
  `restore`; anything else, an empty line or five minutes without an answer
  cancels. Only then does it ask the controller to apply, and prints what was
  written.

Apply plans again inside its transaction, so its result, not the earlier
preview, is what was written. Every restore, applied or not, prints that
restore never enrolls a network, turns on Device Watch, automatic checks or any
other capability, restores an approval or registers a sensor.

## Restore native methods

`backup.restore-preview` and `backup.restore-apply` are native-only methods that
require a verified OS peer and the session secret, like `backup.export`. Their
params are exactly `{"file_bytes": N}` with `1 <= N <= 4194304`: anything else,
including another field, a case-folded or repeated name, `null`, or a
non-integer, is refused. Only after authentication and the params check does
the controller read exactly `N` more bytes, the raw file, from the connection;
the client then closes its sending half. A shorter or longer body is refused.
This keeps the local API's 64 KiB pre-authentication request bound unchanged:
a file larger than that never has to fit in the request line.

A request may take up to 15 seconds rather than the usual five. The result is
the plan, or for apply what was written, including the user's labels, hardware
addresses and check settings. Errors are fixed strings without household
values: `invalid_request` for a refused file, `precondition_failed` for low
free space and `unavailable` for anything else, each saying nothing was
restored.

## How restore decides

Preview and apply call the same planning function over one database state:
preview in a read-only transaction on the read-only pool, apply inside its write
transaction. Without an active Device Watch enrollment every label is
unmatched and every saved check skipped, with the reason "no network is
enrolled".

### Device labels

1. **Same device ID.** If the corrected identity view (merges and splits
   applied) shows a device with the saved ID in the enrolled scope, unretired
   and not a merge source, that is the device: a restore onto the same state.
2. **Hardware address.** Otherwise each saved MAC address is looked up among
   retained MAC claims in the enrolled scope observed in the last 31 days
   (longer than the 30-day standard retention), through the same corrected
   lookup Device Watch uses, so a merge source leads to its target. Every
   candidate must pass the same check as step 1. No candidate is **unmatched**;
   more than one, including saved addresses that point at different devices or
   one address seen on two devices, is **ambiguous**. A split leaves a shared
   address ambiguous rather than undoing the user's correction.
3. **One device, one saved label.** When two saved labels reach the same
   current device, both are **ambiguous**, so the result never depends on file
   order.
4. A matched device with the same label is **unchanged**; with a different
   label it is a **conflict** and keeps its label; an unlabeled device is
   **restored**.

Each restored label is written by the same function that serves a label edit:
it repeats the merge and corrected-view authorization in the transaction and
writes the same `device-label` audit event (schema 2, actor `local-os-user`,
scope and device IDs, whether a label was and is set, never the label). Unlike
a label edit through the API, restore does not require Device Watch to be
turned on: it labels devices in the enrolled network's retained evidence
whether or not collection is running, and turns nothing on.

### Saved checks

Saved DNS and HTTPS checks are restored only into the current enrollment. A
check is **already saved** when an active selection in that scope has the same
settings (names compared in lowercase, as stored), and **repeated** when the
same settings appear earlier in the file. The settings tables allow 16 active
and 256 lifetime records per state directory; a check that would exceed either
is **skipped** in the plan rather than failing the apply. Restored checks go
through the same validation and creation path as `resolver-save` and the HTTPS
settings save, with new references and the same redacted
`resolver-configuration` or `https-configuration` audit. A restored check is
configuration only: it is not approved, scheduled or run.

### Apply

Apply first reads storage health and refuses, before writing anything, when the
database is at its quota or the state directory's volume is at or below the
128 MiB free-space threshold that storage health reports as pressure, or when
that volume's free space cannot be read. A platform without capacity
introspection is not refused, and quota pressure short of the quota is not.

It then writes everything in one SQLite transaction on a dedicated writer
connection, as batch ingestion does, opened with an immediate write lock so the
plan and the writes see one state. A transaction on the controller's shared
writer connection would absorb that connection's concurrent autocommit writes,
such as run audits, and roll them back with a failed restore. Any failure rolls
back every label, check and audit.

Restore never writes network scopes, sensors, automatic-check authorizations,
capability intents, identity corrections or evidence. The file's enrollment is
shown and compared, never applied.

## Limits and interpretations

- **"Currently linked" addresses.** Device Watch gives each claim and link a
  presence interval of minutes. Requiring an unexpired interval would export no
  address for any device not seen in the last few minutes, so the export counts
  every MAC claim still attributed to the device in retained evidence.
- **Retained evidence only.** A labeled device whose evidence has expired is not
  in the corrected view and is not exported, the same rule that decides whether
  its label can be changed.
- **The 100 latest evidence entries.** Addresses come from the bounded device
  detail read. A device with many recent claims may omit an older address.
- **Request time.** The export runs inside the local API's five-second request
  limit. The device bounds keep it there on ordinary state; a very large state
  fails rather than returning a partial backup.
- **Restore time and the write lock.** A restore has 15 seconds. Apply holds
  the database write lock while it plans and writes. A single-statement write
  elsewhere waits up to SQLite's five-second busy timeout; a transaction that
  has already read, such as a label edit, fails at once instead, and is not
  retried: Device Watch collects again on its next cycle, but a user's edit must
  be made again. A restore that runs out of time before committing is rolled
  back. If the commit happens but the reply is lost, the command reports a
  timeout; run the preview again to see the restored state (labels then read
  as unchanged and checks as already saved).
- **The enrolled network.** Saved checks are restored only into an enrolled
  network whose stored settings the save path accepts; otherwise they are
  skipped with a reason, as `resolver-save` would refuse them. Labels do not
  depend on it.
- **Unmatched labels are not kept.** A label for a device this state has not
  seen yet is reported and dropped; restore it again after Device Watch has
  seen the device. There is no pending-label store (ADR 0009, Consequences).
- **Preview and apply are separate reads.** State can change between the
  preview the user confirmed and the apply; the apply's result reports what it
  actually wrote.
- **Interrupted restore.** All-or-nothing behavior relies on the SQLite
  transaction and rollback journal. A write that fails part-way is tested; a
  process killed or a host losing power mid-apply is not.
- **Memory.** Each restore request holds the file, at most 4 MiB, in memory
  after authentication.

## Tests

- `internal/controller/backup`: round trip and canonical bytes; every refusal
  above, including newer-version ordering, case- and Unicode-folded names,
  digest mismatch and each value bound; and that no format field names a secret,
  credential, approval, enablement, sensor, scope, evidence or audit.
- `internal/controller/storage`: the snapshot across labeled, unlabeled,
  retired, other-scope, expired, merged and unmerged devices, batch-backed
  evidence, the eight-address cap and order, retired and other-scope settings,
  no enrollment, and the labeled-device bound. Restore: preview and apply
  agree; same-ID, hardware-address and merge-target matches; ambiguous
  (several devices, a shared address, two labels for one device), conflict,
  unchanged, retired, other-scope and unmatched labels; that each restored
  label has the user-edit audit and a second restore writes nothing; saved
  check dedupe against the enrolled scope and within the file, the global
  active limit, and the no-enrollment skip; full rollback when the last write
  fails (an injected trigger); the free-space and unreadable-capacity
  refusals; invalid input; and that no scope, sensor, authorization,
  identity correction, evidence or other audit kind is written.
- `internal/controller/localapi`: export's exact `{}` params; restore's exact
  `file_bytes` params and body length, a body larger than the request bound and
  bufio buffer, a file of exactly 4 MiB; authentication and a verified peer
  before anything reaches the handler; bounded handler time; and errors that
  do not leak content.
- `cmd/cozysoc`: the export handler's document, with no scope, sensor,
  selection, authorization, gateway or session-secret value in it; the export
  CLI's `0600` file, summary and privacy note, refusal to overwrite a file or
  follow a symbolic link, and argument checks. Restore: an export from one
  state previewed and applied to a "new Mac" with the same hardware under a new
  device ID, without creating an authorization or changing the enrollment; a
  different enrolled network reported; corrupt, newer, oversize, unknown-field
  and digest-mismatch files refused by both the controller handler (before
  storage is called) and the CLI (before the controller is contacted); the
  preview output; apply refused without a terminal before the controller is
  contacted; and apply only after the exact confirmation word.

Not tested: a restore on the reference Mac, a move between two real Macs, a
genuinely full volume, and a process killed or power lost mid-apply.
