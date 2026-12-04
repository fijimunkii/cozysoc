package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// Retention settings (ADR 0011). A household picks the standard duration from
// fixed presets; the other classes stay fixed. Storage can read, preview and
// apply a change and runs the clamp of a shortening in bounded, resumable
// steps. No user action reaches these methods yet.
const (
	RetentionSettingsAuditKind = "retention-settings"
	retentionClampEventKind    = "retention-clamp"

	retentionPreviewBatchCap = 4096
)

// Per-step work bounds of the clamp. Reaching either is progress; the next
// step continues from the stored cursor. Tests lower them.
var (
	retentionApplyStepRows    = 1000
	retentionApplyStepBatches = 32
)

var (
	// ErrRetentionClassFixed refuses a change to a class other than standard.
	ErrRetentionClassFixed = errors.New("only the standard retention class can be changed")
	// ErrRetentionDuration refuses a duration that is not a preset.
	ErrRetentionDuration = errors.New("retention duration must be one of the presets")
	// ErrRetentionChangeInProgress refuses a change while a shortening is
	// still being applied.
	ErrRetentionChangeInProgress = errors.New("a retention change is still being applied")
)

// RetentionStandardPresets returns the durations a household can pick for the
// standard class, shortest first. The shortest is not below any window that
// reads standard records (ADR 0011 section 1); tests check this.
func RetentionStandardPresets() []time.Duration {
	day := 24 * time.Hour
	return []time.Duration{7 * day, 14 * day, 30 * day, 60 * day, 90 * day}
}

// DefaultStandardRetention is the standard duration until a household
// changes it.
const DefaultStandardRetention = 30 * 24 * time.Hour

func isRetentionStandardPreset(d time.Duration) bool {
	for _, preset := range RetentionStandardPresets() {
		if d == preset {
			return true
		}
	}
	return false
}

// RetentionSettings is the setting in force and any change being applied.
type RetentionSettings struct {
	// Standard is the live standard duration. Saved is false while the
	// controller default is in force.
	Standard time.Duration
	Saved    bool
	// Previous and ChangedAt describe the last change, if any.
	Previous  time.Duration
	ChangedAt time.Time
	// Applying is true until every clamp step of a shortening has committed.
	Applying bool
	Phase    string
}

// RetentionPreview counts the standard-class records a change would expire
// now: records still visible whose own time plus the new duration has passed.
// Lengthening expires nothing. Batch counts stop after a fixed number of
// batches and are then lower bounds (BatchCountsAtLeast).
type RetentionPreview struct {
	Current, Target time.Duration
	AsOf            time.Time
	Shortens        bool
	// Applying is set when a change is already being applied; applying
	// another would be refused.
	Applying bool
	// Expiring maps each table, plus "batch_observations" and
	// "batch_claims", to its count.
	Expiring           map[string]int64
	BatchCountsAtLeast bool
}

// RetentionChange is the result of ApplyRetentionChange.
type RetentionChange struct {
	Changed           bool
	Previous, Current time.Duration
	// Shortened is set when stored records will be clamped in steps.
	Shortened bool
}

// RetentionApplyStep reports one bounded clamp step.
type RetentionApplyStep struct {
	// Applying is false when no change was being applied; nothing ran.
	Applying bool
	Phase    string
	// Clamped counts the records this step lowered, per table, plus
	// "batch_observations" and "batch_claims".
	Clamped map[string]int64
	Batches int
	// Done is set when this step finished the change.
	Done bool
}

// The clamp runs these phases in order. A record's own time is the time of
// its event (ADR 0011 section 3).
type retentionClampTable struct {
	name, own string
	byClass   bool
}

var retentionClampTables = []retentionClampTable{
	{"observations", "ingested_at_ns", true},
	{"identity_claims", "observed_at_ns", true},
	{"findings", "created_at_ns", true},
	// Audit-class and standard-class rows share this table.
	{"audit_events", "occurred_at_ns", true},
	// Every cycle is standard.
	{"automatic_check_cycles", "started_at_ns", false},
}

const (
	retentionPhaseBatches = "batches"
	retentionPhaseSweep   = "sweep"
)

