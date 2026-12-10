package storage

const schemaVersion = 14

const migrationV1 = `
CREATE TABLE network_scopes (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    enrolled_at_ns INTEGER NOT NULL,
    retired_at_ns INTEGER,
    metadata TEXT NOT NULL CHECK (json_valid(metadata)),
    CHECK (retired_at_ns IS NULL OR retired_at_ns >= enrolled_at_ns)
) STRICT;

CREATE TABLE sensors (
    id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL,
    ownership TEXT NOT NULL,
    registered_at_ns INTEGER NOT NULL,
    metadata TEXT NOT NULL CHECK (json_valid(metadata))
) STRICT;
CREATE INDEX sensors_scope_idx ON sensors(scope_id, kind);

CREATE TABLE observations (
    id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
    sensor_id TEXT NOT NULL REFERENCES sensors(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL,
    source_stream TEXT NOT NULL,
    source_key TEXT NOT NULL,
    source_event_id TEXT,
    source_time_ns INTEGER,
    ingested_at_ns INTEGER NOT NULL,
    schema_version INTEGER NOT NULL CHECK (schema_version > 0),
    confidence REAL CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    attribution TEXT NOT NULL,
    payload TEXT NOT NULL CHECK (json_valid(payload)),
    retention_class TEXT NOT NULL,
    expires_at_ns INTEGER NOT NULL,
    UNIQUE(sensor_id, source_stream, source_key)
) STRICT;
CREATE INDEX observations_scope_time_idx ON observations(scope_id, ingested_at_ns DESC, id);
CREATE INDEX observations_sensor_time_idx ON observations(sensor_id, ingested_at_ns DESC, id);
CREATE INDEX observations_kind_time_idx ON observations(kind, ingested_at_ns DESC, id);
CREATE INDEX observations_expiry_idx ON observations(expires_at_ns, id);

CREATE TABLE devices (
    id TEXT PRIMARY KEY,
    user_label TEXT,
    created_at_ns INTEGER NOT NULL,
    retired_at_ns INTEGER,
    CHECK (retired_at_ns IS NULL OR retired_at_ns >= created_at_ns)
) STRICT;

CREATE TABLE identity_claims (
    id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL,
    value TEXT NOT NULL,
    observed_at_ns INTEGER NOT NULL,
    valid_until_ns INTEGER,
    confidence REAL CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    source_sensor_id TEXT NOT NULL REFERENCES sensors(id) ON DELETE RESTRICT,
    source_observation_id TEXT REFERENCES observations(id) ON DELETE SET NULL,
    retention_class TEXT NOT NULL,
    expires_at_ns INTEGER NOT NULL,
    CHECK (valid_until_ns IS NULL OR valid_until_ns >= observed_at_ns),
    UNIQUE(source_observation_id, kind, value)
) STRICT;
CREATE INDEX identity_claims_scope_value_idx ON identity_claims(scope_id, kind, value, observed_at_ns DESC);
CREATE INDEX identity_claims_expiry_idx ON identity_claims(expires_at_ns, id);

CREATE TABLE device_claim_links (
    id TEXT PRIMARY KEY,
    device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    claim_id TEXT NOT NULL REFERENCES identity_claims(id) ON DELETE CASCADE,
    valid_from_ns INTEGER NOT NULL,
    valid_until_ns INTEGER,
    confidence REAL CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    authority TEXT NOT NULL,
    reason TEXT NOT NULL,
    evidence_observation_id TEXT REFERENCES observations(id) ON DELETE SET NULL,
    created_at_ns INTEGER NOT NULL,
    CHECK (valid_until_ns IS NULL OR valid_until_ns >= valid_from_ns)
) STRICT;
CREATE INDEX device_claim_links_device_time_idx ON device_claim_links(device_id, valid_from_ns DESC, id);
CREATE INDEX device_claim_links_claim_time_idx ON device_claim_links(claim_id, valid_from_ns DESC, id);

CREATE TABLE coverage_samples (
    id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
    sensor_id TEXT NOT NULL REFERENCES sensors(id) ON DELETE RESTRICT,
    capability_id TEXT NOT NULL,
    status TEXT NOT NULL,
    started_at_ns INTEGER NOT NULL,
    ended_at_ns INTEGER NOT NULL,
    schema_version INTEGER NOT NULL CHECK (schema_version > 0),
    evidence TEXT NOT NULL CHECK (json_valid(evidence)),
    retention_class TEXT NOT NULL,
    expires_at_ns INTEGER NOT NULL,
    CHECK (ended_at_ns >= started_at_ns)
) STRICT;
CREATE INDEX coverage_scope_time_idx ON coverage_samples(scope_id, capability_id, ended_at_ns DESC, id);
CREATE INDEX coverage_expiry_idx ON coverage_samples(expires_at_ns, id);

CREATE TABLE findings (
    id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
    detector_id TEXT NOT NULL,
    detector_version TEXT NOT NULL,
    category TEXT NOT NULL,
    severity TEXT NOT NULL,
    confidence REAL CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    observed_at_ns INTEGER NOT NULL,
    created_at_ns INTEGER NOT NULL,
    schema_version INTEGER NOT NULL CHECK (schema_version > 0),
    payload TEXT NOT NULL CHECK (json_valid(payload)),
    retention_class TEXT NOT NULL,
    expires_at_ns INTEGER NOT NULL
) STRICT;
CREATE INDEX findings_scope_time_idx ON findings(scope_id, observed_at_ns DESC, id);
CREATE INDEX findings_expiry_idx ON findings(expires_at_ns, id);

CREATE TABLE finding_evidence (
    finding_id TEXT NOT NULL REFERENCES findings(id) ON DELETE CASCADE,
    observation_id TEXT NOT NULL,
    PRIMARY KEY (finding_id, observation_id)
) WITHOUT ROWID, STRICT;

CREATE TABLE audit_events (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    actor TEXT NOT NULL,
    occurred_at_ns INTEGER NOT NULL,
    schema_version INTEGER NOT NULL CHECK (schema_version > 0),
    payload TEXT NOT NULL CHECK (json_valid(payload)),
    retention_class TEXT NOT NULL,
    expires_at_ns INTEGER NOT NULL
) STRICT;
CREATE INDEX audit_events_time_idx ON audit_events(occurred_at_ns DESC, id);
CREATE INDEX audit_events_expiry_idx ON audit_events(expires_at_ns, id);

CREATE TABLE ingestion_checkpoints (
    sensor_id TEXT NOT NULL REFERENCES sensors(id) ON DELETE CASCADE,
    stream_id TEXT NOT NULL,
    cursor TEXT NOT NULL,
    updated_at_ns INTEGER NOT NULL,
    PRIMARY KEY (sensor_id, stream_id)
) WITHOUT ROWID, STRICT;

CREATE TABLE storage_events (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    occurred_at_ns INTEGER NOT NULL,
    details TEXT NOT NULL CHECK (json_valid(details)),
    expires_at_ns INTEGER NOT NULL
) STRICT;
CREATE INDEX storage_events_time_idx ON storage_events(occurred_at_ns DESC, id);
CREATE INDEX storage_events_expiry_idx ON storage_events(expires_at_ns, id);
`

