package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// retireFixtureScope marks scope.fixture as a Device Watch network retired at
// the store's clock, as RetireDeviceWatchScope leaves it.
func retireFixtureScope(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.conn.ExecContext(context.Background(), `UPDATE network_scopes SET metadata='{"device_watch":{}}', retired_at_ns=max(enrolled_at_ns,?) WHERE id='scope.fixture'`, s.now().UnixNano()); err != nil {
		t.Fatal(err)
	}
}

func TestDeviceInRetiredNetworkIsFoundPreviewedAndDeleted(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	target := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	other := deletionRecord(2, "device.other", otherMAC, "192.168.50.20")
	ambiguous := deletionRecord(3, "", deletedMAC, "192.168.50.30")
	appendDeletionRecords(t, db, target, other, ambiguous)
	legacy := deletionRecord(4, "device.fixture", deletedMAC, "192.168.50.12")
	storeLegacyDetailRecord(t, s, legacy)

	retireFixtureScope(t, s)

	for device, want := range map[string][]string{"device.fixture": {"scope.fixture"}, "device.other": {"scope.fixture"}, "device.missing": nil} {
		if scopes, err := s.DeviceDeletionScopes(ctx, device); err != nil || !reflect.DeepEqual(scopes, want) {
			t.Fatalf("%s: scopes = %v %v", device, scopes, err)
		}
	}
	if _, err := s.DeviceDeletionScopes(ctx, "Not An ID"); err == nil {
		t.Fatal("invalid device id accepted")
	}

	retired, truncated, err := s.ListRetiredDeviceWatchScopes(ctx, 4)
	if err != nil || truncated || len(retired) != 1 || retired[0].ID != "scope.fixture" || retired[0].RetiredAt == nil {
		t.Fatal("retired scopes", retired, truncated, err)
	}

	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil {
		t.Fatal(err)
	}
	if preview.ScopeRetiredAt == nil || !preview.ScopeRetiredAt.Equal(*retired[0].RetiredAt) || preview.Label != "Fixture device" ||
		!reflect.DeepEqual(preview.HardwareAddresses, []string{deletedMAC}) || preview.Observations != 2 || preview.UnlinkedSightings != 1 ||
		len(preview.Corrections) != 0 || preview.Pending != nil {
		t.Fatalf("preview = %+v", preview)
	}
	record, created, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || !created || record.ScopeID != "scope.fixture" || record.State != DeviceDeletionPending {
		t.Fatal(record, created, err)
	}
	// A pending deletion still names the retired network after its evidence
	// starts to go, so its preview reports the deletion.
	if scopes, err := s.DeviceDeletionScopes(ctx, "device.fixture"); err != nil || !reflect.DeepEqual(scopes, []string{"scope.fixture"}) {
		t.Fatal("pending", scopes, err)
	}
	runDeletionToCompletion(t, s, "device.fixture")
	if n := countRows(t, s, `SELECT count(*) FROM devices WHERE id='device.fixture'`); n != 0 {
		t.Fatal("device row remains")
	}
	if n := countRows(t, s, `SELECT count(*) FROM evidence_batch_identity_routes WHERE device_id='device.fixture'`) +
		countRows(t, s, `SELECT count(*) FROM device_claim_links WHERE device_id='device.fixture'`); n != 0 {
		t.Fatal("links remain", n)
	}
	if scopes, err := s.DeviceDeletionScopes(ctx, "device.fixture"); err != nil || len(scopes) != 0 {
		t.Fatal("complete", scopes, err)
	}
	// The other device in the retired network keeps its evidence.
	if p, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.other"); err != nil || p.Observations != 1 {
		t.Fatal("other device", p, err)
	}
}

