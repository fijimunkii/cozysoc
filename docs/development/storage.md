# Normalized local storage v1

Issue #10 established the controller-owned persistence and ingestion contract for normalized Cozy SOC evidence. #10 is complete; later coverage and operational-health work builds on that contract without reopening it.

## Boundaries

The database is an implementation detail of the controller. Renderers, engines, integrations, and future sensors do not open the SQLite file directly.

The store uses one dedicated controller connection and rollback journaling. This is a correctness baseline, not a claim that rollback mode will always outperform WAL. #29 owns workload measurements before a journal-mode change.

State-directory arguments are literal filesystem paths, including relative paths and names containing spaces, `?`, `#`, or `%`. Both the writer and the separately owned read-only gateway-history pool encode an absolute file URI at the SQLite boundary. State-directory text cannot supply SQLite connection options; the history pool adds its own fixed `mode=ro` option.

## Logical model

The v1 schema persists:

- enrolled `NetworkScope` records;
- `Sensor` observation points;
- immutable normalized `Observation` records;
- user-facing `Device` records;
- immutable temporal `IdentityClaim` evidence;
- separate temporal device↔claim links with inferred/user authority;
- `CoverageSample` evidence envelopes;
- `Finding` records plus observation evidence references;
- security-relevant `AuditEvent` records;
- ingestion checkpoints for safe restart/replay;
- storage/retention events so expired or dropped evidence is observable; and
- standing authorizations for automatic network-quality checks and the cycles
  they run (schema v8, below).

`Activity` remains a query projection over observations and temporal device links. It is not stored as a second copy of the same event stream.

## Observation idempotency

Every normalized observation has both a Cozy SOC ID and a source identity tuple:

`(sensor_id, source_stream, source_key)`

That tuple is unique in SQLite. An adapter should use an upstream event ID when available; otherwise it must derive a stable source key from the source record rather than generating a new random value on every replay.

`source_event_id` is retained separately for upstream provenance. `source_time` may be missing, skewed, or out of order; Cozy SOC also records its own trusted ingestion time. Clock disagreement is evidence, not a reason to reorder or discard the source event.

## Bounded ingestion

Live evidence enters storage through a bounded controller-owned ingestion queue. The default capacity is 256 records and the implementation refuses capacities above 8192.

The normal `Submit...` methods apply backpressure by waiting for queue capacity until the caller context ends. Callers that explicitly choose non-blocking observation submission receive `ErrQueueFull` rather than silent loss.

Every accepted record receives an `IngestionReceipt`. The receipt completes only after the storage operation finishes, so a producer may batch asynchronously and still wait at a durability boundary when needed. Receipt results distinguish a newly inserted observation from a replay that was deduplicated.

Observation checkpoints are advanced only after the observation insert succeeds. If the observation was already present because of replay, the checkpoint is still advanced. Therefore a crash between the original observation write and checkpoint write is recoverable by replay rather than creating duplicate evidence.

The queue publishes bounded in-memory statistics for accepted, processed, deduplicated, rejected, dropped, and failed records. Queue-overflow and storage-write failure episodes use a small reserved internal event lane and become `ingestion-backpressure` or `ingestion-write-failed` storage events. These events never contain the rejected observation payload or a raw driver/database error.

### Measured latency

Each successful channel acceptance has a synchronized acceptance timestamp. The single worker waits for that acceptance marker before it begins processing, so the timing boundary is the real accepted queue entry rather than the caller's submission attempt.

For successfully durable records the controller measures:

- queue wait: accepted → processing start;
- processing duration: processing start → storage completion; and
- durable latency: accepted → successful storage completion.

The initial lag threshold is 5 seconds, anchored conservatively to half of the existing 10-second per-storage-operation timeout. It is an implementation warning threshold, not a measured hardware SLO. #29 remains responsible for named-workload calibration.

Current latency state can be:

- `idle` — no pending work and no recent successful latency sample;
- `current` — recent/pending work remains below the lag rule; or
- `lagging` — the oldest accepted pending item is at least 5 seconds old, or three consecutive recent successful durable completions each took at least 5 seconds.

Successful latency samples remain current for one minute. Quiet pipelines therefore age old measurements to `idle` instead of staying degraded from historical slowness. A later fast successful write resets the slow streak. Failed writes are removed from the pending timing set but do not become successful durable-latency evidence.

Queue utilization remains separate: depth at or above 75% sets a queue-pressure diagnostic, but high utilization alone no longer fails ingestion health. This avoids using queue depth as a proxy for slowness when accepted records are still reaching durable storage promptly.