// Configuration changes and their audits use one SQLite statement. This avoids
// opening a transaction on the pinned connection that could absorb other writes.
const migrationV2 = `
CREATE TABLE resolver_configurations (
 id TEXT PRIMARY KEY,
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 resolver_id TEXT NOT NULL UNIQUE,
 query_id TEXT NOT NULL UNIQUE,
 configuration TEXT NOT NULL CHECK (length(configuration) <= 4096 AND json_valid(configuration)),
 created_at_ns INTEGER NOT NULL,
 retired_at_ns INTEGER CHECK (retired_at_ns IS NULL OR retired_at_ns >= created_at_ns),
 audit_expires_at_ns INTEGER NOT NULL
) STRICT;
CREATE TRIGGER resolver_configuration_insert_guard BEFORE INSERT ON resolver_configurations BEGIN
 SELECT CASE WHEN (SELECT count(*) FROM resolver_configurations) >= 256
 OR (SELECT count(*) FROM resolver_configurations WHERE retired_at_ns IS NULL) >= 16
 OR EXISTS (SELECT 1 FROM resolver_configurations WHERE id = NEW.id OR resolver_id = NEW.resolver_id OR query_id = NEW.query_id)
 OR NEW.retired_at_ns IS NOT NULL
 OR NOT EXISTS (SELECT 1 FROM network_scopes WHERE id = NEW.scope_id AND kind = 'lan' AND retired_at_ns IS NULL)
 THEN RAISE(ABORT, 'resolver configuration unavailable') END;
END;
CREATE TRIGGER resolver_configuration_update_guard BEFORE UPDATE ON resolver_configurations BEGIN
 SELECT CASE WHEN NEW.id != OLD.id OR NEW.scope_id != OLD.scope_id
 OR NEW.resolver_id != OLD.resolver_id OR NEW.query_id != OLD.query_id
 OR NEW.configuration != OLD.configuration OR NEW.created_at_ns != OLD.created_at_ns
 OR OLD.retired_at_ns IS NOT NULL OR NEW.retired_at_ns IS NULL
 THEN RAISE(ABORT, 'resolver configuration is immutable') END;
END;
CREATE TRIGGER resolver_configuration_delete_guard BEFORE DELETE ON resolver_configurations BEGIN
 SELECT RAISE(ABORT, 'resolver configuration is immutable');
END;
CREATE TRIGGER resolver_configuration_created AFTER INSERT ON resolver_configurations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.resolver-configuration.' || NEW.id || '.created', 'resolver-configuration', 'local-os-user', NEW.created_at_ns, 1,
 json_object('schema_version', 1, 'state', 'created', 'selection_id', NEW.id, 'resolver_id', NEW.resolver_id, 'query_id', NEW.query_id, 'scope_id', NEW.scope_id),
 'audit', NEW.audit_expires_at_ns);
END;
CREATE TRIGGER resolver_configuration_retired AFTER UPDATE ON resolver_configurations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.resolver-configuration.' || NEW.id || '.retired', 'resolver-configuration', 'local-os-user', NEW.retired_at_ns, 1,
 json_object('schema_version', 1, 'state', 'retired', 'selection_id', NEW.id, 'resolver_id', NEW.resolver_id, 'query_id', NEW.query_id, 'scope_id', NEW.scope_id),
 'audit', NEW.audit_expires_at_ns);
END;
`

