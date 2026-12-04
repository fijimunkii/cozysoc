package storage

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

const backupScopeMetadata = `{"device_watch":{"interface_name":"fixture0","interface_index":7,"prefixes":["192.168.50.0/24"]}}`

// backupFixture enrolls scope.fixture for Device Watch and stores one
// batch-backed labeled device, device.fixture, with MAC 02:00:00:00:00:01.
func backupFixture(t *testing.T) (*Store, time.Time) {
	t.Helper()
	store, db := detailBatchFixture(t)
	ctx := context.Background()
	record := batchSQLRecord(1)
	if inserted, err := batchSQLAppend(t, db, record); err != nil || !inserted {
		t.Fatal("stage batch evidence", inserted, err)
	}
	at := record.Claims[0].Claim.ObservedAt
	now := at.Add(2 * time.Minute)
	store.now = func() time.Time { return now }
	if _, err := store.conn.ExecContext(ctx, `UPDATE network_scopes SET metadata = ? WHERE id = 'scope.fixture'`, backupScopeMetadata); err != nil {
		t.Fatal(err)
	}
	seedScopeAndSensor(t, store, "scope.other", "sensor.other", at)
	return store, at
}

func addBackupDevice(t *testing.T, store *Store, id, label string, retiredAt *time.Time, at time.Time) {
	t.Helper()
	if err := store.CreateDevice(context.Background(), domain.Device{ID: id, UserLabel: label, CreatedAt: at.Add(-time.Hour), RetiredAt: retiredAt}); err != nil {
		t.Fatal(err)
	}
}