func retentionPhaseAfter(phase string) string {
	for i, table := range retentionClampTables {
		if table.name == phase {
			if i+1 < len(retentionClampTables) {
				return retentionClampTables[i+1].name
			}
			return retentionPhaseBatches
		}
	}
	if phase == retentionPhaseBatches {
		return retentionPhaseSweep
	}
	return ""
}

type retentionState struct {
	standard, target, previous, changedAt sql.NullInt64
	applying                              bool
	phase                                 sql.NullString
	cursor                                int64
	upper                                 sql.NullInt64
}

type retentionStateReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readRetentionState(ctx context.Context, q retentionStateReader) (retentionState, error) {
	var st retentionState
	var state string
	err := q.QueryRowContext(ctx, `SELECT standard_seconds,state,target_seconds,previous_seconds,changed_at_ns,phase,cursor,upper_bound
		FROM retention_settings WHERE id=1`).Scan(&st.standard, &state, &st.target, &st.previous, &st.changedAt, &st.phase, &st.cursor, &st.upper)
	if err != nil {
		return st, fmt.Errorf("read retention settings: %w", err)
	}
	st.applying = state == "applying"
	if st.applying && (!st.target.Valid || !st.phase.Valid || (retentionPhaseAfter(st.phase.String) == "" && st.phase.String != retentionPhaseSweep)) {
		return st, ErrEvidenceBatchData
	}
	return st, nil
}

func seconds(d time.Duration) time.Duration { return d * time.Second }

// loadRetentionSettings sets the live policy from the saved setting. Without
// one, the configured default stays in force.
func (s *Store) loadRetentionSettings(ctx context.Context) error {
	st, err := readRetentionState(ctx, s.conn)
	if err != nil {
		return err
	}
	if st.standard.Valid {
		d := seconds(time.Duration(st.standard.Int64))
		if !isRetentionStandardPreset(d) {
			return fmt.Errorf("saved standard retention is not a preset")
		}
		s.limits.policy.standard.Store(int64(d))
	}
	return nil
}