// Private HTTPS settings remain immutable; audit insertion and configuration
// creation/retirement are one atomic statement on the existing writer.
const migrationV3 = `
CREATE TABLE https_configurations (
 id TEXT PRIMARY KEY,
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 endpoint_id TEXT NOT NULL UNIQUE,
 request_id TEXT NOT NULL UNIQUE,
 profile TEXT NOT NULL CHECK (profile = 'selected-https-v1'),
 configuration TEXT NOT NULL CHECK (length(CAST(configuration AS BLOB)) <= 4096 AND json_valid(configuration) AND json_type(configuration) = 'object'),
 created_at_ns INTEGER NOT NULL,
 retired_at_ns INTEGER CHECK (retired_at_ns IS NULL OR retired_at_ns >= created_at_ns),
 audit_expires_at_ns INTEGER NOT NULL CHECK (audit_expires_at_ns > created_at_ns AND (retired_at_ns IS NULL OR audit_expires_at_ns > retired_at_ns))
) STRICT;
CREATE TRIGGER https_configuration_insert_guard BEFORE INSERT ON https_configurations BEGIN
 SELECT CASE WHEN (SELECT count(*) FROM https_configurations) >= 256
 OR (SELECT count(*) FROM https_configurations WHERE retired_at_ns IS NULL) >= 16
 OR EXISTS (SELECT 1 FROM https_configurations WHERE id = NEW.id OR endpoint_id = NEW.endpoint_id OR request_id = NEW.request_id)
 OR NEW.retired_at_ns IS NOT NULL
 OR NOT EXISTS (SELECT 1 FROM network_scopes WHERE id = NEW.scope_id AND kind = 'lan' AND retired_at_ns IS NULL AND enrolled_at_ns <= NEW.created_at_ns)
 THEN RAISE(ABORT, 'HTTPS configuration unavailable') END;
END;
CREATE TRIGGER https_configuration_update_guard BEFORE UPDATE ON https_configurations BEGIN
 SELECT CASE WHEN NEW.id != OLD.id OR NEW.scope_id != OLD.scope_id
 OR NEW.endpoint_id != OLD.endpoint_id OR NEW.request_id != OLD.request_id OR NEW.profile != OLD.profile
 OR NEW.configuration != OLD.configuration OR NEW.created_at_ns != OLD.created_at_ns
 OR OLD.retired_at_ns IS NOT NULL OR NEW.retired_at_ns IS NULL
 THEN RAISE(ABORT, 'HTTPS configuration is immutable') END;
END;
CREATE TRIGGER https_configuration_delete_guard BEFORE DELETE ON https_configurations BEGIN
 SELECT RAISE(ABORT, 'HTTPS configuration is immutable');
END;
CREATE TRIGGER https_configuration_created AFTER INSERT ON https_configurations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.https-configuration.' || NEW.id || '.created', 'https-configuration', 'local-os-user', NEW.created_at_ns, 1,
 json_object('schema_version', 1, 'state', 'created', 'selection_id', NEW.id, 'endpoint_id', NEW.endpoint_id, 'request_id', NEW.request_id, 'scope_id', NEW.scope_id, 'profile', NEW.profile),
 'audit', NEW.audit_expires_at_ns);
END;
CREATE TRIGGER https_configuration_retired AFTER UPDATE ON https_configurations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.https-configuration.' || NEW.id || '.retired', 'https-configuration', 'local-os-user', NEW.retired_at_ns, 1,
 json_object('schema_version', 1, 'state', 'retired', 'selection_id', NEW.id, 'endpoint_id', NEW.endpoint_id, 'request_id', NEW.request_id, 'scope_id', NEW.scope_id, 'profile', NEW.profile),
 'audit', NEW.audit_expires_at_ns);
END;
`