func TestRetiredNetworkCorrectionNamesTheNetwork(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	r := deletionRecord(1, "device.other", otherMAC, "192.168.50.20")
	appendDeletionRecords(t, db, r)
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_identity_merges VALUES('scope.fixture','device.fixture','device.other',1)`); err != nil {
		t.Fatal(err)
	}
	retireFixtureScope(t, s)
	// device.fixture has no evidence of its own; the merge names the network.
	if scopes, err := s.DeviceDeletionScopes(ctx, "device.fixture"); err != nil || !reflect.DeepEqual(scopes, []string{"scope.fixture"}) {
		t.Fatal(scopes, err)
	}
	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || len(preview.Corrections) != 1 || preview.ScopeRetiredAt == nil {
		t.Fatalf("preview = %+v %v", preview, err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.fixture", "device.fixture"); !errors.Is(err, ErrDeviceDeletionCorrected) {
		t.Fatal(err)
	}
	// In the newly enrolled network the device is not there, so the retired
	// network's correction is not reported as if it could be undone there.
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO network_scopes(id,kind,enrolled_at_ns,metadata) VALUES('scope.new','lan',?,'{"device_watch":{}}')`, s.now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	if p, err := s.PreviewDeviceDeletion(ctx, "scope.new", "device.fixture"); !errors.Is(err, ErrDeviceNotInScope) || len(p.Corrections) != 0 {
		t.Fatal("other network", p, err)
	}
	if _, _, err := s.AcceptDeviceDeletion(ctx, "scope.new", "device.fixture"); !errors.Is(err, ErrDeviceNotInScope) {
		t.Fatal(err)
	}
}

func TestCorrectionsInARetiredNetworkAreFoundAndUndone(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	r := deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10")
	appendDeletionRecords(t, db, r)
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_identity_merges VALUES('scope.fixture','device.other','device.fixture',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_identity_splits VALUES('scope.fixture',?,'device.fixture','device.other',1)`, r.Observation.ID); err != nil {
		t.Fatal(err)
	}
	// While enrolled, neither is in a retired network.
	if scopes, err := s.RetiredCorrectionScopes(ctx, "device.other", ""); err != nil || len(scopes) != 0 {
		t.Fatal(scopes, err)
	}
	retireFixtureScope(t, s)
	for _, tc := range []struct{ source, observation string }{{"device.other", ""}, {"", r.Observation.ID}} {
		if scopes, err := s.RetiredCorrectionScopes(ctx, tc.source, tc.observation); err != nil || !reflect.DeepEqual(scopes, []string{"scope.fixture"}) {
			t.Fatal(tc, scopes, err)
		}
	}
	for _, bad := range []struct{ source, observation string }{{"", ""}, {"device.other", r.Observation.ID}, {"Bad ID", ""}} {
		if _, err := s.RetiredCorrectionScopes(ctx, bad.source, bad.observation); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if changed, err := s.UnmergeDevices(ctx, "scope.fixture", "device.other"); err != nil || !changed {
		t.Fatal("unmerge in retired network", changed, err)
	}
	if changed, err := s.UndoDeviceSplitObservation(ctx, "scope.fixture", r.Observation.ID); err != nil || !changed {
		t.Fatal("unsplit in retired network", changed, err)
	}
	// Merging still needs the enrolled network.
	if _, err := s.MergeDevices(ctx, "scope.fixture", "device.other", "device.fixture"); !errors.Is(err, ErrDeviceNotInScope) {
		t.Fatal("merge in retired network", err)
	}
	preview, err := s.PreviewDeviceDeletion(ctx, "scope.fixture", "device.fixture")
	if err != nil || len(preview.Corrections) != 0 || preview.ScopeRetiredAt == nil {
		t.Fatalf("preview = %+v %v", preview, err)
	}
}

func TestListRetiredDeviceWatchScopesIsNewestFirstAndBounded(t *testing.T) {
	s, _, now := deletionFixture(t)
	ctx := context.Background()
	retireFixtureScope(t, s)
	for i, id := range []string{"scope.later", "scope.latest"} {
		if _, err := s.conn.ExecContext(ctx, `INSERT INTO network_scopes(id,kind,enrolled_at_ns,retired_at_ns,metadata) VALUES(?, 'lan', ?, ?, '{"device_watch":{}}')`,
			id, now.UnixNano(), now.UnixNano()+int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	// A retired scope that never was a Device Watch network is not listed.
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO network_scopes(id,kind,enrolled_at_ns,retired_at_ns,metadata) VALUES('scope.other','lan',?,?,'{}')`,
		now.UnixNano(), now.UnixNano()+10); err != nil {
		t.Fatal(err)
	}
	scopes, truncated, err := s.ListRetiredDeviceWatchScopes(ctx, 2)
	if err != nil || !truncated || len(scopes) != 2 || scopes[0].ID != "scope.latest" || scopes[1].ID != "scope.later" {
		t.Fatal(scopes, truncated, err)
	}
	scopes, truncated, err = s.ListRetiredDeviceWatchScopes(ctx, 3)
	if err != nil || truncated || len(scopes) != 3 || scopes[2].ID != "scope.fixture" {
		t.Fatal(scopes, truncated, err)
	}
	for _, limit := range []int{0, MaxQueryLimit + 1} {
		if _, _, err := s.ListRetiredDeviceWatchScopes(ctx, limit); err == nil {
			t.Fatal("limit accepted", limit)
		}
	}
}