// retentionClampTarget reports the target of a shortening being applied, in
// the caller's transaction.
func retentionClampTarget(ctx context.Context, tx *sql.Tx) (time.Duration, bool, error) {
	var target sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT target_seconds FROM retention_settings WHERE id=1 AND state='applying'`).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if !target.Valid || target.Int64 <= 0 {
		return 0, false, ErrEvidenceBatchData
	}
	return seconds(time.Duration(target.Int64)), true, nil
}

type evidenceBatchClampCounts struct{ Observations, Claims int }

// clampEvidenceRecords lowers each standard-class expiry to the record's own
// time plus target: ingestion time for an observation, observation time for a
// claim. It never raises one, and it copies rather than changes the input.
func clampEvidenceRecords(records []EvidenceBatchRecord, target time.Duration) ([]EvidenceBatchRecord, evidenceBatchClampCounts) {
	var counts evidenceBatchClampCounts
	out := records
	copied := false
	for i, r := range records {
		next, changed := r, false
		if r.Observation != nil && r.ObservationExpiresAt != nil && r.Observation.Retention == domain.RetentionStandard {
			if limit := r.Observation.IngestedAt.Add(target); r.ObservationExpiresAt.After(limit) {
				next.ObservationExpiresAt = &limit
				counts.Observations++
				changed = true
			}
		}
		var claims []RetainedIdentityClaim
		for j, c := range r.Claims {
			if c.Claim.Retention != domain.RetentionStandard {
				continue
			}
			if limit := c.Claim.ObservedAt.Add(target); c.ExpiresAt.After(limit) {
				if claims == nil {
					claims = append([]RetainedIdentityClaim(nil), r.Claims...)
				}
				claims[j].ExpiresAt = limit
				counts.Claims++
			}
		}
		if claims != nil {
			next.Claims = claims
			changed = true
		}
		if changed {
			if !copied {
				out = append([]EvidenceBatchRecord(nil), records...)
				copied = true
			}
			out[i] = next
		}
	}
	return out, counts
}

// RetentionSettings reads the setting in force and any change being applied.
// The single-row read runs on the store connection, which waits out a
// concurrent commit rather than failing as busy.
func (s *Store) RetentionSettings(ctx context.Context) (RetentionSettings, error) {
	if s == nil || s.conn == nil {
		return RetentionSettings{}, fmt.Errorf("storage is unavailable")
	}
	st, err := readRetentionState(ctx, s.conn)
	if err != nil {
		return RetentionSettings{}, err
	}
	standard, _ := s.limits.policy.duration(domain.RetentionStandard)
	result := RetentionSettings{Standard: standard, Saved: st.standard.Valid, Applying: st.applying}
	if st.previous.Valid {
		result.Previous = seconds(time.Duration(st.previous.Int64))
	}
	if st.changedAt.Valid {
		result.ChangedAt = time.Unix(0, st.changedAt.Int64).UTC()
	}
	if st.applying {
		result.Phase = st.phase.String
	}
	return result, nil
}

// RetentionApplyPending reports whether a shortening still has clamp steps.
func (s *Store) RetentionApplyPending(ctx context.Context) (bool, error) {
	settings, err := s.RetentionSettings(ctx)
	return settings.Applying, err
}

// PreviewRetentionChange counts, in one read-only snapshot, what changing the
// class to duration would expire now. It writes nothing.
func (s *Store) PreviewRetentionChange(ctx context.Context, class domain.RetentionClass, duration time.Duration) (RetentionPreview, error) {
	if s == nil || s.gatewayHistoryDB == nil || s.now == nil {
		return RetentionPreview{}, fmt.Errorf("storage is unavailable")
	}
	if class != domain.RetentionStandard {
		return RetentionPreview{}, ErrRetentionClassFixed
	}
	if !isRetentionStandardPreset(duration) {
		return RetentionPreview{}, ErrRetentionDuration
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RetentionPreview{}, fmt.Errorf("begin retention preview: %w", err)
	}
	defer tx.Rollback()
	st, err := readRetentionState(ctx, tx)
	if err != nil {
		return RetentionPreview{}, err
	}
	now := s.now().Round(0).UTC()
	current, _ := s.limits.policy.duration(domain.RetentionStandard)
	preview := RetentionPreview{Current: current, Target: duration, AsOf: now, Shortens: duration < current, Applying: st.applying, Expiring: map[string]int64{}}
	if !preview.Shortens {
		return preview, nil
	}
	target := int64(duration)
	for _, table := range retentionClampTables {
		filter := ""
		if table.byClass {
			filter = " AND retention_class='standard'"
		}
		var n int64
		query := fmt.Sprintf(`SELECT count(*) FROM %s WHERE expires_at_ns>? AND %s<=?%s`, table.name, table.own, filter)
		if err := tx.QueryRowContext(ctx, query, now.UnixNano(), now.UnixNano()-target).Scan(&n); err != nil {
			return RetentionPreview{}, fmt.Errorf("count %s: %w", table.name, err)
		}
		preview.Expiring[table.name] = n
	}
	observations, claims, atLeast, err := previewBatchExpiry(ctx, tx, now, duration)
	if err != nil {
		return RetentionPreview{}, err
	}
	preview.Expiring["batch_observations"] = observations
	preview.Expiring["batch_claims"] = claims
	preview.BatchCountsAtLeast = atLeast
	return preview, nil
}

// previewBatchExpiry decodes batches whose earliest own time is old enough and
// that still hold visible evidence, up to retentionPreviewBatchCap of them.
func previewBatchExpiry(ctx context.Context, tx *sql.Tx, now time.Time, target time.Duration) (observations, claims int64, atLeast bool, err error) {
	cutoff := now.Add(-target).UnixNano()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM evidence_batches
		WHERE (last_observation_expiry_ns>? AND first_observation_ns<=?) OR (last_claim_expiry_ns>? AND first_claim_ns<=?)
		ORDER BY id LIMIT ?`, now.UnixNano(), cutoff, now.UnixNano(), cutoff, retentionPreviewBatchCap+1)
	if err != nil {
		return 0, 0, false, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return 0, 0, false, err
	}
	if len(ids) > retentionPreviewBatchCap {
		ids, atLeast = ids[:retentionPreviewBatchCap], true
	}
	for _, id := range ids {
		_, _, records, err := loadRetainedEvidenceBatch(ctx, tx, id)
		if err != nil {
			return 0, 0, false, err
		}
		for _, r := range records {
			if r.Observation != nil && r.Observation.Retention == domain.RetentionStandard &&
				r.ObservationExpiresAt.After(now) && !r.Observation.IngestedAt.Add(target).After(now) {
				observations++
			}
			for _, c := range r.Claims {
				if c.Claim.Retention == domain.RetentionStandard && c.ExpiresAt.After(now) && !c.Claim.ObservedAt.Add(target).After(now) {
					claims++
				}
			}
		}
	}
	return observations, claims, atLeast, nil
}

