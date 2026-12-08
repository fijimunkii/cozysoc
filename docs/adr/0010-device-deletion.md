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
observation or one claim, but no live action uses them. The device primitive
also deliberately keeps the device's original observations and identity
claims, so its hardware and IP addresses would survive the deletion.

Device Watch groups evidence into batches per source and exact set of linked
(address, device) pairs. A device with stable addresses fills a few hundred
batches in 30 days. One that changes addresses, for example through rotating
IPv6 addresses, fills more. The device primitive stops at 1,024 batches. The
claim primitive scans every batch for each claim. Deleting everything in one
transaction would sometimes be refused, and it would hold the writer for the
whole deletion.

## Decision

### 1. What deleting a device removes

Deleting a device removes these from the controller's database:

- the device row and its label;
- every link to it, in both evidence formats;
- every identity claim (hardware or IP address) linked to it;
- unlinked claims in the same network that carry one of its hardware
  addresses. These are sightings Device Watch could not assign because more
  than one device matched. Any other device that shares the address loses them
  too; they were not part of its view, but the preview says so;
- each original observation that supplied a removed claim, once it has no
  claim left; and
- findings that cite a removed observation (today only arrival findings do).

### 2. What it leaves, and says so

The preview names each of these before the person confirms:

- **Audit history.** Audits keep their records until they expire (180 days by
  default):
  - label, identity-correction and deletion audits name the device ID;
  - a split audit names the observation it split; and
  - acknowledgement audits name the arrival finding.

  These IDs are digests of what was observed, not addresses, but anyone who
  already has the address could confirm a guess against them.
- **Saved checks and automatic checks.** If the device's address is the
  gateway, a saved DNS or HTTPS check target, or an automatic-check target, the
  setting and its run history keep that address. The preview names any that
  match the device's current addresses. An address the device used earlier can
  remain in run history without being named. Deleting the device does not
  retire them.
- **Other sources.** Router neighbor reports and DNS query observations are
  matched to devices by address when read, not by link. Deleting a device does
  not delete them; they expire on their own retention.
- **Other records of the same device.** Device Watch makes a new device record
  after a seven-day gap. An earlier or later record that shares a hardware
  address is a separate device and keeps it.
- **Files outside the controller,** such as saved exports and backups, are the
  person's to delete. Restoring a backup made before the deletion applies its
  label again to a device that has one of the same hardware addresses.