// Schema 4 installs the batch adapter's storage objects while leaving all live
// writers, readers and maintenance on their existing legacy paths. Existing
// evidence is read through the mixed-format compatibility layer after later
// runtime activation; this migration never rewrites or deletes legacy rows.
const migrationV4 = evidenceBatchSchema

// User identity corrections are a small scope-local projection over immutable
// claim/link evidence. Their transitions are recorded separately in audit_events.
const migrationV5 = `
CREATE TABLE device_identity_merges (
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 source_device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE RESTRICT,
 target_device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE RESTRICT,
 created_at_ns INTEGER NOT NULL,
 PRIMARY KEY(scope_id, source_device_id),
 CHECK(source_device_id <> target_device_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX device_identity_merges_target ON device_identity_merges(scope_id,target_device_id,source_device_id);
`

// A split changes the current owner of one reviewed observation's retained
// claim links without rewriting their original inferred association. Link IDs
// remain stable when a record moves between row and batch storage.
const migrationV6 = `
CREATE TABLE device_identity_splits (
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 observation_id TEXT NOT NULL,
 source_device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE RESTRICT,
 target_device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE RESTRICT,
 created_at_ns INTEGER NOT NULL,
 PRIMARY KEY(scope_id,observation_id),
 CHECK(source_device_id <> target_device_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX device_identity_splits_source ON device_identity_splits(scope_id,source_device_id);
CREATE INDEX device_identity_splits_target ON device_identity_splits(scope_id,target_device_id);
CREATE TABLE device_identity_split_targets (
 device_id TEXT PRIMARY KEY REFERENCES devices(id) ON DELETE RESTRICT,
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 created_at_ns INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE device_identity_split_links (
 scope_id TEXT NOT NULL,
 observation_id TEXT NOT NULL,
 link_id TEXT NOT NULL,
 kind TEXT NOT NULL,
 value TEXT NOT NULL,
 observed_at_ns INTEGER NOT NULL,
 PRIMARY KEY(scope_id,link_id),
 FOREIGN KEY(scope_id,observation_id) REFERENCES device_identity_splits(scope_id,observation_id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;
CREATE INDEX device_identity_split_links_observation ON device_identity_split_links(scope_id,observation_id);
`

// Review state belongs to the retained finding and expires with it. The
// corresponding user action is also recorded in the audit history.
const migrationV7 = `
ALTER TABLE findings ADD COLUMN acknowledged_at_ns INTEGER
 CHECK (acknowledged_at_ns IS NULL OR acknowledged_at_ns > 0);
`