// ApplyRetentionChange saves a new standard duration. A longer duration
// applies to records written from now on. A shorter one also starts the clamp
// of stored records, which RunRetentionApplyStep finishes in bounded steps.
// Each change writes a retention-settings audit with the old and new values.
//
// Exclusion: the change takes the write side of the shared policy's lock.
// That waits for every evidence write in flight, each of which holds the read
// side from before it computes an expiry until it commits, and holds out new
// ones. Then, on its own pinned writer with an immediate transaction (so no
// other connection can commit a write in between), it commits the setting
// and stores the new duration in the policy before releasing the lock. A
// write that commits after the change therefore computed its expiry after it,
// from the new duration. A write that committed before it was stored before
// the clamp's frozen bounds, so the clamp reaches it.
func (s *Store) ApplyRetentionChange(ctx context.Context, class domain.RetentionClass, duration time.Duration) (RetentionChange, error) {
	if s == nil || s.conn == nil || s.now == nil {
		return RetentionChange{}, fmt.Errorf("storage is unavailable")
	}
	if class != domain.RetentionStandard {
		return RetentionChange{}, ErrRetentionClassFixed
	}
	if !isRetentionStandardPreset(duration) {
		return RetentionChange{}, ErrRetentionDuration
	}
	policy := s.limits.policy
	policy.writes.Lock()
	defer policy.writes.Unlock()
	current, _ := policy.duration(domain.RetentionStandard)
	change := RetentionChange{Previous: current, Current: current}
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		return RetentionChange{}, fmt.Errorf("open retention writer: %w", err)
	}
	defer writer.Close()
	tx, err := writer.conn.BeginTx(ctx, nil)
	if err != nil {
		return RetentionChange{}, fmt.Errorf("begin retention change: %w", err)
	}
	defer tx.Rollback()
	st, err := readRetentionState(ctx, tx)
	if err != nil {
		return RetentionChange{}, err
	}
	if st.applying {
		return RetentionChange{}, ErrRetentionChangeInProgress
	}
	if duration == current {
		return change, nil
	}
	now := s.now().Round(0).UTC()
	auditExpiry, err := writer.expiry(domain.RetentionAudit)
	if err != nil {
		return RetentionChange{}, err
	}
	change.Changed, change.Current, change.Shortened = true, duration, duration < current
	previous := int64(math.Ceil(current.Seconds()))
	newSeconds := int64(duration / time.Second)
	if change.Shortened {
		_, err = tx.ExecContext(ctx, `UPDATE retention_settings SET standard_seconds=?,previous_seconds=?,changed_at_ns=?,
			state='applying',target_seconds=?,phase=?,cursor=0,upper_bound=NULL WHERE id=1`,
			newSeconds, previous, now.UnixNano(), newSeconds, retentionClampTables[0].name)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE retention_settings SET standard_seconds=?,previous_seconds=?,changed_at_ns=? WHERE id=1`,
			newSeconds, previous, now.UnixNano())
	}
	if err != nil {
		return RetentionChange{}, wrapWrite("save retention setting", err)
	}
	appliesTo := "new-records"
	if change.Shortened {
		appliesTo = "stored-and-new-records"
	}
	payload, err := json.Marshal(map[string]any{
		"class": string(domain.RetentionStandard), "previous_seconds": previous, "standard_seconds": newSeconds, "applies_to": appliesTo,
	})
	if err != nil {
		return RetentionChange{}, err
	}
	id, err := randomID("audit.retention-settings")
	if err != nil {
		return RetentionChange{}, err
	}
	event := domain.AuditEvent{ID: id, Kind: RetentionSettingsAuditKind, Actor: "local-os-user", OccurredAt: now, SchemaVersion: 1, Payload: payload, Retention: domain.RetentionAudit}
	if err := domain.ValidateAuditEvent(event); err != nil {
		return RetentionChange{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events (id,kind,actor,occurred_at_ns,schema_version,payload,retention_class,expires_at_ns)
		VALUES(?,?,?,?,?,?,?,?)`, event.ID, event.Kind, event.Actor, now.UnixNano(), event.SchemaVersion, string(payload), event.Retention, auditExpiry); err != nil {
		return RetentionChange{}, wrapWrite("insert retention settings audit", err)
	}
	if err := tx.Commit(); err != nil {
		return RetentionChange{}, wrapWrite("commit retention change", err)
	}
	policy.standard.Store(int64(duration))
	return change, nil
}