Current ingestion health states are therefore:

- `current` when no current measured lag, backpressure, or write failure is established;
- `lagging` while the measured durable-latency rule is tripped;
- `backpressure` while the current saturation episode is dropping/rejecting evidence;
- `write-failed` while a generic current storage-write failure is active;
- `storage-full` when the current write failure carries SQLite's typed `SQLITE_FULL` result code; and
- `closing` / `closed` during shutdown or disconnection.

The SQLite-full classifier uses the driver's typed error code rather than matching human-readable database error text. The active failure stores only a bounded class such as `sqlite-full`; raw database errors are not copied into storage events or the coverage API.

A `storage-full` ingestion episode remains degraded until a later storage operation succeeds. Current filesystem or quota capacity may recover first, but Cozy SOC does not claim the write path recovered until a successful write proves it. Cumulative dropped/failed totals remain visible for diagnostics after recovery without permanently poisoning current health.

Shutdown stops new submissions and drains all already-accepted records. A shutdown context may time out, but the ingestor does not silently discard the remaining accepted queue when that happens.

## Bounded queries

Observation history queries are always scoped to one enrolled network. They use keyset pagination over trusted controller ingestion time, default to a 24-hour window, reject windows over 31 days, and cap pages at 200 records.

The query layer filters logically expired evidence even before a retention-prune pass physically removes it. Optional sensor and observation-kind filters remain parameterized SQL values rather than dynamic SQL identifiers.

Device listing is also network-scoped and temporal. A device appears only when retained identity evidence and a device↔claim link are valid at the requested time. Overlapping links are not collapsed: if current evidence genuinely supports two possible devices, both remain visible until later evidence or an audited user correction resolves the ambiguity.

## Temporal identity

Identity is deliberately not represented as `device.mac` or `device.ip`.

An identity claim records that a specific source observed a scoped value at a time. Address-like claim values are canonicalized before persistence. IPv4/IPv6 values are always scoped to the enrolled network, so identical RFC1918 addresses on different networks are unrelated unless other evidence links them.

A device↔claim link is a separate temporal assertion with:

- validity interval;
- confidence;
- `inferred` or `user` authority;
- a reason; and
- optional direct observation evidence.

This makes DHCP reuse and merge/split corrections representable without rewriting the original claim. User labels live on the `Device`, not inside inferred hostname/service claims.

A device with `retired_at_ns` set is being deleted, and every reader treats it as gone whatever time it is asked about: device lists, detail, activity, scope membership and Device Watch matching exclude it in both storage formats. Ingestion never links new evidence to it, the arrival inbox hides findings whose evidence links only to retired devices, acknowledgement refuses them, and backups skip it.

## Automatic check authorizations

Schema v8 adds the storage for automatic network-quality checks
([ADR 0008](../adr/0008-automatic-network-quality-checks.md)). Nothing writes it
yet; the scheduler and approval flow come later.

- `automatic_check_authorizations` holds standing authorizations: scope,
  optional resolver selection, gateway address, a per-authorization key, the
  keyed digest of the network attachment (never the router's MAC address), the
  reviewed fingerprint and the 15-minute interval. Triggers enforce that at
  most one is active, that its scope and selection are active when it is
  created, and that it is immutable apart from a one-way revocation. An
  existing ID can never be inserted again, so `INSERT OR REPLACE` cannot
  revive a revoked row. Rows are never deleted; at most 256 can ever exist.
- Creation and revocation write `automatic-check-authorization` audits in the
  same statement. Retiring the scope or the resolver selection revokes the
  authorization in the retiring statement, with reason `scope-retired` or
  `selection-retired` and the controller as actor. Every revocation renews
  the row's audit expiry to the revocation time plus the audit retention it
  was created with, so the revocation audit outlives an authorization that
  stood longer than that retention.
- `automatic_check_cycles` records each cycle's start (with the boot session
  and suspend-aware uptime, for spacing cycles across restarts) before any
  send, then its summary once; an existing cycle ID cannot be inserted again.
  A start is accepted only for an active
  authorization on an unretired scope. Cycle records use `standard` retention
  and are pruned with the other expiring tables. A cycle is immutable apart
  from finishing it once with its expiry unchanged and, since schema 10, an
  expiry-only decrease by a retention clamp. The latest cycle is the most
  recently inserted one, not the latest wall-clock start, so a clock step
  cannot reorder cycles.