func addBackupClaim(t *testing.T, store *Store, scopeID, sensorID, deviceID, claimID string, kind domain.ClaimKind, value string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	valid := at.Add(10 * time.Minute)
	confidence := 0.9
	if err := store.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: claimID, ScopeID: scopeID, Kind: kind, Value: value, ObservedAt: at, ValidUntil: &valid,
		Confidence: &confidence, SourceSensorID: sensorID, Retention: domain.RetentionStandard}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDeviceClaimLink(ctx, domain.DeviceClaimLink{ID: "link." + claimID, DeviceID: deviceID, ClaimID: claimID, ValidFrom: at, ValidUntil: &valid,
		Confidence: &confidence, Authority: domain.LinkInferred, Reason: "fixture", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
}

func TestReadBackupSnapshotUsesCorrectedLabeledDevices(t *testing.T) {
	store, at := backupFixture(t)
	ctx := context.Background()
	claim := func(device, id string, kind domain.ClaimKind, value string, when time.Time) {
		addBackupClaim(t, store, "scope.fixture", "sensor.fixture", device, id, kind, value, when)
	}

	// Ten addresses, one repeated and one IPv4 claim: the eight most recently
	// observed distinct addresses are kept, newest first.
	addBackupDevice(t, store, "device.multi", "Many addresses", nil, at)
	for i := range 10 {
		claim("device.multi", fmt.Sprintf("claim.multi.%d", i), domain.ClaimMAC, fmt.Sprintf("02:00:00:00:01:%02x", i), at.Add(time.Duration(i-10)*time.Minute))
	}
	claim("device.multi", "claim.multi.repeat", domain.ClaimMAC, "02:00:00:00:01:09", at.Add(-30*time.Minute))
	claim("device.multi", "claim.multi.ip", domain.ClaimIPv4, "192.168.50.20", at)

	addBackupDevice(t, store, "device.unlabeled", "", nil, at)
	claim("device.unlabeled", "claim.unlabeled", domain.ClaimMAC, "02:00:00:00:03:01", at)

	retired := at.Add(-time.Minute)
	addBackupDevice(t, store, "device.retired", "Old printer", &retired, at)
	claim("device.retired", "claim.retired", domain.ClaimMAC, "02:00:00:00:03:02", at.Add(-2*time.Minute))

	addBackupDevice(t, store, "device.elsewhere", "Neighbor scope", nil, at)
	addBackupClaim(t, store, "scope.other", "sensor.other", "device.elsewhere", "claim.elsewhere", domain.ClaimMAC, "02:00:00:00:03:03", at)

	addBackupDevice(t, store, "device.expired", "Expired evidence", nil, at)
	claim("device.expired", "claim.expired", domain.ClaimMAC, "02:00:00:00:03:04", at.Add(-time.Hour))
	if _, err := store.conn.ExecContext(ctx, `UPDATE identity_claims SET expires_at_ns = ? WHERE id = 'claim.expired'`, at.UnixNano()); err != nil {
		t.Fatal(err)
	}

	// A merge hides its labeled source; the target keeps its own label and
	// gains the source's addresses.
	addBackupDevice(t, store, "device.source", "Old speaker name", nil, at)
	claim("device.source", "claim.source", domain.ClaimMAC, "02:00:00:00:02:01", at.Add(-time.Minute))
	addBackupDevice(t, store, "device.target", "Kitchen speaker", nil, at)
	claim("device.target", "claim.target", domain.ClaimMAC, "02:00:00:00:02:02", at)
	if changed, err := store.MergeDevices(ctx, "scope.fixture", "device.source", "device.target"); err != nil || !changed {
		t.Fatal("merge", changed, err)
	}

	resolver, err := store.CreateResolverConfiguration(ctx, "scope.fixture", resolverSettings())
	if err != nil {
		t.Fatal(err)
	}
	retiredResolver, err := store.CreateResolverConfiguration(ctx, "scope.fixture", resolverSettings())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RetireResolverConfiguration(ctx, retiredResolver.Disclosure().Selection.ID); err != nil {
		t.Fatal(err)
	}
	https, err := store.CreateHTTPSConfiguration(ctx, "scope.fixture", httpsSettings())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateResolverConfiguration(ctx, "scope.other", resolverSettings()); err != nil {
		t.Fatal(err)
	}

	snapshot, err := store.ReadBackupSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Scope == nil || snapshot.Scope.ID != "scope.fixture" || string(snapshot.Scope.Metadata) != backupScopeMetadata {
		t.Fatalf("scope = %+v", snapshot.Scope)
	}
	if snapshot.SchemaVersion != schemaVersion || !snapshot.ReadAt.Equal(at.Add(2*time.Minute)) {
		t.Fatalf("provenance = %d %v", snapshot.SchemaVersion, snapshot.ReadAt)
	}
	want := []BackupDevice{
		{ID: "device.fixture", Label: "Fixture device", HardwareAddresses: []string{"02:00:00:00:00:01"}},
		{ID: "device.multi", Label: "Many addresses", HardwareAddresses: []string{
			"02:00:00:00:01:09", "02:00:00:00:01:08", "02:00:00:00:01:07", "02:00:00:00:01:06",
			"02:00:00:00:01:05", "02:00:00:00:01:04", "02:00:00:00:01:03", "02:00:00:00:01:02"}},
		{ID: "device.target", Label: "Kitchen speaker", HardwareAddresses: []string{"02:00:00:00:02:02", "02:00:00:00:02:01"}},
	}
	if !reflect.DeepEqual(snapshot.Devices, want) {
		t.Fatalf("devices = %+v", snapshot.Devices)
	}
	if len(snapshot.Resolvers) != 1 || snapshot.Resolvers[0].Disclosure() != resolver.Disclosure() {
		t.Fatal("resolver settings are not the one active selection in the enrolled scope")
	}
	if len(snapshot.HTTPS) != 1 || snapshot.HTTPS[0].Disclosure() != https.Disclosure() {
		t.Fatal("HTTPS settings are not the one active selection in the enrolled scope")
	}

	// Undoing the merge shows the source again, under its own label.
	if changed, err := store.UnmergeDevices(ctx, "scope.fixture", "device.source"); err != nil || !changed {
		t.Fatal("unmerge", changed, err)
	}
	snapshot, err = store.ReadBackupSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, device := range snapshot.Devices {
		ids = append(ids, device.ID+"="+device.Label)
	}
	if !reflect.DeepEqual(ids, []string{"device.fixture=Fixture device", "device.multi=Many addresses", "device.source=Old speaker name", "device.target=Kitchen speaker"}) {
		t.Fatalf("devices after unmerge = %v", ids)
	}
}

func TestReadBackupSnapshotWithoutEnrollmentIsEmpty(t *testing.T) {
	store, at := backupFixture(t)
	ctx := context.Background()
	if _, err := store.CreateResolverConfiguration(ctx, "scope.fixture", resolverSettings()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.conn.ExecContext(ctx, `UPDATE network_scopes SET metadata = '{"fixture":true}' WHERE id = 'scope.fixture'`); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.ReadBackupSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Scope != nil || len(snapshot.Devices) != 0 || len(snapshot.Resolvers) != 0 || len(snapshot.HTTPS) != 0 ||
		snapshot.Devices == nil || snapshot.Resolvers == nil || snapshot.HTTPS == nil || !snapshot.ReadAt.Equal(at.Add(2*time.Minute)) {
		t.Fatalf("unenrolled snapshot = %+v", snapshot)
	}
}

func TestReadBackupSnapshotRefusesTooManyLabeledDevices(t *testing.T) {
	store, at := backupFixture(t)
	ctx := context.Background()
	tx, err := store.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxBackupLabelCandidates {
		if _, err := tx.ExecContext(ctx, `INSERT INTO devices (id, user_label, created_at_ns) VALUES (?, 'Label', ?)`, fmt.Sprintf("device.bulk.%05d", i), at.UnixNano()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadBackupSnapshot(ctx); err != ErrBackupTooLarge {
		t.Fatalf("oversize label set err = %v", err)
	}
}

func TestBackupHardwareAddressesRejectInvalidRetainedValue(t *testing.T) {
	if _, err := backupHardwareAddresses([]DeviceIdentityEvidence{{Kind: domain.ClaimMAC, Value: "not-a-mac"}}); err == nil {
		t.Fatal("invalid retained MAC accepted")
	}
}
