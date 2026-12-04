# ADR 0009: Back up and restore settings and device labels

- **Status:** Proposed
- **Date:** 2026-12-04
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #30
- **Requirements:** [SEC-033](../security/security-requirements.md)

## Context

The v0.1 gate needs a versioned backup of settings and device labels, and a
restore that checks schema and corruption, excludes credentials by default, and
never clones trust (see the [v0.1 gate status](../architecture/v0.1-gate-status.md),
"Backup and restore"). Today a household that moves to a new Mac, or loses its
state directory, re-enrolls its network, re-labels every device and re-saves
every selected check by hand. Devices and Activity offer JSON exports of what
is on screen, but they are not restorable.

What a household would lose is small and hand-made: device labels, saved DNS
and HTTPS check settings, and which network it enrolled. Evidence and history
are large, expire on their own, and describe a past network; they are not part
of this decision.

## Decision

### 1. What a backup contains

A backup is one JSON file, `cozysoc-backup` format version 1, written by the
controller from one read-only snapshot:

- **Device labels:** each labeled, non-retired device's label, its device ID,
  and up to eight of the hardware (MAC) addresses currently linked to it.
- **Saved checks:** each active DNS and HTTPS check selection's settings, as
  `resolver-save` and the HTTPS settings accept them.
- **Enrollment, as information:** the enrolled interface name and prefixes. It
  is shown on restore but never applied: enrollment stays an explicit step.
- **Provenance:** the time it was written, the controller version and the
  storage schema version.

A SHA-256 digest of the canonical content is stored in the file. It detects
corruption and truncation, not deliberate tampering: anyone who can edit the
file can recompute it.

### 2. What a backup never contains

Credentials and Keychain items; evidence, observations, findings and audit
history; automatic-check approvals; Device Watch enablement; sensor
registrations and their trust; the browser session or controller secret. A
backup holds household identifiers (labels and hardware addresses) and is
disclosed as such; it is not encrypted in this version because it holds no
secrets. Encrypted backups and history export are later work under #30.

### 3. Restore

`cozysoc backup restore FILE` previews by default: it validates the file
(format, version, digest, bounds, every field) and lists what would change,
what conflicts and what cannot be matched. Nothing is written. Applying it
(`--apply`, in a foreground terminal) writes everything in one SQLite
transaction, after checking free space, so an interrupted or failed restore
leaves nothing partly applied.

- **Labels** go to the device with the same ID (a restore onto the same
  state), otherwise to the one device currently linked to one of the saved
  hardware addresses. A device with no match, more than one match, or a
  different label already is reported and left alone.
- **Saved checks** are restored into the current enrollment only, and only
  when no identical active selection exists. Without an enrollment they are
  reported and skipped.
- Restore never enrolls a network, enables a capability, restores an
  approval or registers a sensor. Any of those needs its own explicit step
  afterwards, as SEC-033 requires.

A file over the size bound, malformed JSON, a newer format version, an
unknown field or a digest mismatch is refused before restore reads or applies
anything else.

## Consequences

- New native methods for export and restore preview/apply, a `cozysoc backup`
  command, and later a browser view; one restore transaction in storage.
- Labels for devices the new Mac has not seen yet are reported as unmatched
  rather than kept for later; a pending-label store can be added if that proves
  painful.
- The browser's existing Devices and Activity exports stay as they are.

## Alternatives considered

- **Copying the SQLite file.** Simple, but it carries history, approvals and
  sensor identities across hosts, which SEC-033 forbids, and it ties the
  backup to one schema version.
- **Restoring evidence and history.** Large, mostly expired soon after
  restore, and it would present another network's past as this one's.
- **Encrypting every backup.** Nothing in this version needs a secret, and a
  password adds a recovery problem with no protection gained; it belongs with
  history export or credential backup.