// Standing authorizations for automatic network-quality checks (ADR 0008) and
// the cycles they run. An authorization is immutable apart from its one-way
// revocation, and its creation and revocation audits are written by triggers in
// the same statement. Retiring its scope or its resolver selection revokes it in
// the retiring statement. Cycle records expire with the standard retention.
const migrationV8 = `
CREATE TABLE automatic_check_authorizations (
 id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 128),
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 resolver_selection_id TEXT REFERENCES resolver_configurations(id) ON DELETE RESTRICT,
 gateway TEXT NOT NULL CHECK (length(gateway) BETWEEN 7 AND 15),
 attachment_key BLOB NOT NULL CHECK (length(attachment_key) = 32),
 attachment_digest BLOB NOT NULL CHECK (length(attachment_digest) = 32),
 fingerprint BLOB NOT NULL CHECK (length(fingerprint) = 32),
 interval_ns INTEGER NOT NULL CHECK (interval_ns = 900000000000),
 created_at_ns INTEGER NOT NULL CHECK (created_at_ns > 0),
 revoked_at_ns INTEGER CHECK (revoked_at_ns IS NULL OR revoked_at_ns >= created_at_ns),
 revoked_reason TEXT CHECK (revoked_reason IS NULL OR revoked_reason IN ('user', 'scope-retired', 'selection-retired')),
 audit_expires_at_ns INTEGER NOT NULL CHECK (audit_expires_at_ns > created_at_ns),
 CHECK ((revoked_at_ns IS NULL) = (revoked_reason IS NULL)),
 CHECK (revoked_at_ns IS NULL OR audit_expires_at_ns > revoked_at_ns)
) STRICT;
CREATE TRIGGER automatic_check_authorization_insert_guard BEFORE INSERT ON automatic_check_authorizations BEGIN
 SELECT CASE WHEN (SELECT count(*) FROM automatic_check_authorizations) >= 256
 OR EXISTS (SELECT 1 FROM automatic_check_authorizations WHERE id = NEW.id)
 OR EXISTS (SELECT 1 FROM automatic_check_authorizations WHERE revoked_at_ns IS NULL)
 OR NEW.revoked_at_ns IS NOT NULL
 OR NOT EXISTS (SELECT 1 FROM network_scopes WHERE id = NEW.scope_id AND kind = 'lan' AND retired_at_ns IS NULL)
 OR (NEW.resolver_selection_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM resolver_configurations
  WHERE id = NEW.resolver_selection_id AND scope_id = NEW.scope_id AND retired_at_ns IS NULL))
 THEN RAISE(ABORT, 'automatic check authorization unavailable') END;
END;
CREATE TRIGGER automatic_check_authorization_update_guard BEFORE UPDATE ON automatic_check_authorizations BEGIN
 SELECT CASE WHEN NEW.id != OLD.id OR NEW.scope_id != OLD.scope_id
 OR NEW.resolver_selection_id IS NOT OLD.resolver_selection_id OR NEW.gateway != OLD.gateway
 OR NEW.attachment_key != OLD.attachment_key OR NEW.attachment_digest != OLD.attachment_digest
 OR NEW.fingerprint != OLD.fingerprint OR NEW.interval_ns != OLD.interval_ns
 OR NEW.created_at_ns != OLD.created_at_ns
 OR NEW.audit_expires_at_ns != NEW.revoked_at_ns + (OLD.audit_expires_at_ns - OLD.created_at_ns)
 OR OLD.revoked_at_ns IS NOT NULL OR NEW.revoked_at_ns IS NULL
 THEN RAISE(ABORT, 'automatic check authorization is immutable') END;
END;
CREATE TRIGGER automatic_check_authorization_delete_guard BEFORE DELETE ON automatic_check_authorizations BEGIN
 SELECT RAISE(ABORT, 'automatic check authorization is immutable');
END;
CREATE TRIGGER automatic_check_authorization_created AFTER INSERT ON automatic_check_authorizations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.automatic-check-authorization.' || NEW.id || '.created', 'automatic-check-authorization', 'local-os-user', NEW.created_at_ns, 1,
 json_object('schema_version', 1, 'state', 'created', 'authorization_id', NEW.id, 'scope_id', NEW.scope_id,
  'gateway', NEW.gateway, 'resolver_selection_id', NEW.resolver_selection_id, 'interval_ns', NEW.interval_ns),
 'audit', NEW.audit_expires_at_ns);
END;
CREATE TRIGGER automatic_check_authorization_revoked AFTER UPDATE ON automatic_check_authorizations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.automatic-check-authorization.' || NEW.id || '.revoked', 'automatic-check-authorization',
 CASE NEW.revoked_reason WHEN 'user' THEN 'local-os-user' ELSE 'controller' END, NEW.revoked_at_ns, 1,
 json_object('schema_version', 1, 'state', 'revoked', 'authorization_id', NEW.id, 'scope_id', NEW.scope_id, 'reason', NEW.revoked_reason),
 'audit', NEW.audit_expires_at_ns);
END;
CREATE TRIGGER automatic_check_authorization_scope_retired AFTER UPDATE OF retired_at_ns ON network_scopes
 WHEN OLD.retired_at_ns IS NULL AND NEW.retired_at_ns IS NOT NULL BEGIN
 UPDATE automatic_check_authorizations SET revoked_at_ns = max(NEW.retired_at_ns, created_at_ns), revoked_reason = 'scope-retired',
  audit_expires_at_ns = max(NEW.retired_at_ns, created_at_ns) + (audit_expires_at_ns - created_at_ns)
 WHERE scope_id = NEW.id AND revoked_at_ns IS NULL;
END;
CREATE TRIGGER automatic_check_authorization_selection_retired AFTER UPDATE OF retired_at_ns ON resolver_configurations
 WHEN OLD.retired_at_ns IS NULL AND NEW.retired_at_ns IS NOT NULL BEGIN
 UPDATE automatic_check_authorizations SET revoked_at_ns = max(NEW.retired_at_ns, created_at_ns), revoked_reason = 'selection-retired',
  audit_expires_at_ns = max(NEW.retired_at_ns, created_at_ns) + (audit_expires_at_ns - created_at_ns)
 WHERE resolver_selection_id = NEW.id AND revoked_at_ns IS NULL;
END;
CREATE TABLE automatic_check_cycles (
 id TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 128),
 authorization_id TEXT NOT NULL REFERENCES automatic_check_authorizations(id) ON DELETE RESTRICT,
 scope_id TEXT NOT NULL,
 started_at_ns INTEGER NOT NULL CHECK (started_at_ns > 0),
 boot_session TEXT NOT NULL CHECK (length(boot_session) BETWEEN 1 AND 64),
 uptime_ns INTEGER NOT NULL CHECK (uptime_ns >= 0),
 finished_at_ns INTEGER CHECK (finished_at_ns IS NULL OR finished_at_ns >= started_at_ns),
 summary TEXT CHECK (summary IS NULL OR (length(summary) <= 4096 AND json_valid(summary))),
 expires_at_ns INTEGER NOT NULL,
 CHECK ((finished_at_ns IS NULL) = (summary IS NULL))
) STRICT;
CREATE INDEX automatic_check_cycles_latest ON automatic_check_cycles(scope_id, authorization_id);
CREATE INDEX automatic_check_cycles_expiry ON automatic_check_cycles(expires_at_ns, id);
CREATE TRIGGER automatic_check_cycle_insert_guard BEFORE INSERT ON automatic_check_cycles BEGIN
 SELECT CASE WHEN NEW.finished_at_ns IS NOT NULL
 OR EXISTS (SELECT 1 FROM automatic_check_cycles WHERE id = NEW.id)
 OR NOT EXISTS (SELECT 1 FROM automatic_check_authorizations a JOIN network_scopes n ON n.id = a.scope_id
  WHERE a.id = NEW.authorization_id AND a.scope_id = NEW.scope_id AND a.revoked_at_ns IS NULL AND n.retired_at_ns IS NULL)
 THEN RAISE(ABORT, 'automatic check authorization is not active') END;
END;
CREATE TRIGGER automatic_check_cycle_update_guard BEFORE UPDATE ON automatic_check_cycles BEGIN
 SELECT CASE WHEN NEW.id != OLD.id OR NEW.authorization_id != OLD.authorization_id OR NEW.scope_id != OLD.scope_id
 OR NEW.started_at_ns != OLD.started_at_ns OR NEW.boot_session != OLD.boot_session OR NEW.uptime_ns != OLD.uptime_ns
 OR NEW.expires_at_ns != OLD.expires_at_ns OR OLD.finished_at_ns IS NOT NULL OR NEW.finished_at_ns IS NULL
 THEN RAISE(ABORT, 'automatic check cycle is finished or immutable') END;
END;
`