// RunRetentionApplyStep runs one bounded clamp step of a shortening on its
// own writer and commits it with a retention-clamp storage event. Each step
// lowers expiry = min(stored, own time + target) and never raises one, so a
// repeated step is harmless. The phases clamp the plain tables by rowid, then
// every batch up to a frozen upper ID through the shared rewrite path, then
// sweep the batch-summary expiry columns for any batch still beyond the
// target. Only the end of the sweep marks the change done. The cursor and
// bound are stored with the setting, so a restart resumes where it stopped.
func (s *Store) RunRetentionApplyStep(ctx context.Context) (RetentionApplyStep, error) {
	if s == nil || s.conn == nil || s.now == nil {
		return RetentionApplyStep{}, fmt.Errorf("storage is unavailable")
	}
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		return RetentionApplyStep{}, fmt.Errorf("open retention writer: %w", err)
	}
	defer writer.Close()
	tx, err := writer.conn.BeginTx(ctx, nil)
	if err != nil {
		return RetentionApplyStep{}, fmt.Errorf("begin retention step: %w", err)
	}
	defer tx.Rollback()
	if err := requireEvidenceBatchForeignKeys(ctx, tx); err != nil {
		return RetentionApplyStep{}, err
	}
	st, err := readRetentionState(ctx, tx)
	if err != nil || !st.applying {
		return RetentionApplyStep{}, err
	}
	target := seconds(time.Duration(st.target.Int64))
	step := RetentionApplyStep{Applying: true, Phase: st.phase.String, Clamped: map[string]int64{}}
	cursor, upper := st.cursor, st.upper
	var finished bool
	switch step.Phase {
	case retentionPhaseBatches, retentionPhaseSweep:
		if !upper.Valid {
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(id),0) FROM evidence_batches`).Scan(&upper.Int64); err != nil {
				return RetentionApplyStep{}, err
			}
			upper.Valid, cursor = true, 0
		}
		var counts evidenceBatchClampCounts
		cursor, step.Batches, counts, finished, err = clampEvidenceBatchStep(ctx, tx, step.Phase == retentionPhaseSweep, cursor, upper.Int64, target)
		if err != nil {
			return RetentionApplyStep{}, err
		}
		step.Clamped["batch_observations"] = int64(counts.Observations)
		step.Clamped["batch_claims"] = int64(counts.Claims)
	default:
		var table retentionClampTable
		for _, candidate := range retentionClampTables {
			if candidate.name == step.Phase {
				table = candidate
			}
		}
		if table.name == "" {
			return RetentionApplyStep{}, ErrEvidenceBatchData
		}
		if !upper.Valid {
			if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT coalesce(max(rowid),0) FROM %s`, table.name)).Scan(&upper.Int64); err != nil {
				return RetentionApplyStep{}, err
			}
			upper.Valid, cursor = true, 0
		}
		var clamped int64
		cursor, clamped, finished, err = clampRetentionTableStep(ctx, tx, table, cursor, upper.Int64, target)
		if err != nil {
			return RetentionApplyStep{}, err
		}
		step.Clamped[table.name] = clamped
	}
	if finished {
		next := retentionPhaseAfter(step.Phase)
		if step.Phase == retentionPhaseSweep {
			_, err = tx.ExecContext(ctx, `UPDATE retention_settings SET state='idle',target_seconds=NULL,phase=NULL,cursor=0,upper_bound=NULL WHERE id=1`)
			step.Done = true
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE retention_settings SET phase=?,cursor=0,upper_bound=NULL WHERE id=1`, next)
		}
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE retention_settings SET cursor=?,upper_bound=? WHERE id=1`, cursor, upper.Int64)
	}
	if err != nil {
		return RetentionApplyStep{}, wrapWrite("advance retention clamp", err)
	}
	details, err := json.Marshal(map[string]any{"phase": step.Phase, "clamped": step.Clamped, "batches": step.Batches, "done": step.Done})
	if err != nil {
		return RetentionApplyStep{}, err
	}
	if err := insertStorageEvent(ctx, tx, retentionClampEventKind, s.now().Round(0).UTC(), details, writer.expiry); err != nil {
		return RetentionApplyStep{}, err
	}
	if err := tx.Commit(); err != nil {
		return RetentionApplyStep{}, wrapWrite("commit retention step", err)
	}
	return step, nil
}

