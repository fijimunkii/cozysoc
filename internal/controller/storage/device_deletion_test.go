package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

const (
	deletedMAC = "02:00:00:00:00:01"
	otherMAC   = "02:00:00:00:00:02"
)

// deletionFixture has device.fixture (deleted in these tests) and
// device.other, with the clock inside the fixture evidence's retention.
func deletionFixture(t *testing.T) (*Store, *sql.DB, time.Time) {
	t.Helper()
	s, db := detailBatchFixture(t)
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	now := base.Add(30 * time.Minute)
	s.now = func() time.Time { return now }
	if err := s.CreateDevice(context.Background(), domain.Device{ID: "device.other", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	return s, db, now
}

// deletionRecord is one sighting: a hardware and an IP claim, both linked to
// device, or unlinked when device is empty.
func deletionRecord(n int, device, mac, ip string) EvidenceBatchRecord {
	r := batchSQLRecord(n)
	r.Claims[0].Claim.Value = mac
	r.Claims[1].Claim.Value = ip
	if device == "" {
		r.Links = nil
		return r
	}
	for i := range r.Links {
		r.Links[i].DeviceID = device
	}
	return r
}

func appendDeletionRecords(t *testing.T, db *sql.DB, records ...EvidenceBatchRecord) {
	t.Helper()
	for _, r := range records {
		if ok, err := batchSQLAppend(t, db, r); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
}

func arrivalFinding(id, observation string, at time.Time) domain.Finding {
	return domain.Finding{ID: id, ScopeID: "scope.fixture", DetectorID: "device-watch-arrival", DetectorVersion: "1",
		Category: "new-device", Severity: "informational", ObservedAt: at, CreatedAt: at,
		SchemaVersion: 1, Payload: []byte(`{}`), EvidenceObservationIDs: []string{observation}, Retention: domain.RetentionStandard}
}

func runDeletionToCompletion(t *testing.T, s *Store, device string) []DeviceDeletionStep {
	t.Helper()
	var steps []DeviceDeletionStep
	for i := 0; i < 16; i++ {
		step, err := s.RunDeviceDeletionStep(context.Background(), device)
		if err != nil {
			t.Fatal(step, err)
		}
		steps = append(steps, step)
		if step.Done {
			return steps
		}
	}
	t.Fatal("deletion did not finish", steps)
	return nil
}

func countRows(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.conn.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(query, err)
	}
	return n
}

func TestDeviceDeletionRemovesBothFormatsAndLeavesOtherEvidenceExact(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	target1 := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	target2 := deletionRecord(2, "device.fixture", deletedMAC, "192.168.50.11")
	other := deletionRecord(3, "device.other", otherMAC, "192.168.50.20")
	ambiguous := deletionRecord(4, "", deletedMAC, "192.168.50.30")
	unrelated := deletionRecord(5, "", "02:00:00:00:00:09", "192.168.50.40")
	appendDeletionRecords(t, db, target1, target2, other, ambiguous, unrelated)
	legacyTarget := deletionRecord(6, "device.fixture", deletedMAC, "192.168.50.12")
	legacyOther := deletionRecord(7, "device.other", otherMAC, "192.168.50.21")
	legacyAmbiguous := deletionRecord(8, "", deletedMAC, "192.168.50.31")
	for _, r := range []EvidenceBatchRecord{legacyTarget, legacyOther, legacyAmbiguous} {
		storeLegacyDetailRecord(t, s, r)
	}
	for _, f := range []domain.Finding{
		arrivalFinding("finding.dw.arrival.target", target1.Observation.ID, now),
		arrivalFinding("finding.dw.arrival.legacy", legacyTarget.Observation.ID, now),
		arrivalFinding("finding.dw.arrival.other", other.Observation.ID, now),
	} {
		if err := s.InsertFinding(ctx, f); err != nil {
			t.Fatal(err)
		}
	}

	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Label != "Fixture device" || !reflect.DeepEqual(preview.HardwareAddresses, []string{deletedMAC}) ||
		preview.Observations != 3 || preview.Claims != 6 || preview.CountsAtLeast ||
		preview.UnlinkedSightings != 2 || preview.UnlinkedAtLeast || len(preview.Corrections) != 0 || preview.Pending != nil ||
		!reflect.DeepEqual(preview.Remains, DeviceDeletionRemainders()) {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.CurrentAddresses) != 3 {
		t.Fatalf("current addresses = %v", preview.CurrentAddresses)
	}

	record, created, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || !created || record.State != DeviceDeletionPending || record.HardwareAddresses != 1 {
		t.Fatal(record, created, err)
	}
	again, created, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || created || again.DeviceID != record.DeviceID || !again.RequestedAt.Equal(record.RequestedAt) {
		t.Fatal("repeat accept", again, created, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM audit_events WHERE kind='device-deletion' AND json_extract(payload,'$.state')='accepted'`); n != 1 {
		t.Fatal("accept audits", n)
	}

	steps := runDeletionToCompletion(t, s, "")
	if last := steps[len(steps)-1]; last.State != DeviceDeletionComplete || last.DeviceID != "device.fixture" {
		t.Fatal(steps)
	}
	if n := countRows(t, s, `SELECT count(*) FROM devices WHERE id='device.fixture'`); n != 0 {
		t.Fatal("device row survived")
	}
	list, truncated, err := s.ListDeviceDeletions(ctx)
	want := DeviceDeletionCounts{Observations: 5, Claims: 10, Links: 6, Findings: 2}
	if err != nil || truncated || len(list) != 1 || list[0].State != DeviceDeletionComplete || list[0].Removed != want ||
		list[0].HardwareAddresses != 0 || list[0].CompletedAt == nil {
		t.Fatalf("status = %+v %v %v", list, truncated, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM device_deletions WHERE hardware_addresses IS NOT NULL`); n != 0 {
		t.Fatal("hardware addresses kept after completion")
	}
	var payload string
	if err := s.conn.QueryRowContext(ctx, `SELECT payload FROM audit_events WHERE kind='device-deletion' AND json_extract(payload,'$.state')='complete'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var audit map[string]any
	if err := json.Unmarshal([]byte(payload), &audit); err != nil || audit["device_id"] != "device.fixture" || audit["removed_observations"] != float64(5) {
		t.Fatal(payload, err)
	}

	for _, r := range []EvidenceBatchRecord{target1, target2, ambiguous} {
		if _, err := batchSQLRead(t, db, "scope.fixture", r.Observation.ID, now); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("batch evidence survived", r.Observation.ID, err)
		}
	}
	for _, r := range []EvidenceBatchRecord{other, unrelated} {
		got, err := batchSQLRead(t, db, "scope.fixture", r.Observation.ID, now)
		if err != nil || !reflect.DeepEqual(got, r) {
			t.Fatal("other batch evidence changed", r.Observation.ID, err)
		}
	}
	for _, id := range []string{legacyTarget.Observation.ID, legacyAmbiguous.Observation.ID} {
		if n := countRows(t, s, `SELECT count(*) FROM observations WHERE id=?`, id) + countRows(t, s, `SELECT count(*) FROM identity_claims WHERE source_observation_id=?`, id); n != 0 {
			t.Fatal("legacy evidence survived", id)
		}
	}
	if n := countRows(t, s, `SELECT count(*) FROM identity_claims WHERE source_observation_id=?`, legacyOther.Observation.ID); n != 2 {
		t.Fatal("other legacy claims changed", n)
	}
	if n := countRows(t, s, `SELECT count(*) FROM device_claim_links WHERE device_id='device.other'`); n != 2 {
		t.Fatal("other legacy links changed", n)
	}
	if n := countRows(t, s, `SELECT count(*) FROM evidence_batch_identity_routes WHERE device_id='device.fixture'`); n != 0 {
		t.Fatal("routes survived")
	}
	var findings []string
	rows, err := s.conn.QueryContext(ctx, `SELECT id FROM findings ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		findings = append(findings, id)
	}
	rows.Close()
	if !reflect.DeepEqual(findings, []string{"finding.dw.arrival.other"}) {
		t.Fatal("findings", findings)
	}
	// Completed: further steps report done without new work or audits.
	if step, err := s.RunDeviceDeletionStep(ctx, "device.fixture"); err != nil || !step.Done || step.State != DeviceDeletionComplete {
		t.Fatal(step, err)
	}
	if step, err := s.RunDeviceDeletionStep(ctx, ""); err != nil || step.Found {
		t.Fatal(step, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM audit_events WHERE kind='device-deletion'`); n != 2 {
		t.Fatal("audits", n)
	}
}

func TestDeviceDeletionKeepsClaimsLinkedToAnotherDevice(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	shared := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	shared.Links[1].DeviceID = "device.other"
	legacyShared := deletionRecord(2, "device.fixture", deletedMAC, "192.168.50.11")
	legacyShared.Links[1].DeviceID = "device.other"
	appendDeletionRecords(t, db, shared)
	storeLegacyDetailRecord(t, s, legacyShared)
	if err := s.InsertFinding(ctx, arrivalFinding("finding.dw.arrival.shared", shared.Observation.ID, now)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	runDeletionToCompletion(t, s, "device.fixture")
	want := shared
	want.Claims = shared.Claims[1:]
	want.Links = shared.Links[1:]
	got, err := batchSQLRead(t, db, "scope.fixture", shared.Observation.ID, now)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("kept record = %+v %v", got, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM observations WHERE id=?`, legacyShared.Observation.ID); n != 1 {
		t.Fatal("legacy observation with another device's claim removed")
	}
	if n := countRows(t, s, `SELECT count(*) FROM identity_claims WHERE source_observation_id=? AND kind='ipv4'`, legacyShared.Observation.ID); n != 1 {
		t.Fatal("other device's legacy claim removed")
	}
	if n := countRows(t, s, `SELECT count(*) FROM identity_claims WHERE source_observation_id=? AND kind='mac'`, legacyShared.Observation.ID); n != 0 {
		t.Fatal("deleted device's legacy claim kept")
	}
	if n := countRows(t, s, `SELECT count(*) FROM findings`); n != 1 {
		t.Fatal("finding of a kept observation removed")
	}
}

func TestDeviceDeletionRefusesCorrectedDevice(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	r := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	appendDeletionRecords(t, db, r)
	for _, tc := range []struct {
		insert, remove string
		want           DeviceDeletionCorrection
	}{
		{`INSERT INTO device_identity_merges VALUES('scope.fixture','device.other','device.fixture',1)`, `DELETE FROM device_identity_merges`,
			DeviceDeletionCorrection{Kind: "merge", ScopeID: "scope.fixture", SourceDeviceID: "device.other", TargetDeviceID: "device.fixture"}},
		{`INSERT INTO device_identity_splits VALUES('scope.fixture','` + r.Observation.ID + `','device.fixture','device.other',1)`, `DELETE FROM device_identity_splits`,
			DeviceDeletionCorrection{Kind: "split", ScopeID: "scope.fixture", SourceDeviceID: "device.fixture", TargetDeviceID: "device.other", ObservationID: r.Observation.ID}},
	} {
		if _, err := s.conn.ExecContext(ctx, tc.insert); err != nil {
			t.Fatal(err)
		}
		preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
		if err != nil || !reflect.DeepEqual(preview.Corrections, []DeviceDeletionCorrection{tc.want}) {
			t.Fatalf("preview = %+v %v", preview, err)
		}
		_, _, err = s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture")
		var refused *DeviceDeletionCorrectionError
		if !errors.Is(err, ErrDeviceDeletionCorrected) || !errors.As(err, &refused) || !reflect.DeepEqual(refused.Corrections, []DeviceDeletionCorrection{tc.want}) {
			t.Fatal(err)
		}
		if n := countRows(t, s, `SELECT count(*) FROM devices WHERE retired_at_ns IS NOT NULL`) + countRows(t, s, `SELECT count(*) FROM device_deletions`); n != 0 {
			t.Fatal("refused deletion wrote")
		}
		if _, err := s.conn.ExecContext(ctx, tc.remove); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.missing"); !errors.Is(err, ErrDeviceNotInScope) {
		t.Fatal(err)
	}
}

func TestDeviceDeletionStepsAreBoundedAndResumeAfterReopen(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	// Each address is its own routing group, so each sighting is its own batch.
	total := deviceDeletionStepBatches + 6
	for i := 0; i < total; i++ {
		appendDeletionRecords(t, db, deletionRecord(i+1, "device.fixture", deletedMAC, fmt.Sprintf("10.0.%d.%d", i/200, i%200+1)))
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	step, err := s.RunDeviceDeletionStep(ctx, "")
	if err != nil || step.Done || step.State != DeviceDeletionPending || step.Removed.Observations != deviceDeletionStepBatches {
		t.Fatalf("first step = %+v %v", step, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM devices WHERE id='device.fixture'`); n != 1 {
		t.Fatal("device deleted before its evidence")
	}
	if list, _, err := s.ListDeviceDeletions(ctx); err != nil || len(list) != 1 || list[0].State != DeviceDeletionPending ||
		list[0].Removed != (DeviceDeletionCounts{}) || list[0].HardwareAddresses != 1 {
		t.Fatalf("pending status = %+v %v", list, err)
	}
	// A new ambiguous sighting carrying the address arrives between steps.
	late := deletionRecord(1000, "", deletedMAC, "192.168.50.99")
	appendDeletionRecords(t, db, late)

	// Stop between steps, as after a crash, and resume from storage alone.
	dir := filepath.Dir(s.Path())
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir, testLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopened.now = func() time.Time { return now }
	steps := runDeletionToCompletion(t, reopened, "")
	if len(steps) != 1 || steps[0].Removed.Observations != total-deviceDeletionStepBatches+1 {
		t.Fatalf("resumed steps = %+v", steps)
	}
	list, _, err := reopened.ListDeviceDeletions(ctx)
	if err != nil || len(list) != 1 || list[0].Removed.Observations != total+1 || list[0].Removed.Claims != 2*(total+1) {
		t.Fatalf("final status = %+v %v", list, err)
	}
	var batches int
	if err := reopened.conn.QueryRowContext(ctx, `SELECT count(*) FROM evidence_batches`).Scan(&batches); err != nil || batches != 0 {
		t.Fatal("batches left", batches, err)
	}
}

func TestDeviceDeletionStuckOnCorruptionNeverCompletes(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"))
	legacy := deletionRecord(2, "device.fixture", deletedMAC, "192.168.50.11")
	storeLegacyDetailRecord(t, s, legacy)
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE evidence_batches SET data=x'00'`); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		step, err := s.RunDeviceDeletionStep(ctx, "device.fixture")
		if !errors.Is(err, ErrDeviceDeletionStuck) || step.State != DeviceDeletionStuck || step.ErrorClass != DeviceDeletionCorruptEvidence || step.Done {
			t.Fatalf("step = %+v %v", step, err)
		}
		list, _, err := s.ListDeviceDeletions(ctx)
		if err != nil || len(list) != 1 || list[0].State != DeviceDeletionStuck || list[0].ErrorClass != DeviceDeletionCorruptEvidence ||
			list[0].Attempts != attempt || !list[0].NextAttemptAt.After(now) || list[0].HardwareAddresses != 1 {
			t.Fatalf("status = %+v %v", list, err)
		}
	}
	// The rolled-back step removed nothing, and the backoff defers the next one.
	if n := countRows(t, s, `SELECT count(*) FROM observations WHERE id=?`, legacy.Observation.ID); n != 1 {
		t.Fatal("stuck step kept a partial removal")
	}
	if n := countRows(t, s, `SELECT count(*) FROM devices WHERE id='device.fixture' AND retired_at_ns IS NOT NULL`); n != 1 {
		t.Fatal("stuck deletion lost its retired device")
	}
	if step, err := s.RunDeviceDeletionStep(ctx, ""); err != nil || step.Found {
		t.Fatal("backoff ignored", step, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM audit_events WHERE kind='device-deletion' AND json_extract(payload,'$.state')='complete'`); n != 0 {
		t.Fatal("stuck deletion audited as complete")
	}
}

func TestMalformedDeletionRecordIsStuckAndDoesNotBlockOthers(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db,
		deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"),
		deletionRecord(2, "device.other", otherMAC, "192.168.50.20"))
	for _, id := range []string{"device.fixture", "device.other"} {
		if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", id); err != nil {
			t.Fatal(err)
		}
	}
	// device.fixture sorts first and is due at the same time as device.other.
	if _, err := s.conn.ExecContext(ctx, `UPDATE device_deletions SET hardware_addresses='["not-a-mac"]' WHERE device_id='device.fixture'`); err != nil {
		t.Fatal(err)
	}
	step, err := s.RunDeviceDeletionStep(ctx, "")
	if !errors.Is(err, ErrDeviceDeletionStuck) || step.DeviceID != "device.fixture" || step.ErrorClass != DeviceDeletionCorruptEvidence {
		t.Fatalf("step = %+v %v", step, err)
	}
	var state string
	var next int64
	if err := s.conn.QueryRowContext(ctx, `SELECT state,next_attempt_at_ns FROM device_deletions WHERE device_id='device.fixture'`).Scan(&state, &next); err != nil || state != "stuck" || next <= now.UnixNano() {
		t.Fatal(state, next, err)
	}
	steps := runDeletionToCompletion(t, s, "")
	if steps[len(steps)-1].DeviceID != "device.other" {
		t.Fatal("next deletion not picked", steps)
	}
	if n := countRows(t, s, `SELECT count(*) FROM device_deletions WHERE device_id='device.fixture' AND state='stuck'`); n != 1 {
		t.Fatal("malformed record left its stuck state")
	}
}

func TestDeviceDeletionStuckWhenUnlinkedScanExceedsBudget(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	if err := s.CreateSensor(ctx, domain.Sensor{ID: "sensor.second", ScopeID: "scope.fixture", Kind: "desktop-discovery", Ownership: "builtin",
		RegisteredAt: now, Metadata: json.RawMessage(`{"fixture":true}`)}); err != nil {
		t.Fatal(err)
	}
	first := deletionRecord(1, "", "02:00:00:00:00:08", "192.168.50.10")
	second := deletionRecord(2, "", "02:00:00:00:00:09", "192.168.50.11")
	second.Observation.SensorID = "sensor.second"
	for i := range second.Claims {
		second.Claims[i].Claim.SourceSensorID = "sensor.second"
	}
	appendDeletionRecords(t, db, deletionRecord(3, "device.fixture", deletedMAC, "192.168.50.12"), first, second)
	previous := deviceDeletionUnlinkedScanBatches
	deviceDeletionUnlinkedScanBatches = 1
	t.Cleanup(func() { deviceDeletionUnlinkedScanBatches = previous })
	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || !preview.UnlinkedAtLeast {
		t.Fatalf("preview = %+v %v", preview, err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	step, err := s.RunDeviceDeletionStep(ctx, "device.fixture")
	if !errors.Is(err, ErrDeviceDeletionStuck) || step.ErrorClass != DeviceDeletionWorkBudget {
		t.Fatal(step, err)
	}
	// With the budget restored the deletion finishes.
	deviceDeletionUnlinkedScanBatches = previous
	runDeletionToCompletion(t, s, "device.fixture")
	for _, r := range []EvidenceBatchRecord{first, second} {
		if got, err := batchSQLRead(t, db, "scope.fixture", r.Observation.ID, now); err != nil || !reflect.DeepEqual(got, r) {
			t.Fatal("unrelated unlinked evidence changed", err)
		}
	}
}

func TestRetiredDeviceIsHiddenFromReadersMatchingAndInbox(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	target := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	other := deletionRecord(2, "device.other", otherMAC, "192.168.50.20")
	appendDeletionRecords(t, db, target, other)
	for _, f := range []domain.Finding{
		arrivalFinding("finding.dw.arrival.target", target.Observation.ID, now),
		arrivalFinding("finding.dw.arrival.other", other.Observation.ID, now),
	} {
		if err := s.InsertFinding(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	page, err := s.ListRecentArrivalFindings(ctx, now)
	if err != nil || len(page.Findings) != 2 {
		t.Fatal(page, err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	page, err = s.ListRecentArrivalFindings(ctx, now)
	if err != nil || len(page.Findings) != 1 || page.Findings[0].ID != "finding.dw.arrival.other" {
		t.Fatal("inbox", page, err)
	}
	if _, _, err := s.AcknowledgeArrivalFinding(ctx, "finding.dw.arrival.target"); !errors.Is(err, ErrArrivalFindingNotFound) {
		t.Fatal("acknowledged a retired device's finding", err)
	}
	if _, changed, err := s.AcknowledgeArrivalFinding(ctx, "finding.dw.arrival.other"); err != nil || !changed {
		t.Fatal(changed, err)
	}

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	reader, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		t.Fatal(err)
	}
	// Every time asked about, including before the retirement.
	for _, asOf := range []time.Time{now.Add(-time.Minute), now, now.Add(time.Hour)} {
		devices, err := reader.ListDeviceEvidence(ctx, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: asOf})
		if err != nil || len(devices.Devices) != 1 || devices.Devices[0].Device.ID != "device.other" {
			t.Fatal("device list", asOf, devices, err)
		}
		if _, err := reader.GetDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: "scope.fixture", DeviceID: "device.fixture", AsOf: asOf}); !errors.Is(err, ErrDeviceEvidenceNotFound) {
			t.Fatal("device detail", asOf, err)
		}
	}
	base := target.Claims[0].Claim.ObservedAt
	matched, err := reader.FindRecentDevicesByClaim(ctx, "scope.fixture", domain.ClaimMAC, deletedMAC, base.Add(-time.Hour), base)
	if err != nil || len(matched) != 0 {
		t.Fatal("matching returned a retired device", matched, err)
	}
	if _, err := s.SetDeviceLabel(ctx, "scope.fixture", "device.fixture", "renamed"); !errors.Is(err, ErrDeviceNotInScope) {
		t.Fatal("label", err)
	}
	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || preview.Pending == nil || preview.Pending.State != DeviceDeletionPending {
		t.Fatalf("pending preview = %+v %v", preview, err)
	}
}

func TestInboxHidesLegacyEvidenceOfRetiredDeviceAndScansPastTheLimit(t *testing.T) {
	s, _, now := deletionFixture(t)
	ctx := context.Background()
	target := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	other := deletionRecord(2, "device.other", otherMAC, "192.168.50.20")
	storeLegacyDetailRecord(t, s, target)
	storeLegacyDetailRecord(t, s, other)
	// Exactly the scan limit of rows: the retired device's findings are newer,
	// and exactly a page of visible findings follows them.
	hidden := arrivalFindingScanLimit - MaxRecentArrivalFindings
	for i := 0; i < arrivalFindingScanLimit; i++ {
		observation, at := other.Observation.ID, now.Add(-time.Duration(i+1)*time.Second)
		if i < hidden {
			observation = target.Observation.ID
		}
		if err := s.InsertFinding(ctx, arrivalFinding(fmt.Sprintf("finding.dw.arrival.%04d", i), observation, at)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListRecentArrivalFindings(ctx, now)
	if err != nil || len(page.Findings) != MaxRecentArrivalFindings || page.Truncated {
		t.Fatal("inbox", len(page.Findings), page.Truncated, err)
	}
	for _, f := range page.Findings {
		if f.EvidenceObservationID != other.Observation.ID {
			t.Fatal("legacy finding of a retired device shown", f.ID)
		}
	}
	if _, _, err := s.AcknowledgeArrivalFinding(ctx, "finding.dw.arrival.0000"); !errors.Is(err, ErrArrivalFindingNotFound) {
		t.Fatal("acknowledged a retired device's legacy finding", err)
	}
	// One more row than the scan limit is truncated.
	if err := s.InsertFinding(ctx, arrivalFinding("finding.dw.arrival.extra", other.Observation.ID, now.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if page, err := s.ListRecentArrivalFindings(ctx, now); err != nil || len(page.Findings) != MaxRecentArrivalFindings || !page.Truncated {
		t.Fatal("truncation", len(page.Findings), page.Truncated, err)
	}
}

func TestRetiredMergeTargetIsRejectedAtEveryTime(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.other", otherMAC, "192.168.50.20"))
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_identity_merges VALUES('scope.fixture','device.other','device.fixture',1)`); err != nil {
		t.Fatal(err)
	}
	// Retired after the time asked about: still gone.
	if _, err := s.conn.ExecContext(ctx, `UPDATE devices SET retired_at_ns=? WHERE id='device.fixture'`, now.Add(time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	reader, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ListDeviceEvidence(ctx, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now}); !errors.Is(err, ErrEvidenceBatchData) {
		t.Fatal("retired merge target accepted", err)
	}
}

func TestInventoryLabeledDevicesExcludesPendingDeletion(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"))
	if inv, err := s.Inventory(ctx); err != nil || inv.LabeledDevices != 1 {
		t.Fatal(inv, err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	if inv, err := s.Inventory(ctx); err != nil || inv.LabeledDevices != 0 {
		t.Fatal(inv, err)
	}
}

func TestStagerDropsOnlyLinksToRetiredDevices(t *testing.T) {
	_, db, _ := deletionFixture(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `UPDATE devices SET retired_at_ns=created_at_ns WHERE id='device.fixture'`); err != nil {
		t.Fatal(err)
	}
	sighting := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	sighting.Links[1].DeviceID = "device.other"
	stager, err := NewEvidenceBatchStager(testLimits(), func(_ context.Context, _ *MixedIdentitySnapshot, o domain.Observation) (EvidenceBatchPlan, error) {
		finding := arrivalFinding("finding.dw.arrival.mixed", o.ID, sighting.Claims[0].Claim.ObservedAt)
		finding.CreatedAt = o.IngestedAt
		return EvidenceBatchPlan{NewDevice: &domain.Device{ID: "device.fixture", CreatedAt: sighting.Claims[0].Claim.ObservedAt},
			Claims: []domain.IdentityClaim{sighting.Claims[0].Claim, sighting.Claims[1].Claim}, Links: sighting.Links, ArrivalFinding: &finding}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	stored, inserted, err := stager.Stage(ctx, tx, *sighting.Observation)
	if err != nil || !inserted || len(stored.Claims) != 2 || !reflect.DeepEqual(stored.Links, sighting.Links[1:]) {
		t.Fatalf("staged = %+v %v %v", stored, inserted, err)
	}
	var findings int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM findings`).Scan(&findings); err != nil || findings != 0 {
		t.Fatal("arrival finding raised for a retired device", findings, err)
	}
}

func TestSameMinuteRecollectionOfDeletedDeviceIsStoredUnlinkedThenRemoved(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	original := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	appendDeletionRecords(t, db, original)
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	// A re-collection plans the same derived device ID as the retired device.
	recollected := deletionRecord(2, "", deletedMAC, "192.168.50.10")
	stager, err := NewEvidenceBatchStager(testLimits(), func(_ context.Context, _ *MixedIdentitySnapshot, o domain.Observation) (EvidenceBatchPlan, error) {
		claims := []domain.IdentityClaim{recollected.Claims[0].Claim, recollected.Claims[1].Claim}
		links := deletionRecord(2, "device.fixture", deletedMAC, "192.168.50.10").Links
		finding := arrivalFinding("finding.dw.arrival.recollected", o.ID, original.Claims[0].Claim.ObservedAt)
		finding.CreatedAt = o.IngestedAt
		return EvidenceBatchPlan{NewDevice: &domain.Device{ID: "device.fixture", CreatedAt: original.Claims[0].Claim.ObservedAt}, Claims: claims, Links: links, ArrivalFinding: &finding}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	stored, inserted, err := stager.Stage(ctx, tx, *recollected.Observation)
	if err != nil || !inserted || len(stored.Links) != 0 || len(stored.Claims) != 2 {
		t.Fatalf("staged = %+v %v %v", stored, inserted, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM findings`); n != 0 {
		t.Fatal("arrival finding raised for a retired device")
	}
	// Only the original sighting's two routes name the retired device.
	if n := countRows(t, s, `SELECT count(*) FROM evidence_batch_identity_routes WHERE device_id='device.fixture'`); n != 2 {
		t.Fatal("re-collection linked to the retired device", n)
	}
	runDeletionToCompletion(t, s, "device.fixture")
	if _, err := batchSQLRead(t, db, "scope.fixture", recollected.Observation.ID, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("unlinked re-collection survived", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM evidence_batches`); n != 0 {
		t.Fatal("evidence left", n)
	}
}

func TestLegacyLinkToRetiredDeviceIsNotWritten(t *testing.T) {
	s, _, _ := deletionFixture(t)
	ctx := context.Background()
	r := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	if ok, err := s.InsertObservation(ctx, *r.Observation); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.InsertIdentityClaim(ctx, r.Claims[0].Claim); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE devices SET retired_at_ns=created_at_ns WHERE id='device.fixture'`); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureDeviceClaimLink(ctx, r.Links[0]); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM device_claim_links`); n != 0 {
		t.Fatal("link written to a retired device")
	}
}

func TestDeviceDeletionPreviewNamesSettingsAtCurrentAddresses(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db,
		deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.5"),
		detailAt(deletionRecord(2, "device.fixture", deletedMAC, "192.168.50.1"), time.Minute))
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO automatic_check_authorizations
		(id,scope_id,gateway,attachment_key,attachment_digest,fingerprint,interval_ns,created_at_ns,audit_expires_at_ns)
		VALUES('authorization.one','scope.fixture','192.168.50.1',zeroblob(32),zeroblob(32),zeroblob(32),900000000000,?,?)`, now.UnixNano(), now.Add(time.Hour).UnixNano()); err != nil {
		t.Fatal(err)
	}
	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(preview.CurrentAddresses, []string{"192.168.50.1"}) ||
		!reflect.DeepEqual(preview.Settings, []DeviceDeletionSetting{{Kind: DeviceDeletionSettingAutomaticGateway, ID: "authorization.one"}}) {
		t.Fatalf("preview = %+v", preview)
	}
}

// detailAt moves a sighting later by offset.
func detailAt(r EvidenceBatchRecord, offset time.Duration) EvidenceBatchRecord {
	at := r.Claims[0].Claim.ObservedAt.Add(offset)
	r.Observation.SourceTime = &at
	for i := range r.Claims {
		r.Claims[i].Claim.ObservedAt = at
		r.Links[i].ValidFrom = at
		r.Links[i].CreatedAt = at
	}
	return r
}

func TestCompletedDeviceDeletionExpiresWithItsAudit(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"))
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	if counts, err := s.PruneExpired(ctx, now.Add(365*24*time.Hour), 100); err != nil || counts["device_deletions"] != 0 {
		t.Fatal("pending deletion expired", counts, err)
	}
	runDeletionToCompletion(t, s, "device.fixture")
	if counts, err := s.PruneExpired(ctx, now.Add(time.Hour), 100); err != nil || counts["device_deletions"] != 0 {
		t.Fatal(counts, err)
	}
	if counts, err := s.PruneExpired(ctx, now.Add(365*24*time.Hour), 100); err != nil || counts["device_deletions"] != 1 {
		t.Fatal(counts, err)
	}
}

func TestEveryWriterConnectionUsesSecureDelete(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	var on int
	if err := s.conn.QueryRowContext(ctx, `PRAGMA secure_delete`).Scan(&on); err != nil || on != 1 {
		t.Fatal("store writer", on, err)
	}
	writer, err := openPinnedWriter(ctx, s, "mode=rw", time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.conn.QueryRowContext(ctx, `PRAGMA secure_delete`).Scan(&on); err != nil || on != 1 {
		t.Fatal("pinned writer", on, err)
	}
}

func TestDeviceDeletionSchemaV9MigratesAndRetriesAtomically(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(map[bool]string{false: "existing", true: "rollback"}[conflict], func(t *testing.T) {
			dir := t.TempDir()
			dsn, err := sqliteFileURI(filepath.Join(dir, Filename))
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", dsn)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(migrationV1 + migrationV2 + migrationV3 + migrationV4 + migrationV5 + migrationV6 + migrationV7 + migrationV8 + `
				INSERT INTO network_scopes VALUES('scope.home','lan',1,NULL,'{}');
				INSERT INTO devices VALUES('device.existing',NULL,1,NULL);
				PRAGMA user_version=8;`); err != nil {
				t.Fatal(err)
			}
			if conflict {
				if _, err := db.Exec(`CREATE TABLE device_deletions(dummy INTEGER) STRICT`); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if conflict {
				if s, err := Open(dir, DefaultLimits()); err == nil {
					s.Close()
					t.Fatal("conflicting v9 object accepted")
				}
				db, err = sql.Open("sqlite", dsn)
				if err != nil {
					t.Fatal(err)
				}
				var version, partial int
				if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name LIKE 'device_deletions_%'`).Scan(&partial); err != nil {
					t.Fatal(err)
				}
				if version != 8 || partial != 0 {
					t.Fatal("failed migration changed v8", version, partial)
				}
				if _, err := db.Exec(`DROP TABLE device_deletions`); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			s, err := Open(dir, DefaultLimits())
			if err != nil {
				t.Fatal("v9 migration", err)
			}
			defer s.Close()
			if version, err := s.SchemaVersion(context.Background()); err != nil || version != schemaVersion || schemaVersion != 9 {
				t.Fatal("schema version", version, err)
			}
			if n := countRows(t, s, `SELECT count(*) FROM devices WHERE id='device.existing'`); n != 1 {
				t.Fatal("prior device changed")
			}
			if n := countRows(t, s, `SELECT count(*) FROM device_deletions`); n != 0 {
				t.Fatal("deletions not empty")
			}
		})
	}
}

// A step that cannot get the database within the busy timeout records
// nothing: it is retried later, never reported as stuck.
func TestDeviceDeletionStepIsBusyNotStuckWhenAReaderHoldsTheDatabase(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the SQLite busy timeout")
	}
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"))
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); err != nil {
		t.Fatal(err)
	}
	// In rollback-journal mode an open read transaction holds a shared lock,
	// so the step's commit cannot take the exclusive lock it needs.
	reader, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRowContext(ctx, `SELECT count(*) FROM devices`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	step, err := s.RunDeviceDeletionStep(ctx, "")
	_ = reader.Rollback()
	if !errors.Is(err, ErrDeviceDeletionBusy) || errors.Is(err, ErrDeviceDeletionStuck) || step.DeviceID != "device.fixture" || step.Done {
		t.Fatalf("step = %+v %v", step, err)
	}
	list, _, err := s.ListDeviceDeletions(ctx)
	if err != nil || len(list) != 1 || list[0].State != DeviceDeletionPending || list[0].Attempts != 0 || list[0].ErrorClass != "" {
		t.Fatalf("status after a busy step = %+v %v", list, err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM devices WHERE id='device.fixture'`); n != 1 {
		t.Fatal("busy step committed")
	}
	runDeletionToCompletion(t, s, "")
}

// The read-only pool waits out a commit instead of failing at once, so status
// and previews do not fail while the deletion worker commits a step.
func TestReadOnlySnapshotWaitsForACommitInProgress(t *testing.T) {
	s, _, _ := deletionFixture(t)
	ctx := context.Background()
	dsn, err := sqliteFileURI(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	conn, err := other.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// An exclusive lock is what a committing writer holds.
	if _, err := conn.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		_, err := conn.ExecContext(ctx, `COMMIT`)
		released <- err
	}()
	start := time.Now()
	if _, _, err := s.ListDeviceDeletions(ctx); err != nil {
		t.Fatal("read failed during a commit", err)
	}
	if waited := time.Since(start); waited < 250*time.Millisecond {
		t.Fatal("read did not wait for the lock", waited)
	}
	if err := <-released; err != nil {
		t.Fatal(err)
	}
}

func TestDeviceDeletionHealthSummarizesUnfinishedDeletions(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	if health, err := s.DeviceDeletionHealth(ctx); err != nil || health.Pending != 0 || health.Stuck != 0 || health.OldestStuckRequestedAt != nil ||
		health.StuckErrorClasses == nil || len(health.StuckErrorClasses) != 0 {
		t.Fatalf("empty health = %+v %v", health, err)
	}
	appendDeletionRecords(t, db,
		deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"),
		deletionRecord(2, "device.other", otherMAC, "192.168.50.20"))
	var requested time.Time
	for _, id := range []string{"device.fixture", "device.other"} {
		record, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", id)
		if err != nil {
			t.Fatal(err)
		}
		requested = record.RequestedAt
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE device_deletions SET hardware_addresses='["not-a-mac"]' WHERE device_id='device.fixture'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunDeviceDeletionStep(ctx, "device.fixture"); !errors.Is(err, ErrDeviceDeletionStuck) {
		t.Fatal(err)
	}
	health, err := s.DeviceDeletionHealth(ctx)
	if err != nil || health.Pending != 1 || health.Stuck != 1 || health.OldestStuckRequestedAt == nil || !health.OldestStuckRequestedAt.Equal(requested) ||
		!reflect.DeepEqual(health.StuckErrorClasses, []DeviceDeletionErrorClass{DeviceDeletionCorruptEvidence}) {
		t.Fatalf("health = %+v %v", health, err)
	}
	if err := s.MarkDeviceDeletionContended(ctx, "device.other"); err != nil {
		t.Fatal(err)
	}
	health, err = s.DeviceDeletionHealth(ctx)
	if err != nil || health.Pending != 0 || health.Stuck != 2 ||
		!reflect.DeepEqual(health.StuckErrorClasses, []DeviceDeletionErrorClass{DeviceDeletionCorruptEvidence, DeviceDeletionStorageError}) {
		t.Fatalf("health = %+v %v", health, err)
	}
}

// A caller escalates a deletion that is always busy: it becomes stuck with
// the normal backoff, so the next due deletion is picked first.
func TestContendedDeviceDeletionIsMarkedStuck(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db,
		deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"),
		deletionRecord(2, "device.other", otherMAC, "192.168.50.20"))
	for _, id := range []string{"device.fixture", "device.other"} {
		if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkDeviceDeletionContended(ctx, "device.fixture"); err != nil {
		t.Fatal(err)
	}
	list, _, err := s.ListDeviceDeletions(ctx)
	if err != nil || len(list) != 2 || list[0].DeviceID != "device.fixture" || list[0].State != DeviceDeletionStuck ||
		list[0].ErrorClass != DeviceDeletionStorageError || list[0].Attempts != 1 || !list[0].NextAttemptAt.Equal(now.Add(deviceDeletionBaseBackoff)) {
		t.Fatalf("status = %+v %v", list, err)
	}
	steps := runDeletionToCompletion(t, s, "")
	if steps[len(steps)-1].DeviceID != "device.other" {
		t.Fatal("the contended deletion still held up the next one", steps)
	}
	for _, id := range []string{"device.other", "device.unknown"} {
		if err := s.MarkDeviceDeletionContended(ctx, id); !errors.Is(err, ErrDeviceDeletionNotFound) {
			t.Fatal(id, err)
		}
	}
}
