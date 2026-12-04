# ADR 0011: Retention settings a household can change

- **Status:** Proposed
- **Date:** 2026-12-04
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #30
- **Requirements:** [SEC-020](../security/security-requirements.md), [SEC-030](../security/security-requirements.md)

## Context

The v0.1 gate needs user-facing retention settings (see the [v0.1 gate
status](../architecture/v0.1-gate-status.md), "Privacy controls and
retention"). Today the four retention classes have fixed durations: ephemeral
24 hours, short 7 days, standard 30 days, audit 180 days. Tools shows them but
cannot change them.

Each record's expiry is written as an absolute time when the record is stored,
in SQLite columns and inside packed evidence batches, and readers hide anything
past it. Changing a duration therefore does nothing to records already stored
unless their expiry is rewritten. Some features also read history over fixed
windows: Device Watch keeps a device's identity across hardware-address
sightings for 7 days, device activity history covers 7 days, and network
quality history covers 24 hours. A retention shorter than such a window would
make those features fail without saying why.

## Decision

### 1. What can be changed

A household picks from presets for two classes. Each preset is at least as
long as every window that reads that class:

| Class | Holds | Presets | Default |
| --- | --- | --- | --- |
| short | Device Watch coverage samples; only the latest one, within minutes, is read back | 1, 3, 7, 14 days | 7 days |
| standard | Device Watch neighbor observations, identity claims and arrival findings; automatic-check runs and cycles | 7, 14, 30, 60, 90 days | 30 days |

Standard's 7-day minimum is Device Watch's identity continuity horizon and the
device activity history window. Short must not exceed standard.

Two classes stay fixed in this version:

- **Ephemeral (24 hours).** It is already the shortest class, and the router
  neighbor and DNS query views that read it cover exactly 24 hours.
- **Audit (180 days).** It records approvals, revocations and identity
  corrections ([SEC-030](../security/security-requirements.md)). The
  automatic-check authorization schema also derives revocation-audit expiry
  from it.

### 2. Shortening applies to what is stored

A shorter duration applies to existing records. Each record of that class
expires at the earlier of its stored expiry and its own time plus the new
duration. Its own time is when it was observed, sampled or occurred.

A record written under an even shorter earlier setting keeps its earlier expiry.
Shortening never extends anything.

The rewrite runs in bounded, resumable steps on the controller's own writer:

- SQL `UPDATE` for the plain tables;
- the shared batch rewrite path for packed evidence.

Until every step is done, Tools says the change is being applied. Records
already past the new expiry are hidden as each step commits, and retention
pruning removes them afterwards. Each step commits a storage event with counts.

### 3. Lengthening applies to new records

A longer duration applies only to records written after the change. Existing
records keep their expiry: a record that would have expired is not brought back
or kept longer than the setting in force when it was written. The confirmation
says so. It also shows the current database use against its 1 GiB limit,
because longer retention uses more of it.

### 4. Storage and audit

The settings live in one controller-owned table. The controller reads it when
it starts, and a change takes effect for new writes when its transaction
commits. Each change writes a `retention-settings` audit with the old and new
durations.

Restore (ADR 0009) does not carry retention settings in this version.

### 5. Interfaces

- **Native methods:**
  - read the settings and any change in progress;
  - preview a change, returning per-class counts of records it would expire now
    and a single-use review ID;
  - apply a change, consuming that review ID.
- **CLI:** `cozysoc storage retention` shows the settings. Adding `set CLASS
  DURATION` previews a change, and `--apply` asks for typed confirmation in a
  foreground terminal.
- **Browser:** the Tools storage section edits the settings with the same
  preview and confirmation, through the authenticated mutation path.

## Consequences

- Readers keep using stored expiry and need no new rule.
- The batch rewrite path gains an expiry-clamp operation, beside its existing
  pruning and deletion uses.
- The windows named above become constraints that tests check against the
  presets. A future feature that reads a class over a longer window must raise
  that class's minimum preset.

## Alternatives considered

- **Computing expiry at read time from the current setting.** No rewrite, but
  every reader and the pruner would need a second rule, and a missed reader
  would show evidence past its retention.
- **Lengthening existing records too.** It would keep data longer than the
  setting it was collected under, and it cannot revive what was already
  pruned.
- **Free-form durations.** These need more validation and testing than
  presets, for no clear household benefit.
- **Making audit adjustable.** That would weaken the record of approvals and
  revocations, and conflicts with the authorization schema's expiry rule.
