# ADR 0010: Delete a device and the evidence that identifies it

- **Status:** Proposed
- **Date:** 2026-12-04
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #30
- **Requirements:** [SEC-020](../security/security-requirements.md), [SEC-030](../security/security-requirements.md)

## Context

The v0.1 gate needs per-item deletion (see the [v0.1 gate
status](../architecture/v0.1-gate-status.md), "Privacy controls and
retention"). Storage has reserved primitives that delete a device's links, one
observation or one claim, but no live action uses them, and the device primitive
deliberately keeps the device's original observations and identity claims, so
its hardware and IP addresses would survive the deletion.

The primitives were also bounded for a different job. Device Watch writes about
one batch of up to 100 records a minute, so a device seen for 30 days appears in
tens of thousands of batches; the device primitive stops at 1,024 and the claim
primitive scans every batch per claim. A deletion that has to finish in one
transaction would refuse exactly the devices a household most wants to remove.

## Decision

### 1. What deleting a device removes

Deleting a device removes, from the controller's database:

- the device row and its label;
- every link to it, in both evidence formats;
- every identity claim (hardware or IP address) linked to it;
- each original observation that supplied those claims once it has no claim
  left; and
- arrival findings whose only evidence was those observations.

The device leaves Devices, device detail, Activity and backups as soon as the
deletion is accepted, before the evidence is gone.

### 2. What it leaves, and says so

The confirmation states each of these before the person confirms:

- **Audit history** keeps its records until they expire (180 days by default):
  label and identity-correction audits name the device ID, and a split audit
  names the observation it split, whose ID contains a hardware address.
- **Other sources** match devices by address when read, not by link: router
  neighbor reports and DNS query observations are not deleted and expire on
  their own retention.
- **Files outside the controller**, such as saved exports and backups, are the
  person's to delete.
- **Disk contents:** the deleting connection uses SQLite `secure_delete`, but
  this is not forensic erasure (#30 non-goal); copies can remain in filesystem
  blocks, snapshots and Time Machine.
- **It can come back:** if Device Watch is on and the device is still on the
  network, its next sighting creates a new, unlabeled device with a new ID and
  may raise a new arrival finding. Deletion does not block a device; a block
  list would itself have to keep the address.

### 3. Corrections first

A device that is part of a merge or a split cannot be deleted. The preview names
the correction, and the person undoes it first. Each undo writes its own audit,
and no correction is left pointing at a deleted device.

### 4. Deleting in steps that survive a restart

1. **Accept.** In one transaction, the controller checks the device and its
   corrections, marks it retired with a pending deletion record, and writes a
   `device-deletion` audit with the device ID. From then on, readers hide it,
   backups skip it, and Device Watch never links a new sighting to it.
2. **Remove.** A controller-owned worker removes its evidence in bounded
   transactions on its own pinned writer. Each transaction commits on its own
   and leaves storage valid. After a crash or restart, the worker resumes from
   whatever is left.
3. **Finish.** When no link or route names the device, one transaction deletes
   the device row and its remaining claims, marks the deletion complete with
   counts, and writes the completing audit.

Bounded per-step work keeps Device Watch ingestion and retention running between
steps. A step that finds corrupt evidence stops with an error status, keeps the
device hidden and retries later. It never reports completion.

### 5. Interfaces

- **Native methods:** a preview that returns the device, its corrections, what
  will be removed, what remains, and a single-use review ID; a delete that
  consumes that ID; and a status that lists pending and recent deletions.
- **CLI:** `cozysoc device delete DEVICE` previews. Adding `--apply` asks for
  typed confirmation in a foreground terminal.
- **Browser:** device detail gets a Delete action that shows the same preview
  and confirmation through the authenticated mutation path.

## Consequences

- One new storage table for deletion records, and changes so that matching and
  readers skip retired devices.
- A new bounded primitive that removes a device's links, claims and emptied
  observations together, batch by batch. The existing per-claim scan is not
  reused for this.
- Deletion is not instant on disk. Status shows progress, and deletion counts
  are only reported once complete.

## Alternatives considered

- **One transaction.** Simple and atomic, but it refuses any long-lived device
  or holds the writer for a long time.
- **Deleting the device and links only.** The existing primitive does this. It
  leaves the addresses behind, which is what a person deleting a device wants
  gone.
- **Waiting for expiry.** Not a control: the device row and label never expire.
- **Deleting merged or split devices together.** This would remove a device the
  person did not pick, or rewrite another device's history without an undo.
