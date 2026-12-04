# ADR 0011: Retention settings a household can change

- **Status:** Proposed
- **Date:** 2026-12-04
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #30
- **Requirements:** [SEC-020](../security/security-requirements.md), [SEC-030](../security/security-requirements.md)

## Context

The v0.1 gate needs user-facing retention settings; see "Privacy controls and
retention" in the [v0.1 gate status](../architecture/v0.1-gate-status.md).

The four retention classes have fixed durations:

| Class | Duration |
| --- | --- |
| ephemeral | 24 hours |
| short | 7 days |
| standard | 30 days |
| audit | 180 days |

Tools shows these durations but cannot change them.

Each record's expiry is an absolute time, written when the record is stored.
It is kept in SQLite columns and inside packed evidence batches, and readers
hide anything past it. Changing a duration therefore does nothing to records
already stored unless their expiry is rewritten. The duration is also copied
into each writer when the writer opens: the store, the Device Watch ingestor
and its stager each hold their own copy.

Some features read history over fixed windows:

- Device Watch identity continuity covers 7 days.
- Device activity history covers 7 days.
- Network quality history covers 24 hours.

A retention shorter than such a window would make those features fail without
saying why.

## Decision

### 1. What can be changed

A household picks the **standard** duration from presets: 7, 14, 30, 60 or 90
days. The default is 30 days.

Standard holds the evidence that identifies devices:

- Device Watch neighbor observations;
- IP and hardware-address identity claims;
- arrival findings; and
- automatic-check runs and cycles.

The 7-day minimum matches the identity continuity horizon and the device
activity window. Readers that cap a query at 31 days read whatever is retained,
so a shorter setting only narrows what they find. For example, restore matches
labels over a shorter span.

The other classes stay fixed in this version:

- **Ephemeral (24 hours).** It is already the shortest class, and the router
  neighbor and DNS query views that read it cover exactly 24 hours.
- **Short (7 days).** Coverage reads the newest Device Watch sample at any age.
  It says "no collection yet" once the last sample has expired, so a shorter
  setting would turn a weekend asleep into a false claim. A coverage marker
  that never expires would have to come first.
- **Audit (180 days).** It records approvals, revocations and identity
  corrections ([SEC-030](../security/security-requirements.md)). The
  automatic-check authorization schema also derives revocation-audit expiry
  from it.

### 2. One live setting for every writer

The settings live in one controller-owned table, which the controller reads
when it starts. Every writer and stager reads the current duration from one
shared, synchronized policy when it computes an expiry. It does not keep a copy
taken when it opened.

A change commits to the table and updates the shared policy while the store
holds out evidence writes, so no write can compute an expiry from the old
duration after the change commits. Rewriting stored records starts only after
that. Records written from then on already use the new duration.

Each change writes a `retention-settings` audit with the old and new
durations.

### 3. Shortening applies to what is stored

A shorter duration applies to existing standard-class records. Each one expires
at the earlier of its stored expiry and its own time plus the new duration. A
record's own time is the time of its event:

| Record | Own time |
| --- | --- |
| Observation | Ingestion time |
| Identity claim | Observation time |
| Finding | Creation time |
| Audit event of class standard | Occurrence time |
| Automatic-check cycle | Start time |

Packed batch records use the same fields inside the batch. Shortening never
extends anything.

The rewrite runs in bounded steps, and a restart resumes it:

- **Plain tables** are updated with SQL `UPDATE`. Audit events are filtered by
  `retention_class`, because audit-class and standard-class rows share the
  table.
- **Packed evidence** goes through the shared batch rewrite path. That path
  keeps the record, lookup and batch-summary expiries equal.
  - A cursor over a frozen upper batch ID handles batches that the clamp
    itself splits.
  - Pruning and deletion also rewrite batches through the same path, and can
    split an unclamped batch past the frozen bound. While a change is being
    applied, that path therefore clamps every record it rewrites to the
    target.
  - The apply ends with a sweep over the batch-summary expiry columns. It
    finds any batch whose latest expiry is still beyond the target, and
    clamps it before the change is reported as done.
- **Automatic-check cycles** need a schema migration first. Their update
  trigger refuses any change to expiry, and refuses every update to a finished
  cycle. The new trigger has two separate branches, each with tests:
  - finishing a cycle, as today, with its expiry unchanged; and
  - an expiry-only decrease, on a finished or unfinished cycle, with every
    other column unchanged.

The target duration, the apply state and the cursor are stored with the
setting. Because the clamp only ever lowers an expiry, repeating a step is
harmless. Until every step is done, Tools says the change is being applied.
Records already past their new expiry disappear from views as each step
commits, and retention pruning removes them afterwards. Each step commits a
storage event with counts.

### 4. Lengthening applies to new records

A longer duration applies only to records written after the change. Existing
records keep their expiry. A record is never revived, or kept longer than the
setting in force when it was written. Records written together in one
transaction (an observation with its claims and finding) therefore stay
consistent with each other.

The confirmation says this, and shows database use against the 1 GiB limit,
because longer retention uses more of it.

Restore (ADR 0009) does not carry retention settings in this version.

### 5. Interfaces

- **Native methods:**
  - read the setting and any change in progress;
  - preview a change, returning counts of records it would expire now and a
    single-use review ID; and
  - apply a change, consuming that review ID.
- **CLI:** `cozysoc storage retention` shows the setting.
  `cozysoc storage retention set standard DURATION` previews a change. Adding
  `--apply` asks for typed confirmation in a foreground terminal.
- **Browser:** the Tools storage section edits the setting with the same
  preview and confirmation, through the authenticated mutation path.

## Consequences

- Readers keep using stored expiry and need no new rule.
- Writers stop copying retention durations when they open.
- The batch rewrite path gains an expiry-clamp operation.
- A schema migration relaxes the cycle update trigger, allowing an expiry to
  decrease and nothing else.
- Tests check the presets against the windows named above. A future feature
  that reads standard records over a longer window must raise the minimum
  preset.

## Alternatives considered

- **Computing expiry at read time from the current setting.** No rewrite, but
  every reader and the pruner would need a second rule. A missed reader would
  show evidence past its retention.
- **Clamping from the stored expiry minus the old duration.** This matches the
  write-time base, but after a lengthening followed by a shortening it would
  expire records written under the older setting far too early.
- **Lengthening existing records too.** This would keep data longer than the
  setting it was collected under, and it cannot revive what was already
  pruned.
- **Making every class adjustable now.** The short class needs a durable
  coverage marker first. Audit adjustment would weaken the record of approvals
  and revocations, and it conflicts with the authorization schema's expiry
  rule.