// Device deletion records (ADR 0010). A pending or stuck record keeps the
// deleted device's hardware addresses so the worker can find unlinked
// sightings; completion clears them and keeps only the device ID and counts
// until the audit retention expires. The device row itself is not referenced:
// it is deleted when the deletion completes.
const migrationV9 = `
CREATE TABLE device_deletions (
 device_id TEXT PRIMARY KEY CHECK (length(device_id) BETWEEN 1 AND 128),
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 requested_at_ns INTEGER NOT NULL CHECK (requested_at_ns > 0),
 hardware_addresses TEXT CHECK (hardware_addresses IS NULL OR (length(hardware_addresses) <= 2048
  AND json_valid(hardware_addresses) AND json_type(hardware_addresses) = 'array'
  AND json_array_length(hardware_addresses) <= 64)),
 state TEXT NOT NULL CHECK (state IN ('pending', 'stuck', 'complete')),
 error_class TEXT CHECK (error_class IS NULL OR error_class IN ('corrupt-evidence', 'work-budget', 'storage')),
 attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 next_attempt_at_ns INTEGER NOT NULL,
 removed_observations INTEGER NOT NULL DEFAULT 0 CHECK (removed_observations >= 0),
 removed_claims INTEGER NOT NULL DEFAULT 0 CHECK (removed_claims >= 0),
 removed_links INTEGER NOT NULL DEFAULT 0 CHECK (removed_links >= 0),
 removed_findings INTEGER NOT NULL DEFAULT 0 CHECK (removed_findings >= 0),
 completed_at_ns INTEGER CHECK (completed_at_ns IS NULL OR completed_at_ns >= requested_at_ns),
 audit_expires_at_ns INTEGER NOT NULL CHECK (audit_expires_at_ns > requested_at_ns),
 CHECK ((state = 'complete') = (completed_at_ns IS NOT NULL)),
 CHECK ((state = 'complete') = (hardware_addresses IS NULL)),
 CHECK ((state = 'stuck') = (error_class IS NOT NULL))
) STRICT;
CREATE INDEX device_deletions_work ON device_deletions(state, next_attempt_at_ns, device_id);
CREATE INDEX device_deletions_expiry ON device_deletions(audit_expires_at_ns, device_id);
`