Since schema 12, an authorization also records whether it includes router
names (`router_names`, 0 or 1), immutably, and its creation audit carries it.
An authorization from before schema 12 reads as not including them.
Replacing an authorization ([ADR 0013](../adr/0013-router-device-names.md) §1)
revokes the active one, with reason `user`, and inserts the new one in one
transaction; it changes nothing if the active authorization is not the one
replaced.

## Router names

Schema 12 adds two tables for [router names](router-names.md), apart from
identity claims so that no presence, membership, detail, matching or split
reader ever sees them:

- `device_router_names` keeps one row per device and address the router was
  asked about: the scope, the address, the name and when it was learned. The
  table refuses a name that is not 1 to 63 ASCII letters, digits, hyphens or
  underscores. A later name for the same pair replaces the row; a later "no
  name" leaves it. The device list reads, in the same snapshot as the list,
  rows learned within the current standard retention, and shows the newest
  one, of the device or a device merged into it, whose address the row still
  lists.
- `router_name_lookups` keeps when each device and address pair was last
  asked, whatever the answer, only to space lookups.
- Both reference the device row with `ON DELETE CASCADE`, so completing a
  device's deletion removes them. A lookup result is stored only for a device
  that exists, is not retired and has no deletion record, on an unretired
  scope.
- The retention sweep deletes names older than the standard retention and
  lookup rows older than 24 hours. Each name keeps the standard-retention
  expiry it was written with; a read needs both that and the current
  retention, and a shortening lowers every stored name's expiry in the
  transaction that saves it, so a later increase does not bring it back. They are not part of a
  settings backup.
- Schema 13 adds `router_names_setting`, one row holding the device-names
  setting, on by default; changing it writes a `router-names-setting` audit.
- Schema 14 adds `device_announced_names`
  ([ADR 0014](../adr/0014-announced-device-names.md)): the name a device
  announced for its own address over multicast DNS, kept, read, pruned,
  clamped and deleted like router names, with a name of 1 to 63 bytes.

## Retention, database quota, and host-volume capacity

The store records an explicit expiry timestamp on evidence-bearing rows and has four internal retention classes. The initial durations are implementation defaults, not a permanent product promise:

- `ephemeral`: 24 hours;
- `short`: 7 days;
- `standard`: 30 days by default; and
- `audit`: 180 days.

### Retention settings

[ADR 0011](../adr/0011-retention-settings.md) makes the `standard` duration a
household setting. Storage can read, preview and apply it; the native methods,
`cozysoc storage retention` and the Tools storage section that change it are
described in [retention settings](retention-settings.md).

- **Presets.** The setting is one of 7, 14, 30, 60 or 90 days. The shortest is
  not below the 7-day Device Watch identity continuity horizon or the 7-day
  device activity history window; tests check both. The other classes stay
  fixed.
- **Storage.** Schema 10 adds a one-row `retention_settings` table. It holds
  the saved standard duration (none until the first change, which keeps the
  30-day default), the previous duration and change time, and the state of a
  change still being applied: `idle`, `applying` or `stuck`, the target, the
  clamp phase, its cursor and frozen upper bound, and for a stuck apply its
  error class, attempt count and next attempt time. The table refuses a
  duration that is not a preset. Restore does not carry the setting.
- **One live policy.** An open store keeps one synchronized retention policy.
  Every pinned writer, the batch stager and legacy repair opened from it share
  that policy and read it whenever they compute an expiry; none keeps a copy.
  The store loads the saved setting when it opens.
- **Changing it.** A change takes the policy's write lock, which waits for
  evidence writes in flight and holds out new ones: every writer that can store
  a `standard` expiry holds the read side from before it computes the expiry
  until its transaction ends. The change then commits the setting and a
  `retention-settings` audit (old and new durations) in one immediate
  transaction and updates the policy before it releases the lock. No record
  that commits after the change uses the old duration. Records written from
  then on expire at the write time plus the new duration.
- **Lengthening** applies only to records written afterwards. Stored expiries
  are not touched.
- **Replacing a change.** A change made while an earlier one is still being
  applied, stuck or not, replaces it: the clamp starts again from its first
  phase with the new target, whether that is shorter or longer. Records the
  earlier, shorter target already clamped keep their shorter expiry, because
  the clamp never extends one. Applying the duration already in force changes
  nothing, also while a change is being applied, and leaves a stuck apply
  stuck until its backoff passes.
