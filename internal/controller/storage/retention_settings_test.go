package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

const day = 24 * time.Hour

// retentionStore opens a store with the default 30-day standard duration and
// a frozen clock at the returned time.
func retentionStore(t *testing.T, dir string) (*Store, time.Time) {
	t.Helper()
	limits := DefaultLimits()
	limits.MaxBytes = 64 << 20
	s, err := Open(dir, limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, now
}

func retentionDB(t *testing.T, s *Store) *sql.DB {
	t.Helper()
	dsn, err := sqliteFileURI(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn+"?mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// timedBatchRecord is batch record n observed at at, ingested a minute
// later, with every expiry at expiry.
func timedBatchRecord(n int, at, expiry time.Time) EvidenceBatchRecord {
	r := batchSQLRecord(n)
	ingested, valid, exp := at.Add(time.Minute), at.Add(10*time.Minute), expiry
	r.Observation.SourceTime = &at
	r.Observation.IngestedAt = ingested
	r.ObservationExpiresAt = &exp
	for i := range r.Claims {
		r.Claims[i].Claim.ObservedAt = at
		r.Claims[i].Claim.ValidUntil = &valid
		r.Claims[i].ExpiresAt = expiry.Add(time.Duration(i+1) * time.Hour)
		r.Links[i].ValidFrom = at
		r.Links[i].ValidUntil = &valid
		r.Links[i].CreatedAt = at
	}
	return r
}

func runRetentionSteps(t *testing.T, s *Store) []RetentionApplyStep {
	t.Helper()
	var steps []RetentionApplyStep
	for i := 0; i < 1000; i++ {
		step, err := s.RunRetentionApplyStep(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !step.Applying {
			return steps
		}
		steps = append(steps, step)
		if step.Done {
			return steps
		}
	}
	t.Fatal("clamp did not finish")
	return nil
}

func expiryOf(t *testing.T, s *Store, table, id string) int64 {
	t.Helper()
	var expiry int64
	// Only test-owned constant table names enter this helper.
	if err := s.conn.QueryRowContext(context.Background(), "SELECT expires_at_ns FROM "+table+" WHERE id=?", id).Scan(&expiry); err != nil {
		t.Fatal(table, id, err)
	}
	return expiry
}

// allBatches loads and verifies every stored batch: the record expiries, the
// lookup expiries and the batch-summary expiries must agree.
func allBatches(t *testing.T, db *sql.DB) map[int64][]EvidenceBatchRecord {
	t.Helper()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM evidence_batches ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	result := map[int64][]EvidenceBatchRecord{}
	for _, id := range ids {
		_, _, records, err := loadRetainedEvidenceBatch(ctx, tx, id)
		if err != nil {
			t.Fatal("batch expiry copies disagree", id, err)
		}
		result[id] = records
	}
	return result
}

func requireClamped(t *testing.T, records []EvidenceBatchRecord, target time.Duration) {
	t.Helper()
	for _, r := range records {
		if r.Observation != nil && r.ObservationExpiresAt.After(r.Observation.IngestedAt.Add(target)) {
			t.Fatal("unclamped batch observation", r.Observation.ID)
		}
		for _, c := range r.Claims {
			if c.ExpiresAt.After(c.Claim.ObservedAt.Add(target)) {
				t.Fatal("unclamped batch claim", c.Claim.ID)
			}
		}
	}
}

func TestRetentionPresetsAndValidation(t *testing.T) {
	presets := RetentionStandardPresets()
	want := []time.Duration{7 * day, 14 * day, 30 * day, 60 * day, 90 * day}
	if fmt.Sprint(presets) != fmt.Sprint(want) || DefaultLimits().Retention[domain.RetentionStandard] != DefaultStandardRetention || !isRetentionStandardPreset(DefaultStandardRetention) {
		t.Fatal(presets)
	}
	// ADR 0011: no preset is shorter than a window that reads standard
	// records. Device Watch identity continuity is checked in its package.
	for _, preset := range presets {
		if preset < deviceActivityHistoryWindow {
			t.Fatal("preset shorter than device activity history", preset)
		}
	}
	s, _ := retentionStore(t, t.TempDir())
	ctx := context.Background()
	for _, d := range []time.Duration{0, -day, day, 10 * day, 30*day + time.Second, 365 * day} {
		if _, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, d); !errors.Is(err, ErrRetentionDuration) {
			t.Fatal(d, err)
		}
		if _, err := s.PreviewRetentionChange(ctx, domain.RetentionStandard, d); !errors.Is(err, ErrRetentionDuration) {
			t.Fatal(d, err)
		}
	}
	for _, class := range []domain.RetentionClass{domain.RetentionEphemeral, domain.RetentionShort, domain.RetentionAudit} {
		if _, err := s.ApplyRetentionChange(ctx, class, 7*day); !errors.Is(err, ErrRetentionClassFixed) {
			t.Fatal(class, err)
		}
	}
	// The table refuses a non-preset even from a direct write.
	if _, err := s.conn.ExecContext(ctx, `UPDATE retention_settings SET standard_seconds=86400`); err == nil {
		t.Fatal("non-preset saved")
	}
	settings, err := s.RetentionSettings(ctx)
	if err != nil || settings.Standard != 30*day || settings.Saved || settings.Applying {
		t.Fatal(settings, err)
	}
	if change, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, 30*day); err != nil || change.Changed {
		t.Fatal("unchanged setting", change, err)
	}
	if n, _ := s.StorageEventCount(ctx, retentionClampEventKind); n != 0 {
		t.Fatal(n)
	}
}

func TestRetentionPolicyIsLiveForOpenWritersAndStagers(t *testing.T) {
	ctx := context.Background()
	s, _ := retentionStore(t, t.TempDir())
	s.now = time.Now
	seedScopeAndSensor(t, s, "scope.fixture", "sensor.fixture", time.Now().UTC())
	r := batchSQLRecord(1)
	ingestor, err := NewEvidenceBatchIngestor(s, 1, nil, func(context.Context, *MixedIdentitySnapshot, domain.Observation) (EvidenceBatchPlan, error) {
		return fixtureBatchPlan(r), nil
	}, unusedLegacyRepair)
	if err != nil {
		t.Fatal(err)
	}
	defer ingestor.Close(ctx)
	stager, err := NewEvidenceBatchStager(s.limits, func(context.Context, *MixedIdentitySnapshot, domain.Observation) (EvidenceBatchPlan, error) {
		return EvidenceBatchPlan{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	writer, err := openEvidenceBatchWriter(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	sink := ingestor.sink.(*evidenceBatchIngestionSink)
	for _, d := range []time.Duration{30 * day, 14 * day} {
		if d != 30*day {
			if _, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, d); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := stager.retention.duration(domain.RetentionStandard); got != d {
			t.Fatal("stager kept a copy", got)
		}
		if got, _ := sink.stager.retention.duration(domain.RetentionStandard); got != d {
			t.Fatal("ingestion stager kept a copy", got)
		}
		before := time.Now()
		if at, err := writer.expiry(domain.RetentionStandard); err != nil || at < before.Add(d).UnixNano() || at > time.Now().Add(d).UnixNano() {
			t.Fatal("pinned writer kept a copy", err)
		}
		if got := s.RetentionDurations()[domain.RetentionStandard]; got != d {
			t.Fatal(got)
		}
	}
	// A record the open ingestor writes after the change uses the new value.
	before := time.Now()
	receipt, err := ingestor.SubmitObservation(ctx, *r.Observation, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := receipt.Wait(ctx); err != nil || !result.Inserted {
		t.Fatal(result, err)
	}
	var expiry int64
	if err := s.conn.QueryRowContext(ctx, `SELECT expires_at_ns FROM evidence_batch_lookup`).Scan(&expiry); err != nil {
		t.Fatal(err)
	}
	if expiry < before.Add(14*day).UnixNano() || expiry > time.Now().Add(14*day).UnixNano() {
		t.Fatal("ingestor used the old duration", time.Unix(0, expiry))
	}
	// The other classes stay fixed.
	if got := s.RetentionDurations(); got[domain.RetentionEphemeral] != day || got[domain.RetentionShort] != 7*day || got[domain.RetentionAudit] != 180*day {
		t.Fatal(got)
	}
}

func TestRetentionChangeWaitsForWritesInFlight(t *testing.T) {
	ctx := context.Background()
	s, _ := retentionStore(t, t.TempDir())
	release := s.holdRetention()
	done := make(chan error, 1)
	go func() {
		_, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatal("change committed during a write", err)
	case <-time.After(100 * time.Millisecond):
	}
	// The write in flight still computes from the old duration.
	if at, err := s.expiry(domain.RetentionStandard); err != nil || at != s.now().Add(30*day).UnixNano() {
		t.Fatal(err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if at, err := s.expiry(domain.RetentionStandard); err != nil || at != s.now().Add(7*day).UnixNano() {
		t.Fatal(err)
	}
}

type retentionFixture struct {
	s       *Store
	db      *sql.DB
	now     time.Time
	expect  map[string]int64 // table/id -> expiry after a clamp to 7 days
	records []EvidenceBatchRecord
}

// seedRetentionFixture stores standard records of every kind written under
// the 30-day default at different times, plus records of other classes.
func seedRetentionFixture(t *testing.T, dir string) *retentionFixture {
	t.Helper()
	ctx := context.Background()
	s, now := retentionStore(t, dir)
	f := &retentionFixture{s: s, db: retentionDB(t, s), now: now, expect: map[string]int64{}}
	seedScopeAndSensor(t, s, "scope.home", "sensor.home", now.Add(-60*day))
	seedScopeAndSensor(t, s, "scope.fixture", "sensor.fixture", now.Add(-60*day))
	at := func(offset time.Duration) { s.now = func() time.Time { return now.Add(offset) } }
	clamp := func(own time.Time, stored int64) int64 { return min(stored, own.Add(7*day).UnixNano()) }
	// Legacy observations, claims, findings and audits.
	for i, age := range []time.Duration{20 * day, 10 * day, 3 * day, time.Hour} {
		at(-age)
		own := now.Add(-age)
		o := observationFixture(fmt.Sprintf("obs.%d", i), "scope.home", "sensor.home", own)
		if _, err := s.InsertObservation(ctx, o); err != nil {
			t.Fatal(err)
		}
		f.expect["observations/"+o.ID] = clamp(own, own.Add(30*day).UnixNano())
		claim := domain.IdentityClaim{ID: fmt.Sprintf("claim.%d", i), ScopeID: "scope.home", Kind: domain.ClaimMAC, Value: fmt.Sprintf("02:00:00:00:00:%02x", i),
			ObservedAt: own, SourceSensorID: "sensor.home", SourceObservationID: o.ID, Retention: domain.RetentionStandard}
		if err := s.InsertIdentityClaim(ctx, claim); err != nil {
			t.Fatal(err)
		}
		f.expect["identity_claims/"+claim.ID] = clamp(own, own.Add(30*day).UnixNano())
		finding := domain.Finding{ID: fmt.Sprintf("finding.%d", i), ScopeID: "scope.home", DetectorID: "fixture", DetectorVersion: "1", Category: "new-device",
			Severity: "informational", ObservedAt: own, CreatedAt: own, SchemaVersion: 1, Payload: json.RawMessage(`{}`), Retention: domain.RetentionStandard}
		if err := s.InsertFinding(ctx, finding); err != nil {
			t.Fatal(err)
		}
		f.expect["findings/"+finding.ID] = clamp(own, own.Add(30*day).UnixNano())
		for _, class := range []domain.RetentionClass{domain.RetentionStandard, domain.RetentionAudit} {
			event := domain.AuditEvent{ID: fmt.Sprintf("audit.%s.%d", class, i), Kind: "fixture-run", Actor: "controller", OccurredAt: own,
				SchemaVersion: 1, Payload: json.RawMessage(`{}`), Retention: class}
			if err := s.InsertAuditEvent(ctx, event); err != nil {
				t.Fatal(err)
			}
			stored := own.Add(30 * day).UnixNano()
			if class == domain.RetentionAudit {
				f.expect["audit_events/"+event.ID] = own.Add(180 * day).UnixNano()
			} else {
				f.expect["audit_events/"+event.ID] = clamp(own, stored)
			}
		}
		// Other classes are never clamped.
		other := observationFixture(fmt.Sprintf("obs.ephemeral.%d", i), "scope.home", "sensor.home", own)
		other.Retention = domain.RetentionEphemeral
		if _, err := s.InsertObservation(ctx, other); err != nil {
			t.Fatal(err)
		}
		f.expect["observations/"+other.ID] = own.Add(day).UnixNano()
		sample := domain.CoverageSample{ID: fmt.Sprintf("coverage.%d", i), ScopeID: "scope.home", SensorID: "sensor.home", CapabilityID: "fixture",
			Status: "current", StartedAt: own, EndedAt: own, SchemaVersion: 1, Evidence: json.RawMessage(`{}`), Retention: domain.RetentionShort}
		if err := s.InsertCoverageSample(ctx, sample); err != nil {
			t.Fatal(err)
		}
		f.expect["coverage_samples/"+sample.ID] = own.Add(7 * day).UnixNano()
	}
	// Automatic-check cycles, one finished and one unfinished.
	at(0)
	authorization, err := s.CreateAutomaticAuthorization(ctx, AutomaticAuthorization{ScopeID: "scope.home", Gateway: automaticAuthorization("").Gateway,
		AttachmentKey: [32]byte{1}, AttachmentDigest: [32]byte{2}, Fingerprint: [32]byte{3}, Interval: AutomaticCheckInterval})
	if err != nil {
		t.Fatal(err)
	}
	for i, age := range []time.Duration{20 * day, 2 * day} {
		at(-age)
		cycle, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: authorization.ID, ScopeID: "scope.home", BootSession: "boot-1"})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := s.FinishAutomaticCycle(ctx, cycle.ID, json.RawMessage(`{"ok":true}`)); err != nil {
				t.Fatal(err)
			}
		}
		own := now.Add(-age)
		f.expect["automatic_check_cycles/"+cycle.ID] = clamp(own, own.Add(30*day).UnixNano())
	}
	at(0)
	// Batch records over several batches.
	for i, age := range []time.Duration{25 * day, 20 * day, 12 * day, 5 * day, day} {
		own := now.Add(-age)
		r := timedBatchRecord(i+1, own, own.Add(30*day))
		if i == 2 {
			r.Observation.SourceStream = "fixture.other"
		}
		if ok, err := batchSQLAppend(t, f.db, r); !ok || err != nil {
			t.Fatal(ok, err)
		}
		f.records = append(f.records, r)
	}
	return f
}

func (f *retentionFixture) verify(t *testing.T) {
	t.Helper()
	for key, want := range f.expect {
		table, id, _ := strings.Cut(key, "/")
		if got := expiryOf(t, f.s, table, id); got != want {
			t.Fatalf("%s expiry %s, want %s", key, time.Unix(0, got).UTC(), time.Unix(0, want).UTC())
		}
	}
	var got []EvidenceBatchRecord
	for _, records := range allBatches(t, f.db) {
		requireClamped(t, records, 7*day)
		got = append(got, records...)
	}
	if len(got) != len(f.records) {
		t.Fatal("batch records lost", len(got))
	}
	byID := map[string]EvidenceBatchRecord{}
	for _, r := range got {
		byID[r.Observation.ID] = r
	}
	for _, want := range f.records {
		r := byID[want.Observation.ID]
		if r.Observation == nil || !r.ObservationExpiresAt.Equal(minTime(*want.ObservationExpiresAt, want.Observation.IngestedAt.Add(7*day))) {
			t.Fatal("batch observation expiry", want.Observation.ID)
		}
		for i, c := range r.Claims {
			if !c.ExpiresAt.Equal(minTime(want.Claims[i].ExpiresAt, want.Claims[i].Claim.ObservedAt.Add(7*day))) {
				t.Fatal("batch claim expiry", c.Claim.ID)
			}
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func TestRetentionShorteningClampsStoredRecordsInSteps(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	restore := retentionApplyStepRows
	retentionApplyStepRows, retentionApplyStepBatches = 3, 2
	t.Cleanup(func() { retentionApplyStepRows, retentionApplyStepBatches = restore, 32 })

	preview, err := f.s.PreviewRetentionChange(ctx, domain.RetentionStandard, 7*day)
	if err != nil || !preview.Shortens || preview.Applying || preview.BatchCountsAtLeast {
		t.Fatal(preview, err)
	}
	// Ages 20 and 10 days expire now; 3 days and an hour do not.
	want := map[string]int64{"observations": 2, "identity_claims": 2, "findings": 2, "audit_events": 2, "automatic_check_cycles": 1, "batch_observations": 3, "batch_claims": 6}
	if fmt.Sprint(preview.Expiring) != fmt.Sprint(want) {
		t.Fatal(preview.Expiring)
	}
	if longer, err := f.s.PreviewRetentionChange(ctx, domain.RetentionStandard, 60*day); err != nil || longer.Shortens || len(longer.Expiring) != 0 {
		t.Fatal(longer, err)
	}

	change, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day)
	if err != nil || !change.Changed || !change.Shortened || change.Previous != 30*day || change.Current != 7*day {
		t.Fatal(change, err)
	}
	settings, err := f.s.RetentionSettings(ctx)
	if err != nil || !settings.Applying || settings.Standard != 7*day || !settings.Saved || settings.Previous != 30*day || settings.Phase != "observations" {
		t.Fatal(settings, err)
	}
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 14*day); !errors.Is(err, ErrRetentionChangeInProgress) {
		t.Fatal(err)
	}
	if preview, err := f.s.PreviewRetentionChange(ctx, domain.RetentionStandard, 14*day); err != nil || !preview.Applying || preview.Shortens {
		t.Fatal(preview, err)
	}
	var payload string
	if err := f.s.conn.QueryRowContext(ctx, `SELECT payload FROM audit_events WHERE kind=? AND retention_class='audit'`, RetentionSettingsAuditKind).Scan(&payload); err != nil ||
		payload != `{"applies_to":"stored-and-new-records","class":"standard","previous_seconds":2592000,"standard_seconds":604800}` {
		t.Fatal(payload, err)
	}

	steps := runRetentionSteps(t, f.s)
	if len(steps) < 8 || !steps[len(steps)-1].Done || steps[len(steps)-1].Phase != retentionPhaseSweep {
		t.Fatal(len(steps), steps)
	}
	if n, err := f.s.StorageEventCount(ctx, retentionClampEventKind); err != nil || n != len(steps) {
		t.Fatal("each step commits one storage event", n, len(steps), err)
	}
	total := map[string]int64{}
	for _, step := range steps {
		for table, n := range step.Clamped {
			total[table] += n
		}
	}
	// Every standard record older than an hour has a stored expiry beyond its
	// own time plus seven days; the hour-old one and the 1-day cycle clamp too.
	if total["observations"] != 4 || total["identity_claims"] != 4 || total["findings"] != 4 || total["audit_events"] != 4 ||
		total["automatic_check_cycles"] != 2 || total["batch_observations"] != 5 || total["batch_claims"] != 10 {
		t.Fatal(total)
	}
	f.verify(t)
	settings, err = f.s.RetentionSettings(ctx)
	if err != nil || settings.Applying || settings.Standard != 7*day || settings.Phase != "" {
		t.Fatal(settings, err)
	}
	if pending, err := f.s.RetentionApplyPending(ctx); err != nil || pending {
		t.Fatal(pending, err)
	}
	if step, err := f.s.RunRetentionApplyStep(ctx); err != nil || step.Applying {
		t.Fatal("idle step ran", step, err)
	}
	// New records use the new duration.
	o := observationFixture("obs.new", "scope.home", "sensor.home", f.now)
	if _, err := f.s.InsertObservation(ctx, o); err != nil || expiryOf(t, f.s, "observations", "obs.new") != f.now.Add(7*day).UnixNano() {
		t.Fatal(err)
	}
}

func TestRetentionClampHidesRecordsAfterEachStep(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	view, err := NewCanonicalEvidenceView(f.s)
	if err != nil {
		t.Fatal(err)
	}
	visible := func(scope string) map[string]bool {
		page, err := view.ListObservations(ctx, ObservationQuery{ScopeID: scope, Since: f.now.Add(-30 * day), Until: f.now, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, o := range page.Observations {
			ids[o.ID] = true
		}
		return ids
	}
	old := f.records[0].Observation.ID
	if !visible("scope.home")["obs.0"] || !visible("scope.fixture")[old] {
		t.Fatal("fixture not visible before the change")
	}
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	step, err := f.s.RunRetentionApplyStep(ctx)
	if err != nil || step.Phase != "observations" || step.Clamped["observations"] != 4 {
		t.Fatal(step, err)
	}
	if got := visible("scope.home"); got["obs.0"] || got["obs.1"] || !got["obs.2"] || !got["obs.3"] {
		t.Fatal("legacy readers still show clamped records", got)
	}
	if !visible("scope.fixture")[old] {
		t.Fatal("batch clamped before its phase")
	}
	for {
		step, err = f.s.RunRetentionApplyStep(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if step.Phase == retentionPhaseBatches {
			break
		}
	}
	if got := visible("scope.fixture"); got[old] || got[f.records[1].Observation.ID] || !got[f.records[3].Observation.ID] {
		t.Fatal("batch readers still show clamped records", got)
	}
}

func TestRetentionClampResumesAfterRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := seedRetentionFixture(t, dir)
	restore := retentionApplyStepRows
	retentionApplyStepRows, retentionApplyStepBatches = 2, 1
	t.Cleanup(func() { retentionApplyStepRows, retentionApplyStepBatches = restore, 32 })
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		if step, err := f.s.RunRetentionApplyStep(ctx); err != nil || step.Done {
			t.Fatal(step, err)
		}
	}
	settings, err := f.s.RetentionSettings(ctx)
	if err != nil || !settings.Applying || settings.Phase == "observations" {
		t.Fatal(settings, err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	// The configured default is 30 days; the saved setting wins.
	reopened, err := Open(dir, Limits{MaxBytes: 64 << 20, Retention: DefaultLimits().Retention})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	reopened.now = f.s.now
	if got := reopened.RetentionDurations()[domain.RetentionStandard]; got != 7*day {
		t.Fatal("saved setting not loaded", got)
	}
	if pending, err := reopened.RetentionApplyPending(ctx); err != nil || !pending {
		t.Fatal(pending, err)
	}
	resumed, err := reopened.RetentionSettings(ctx)
	if err != nil || resumed.Phase != settings.Phase {
		t.Fatal(resumed, err)
	}
	steps := runRetentionSteps(t, reopened)
	if len(steps) == 0 || !steps[len(steps)-1].Done {
		t.Fatal(steps)
	}
	f.s, f.db = reopened, retentionDB(t, reopened)
	f.verify(t)
}

func TestRetentionLengtheningAppliesToNewRecordsOnly(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	before := map[string]int64{}
	for key := range f.expect {
		table, id, _ := strings.Cut(key, "/")
		before[key] = expiryOf(t, f.s, table, id)
	}
	batches := allBatches(t, f.db)
	change, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 60*day)
	if err != nil || !change.Changed || change.Shortened || change.Current != 60*day {
		t.Fatal(change, err)
	}
	if pending, err := f.s.RetentionApplyPending(ctx); err != nil || pending {
		t.Fatal(pending, err)
	}
	if step, err := f.s.RunRetentionApplyStep(ctx); err != nil || step.Applying {
		t.Fatal(step, err)
	}
	for key, want := range before {
		table, id, _ := strings.Cut(key, "/")
		if got := expiryOf(t, f.s, table, id); got != want {
			t.Fatal("lengthening changed a stored record", key)
		}
	}
	if !reflect.DeepEqual(allBatches(t, f.db), batches) {
		t.Fatal("lengthening rewrote batches")
	}
	o := observationFixture("obs.new", "scope.home", "sensor.home", f.now)
	if _, err := f.s.InsertObservation(ctx, o); err != nil || expiryOf(t, f.s, "observations", "obs.new") != f.now.Add(60*day).UnixNano() {
		t.Fatal(err)
	}
	var count int
	if err := f.s.conn.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE kind=? AND json_extract(payload,'$.applies_to')='new-records'`, RetentionSettingsAuditKind).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	// A later shortening clamps from each record's own time, not from the
	// longer setting's expiry.
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	runRetentionSteps(t, f.s)
	if got := expiryOf(t, f.s, "observations", "obs.new"); got != f.now.Add(7*day).UnixNano() {
		t.Fatal(time.Unix(0, got))
	}
	f.verify(t)
}

// Pruning and deletion rewrite batches through the same path as the clamp.
// While a change is applied, a rewrite that splits a batch past the frozen
// bound still clamps every part.
func TestRetentionRewriteDuringApplyClampsSplitBatches(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	// A batch that pruning will rewrite: one record already expired, one
	// unclamped survivor.
	expired, survivor := timedBatchRecord(60, f.now.Add(-26*day), f.now.Add(-time.Hour)), timedBatchRecord(61, f.now.Add(-10*day), f.now.Add(20*day))
	for _, r := range []EvidenceBatchRecord{expired, survivor} {
		r.Observation.SourceStream = "fixture.prune"
		if ok, err := batchSQLAppend(t, f.db, r); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id, maxID int64
	if err := tx.QueryRowContext(ctx, `SELECT min(id),max(id) FROM evidence_batches`).Scan(&id, &maxID); err != nil {
		t.Fatal(err)
	}
	source, group, records, err := loadRetainedEvidenceBatch(ctx, tx, id)
	if err != nil {
		t.Fatal(err)
	}
	// Grown payloads force the rewrite to repartition into new batch IDs.
	grown := append([]EvidenceBatchRecord(nil), records...)
	own := f.now.Add(-20 * day)
	for i := 100; i < 120; i++ {
		r := timedBatchRecord(i, own, own.Add(30*day))
		r.Observation.Payload = json.RawMessage(`{"padding":"` + strings.Repeat("a", 60000) + `"}`)
		grown = append(grown, r)
	}
	if err := rewriteEvidenceBatchRecords(ctx, tx, id, source, group, grown); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	split := 0
	for batch, records := range allBatches(t, f.db) {
		if batch == id || batch > maxID {
			requireClamped(t, records, 7*day)
		}
		if batch > maxID {
			split++
		}
	}
	if split == 0 {
		t.Fatal("rewrite did not split past the bound")
	}
	// Pruning during the apply clamps the survivors it rewrites.
	result, err := f.s.PruneEvidenceBatchExpired(ctx, f.now, 100, 100)
	if err != nil || result.BatchObservations == 0 {
		t.Fatal(result, err)
	}
	found := false
	for _, records := range allBatches(t, f.db) {
		for _, r := range records {
			if r.Observation != nil && r.Observation.ID == survivor.Observation.ID {
				requireClamped(t, records, 7*day)
				found = true
			}
		}
	}
	if !found {
		t.Fatal("survivor lost")
	}
	runRetentionSteps(t, f.s)
	for _, records := range allBatches(t, f.db) {
		requireClamped(t, records, 7*day)
	}
}

func TestRetentionSweepClampsBatchesMissedBeforeIt(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	for {
		settings, err := f.s.RetentionSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if settings.Phase == retentionPhaseSweep {
			break
		}
		if step, err := f.s.RunRetentionApplyStep(ctx); err != nil || step.Done {
			t.Fatal(step, err)
		}
	}
	// A batch that escaped the batch phase: appended unclamped behind its
	// frozen bound, as no live path does.
	own := f.now.Add(-20 * day)
	missed := timedBatchRecord(50, own, own.Add(30*day))
	missed.Observation.SourceStream = "fixture.missed"
	if ok, err := batchSQLAppend(t, f.db, missed); !ok || err != nil {
		t.Fatal(ok, err)
	}
	f.records = append(f.records, missed)
	steps := runRetentionSteps(t, f.s)
	var clamped int64
	for _, step := range steps {
		if step.Phase != retentionPhaseSweep {
			t.Fatal("sweep did not run last", step.Phase)
		}
		clamped += step.Clamped["batch_observations"]
	}
	if clamped != 1 || !steps[len(steps)-1].Done {
		t.Fatal(clamped, steps)
	}
	f.verify(t)
}

func TestAutomaticCycleUpdateGuardBranches(t *testing.T) {
	ctx := context.Background()
	s, _ := settingsStore(t)
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	start := func() AutomaticCycle {
		c, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1", Uptime: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	exec := func(query string, args ...any) error {
		_, err := s.conn.ExecContext(ctx, query, args...)
		return err
	}
	open, finished := start(), start()
	expiry := expiryOf(t, s, "automatic_check_cycles", open.ID)
	// Branch 1: finishing, once, with the expiry unchanged.
	if err := exec(`UPDATE automatic_check_cycles SET finished_at_ns=started_at_ns+1, summary='{}', expires_at_ns=expires_at_ns-1 WHERE id=?`, finished.ID); err == nil {
		t.Fatal("finishing changed the expiry")
	}
	if err := s.FinishAutomaticCycle(ctx, finished.ID, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := exec(`UPDATE automatic_check_cycles SET summary='{"ok":false}' WHERE id=?`, finished.ID); err == nil {
		t.Fatal("finished cycle changed")
	}
	if err := s.FinishAutomaticCycle(ctx, finished.ID, json.RawMessage(`{}`)); !errors.Is(err, ErrAutomaticCycle) {
		t.Fatal("finished twice", err)
	}
	// Branch 2: an expiry-only decrease, on a finished or unfinished cycle.
	for _, id := range []string{open.ID, finished.ID} {
		if err := exec(`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-? WHERE id=?`, int64(day), id); err != nil {
			t.Fatal(id, err)
		}
	}
	if got := expiryOf(t, s, "automatic_check_cycles", open.ID); got != expiry-int64(day) {
		t.Fatal(got)
	}
	for _, update := range []string{
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns+1 WHERE id=?`,
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns WHERE id=?`,
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1, uptime_ns=uptime_ns+1 WHERE id=?`,
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1, boot_session='boot-2' WHERE id=?`,
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1, started_at_ns=started_at_ns-1 WHERE id=?`,
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1, summary='{"ok":false}' WHERE id=?`,
		`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1, finished_at_ns=finished_at_ns+1 WHERE id=?`,
	} {
		if err := exec(update, finished.ID); err == nil {
			t.Fatal("finished cycle accepted", update)
		}
	}
	// Decreasing an unfinished cycle's expiry while finishing it is neither
	// branch.
	if err := exec(`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1, finished_at_ns=started_at_ns, summary='{}' WHERE id=?`, open.ID); err == nil {
		t.Fatal("finish with an expiry change accepted")
	}
	if err := s.FinishAutomaticCycle(ctx, open.ID, json.RawMessage(`{}`)); err != nil {
		t.Fatal("decreased cycle cannot finish", err)
	}
}

func TestRetentionSettingsMigrationFromSchema9(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	// Roll the database back to schema 9: drop the settings table and restore
	// the old cycle guard.
	for _, statement := range []string{
		`DROP TABLE retention_settings`,
		`DROP TRIGGER automatic_check_cycle_update_guard`,
		`CREATE TRIGGER automatic_check_cycle_update_guard BEFORE UPDATE ON automatic_check_cycles BEGIN SELECT 1; END`,
		`PRAGMA user_version=9`,
	} {
		if _, err := s.conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != 10 {
		t.Fatal(version, err)
	}
	settings, err := s.RetentionSettings(ctx)
	if err != nil || settings.Saved || settings.Applying || settings.Standard != 30*day {
		t.Fatal(settings, err)
	}
	var trigger string
	if err := s.conn.QueryRowContext(ctx, `SELECT sql FROM sqlite_schema WHERE name='automatic_check_cycle_update_guard'`).Scan(&trigger); err != nil || !strings.Contains(trigger, "NEW.expires_at_ns < OLD.expires_at_ns") {
		t.Fatal(trigger, err)
	}
}