// Retention settings (ADR 0011). One row holds the household's standard
// duration (NULL keeps the controller default) and the state of a shortening
// being applied: the target, the previous duration, the clamp phase, and its
// cursor and frozen upper bound. A clamp step that fails for any reason but a
// busy database leaves the apply stuck with an error class and a backoff.
// generation counts changes, so a stuck mark lands only on the change whose
// step failed. The
// cycle update guard gains a second branch so a clamp can lower a cycle's
// expiry and change nothing else.
const migrationV10 = `
CREATE TABLE retention_settings (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 standard_seconds INTEGER CHECK (standard_seconds IS NULL OR standard_seconds IN (604800, 1209600, 2592000, 5184000, 7776000)),
 state TEXT NOT NULL CHECK (state IN ('idle', 'applying', 'stuck')),
 target_seconds INTEGER CHECK (target_seconds IS NULL OR target_seconds IN (604800, 1209600, 2592000, 5184000, 7776000)),
 previous_seconds INTEGER CHECK (previous_seconds IS NULL OR previous_seconds > 0),
 changed_at_ns INTEGER CHECK (changed_at_ns IS NULL OR changed_at_ns > 0),
 phase TEXT CHECK (phase IS NULL OR phase IN ('observations', 'identity_claims', 'findings', 'audit_events',
  'automatic_check_cycles', 'batches', 'sweep')),
 cursor INTEGER NOT NULL DEFAULT 0 CHECK (cursor >= 0),
 upper_bound INTEGER CHECK (upper_bound IS NULL OR upper_bound >= 0),
 error_class TEXT CHECK (error_class IS NULL OR error_class IN ('corrupt-evidence', 'work-budget', 'storage')),
 attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 next_attempt_at_ns INTEGER,
 generation INTEGER NOT NULL DEFAULT 0 CHECK (generation >= 0),
 CHECK ((state != 'idle') = (target_seconds IS NOT NULL)),
 CHECK ((state != 'idle') = (phase IS NOT NULL)),
 CHECK ((state = 'stuck') = (error_class IS NOT NULL)),
 CHECK ((state = 'stuck') = (next_attempt_at_ns IS NOT NULL)),
 CHECK (state = 'idle' OR target_seconds = standard_seconds)
) STRICT;
INSERT INTO retention_settings (id, state) VALUES (1, 'idle');
DROP TRIGGER automatic_check_cycle_update_guard;
CREATE TRIGGER automatic_check_cycle_update_guard BEFORE UPDATE ON automatic_check_cycles BEGIN
 SELECT CASE WHEN NEW.id != OLD.id OR NEW.authorization_id != OLD.authorization_id OR NEW.scope_id != OLD.scope_id
 OR NEW.started_at_ns != OLD.started_at_ns OR NEW.boot_session != OLD.boot_session OR NEW.uptime_ns != OLD.uptime_ns
 OR NOT (
  -- Finishing a cycle, as before: once, with its expiry unchanged.
  (OLD.finished_at_ns IS NULL AND NEW.finished_at_ns IS NOT NULL AND NEW.expires_at_ns = OLD.expires_at_ns)
  -- A retention clamp: the expiry decreases and nothing else changes.
  OR (NEW.expires_at_ns < OLD.expires_at_ns AND NEW.finished_at_ns IS OLD.finished_at_ns AND NEW.summary IS OLD.summary)
 )
 THEN RAISE(ABORT, 'automatic check cycle is finished or immutable') END;
END;
`

// Check opt-ins (ADR 0012). One row per active check whose availability has
// been chosen: by a serve flag, which only ever turns a check on, or by the
// local user, who can turn it on or off. A missing row means off and never
// chosen. A flag never overwrites the local user's choice.
const migrationV11 = `
CREATE TABLE check_opt_ins (
 check_name TEXT PRIMARY KEY CHECK (check_name IN ('gateway', 'resolver', 'https')),
 enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
 source TEXT NOT NULL CHECK (source IN ('serve-flag', 'local-user')),
 changed_at_ns INTEGER NOT NULL CHECK (changed_at_ns > 0),
 CHECK (source = 'local-user' OR enabled = 1)
) STRICT;
`