- **Shortening** also applies to stored `standard` records. Each one expires at
  the earlier of its stored expiry and its own time plus the new duration. Own
  time is ingestion time for an observation, observation time for a claim,
  creation time for a finding, occurrence time for a `standard`-class audit
  event and start time for an automatic-check cycle. Batch records use the
  same fields. `RunRetentionApplyStep` clamps in bounded steps, each in its own
  immediate transaction with a `retention-clamp` storage event of counts:
  1,000 rows of one plain table per step (by rowid up to a bound frozen when
  the table's phase starts; `audit_events` and observations, claims and
  findings filtered to `standard`), then 32 batches per step up to a frozen
  batch ID through the shared batch rewrite path, then a sweep over the
  batch-summary expiry columns. The sweep selects every batch whose latest
  expiry is beyond its earliest own time plus the target, which is most
  batches that have received evidence since the change; it decodes each and
  rewrites only those that still hold an unclamped record. Only the end of
  the sweep returns the setting to `idle`. Steps only lower expiries, so
  repeating one is harmless, and a restart resumes from the stored phase and
  cursor. Records past their new expiry disappear from views as each step
  commits, and retention pruning removes them later.
- **New records during an apply.** A record written while a shortening is
  being applied expires at its write time plus the new duration, not its own
  time plus it. A claim whose observation time is older than its write time,
  such as one from a delayed or repaired sighting, can therefore keep an
  expiry above its own time plus the target until a batch rewrite or the
  final sweep lowers it. Legacy rows written after a table's bound was frozen
  are not lowered.
- **Stuck.** A step that fails rolls back. A busy database records nothing,
  and the step is retried. Any other failure, such as a batch that fails
  validation, marks the apply `stuck` with an error class
  (`corrupt-evidence`, `work-budget` or `storage`) and a backoff of one minute
  doubling to six hours. A step that overruns its deadline (one minute in the
  controller) is stuck as `work-budget`; a cancelled step, as at shutdown,
  records nothing. The mark is recorded only if the settings row still holds
  the change and position the step read: each change increments a
  `generation` counter, so a change that replaced it while the step failed
  is not marked, and the step reports itself superseded. If the mark itself
  cannot be written, the step reports a busy database and is retried. A stuck
  apply is still being applied: rewrites keep clamping, the setting stays in
  force, and a later change replaces it.
  `RetentionApplyHealth` reports the state, phase, attempts, error class and
  next attempt time, with no identifiers, in the storage overview.
- **Preview.** `PreviewRetentionChange` counts, in one read-only snapshot and
  per table, the visible `standard` records that a change would expire now. It
  decodes at most 4,096 candidate batches and then reports the batch counts as
  lower bounds.
- **Controller.** Storage signals the live controller's worker when a change
  that needs clamp steps commits. The worker also checks every minute, which
  retries a stuck apply once its backoff passes, and while a change is applying
  it runs one step every two seconds, or after five seconds when the database
  was busy. Its logs carry counts only. Shutdown waits for the step in
  progress.
- **Write contention.** Every transaction that reads before it writes begins
  immediately on its own pinned writer connection: batch ingestion, clamp,
  deletion, restore and retention steps, and the store mutations such as
  network enrollment and retirement, device labels, merges and splits, check
  settings and arrival acknowledgements. A writer that starts while another
  holds the write lock waits under the five-second busy timeout instead of
  failing at once, as a deferred transaction's promotion from reading to
  writing would, and it waits without holding the store's own connection,
  whose other statements would otherwise run inside its transaction.
- **Closing.** Every writer except batch ingestion's opens the database by
  path for one bounded step or mutation, so closing the store waits for
  writers in flight and refuses new ones: none writes after the store has
  closed. Batch ingestion keeps one writer for as long as Device Watch
  ingests, and its owner closes the ingestor before the store. If the
  ingestor does not finish within the controller's ten-second shutdown
  deadline, the controller abandons it before closing the store: the item in
  progress finishes, and every item still queued completes as not written,
  with nothing more recorded. That wait is bounded too: a write stalled past
  it, for example on a disk that stopped responding, may still commit as the
  controller exits, after the store has closed.

The current store hard-limits the main database with SQLite `max_page_count`; the default is the architecture target of 1 GiB. Transient filesystem overhead and sustained-growth behavior still require #29 measurement.