// clampRetentionTableStep clamps up to retentionApplyStepRows rows after
// cursor, up to the frozen upper rowid. Rows written after the bound was
// frozen already use the new duration.
func clampRetentionTableStep(ctx context.Context, tx *sql.Tx, table retentionClampTable, cursor, upper int64, target time.Duration) (next, clamped int64, finished bool, err error) {
	var scanned, last int64
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*),coalesce(max(rowid),0) FROM
		(SELECT rowid FROM %s WHERE rowid>? AND rowid<=? ORDER BY rowid LIMIT ?)`, table.name), cursor, upper, retentionApplyStepRows).Scan(&scanned, &last); err != nil {
		return 0, 0, false, err
	}
	if scanned == 0 {
		return cursor, 0, true, nil
	}
	filter := ""
	if table.byClass {
		filter = " AND retention_class='standard'"
	}
	t := int64(target)
	// The own-time bound keeps own+target within int64.
	result, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET expires_at_ns=%s+? WHERE rowid>? AND rowid<=?%s AND %s<=? AND expires_at_ns>%s+?`,
		table.name, table.own, filter, table.own, table.own), t, cursor, last, math.MaxInt64-t, t)
	if err != nil {
		return 0, 0, false, wrapWrite("clamp "+table.name, err)
	}
	clamped, err = result.RowsAffected()
	if err != nil {
		return 0, 0, false, err
	}
	return last, clamped, scanned < int64(retentionApplyStepRows), nil
}

// clampEvidenceBatchStep clamps up to retentionApplyStepBatches batches after
// cursor, up to the frozen upper ID. A batch the clamp repartitions gets new
// IDs; those records are already clamped. The sweep selects only batches
// whose summary shows a latest expiry beyond the earliest own time plus the
// target: any batch holding an unclamped record matches, and a batch that
// matches but needs nothing is left unchanged.
func clampEvidenceBatchStep(ctx context.Context, tx *sql.Tx, sweep bool, cursor, upper int64, target time.Duration) (next int64, batches int, counts evidenceBatchClampCounts, finished bool, err error) {
	query := `SELECT id FROM evidence_batches WHERE id>? AND id<=? ORDER BY id LIMIT ?`
	args := []any{cursor, upper, retentionApplyStepBatches}
	if sweep {
		query = `SELECT id FROM evidence_batches WHERE id>? AND id<=?
			AND (last_observation_expiry_ns>first_observation_ns+? OR last_claim_expiry_ns>first_claim_ns+?) ORDER BY id LIMIT ?`
		args = []any{cursor, upper, int64(target), int64(target), retentionApplyStepBatches}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, 0, counts, false, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			break
		}
		ids = append(ids, id)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return 0, 0, counts, false, err
	}
	next = cursor
	for _, id := range ids {
		source, group, records, err := loadRetainedEvidenceBatch(ctx, tx, id)
		if err != nil {
			return 0, 0, counts, false, err
		}
		clamped, c := clampEvidenceRecords(records, target)
		if c.Observations+c.Claims > 0 {
			if err := rewriteEvidenceBatchRecords(ctx, tx, id, source, group, clamped); err != nil {
				return 0, 0, counts, false, err
			}
			counts.Observations += c.Observations
			counts.Claims += c.Claims
		}
		batches++
		next = id
	}
	return next, batches, counts, len(ids) < retentionApplyStepBatches, nil
}