// Router names (ADR 0013). device_router_names keeps the newest name the
// approved router reported for each device and address it was asked about,
// with the standard-retention expiry it was written with; a row is read only
// before that expiry and within the current standard retention, so a
// shortened retention applies at once and a longer one only to new names.
// router_name_lookups keeps when each pair was last asked, for 24 hours, only
// to space lookups. Both follow the device row: completing a deletion removes
// them. An automatic-checks authorization records whether it includes router
// names, immutably, and its creation audit says so.
const migrationV12 = `
CREATE TABLE device_router_names (
 device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 address TEXT NOT NULL CHECK (length(address) BETWEEN 7 AND 15),
 name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 63 AND name NOT GLOB '*[^A-Za-z0-9_-]*'),
 observed_at_ns INTEGER NOT NULL CHECK (observed_at_ns > 0),
 expires_at_ns INTEGER NOT NULL CHECK (expires_at_ns > observed_at_ns),
 PRIMARY KEY (device_id, address)
) STRICT;
CREATE INDEX device_router_names_scope ON device_router_names(scope_id, observed_at_ns);
CREATE INDEX device_router_names_observed ON device_router_names(observed_at_ns);
CREATE INDEX device_router_names_expiry ON device_router_names(expires_at_ns);
CREATE TABLE router_name_lookups (
 device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 address TEXT NOT NULL CHECK (length(address) BETWEEN 7 AND 15),
 asked_at_ns INTEGER NOT NULL CHECK (asked_at_ns > 0),
 PRIMARY KEY (device_id, address)
) STRICT;
CREATE INDEX router_name_lookups_scope ON router_name_lookups(scope_id, asked_at_ns);
CREATE INDEX router_name_lookups_asked ON router_name_lookups(asked_at_ns);
ALTER TABLE automatic_check_authorizations ADD COLUMN router_names INTEGER NOT NULL DEFAULT 0 CHECK (router_names IN (0, 1));
DROP TRIGGER automatic_check_authorization_update_guard;
CREATE TRIGGER automatic_check_authorization_update_guard BEFORE UPDATE ON automatic_check_authorizations BEGIN
 SELECT CASE WHEN NEW.id != OLD.id OR NEW.scope_id != OLD.scope_id
 OR NEW.resolver_selection_id IS NOT OLD.resolver_selection_id OR NEW.gateway != OLD.gateway
 OR NEW.attachment_key != OLD.attachment_key OR NEW.attachment_digest != OLD.attachment_digest
 OR NEW.fingerprint != OLD.fingerprint OR NEW.interval_ns != OLD.interval_ns
 OR NEW.created_at_ns != OLD.created_at_ns OR NEW.router_names != OLD.router_names
 OR NEW.audit_expires_at_ns != NEW.revoked_at_ns + (OLD.audit_expires_at_ns - OLD.created_at_ns)
 OR OLD.revoked_at_ns IS NOT NULL OR NEW.revoked_at_ns IS NULL
 THEN RAISE(ABORT, 'automatic check authorization is immutable') END;
END;
DROP TRIGGER automatic_check_authorization_created;
CREATE TRIGGER automatic_check_authorization_created AFTER INSERT ON automatic_check_authorizations BEGIN
 INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
 VALUES ('audit.automatic-check-authorization.' || NEW.id || '.created', 'automatic-check-authorization', 'local-os-user', NEW.created_at_ns, 1,
 json_object('schema_version', 1, 'state', 'created', 'authorization_id', NEW.id, 'scope_id', NEW.scope_id,
  'gateway', NEW.gateway, 'resolver_selection_id', NEW.resolver_selection_id, 'interval_ns', NEW.interval_ns,
  'router_names', json(CASE NEW.router_names WHEN 1 THEN 'true' ELSE 'false' END)),
 'audit', NEW.audit_expires_at_ns);
END;
`

// The device-names setting (ADR 0013 §1). One row, on unless the local user
// turned it off. It pauses or resumes the router-names layer of an approval
// that includes it, and decides whether a new browser approval includes it;
// it never adds traffic an approval does not cover.
const migrationV13 = `
CREATE TABLE router_names_setting (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
 changed_at_ns INTEGER CHECK (changed_at_ns IS NULL OR changed_at_ns > 0)
) STRICT;
INSERT INTO router_names_setting (id, enabled) VALUES (1, 1);
`

// Announced names (ADR 0014): the name a device announced for its own
// address over multicast DNS, heard passively, one row per device and
// address, kept and read like router names (schema 12).
const migrationV14 = `
CREATE TABLE device_announced_names (
 device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
 scope_id TEXT NOT NULL REFERENCES network_scopes(id) ON DELETE RESTRICT,
 address TEXT NOT NULL CHECK (length(address) BETWEEN 7 AND 15),
 name TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 63),
 observed_at_ns INTEGER NOT NULL CHECK (observed_at_ns > 0),
 expires_at_ns INTEGER NOT NULL CHECK (expires_at_ns > observed_at_ns),
 PRIMARY KEY (device_id, address)
) STRICT;
CREATE INDEX device_announced_names_scope ON device_announced_names(scope_id, observed_at_ns);
CREATE INDEX device_announced_names_observed ON device_announced_names(observed_at_ns);
CREATE INDEX device_announced_names_expiry ON device_announced_names(expires_at_ns);
`