The authenticated Tools storage section reads the controller-owned store through `storage.overview` and shows active expiry durations, live page accounting, and a stored-record inventory. The inventory counts batch evidence records, separate observations and identity claims, coverage samples, findings, audits, selected-check settings (including retired records), and labeled device rows (excluding devices whose deletion is pending) from one read-only database snapshot. It also shows how many [device deletions](device-deletion.md) are pending or stuck, when the oldest stuck one was accepted and their error classes, without naming a device, and whether a [retention change](#retention-settings) is being applied: `retention_apply` is `idle`, `applying` with its phase and change time, or `stuck` with its phase, attempts, fixed error class and next attempt time. It names no record. A failure reading either summary marks only that summary unavailable, and the Tools page shows "Status unavailable" for it while the rest of the section stays readable. Batch records may retain identity claims after an observation expires. Counts include rows awaiting expiry cleanup and are not a per-class byte breakdown, a count of currently visible devices, or a complete inventory of transient files, settings, Keychain secrets, user-saved exports, or connected services. SQLite page use remains the authoritative database-size measure. The section also changes the standard [retention setting](retention-settings.md) through its own preview and confirmation; it does not offer backup or restore. A [settings and device-label backup](backup.md) can be exported and restored from the command line. A [device can be deleted](device-deletion.md) from the command line or from its evidence view on Devices, and a separate Tools card reads each deletion's status on request. Its host-volume figure is filesystem capacity, not the size of Cozy SOC data outside the SQLite file.

Devices and Activity offer reviewed, local JSON exports of their current bounded read projections. The device export contains at most 100 retained identity records for one device; the Activity export contains the current 24-hour window. Each versioned file carries its original read time and truncation status, may contain household identifiers, and is neither a full history export nor a restorable backup. Saving does not query the controller again or upload data. See the [frontend export contract](frontend.md) for the exact behavior and privacy limits.

The Tools view also distinguishes expiring evidence from durable settings. Current Device Watch coverage samples use `short` retention; neighbor observations, IP/MAC identity claims, and informational first-arrival findings use `standard`; its collector does not use `ephemeral`. Separately approved AdGuard Home one-shot query observations use `ephemeral` (24 hours) and do not create device identity claims or coverage samples. Enrollment, label and identity-correction audits, plus the history of network checks a person approved, use `audit`; runs and cycle records of [automatic checks](automatic-checks.md) use `standard`. Those deadlines do not remove saved network scopes, sensor registrations, device rows/labels, identity corrections, selected-check settings, or controller configuration. User-saved JSON files are outside controller cleanup. The UI discloses these limits until #30 supplies deletion and recovery controls.

Operational database-quota health uses SQLite page accounting rather than raw file size alone. The controller reports allocated database bytes, actively used page bytes, reusable free-list bytes, and the effective `max_page_count` capacity. Pressure begins when used pages reach 90% of that configured database quota; reusable free-list pages count as headroom, so retention pruning can recover capacity even if the database file has not physically shrunk.

Host-volume capacity is a separate signal. On Darwin and Linux the controller reads filesystem statistics for the volume containing the state directory and reports total and **available-to-this-process** bytes. Filesystem states are:

- `current` when available bytes are above the bounded warning threshold;
- `pressure` when available bytes are at or below 128 MiB but still nonzero;
- `full` only when the operating system reports zero available bytes; and
- `unavailable` when capacity cannot be established.

The 128 MiB value is a controller operational-headroom warning, not a claim that the OS will fail the next write at that point. It is also not a protection score. `full` is not inferred from database size: it requires current filesystem evidence reporting zero available bytes.

Database quota and host-volume capacity can therefore disagree legitimately. A database can be at its SQLite quota while the host volume has ample space, or the host volume can be nearly/full while the database remains far below its own quota. When SQLite returns typed `SQLITE_FULL`, the current quota/filesystem evidence is used to explain the likely limiting capacity. If neither current capacity signal is limiting, the ingestion state remains `sqlite-full` until a successful write proves recovery rather than inventing a cause.

On unsupported platforms filesystem capacity is reported as unsupported/unavailable and does not by itself degrade storage verification. On a platform where capacity introspection is expected but cannot currently be read, the filesystem state is `unavailable` and coverage degrades as `filesystem-unknown` rather than guessing current or full.

The live controller completes its first mixed-format retention pass after
acquiring its local socket and before accepting API requests. This keeps the
startup pass from contending with the first network-enrollment transaction.
Later passes run every 15 minutes. Each pass is bounded to 10,000 rows per
legacy table and 100 batch records. At database-quota pressure or host-volume
pressure/full, a cycle repeats bounded passes while expired evidence is found,
up to 64 passes or five minutes total. It never shortens a retention deadline to
relieve pressure. Each successful deletion commits a `retention-expired` storage
event with counts atomically; a no-op pass writes no event. Pruning can make
database pages reusable without reducing the database file size or immediately
restoring free space to the host volume.

## Privacy

Every writer connection sets SQLite `secure_delete`, so pages freed by deletion or retention are overwritten. Pages freed by earlier versions, rollback-journal blocks, filesystem snapshots and backups can still hold copies; this is not forensic erasure.

Normalized JSON envelopes are capped at 64 KiB. The v1 schema has no full-packet/PCAP column and the product contract forbids adapters from storing raw packet payloads through generic observation metadata. Future diagnostic packet capture, if added, must be a separately consented, bounded path under #30 rather than an accidental use of the normalized event store.

Secret bytes do not belong in this database. Credential-bearing capability fields remain opaque references to the secret-store boundary.

## Follow-on work after completed #10

The normalized-storage milestone is complete. Follow-on issues still own product and lab work that builds on it, including:

- auditable merge/split correction UX and broader multi-sensor overlap behavior where later capabilities need it;
- named-workload calibration and overload recovery for the measured latency/resource thresholds;
- real low-disk/full-volume recovery evidence on named filesystems/hardware; and
- broader controller/API projections for future sensors and capabilities.

Schema 2 adds [immutable selected-resolver settings](resolver-configuration.md).
Upgrades from schema 1 preserve existing rows. Settings and their redacted audits
commit atomically through single-statement triggers on the pinned writer; reads
use the separate read-only pool. Configuration is bounded, private local state,
not a measurement or persistent probe consent.

Schema 3 adds [immutable selected-HTTPS settings](https-configuration.md), with
atomic redacted save/retire audits and bounded reads on the existing read-only
pool. Upgrades from schemas 1 and 2 preserve prior records and roll back the
whole migration on failure. Saving settings grants no execution authority.

Schema 4 installs the Device Watch batch tables, query indexes
and integrity triggers. The migration preserves all legacy evidence and settings,
and rolls back both DDL and the version update on failure. The configured page
quota is applied before migration so an upgrade cannot commit beyond it.
The live controller selects the batch writer for new Device Watch neighbor
evidence and serves presence, detail and activity through the canonical
mixed-format read view;
each request uses one fixed read-only SQLite snapshot and can see retained batch
evidence alongside earlier rows. The controller also runs mixed-format retention
over the installed schema. Other observation kinds keep their existing storage
path. The #150 storage design decision is complete; the full live-controller
resource measurement remains an untested #29 validation gate.

Schema 9 adds the `device_deletions` table for [device deletion](../adr/0010-device-deletion.md).
A pending or stuck record keeps the device's hardware addresses (at most 64);
completion clears them and keeps the device ID and counts until the audit
retention expires. Upgrades from schema 8 preserve existing rows, and a
conflicting object rolls back the whole migration.

Schema 10 adds the `retention_settings` table and replaces the automatic-check
cycle update guard with one that also allows an expiry-only decrease (see
[Retention settings](#retention-settings)). Upgrades from schema 9 keep the
30-day default and every stored expiry.

Schema 11 adds the `check_opt_ins` table: one row per active check (`gateway`,
`resolver`, `https`) whose availability has been chosen, by a serve flag (always
on) or by the local user (on or off), with the time of the choice. A missing
row means off. Upgrades from schema 10 store nothing, so every check stays as
its flags make it. The [service guide](service.md#check-opt-ins) describes the
precedence.

## Mixed-format maintenance and reserved deletion boundary

The mixed-format adapter has an owned, quota-configured retention pass that
commits legacy/batch expiry and its storage audit atomically. The live controller
schedules this pass after acquiring its local socket. See the [batch retention
contract](evidence-batch-codec.md#owned-mixed-format-retention-and-audit) for
transaction ownership, count semantics and bounds.

Caller-owned reserved primitives also delete a device and its links globally,
or delete a scoped observation or claim across legacy and batch storage. Claim
deletion removes every current same-scope ID match and dependent link, including
duplicates that the pending global uniqueness contract does not yet prevent.
These operations validate selected batch evidence and derived indexes, rebuild
them transactionally and require owner rollback on any error. They are not wired
to a live controller or UI action. See the [mixed deletion
contracts](evidence-batch-codec.md#transactional-mixed-device-deletion).

Store-owned device deletion previews, accepts, steps and lists a deletion that
removes the device with its identifying evidence in bounded transactions, each
on its own pinned writer. The controller's [device deletion](device-deletion.md)
CLI, native methods, browser routes and worker use it. See [bounded
device
deletion](evidence-batch-codec.md#bounded-device-deletion-with-its-evidence).
