# Settings and device-label backup

[ADR 0009](../adr/0009-settings-and-label-backup.md) defines a versioned backup
of device labels and saved checks. The export half is built: the controller
writes a `cozysoc-backup` file on request. Restore is not built yet; nothing
reads a backup back into a state directory, and the v0.1 "Backup and restore"
gate stays open until it is ([gate status](../architecture/v0.1-gate-status.md)).

## Command

```sh
cozysoc backup export [--state-dir PATH] FILE
```

The command asks the running controller for a backup, checks the reply with the
same strict decoder a restore will use, and writes it to `FILE`:

- `FILE` is created with mode `0600` and exclusive create: an existing file, or
  a symbolic link at that path (even a dangling one), is refused before the
  controller is contacted and again at create time. Nothing is ever overwritten.
- A failed write removes the partial file.
- It prints the number of device labels and saved DNS and HTTPS checks, the
  enrolled network as information, and a privacy note: the file contains device
  names and hardware (MAC) addresses, contains no passwords, keys or other
  credentials, and is not encrypted. Labels and addresses are not printed.

Export changes nothing in the controller and writes no audit event.

## Native method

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
value. The CLI applies it to the controller's reply before writing.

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

## Tests

- `internal/controller/backup`: round trip and canonical bytes; every refusal
  above, including newer-version ordering, case- and Unicode-folded names,
  digest mismatch and each value bound; and that no format field names a secret,
  credential, approval, enablement, sensor, scope, evidence or audit.
- `internal/controller/storage`: the snapshot across labeled, unlabeled,
  retired, other-scope, expired, merged and unmerged devices, batch-backed
  evidence, the eight-address cap and order, retired and other-scope settings,
  no enrollment, and the labeled-device bound.
- `internal/controller/localapi`: exact `{}` params, authentication and a
  verified peer, bounded handler time, and errors that do not leak content.
- `cmd/cozysoc`: the handler's document, with no scope, sensor, selection,
  authorization, gateway or session-secret value in it; the CLI's `0600` file,
  summary and privacy note, refusal to overwrite a file or follow a symbolic
  link, and argument checks.