- **Disk contents.**
  - Evidence batches are rewritten every time a sighting is appended. Earlier
    copies can stay in free pages inside the database file until the space is
    reused.
  - From this change on, every writer connection uses SQLite `secure_delete`,
    which overwrites pages as they are freed. Pages freed earlier, filesystem
    blocks from the rollback journal, APFS snapshots and Time Machine can still
    hold copies.
  - This is not forensic erasure (a #30 non-goal).
- **It can come back.** If Device Watch is on and the device is still on the
  network, its next sighting creates a new, unlabeled device and may raise a new
  arrival finding. The new device usually has a new ID. Deletion does not block
  a device: a block list would itself have to keep the address.

### 3. Corrections first

A device that is part of a merge or a split cannot be deleted. The preview names
the correction, and the person undoes it first. Each undo writes its own audit,
and no correction is left pointing at a deleted device.

### 4. Deleting in steps that survive a restart

1. **Accept.** In one transaction, the controller checks the device and its
   corrections, sets `devices.retired_at_ns`, records a pending deletion with
   the device's hardware addresses, and writes a `device-deletion` audit with
   the device ID.
   - Every reader treats a retired device as gone, whatever time it is asked
     about.
   - The arrival inbox resolves each finding's device through its evidence.
     It hides a retired device's findings, and acknowledgement refuses them.
     Today neither checks the device, so both change.
   - Device Watch matching never links any sighting to a retired device, even
     one captured before acceptance.
   - Ingestion never writes a link to a retired device. A re-collection within
     the same minute can plan the same device ID, because device IDs derive
     from the observation. That sighting is stored unlinked and, because it
     carries a deleted hardware address, the worker removes it.
   - Backups skip it.
   - Label, merge, split and restore already refuse a device that is not in
     the current view, so nothing new can reference it.
2. **Remove.** A controller-owned worker removes evidence in bounded
   transactions on its own pinned writer.
   - Each transaction removes whole observations: the observation, its claims
     and links to this device, and the findings that cite it, together. A
     crash can never leave an observation that can no longer be traced back
     to the device.
   - Each transaction commits on its own and leaves storage valid.
   - After a crash or restart, the worker resumes from whatever links, routes
     and matching unlinked claims are left.
3. **Finish.** When nothing names the device and no unlinked claim carries one
   of its recorded hardware addresses, one transaction:
   - deletes the device row;
   - clears the stored addresses from the deletion record;
   - marks the deletion complete with counts; and
   - writes the completing audit.

   The record keeps only the device ID and counts, and expires with the audit
   retention.

A step that finds corrupt evidence or exhausts its work budget stops and
retries later with backoff. The device stays hidden and storage health reports
the deletion as stuck, with the error class. A stuck deletion is never reported
as complete. Until it finishes, the pending record keeps the device's hardware
addresses, and the status says so. While it is pending or stuck, replay repair
also skips any legacy sighting that carries one of those addresses, including
one belonging to another device that shares the address.

Unlinked sightings are found through the unlinked group of each source in the
scope. Each group holds every ambiguous sighting from that source, so a very
large group can exhaust the budget and leave the deletion stuck. Two surviving
devices that share an address can keep adding ambiguous sightings while the
deletion runs. Finish waits until none is left, so the deletion may also show
as stuck.

### 5. Interfaces

- **Native methods:**
  - a preview that returns the device, its corrections, what will be removed,
    what remains (section 2) and a single-use review ID;
  - a delete that consumes that review ID; and
  - a status that lists pending, stuck and recent deletions.
- **CLI:** `cozysoc device delete DEVICE` previews the deletion. With
  `--apply`, it asks for typed confirmation in a foreground terminal.
- **Browser:** device detail gets a Delete action that shows the same preview
  and confirmation through the authenticated mutation path.

### Amendment (2026-12-08): devices in retired networks

Deletion first looked only in the enrolled network, so a device recorded only
in a network that was later retired could never be deleted: retention expires
its evidence, but not its device row or label. Deletion now also resolves the
device in the retired Device Watch network that names it, and
`networks.retired` and `networks.retired-devices` list those networks and
page through their devices so a person can find
it. The review binds the network and whether it was retired, and is checked
again inside the accepting transaction. A device that more than one network
names is refused, because removal works by device ID in every network.
Corrections still come first: undoing a merge or split also works in a retired
network, so section 3 holds there too. A device whose evidence has all expired
is still not reachable; see [device
deletion](../development/device-deletion.md#retired-networks).

## Consequences

- One new storage table holds deletion records.
- Readers and Device Watch matching change so that any retired device is
  excluded, not only one retired before the time asked about.
- A new bounded primitive removes a device's observations, together with their
  claims, links and findings, batch by batch. It finds them through the
  device's routes, and through the unlinked group of each source in the
  scope. The
  existing per-claim scan is not reused.
- Every writer connection turns on `secure_delete`.
- Deletion is not instant on disk. Status shows progress, and counts are
  reported only once the deletion is complete.

## Alternatives considered

- **One transaction.** Simple and atomic, but it refuses devices with many
  addresses and holds the writer throughout.
- **Deleting the device and links only.** This is what the existing primitive
  does. It leaves behind the addresses, which a person deleting a device wants
  gone.
- **Waiting for expiry.** Not a control: the device row and label never expire.
- **Deleting merged or split devices together.** This would remove a device the
  person did not pick, or rewrite another device's history without an undo.
- **`VACUUM` after each deletion.** It would rewrite the whole database and need
  free space equal to its size. Periodic compaction can be a later storage
  setting.
