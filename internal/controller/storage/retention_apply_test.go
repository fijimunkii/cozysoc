package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// v9CycleGuard is the exact automatic-check cycle update guard of schemas 8
// and 9.
func v9CycleGuard(t *testing.T) string {
	t.Helper()
	start := strings.Index(migrationV8, "CREATE TRIGGER automatic_check_cycle_update_guard")
	if start < 0 {
		t.Fatal("v9 guard not found")
	}
	end := strings.Index(migrationV8[start:], "\nEND;")
	return migrationV8[start : start+end+len("\nEND;")]
}

func TestRetentionSettingsMigrationFromSchema9(t *testing.T) {
	ctx := context.Background()
	s, dir := settingsStore(t)
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	var cycles [2]AutomaticCycle
	for i := range cycles {
		if cycles[i], err = s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"}); err != nil {
			t.Fatal(err)
		}
	}
	open, finished := cycles[0], cycles[1]
	if err := s.FinishAutomaticCycle(ctx, finished.ID, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	// Turn the database back into schema 9: no settings table and the exact
	// v9 guard, which refuses every expiry change, and no later tables.
	for _, statement := range append(schema11Statements(t),
		`DROP TABLE check_opt_ins`,
		`DROP TABLE retention_settings`,
		`DROP TRIGGER automatic_check_cycle_update_guard`,
		v9CycleGuard(t),
		`PRAGMA user_version=9`,
	) {
		if _, err := s.conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{open.ID, finished.ID} {
		if _, err := s.conn.ExecContext(ctx, `UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-1 WHERE id=?`, id); err == nil {
			t.Fatal("v9 guard allowed an expiry change")
		}
	}
	expiries := map[string]int64{open.ID: expiryOf(t, s, "automatic_check_cycles", open.ID), finished.ID: expiryOf(t, s, "automatic_check_cycles", finished.ID)}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != schemaVersion {
		t.Fatal(version, err)
	}
	settings, err := s.RetentionSettings(ctx)
	if err != nil || settings.Saved || settings.Applying || settings.Standard != 30*day {
		t.Fatal(settings, err)
	}
	for id, expiry := range expiries {
		if got := expiryOf(t, s, "automatic_check_cycles", id); got != expiry {
			t.Fatal("upgrade changed a cycle", id)
		}
	}
	exec := func(query string, args ...any) error {
		_, err := s.conn.ExecContext(ctx, query, args...)
		return err
	}
	// Branch 2 on both upgraded rows: an expiry-only decrease.
	for _, id := range []string{open.ID, finished.ID} {
		if err := exec(`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns-? WHERE id=?`, int64(day), id); err != nil {
			t.Fatal(id, err)
		}
		if err := exec(`UPDATE automatic_check_cycles SET expires_at_ns=expires_at_ns+1 WHERE id=?`, id); err == nil {
			t.Fatal("upgraded guard allowed an increase", id)
		}
	}
	if err := exec(`UPDATE automatic_check_cycles SET summary='{}' WHERE id=?`, finished.ID); err == nil {
		t.Fatal("upgraded guard changed a finished cycle")
	}
	// Branch 1 on the upgraded unfinished row: finishing, expiry unchanged.
	if err := exec(`UPDATE automatic_check_cycles SET finished_at_ns=started_at_ns, summary='{}', expires_at_ns=expires_at_ns-1 WHERE id=?`, open.ID); err == nil {
		t.Fatal("finishing changed the expiry")
	}
	if err := s.FinishAutomaticCycle(ctx, open.ID, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAutomaticCycle(ctx, open.ID, json.RawMessage(`{}`)); !errors.Is(err, ErrAutomaticCycle) {
		t.Fatal("finished twice", err)
	}
}

func TestRetentionApplyStuckIsReportedRetriedAndReplaced(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	now := f.now
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	// A lookup whose expiry disagrees with its record fails batch validation.
	corrupt := `UPDATE evidence_batch_lookup SET expires_at_ns=expires_at_ns+? WHERE batch_id=(SELECT min(batch_id) FROM evidence_batch_lookup) AND slot=0`
	if _, err := f.s.conn.ExecContext(ctx, corrupt, 1); err != nil {
		t.Fatal(err)
	}
	var step RetentionApplyStep
	var err error
	for i := 0; ; i++ {
		step, err = f.s.RunRetentionApplyStep(ctx)
		if errors.Is(err, ErrRetentionApplyStuck) {
			break
		}
		if err != nil || step.Done || i > 100 {
			t.Fatal(step, err)
		}
	}
	if !step.Stuck || step.ErrorClass != RetentionApplyCorruptEvidence || step.Phase != retentionPhaseBatches {
		t.Fatal(step)
	}
	settings, err := f.s.RetentionSettings(ctx)
	if err != nil || !settings.Applying || !settings.Stuck || settings.ErrorClass != RetentionApplyCorruptEvidence ||
		settings.NextAttemptAt == nil || !settings.NextAttemptAt.Equal(now.Add(time.Minute)) {
		t.Fatal(settings, err)
	}
	health, err := f.s.RetentionApplyHealth(ctx)
	if err != nil || health.State != RetentionApplyStuck || health.Attempts != 1 || health.ErrorClass != RetentionApplyCorruptEvidence ||
		health.Phase != retentionPhaseBatches || health.ChangedAt == nil || !health.NextAttemptAt.Equal(now.Add(time.Minute)) {
		t.Fatal(health, err)
	}
	// The backoff defers the next step, which does nothing.
	events, _ := f.s.StorageEventCount(ctx, retentionClampEventKind)
	if pending, err := f.s.RetentionApplyPending(ctx); err != nil || pending {
		t.Fatal(pending, err)
	}
	if step, err := f.s.RunRetentionApplyStep(ctx); err != nil || !step.Stuck || len(step.Clamped) != 0 {
		t.Fatal(step, err)
	}
	if after, _ := f.s.StorageEventCount(ctx, retentionClampEventKind); after != events {
		t.Fatal("deferred step wrote an event")
	}
	// After the backoff it retries, fails again and backs off longer.
	f.s.now = func() time.Time { return now.Add(time.Minute) }
	if pending, err := f.s.RetentionApplyPending(ctx); err != nil || !pending {
		t.Fatal(pending, err)
	}
	if _, err := f.s.RunRetentionApplyStep(ctx); !errors.Is(err, ErrRetentionApplyStuck) {
		t.Fatal(err)
	}
	if health, _ := f.s.RetentionApplyHealth(ctx); health.Attempts != 2 || !health.NextAttemptAt.Equal(now.Add(3*time.Minute)) {
		t.Fatal(health)
	}
	// The duration already in force changes nothing; the apply stays stuck.
	if same, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil || same.Changed {
		t.Fatal(same, err)
	}
	if settings, _ := f.s.RetentionSettings(ctx); !settings.Stuck {
		t.Fatal(settings)
	}
	// A new change replaces the stuck apply, even a longer one, and starts
	// again from the first phase.
	change, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 14*day)
	if err != nil || !change.Changed || change.Shortened || !change.Replaced || !change.Clamping || change.Previous != 7*day {
		t.Fatal(change, err)
	}
	health, err = f.s.RetentionApplyHealth(ctx)
	if err != nil || health.State != RetentionApplyApplying || health.Attempts != 0 || health.ErrorClass != "" || health.NextAttemptAt != nil || health.Phase != "observations" {
		t.Fatal(health, err)
	}
	if _, err := f.s.conn.ExecContext(ctx, corrupt, -1); err != nil {
		t.Fatal(err)
	}
	if steps := runRetentionSteps(t, f.s); !steps[len(steps)-1].Done {
		t.Fatal(steps)
	}
	if health, _ := f.s.RetentionApplyHealth(ctx); health.State != RetentionApplyIdle || health.Attempts != 0 {
		t.Fatal(health)
	}
	// Legacy rows clamped to the first, shorter target keep it; the clamp
	// never extends. Batches, never reached by it, use the new target.
	for key, want := range f.expect {
		table, id, _ := strings.Cut(key, "/")
		if got := expiryOf(t, f.s, table, id); got != want {
			t.Fatal("expiry", key)
		}
	}
	for _, records := range allBatches(t, f.db) {
		requireClamped(t, records, 14*day)
		for _, r := range records {
			if !r.ObservationExpiresAt.Equal(r.Observation.IngestedAt.Add(14 * day)) {
				t.Fatal("batch not clamped to the replacing target", r.Observation.ID)
			}
		}
	}
}

func TestBatchIngestionWaitsForAnImmediateWriter(t *testing.T) {
	ctx := context.Background()
	s, _ := batchSQLFixture(t)
	r := batchSQLRecord(1)
	ingestor, err := NewEvidenceBatchIngestor(s, 1, nil, func(context.Context, *MixedIdentitySnapshot, domain.Observation) (EvidenceBatchPlan, error) {
		return fixtureBatchPlan(r), nil
	}, unusedLegacyRepair)
	if err != nil {
		t.Fatal(err)
	}
	defer ingestor.Close(ctx)
	// Another immediate writer, as a clamp or deletion step, holds the
	// write lock while the observation arrives.
	holder, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	tx, err := holder.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ingestor.SubmitObservation(ctx, *r.Observation, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if result, err := receipt.Wait(ctx); err != nil || !result.Inserted {
		t.Fatal("ingestion failed behind an immediate writer", result, err)
	}
}

func TestRetentionPreviewBatchCountsAtLeast(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	full, err := f.s.PreviewRetentionChange(ctx, domain.RetentionStandard, 7*day)
	if err != nil || full.BatchCountsAtLeast {
		t.Fatal(full, err)
	}
	old := retentionPreviewBatchCap
	retentionPreviewBatchCap = 1
	t.Cleanup(func() { retentionPreviewBatchCap = old })
	capped, err := f.s.PreviewRetentionChange(ctx, domain.RetentionStandard, 7*day)
	if err != nil || !capped.BatchCountsAtLeast {
		t.Fatal(capped, err)
	}
	// The first batch holds the 25- and 20-day records; the 12-day one is
	// in the second and is not counted.
	if capped.Expiring["batch_observations"] != 2 || capped.Expiring["batch_claims"] != 4 ||
		full.Expiring["batch_observations"] != 3 || capped.Expiring["observations"] != full.Expiring["observations"] {
		t.Fatal(capped.Expiring, full.Expiring)
	}
}

func TestClampEvidenceRecordsOnlyLowersStandardExpiry(t *testing.T) {
	own := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	r := timedBatchRecord(1, own, own.Add(30*day))
	r.Claims[1].Claim.Retention = domain.RetentionShort
	claimOnly := timedBatchRecord(2, own, own.Add(30*day))
	claimOnly.Observation, claimOnly.ObservationExpiresAt = nil, nil
	input := []EvidenceBatchRecord{r, claimOnly}
	before := fmt.Sprintf("%v", input[0].Claims)
	out, counts := clampEvidenceRecords(input, 7*day)
	if counts != (evidenceBatchClampCounts{Observations: 1, Claims: 3}) {
		t.Fatal(counts)
	}
	if fmt.Sprintf("%v", input[0].Claims) != before {
		t.Fatal("clamp changed its input")
	}
	if !out[0].ObservationExpiresAt.Equal(r.Observation.IngestedAt.Add(7*day)) || !out[0].Claims[0].ExpiresAt.Equal(own.Add(7*day)) ||
		!out[0].Claims[1].ExpiresAt.Equal(r.Claims[1].ExpiresAt) {
		t.Fatal("standard not clamped or non-standard claim changed", out[0])
	}
	if out[1].Observation != nil || !out[1].Claims[0].ExpiresAt.Equal(own.Add(7*day)) || !out[1].Claims[1].ExpiresAt.Equal(own.Add(7*day)) {
		t.Fatal("claim-only record not clamped", out[1])
	}
	// Already at or below the target: nothing changes.
	if _, counts := clampEvidenceRecords(out, 7*day); counts != (evidenceBatchClampCounts{}) {
		t.Fatal("clamp is not idempotent", counts)
	}
}

func TestRetentionClampsClaimOnlyAndSkipsNonStandardBatchClaims(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	own := f.now.Add(-20 * day)
	// Its observation expires before the change, leaving its claims.
	claimOnly := timedBatchRecord(70, own, f.now.Add(-time.Hour))
	claimOnly.Observation.SourceStream = "fixture.claims"
	for i := range claimOnly.Claims {
		claimOnly.Claims[i].ExpiresAt = own.Add(30 * day)
	}
	mixed := timedBatchRecord(71, own, own.Add(30*day))
	mixed.Observation.SourceStream = "fixture.mixed"
	mixed.Claims[1].Claim.Retention = domain.RetentionShort
	for _, r := range []EvidenceBatchRecord{claimOnly, mixed} {
		if ok, err := batchSQLAppend(t, f.db, r); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if result, err := f.s.PruneEvidenceBatchExpired(ctx, f.now, 100, 100); err != nil || result.BatchObservations != 1 {
		t.Fatal(result, err)
	}
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	runRetentionSteps(t, f.s)
	var sawClaimOnly, sawMixed bool
	for _, records := range allBatches(t, f.db) {
		for _, r := range records {
			switch {
			case r.Observation == nil && r.Claims[0].Claim.ID == claimOnly.Claims[0].Claim.ID:
				sawClaimOnly = true
				for _, c := range r.Claims {
					if !c.ExpiresAt.Equal(own.Add(7 * day)) {
						t.Fatal("claim-only record not clamped", c.Claim.ID)
					}
				}
			case r.Observation != nil && r.Observation.ID == mixed.Observation.ID:
				sawMixed = true
				if !r.Claims[0].ExpiresAt.Equal(own.Add(7*day)) || !r.Claims[1].ExpiresAt.Equal(mixed.Claims[1].ExpiresAt) {
					t.Fatal("standard claim not clamped or short claim changed")
				}
			}
		}
	}
	if !sawClaimOnly || !sawMixed {
		t.Fatal(sawClaimOnly, sawMixed)
	}
}

func TestDeviceDeletionDuringRetentionApplyClampsAndTheApplyFinishes(t *testing.T) {
	ctx := context.Background()
	s, now := retentionStore(t, t.TempDir())
	db := retentionDB(t, s)
	own := now.Add(-20 * day)
	seedScopeAndSensor(t, s, "scope.fixture", "sensor.fixture", own.Add(-day))
	if err := s.CreateDevice(ctx, domain.Device{ID: "device.fixture", CreatedAt: own}); err != nil {
		t.Fatal(err)
	}
	sighting := func(n int, device, mac, ip string) EvidenceBatchRecord {
		r := timedBatchRecord(n, own, own.Add(30*day))
		r.Claims[0].Claim.Value, r.Claims[1].Claim.Value = mac, ip
		if device == "" {
			r.Links = nil
		}
		return r
	}
	linked := sighting(1, "device.fixture", deletedMAC, "192.168.50.10")
	removed := sighting(2, "", deletedMAC, "192.168.50.11")
	kept := sighting(3, "", "02:00:00:00:00:99", "192.168.50.12")
	appendDeletionRecords(t, db, linked, removed, kept)
	if _, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	runDeletionToCompletion(t, s, "device.fixture")
	// The clamp has not reached the batches yet; the deletion's rewrite of
	// the unlinked batch clamped the record it kept.
	if settings, _ := s.RetentionSettings(ctx); !settings.Applying || settings.Phase != "observations" {
		t.Fatal(settings)
	}
	var found bool
	for _, records := range allBatches(t, db) {
		for _, r := range records {
			if r.Observation.ID == removed.Observation.ID || r.Observation.ID == linked.Observation.ID {
				t.Fatal("deleted sighting kept")
			}
			if r.Observation.ID == kept.Observation.ID {
				found = true
				requireClamped(t, records, 7*day)
			}
		}
	}
	if !found {
		t.Fatal("other sighting lost")
	}
	if steps := runRetentionSteps(t, s); !steps[len(steps)-1].Done {
		t.Fatal(steps)
	}
	for _, records := range allBatches(t, db) {
		requireClamped(t, records, 7*day)
	}
}