// The worker removes a device's evidence in every network, so a device that
// two networks name is not previewed in either.
func TestDeviceNamedInTwoNetworksIsNotPreviewed(t *testing.T) {
	s, db, now := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"))
	retireFixtureScope(t, s)
	seedScopeAndSensor(t, s, "scope.legacy", "sensor.legacy", now)
	legacy := deletionRecord(2, "device.fixture", deletedMAC, "192.168.50.11")
	legacy.Observation.ScopeID = "scope.legacy"
	legacy.Observation.SensorID = "sensor.legacy"
	for i := range legacy.Claims {
		legacy.Claims[i].Claim.ScopeID = "scope.legacy"
		legacy.Claims[i].Claim.SourceSensorID = "sensor.legacy"
	}
	storeLegacyDetailRecord(t, s, legacy)
	scopes, err := s.DeviceDeletionScopes(ctx, "device.fixture")
	if err != nil || !reflect.DeepEqual(scopes, []string{"scope.fixture", "scope.legacy"}) {
		t.Fatal(scopes, err)
	}
	for _, scope := range scopes {
		if _, err := s.PreviewDeviceDeletion(ctx, scope, "device.fixture"); !errors.Is(err, ErrDeviceNotInScope) {
			t.Fatal(scope, err)
		}
		if _, _, err := s.AcceptDeviceDeletion(ctx, scope, "device.fixture"); !errors.Is(err, ErrDeviceNotInScope) {
			t.Fatal(scope, err)
		}
	}
}

// A check of the re-read preview runs inside the write transaction; its error
// writes nothing.
func TestAcceptReviewedDeviceDeletionChecksInsideTheTransaction(t *testing.T) {
	s, db, _ := deletionFixture(t)
	ctx := context.Background()
	appendDeletionRecords(t, db, deletionRecord(1, "device.fixture", deletedMAC, "192.168.50.10"))
	refused := errors.New("review changed")
	var seen DeviceDeletionPreview
	if _, _, err := s.AcceptReviewedDeviceDeletion(ctx, "scope.fixture", "device.fixture", func(p DeviceDeletionPreview) error {
		seen = p
		return refused
	}); !errors.Is(err, refused) || seen.DeviceID != "device.fixture" || seen.ScopeRetiredAt != nil {
		t.Fatal(err, seen)
	}
	if n := countRows(t, s, `SELECT count(*) FROM devices WHERE retired_at_ns IS NOT NULL`) + countRows(t, s, `SELECT count(*) FROM device_deletions`); n != 0 {
		t.Fatal("refused check wrote")
	}
	retireFixtureScope(t, s)
	if _, created, err := s.AcceptReviewedDeviceDeletion(ctx, "scope.fixture", "device.fixture", func(p DeviceDeletionPreview) error {
		if p.ScopeRetiredAt == nil {
			return refused
		}
		return nil
	}); err != nil || !created {
		t.Fatal(created, err)
	}
}
