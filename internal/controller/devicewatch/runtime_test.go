package devicewatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

func TestRuntimeClassifiesTypedNeighborPermission(t *testing.T) {
	if got := runtimeErrorClass(ErrSnapshotPermission); got != "permission-required" {
		t.Fatalf("permission error class = %q", got)
	}
	if got := runtimeErrorClass(errors.New("permission denied")); got == "permission-required" {
		t.Fatalf("untyped error inferred permission: %q", got)
	}
}

func TestRuntimeFlowsPassiveNeighborIntoTemporalPresence(t *testing.T) {
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	ingestor, err := storage.NewEvidenceBatchIngestor(store, 8, slog.Default(), PlanBatchEvidence, RepairLegacyObservation)
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = ingestor.Close(closeCtx)
		_ = store.Close()
	})

	now := time.Now().UTC().Truncate(time.Second)
	binding := ScopeBinding{InterfaceName: "en0", InterfaceIndex: 7, Prefixes: []string{"192.168.1.0/24"}}
	metadata, err := EncodeScopeMetadata(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateNetworkScope(ctx, domain.NetworkScope{
		ID: "scope.home", Kind: "lan", EnrolledAt: now, Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
	inspector := fakeInspector{state: InterfaceState{
		Name: "en0", Index: 7, Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast,
		Prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.42/24")},
	}}
	snapshotter := &fakeSnapshotter{snapshot: Snapshot{
		CapturedAt: now, InterfaceName: "en0",
		Sources:   []SourceStatus{{Method: MethodARPCache, Available: true}, {Method: MethodNDPCache}},
		Neighbors: []Neighbor{neighborFixture("192.168.1.10", "aa:bb:cc:dd:ee:01", "en0", MethodARPCache)},
	}}
	runtime, err := newRuntime(store, ingestor, slog.Default(), inspector, snapshotter, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	runtime.now = func() time.Time { return now }
	if err := runtime.Start(ctx, "scope.home"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_, _ = runtime.Stop(stopCtx)
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		state := runtime.State()
		if !state.LastSuccessfulAt.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("runtime never completed initial collection: %+v", state)
		}
		time.Sleep(10 * time.Millisecond)
	}
	view, err := storage.NewCanonicalEvidenceView(store)
	if err != nil {
		t.Fatal(err)
	}
	presence, err := ListPresence(ctx, view, "scope.home", now.Add(time.Minute), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(presence.Devices) != 1 {
		t.Fatalf("presence devices = %d, want 1", len(presence.Devices))
	}
	device := presence.Devices[0]
	if device.State != PresenceVisible || !device.FirstSeen.Equal(now) || !device.LastSeen.Equal(now) {
		t.Fatalf("unexpected device presence: %+v", device)
	}
	if !reflect.DeepEqual(device.IPAddresses, []string{"192.168.1.10"}) || !reflect.DeepEqual(device.HardwareAddresses, []string{"aa:bb:cc:dd:ee:01"}) {
		t.Fatalf("the list row does not carry the observed neighbor's addresses: %+v", device)
	}
	if snapshotter.calls != 1 {
		t.Fatalf("snapshot calls = %d, want 1", snapshotter.calls)
	}
}

func TestCanonicalRuntimeCommitsBatchEvidenceBeforePresence(t *testing.T) {
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	ingestor, err := storage.NewEvidenceBatchIngestor(store, 8, slog.Default(), PlanBatchEvidence, RepairLegacyObservation)
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = ingestor.Close(closeCtx)
		_ = store.Close()
	})
	now := time.Now().UTC().Truncate(time.Second)
	binding := ScopeBinding{InterfaceName: "en0", InterfaceIndex: 7, Prefixes: []string{"192.168.1.0/24"}}
	metadata, err := EncodeScopeMetadata(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateNetworkScope(ctx, domain.NetworkScope{ID: "scope.home", Kind: "lan", EnrolledAt: now, Metadata: metadata}); err != nil {
		t.Fatal(err)
	}
	inspector := fakeInspector{state: InterfaceState{Name: "en0", Index: 7, Flags: net.FlagUp | net.FlagBroadcast | net.FlagMulticast, Prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.1.42/24")}}}
	snapshotter := &fakeSnapshotter{snapshot: Snapshot{CapturedAt: now, InterfaceName: "en0", Sources: []SourceStatus{{Method: MethodARPCache, Available: true}}, Neighbors: []Neighbor{neighborFixture("192.168.1.10", "aa:bb:cc:dd:ee:01", "en0", MethodARPCache)}}}
	r, err := newRuntime(store, ingestor, slog.Default(), inspector, snapshotter, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return now }
	if err := r.Start(ctx, "scope.home"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_, _ = r.Stop(stopCtx)
	})
	deadline := time.Now().Add(5 * time.Second)
	for r.State().LastSuccessfulAt.IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("canonical runtime did not complete its first collection", r.State())
		}
		time.Sleep(10 * time.Millisecond)
	}
	view, err := storage.NewCanonicalEvidenceView(store)
	if err != nil {
		t.Fatal(err)
	}
	presence, err := ListPresence(ctx, view, "scope.home", now.Add(time.Minute), "", 10)
	if err != nil || len(presence.Devices) != 1 || presence.Devices[0].State != PresenceVisible {
		t.Fatal("canonical evidence was not visible", presence, err)
	}
	db, err := sql.Open("sqlite", store.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var batch, legacy int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM evidence_batch_lookup").Scan(&batch); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM observations").Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if batch != 1 || legacy != 0 || snapshotter.calls != 1 {
		t.Fatal("runtime bypassed canonical batch ingestion", batch, legacy, snapshotter.calls)
	}
}

func TestRuntimeRequiresAtomicEvidence(t *testing.T) {
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ingestor, err := storage.NewIngestor(store, 1, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer ingestor.Close(context.Background())
	_, err = newRuntime(store, ingestor, slog.Default(), fakeInspector{}, &fakeSnapshotter{}, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "requires atomic batch evidence") {
		t.Fatal("runtime accepted a non-atomic evidence queue", err)
	}
}

func TestPresenceCarriesBoundedAddressesByKind(t *testing.T) {
	at := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	summary := storage.DeviceEvidenceSummary{Device: domain.Device{ID: "device.one", CreatedAt: at}, FirstSeen: at, LastSeen: at}
	if presence := PresenceFromEvidence(summary, at); presence.IPAddresses != nil || presence.HardwareAddresses != nil {
		t.Fatalf("a device without address evidence must carry no address fields: %+v", presence)
	}
	summary.Addresses = []storage.DeviceAddress{
		{Kind: domain.ClaimIPv4, Value: "192.0.2.6", ObservedAt: at},
		{Kind: domain.ClaimIPv6, Value: "fe80::6", ObservedAt: at},
		{Kind: domain.ClaimMAC, Value: "02:00:00:00:00:06", ObservedAt: at},
		{Kind: domain.ClaimHostname, Value: "lamp.local", ObservedAt: at},
		{Kind: domain.ClaimIPv4, Value: "192.0.2.5", ObservedAt: at.Add(-time.Minute)},
		{Kind: domain.ClaimIPv4, Value: "192.0.2.4", ObservedAt: at.Add(-2 * time.Minute)},
		{Kind: domain.ClaimIPv4, Value: "192.0.2.3", ObservedAt: at.Add(-3 * time.Minute)},
	}
	presence := PresenceFromEvidence(summary, at)
	if want := []string{"192.0.2.6", "fe80::6", "192.0.2.5", "192.0.2.4"}; !reflect.DeepEqual(presence.IPAddresses, want) {
		t.Fatalf("IP addresses = %v, want the newest %d in order: %v", presence.IPAddresses, storage.MaxDeviceListAddresses, want)
	}
	if want := []string{"02:00:00:00:00:06"}; !reflect.DeepEqual(presence.HardwareAddresses, want) {
		t.Fatalf("hardware addresses = %v, want %v", presence.HardwareAddresses, want)
	}
}

func TestPresenceBecomesUncertainWithoutFabricatedOffline(t *testing.T) {
	reader := fakeDeviceEvidenceReader{page: storage.DeviceEvidencePage{Devices: []storage.DeviceEvidenceSummary{{
		Device:    domain.Device{ID: "device.one", CreatedAt: time.Unix(100, 0).UTC()},
		FirstSeen: time.Unix(100, 0).UTC(), LastSeen: time.Unix(200, 0).UTC(),
	}}}}
	page, err := ListPresence(context.Background(), reader, "scope.home", time.Unix(500, 0).UTC(), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Devices) != 1 || page.Devices[0].State != PresenceUncertain {
		t.Fatalf("stale passive evidence was not uncertain: %+v", page)
	}
}

func TestEnabledScopeIDRequiresEnabledIntent(t *testing.T) {
	raw, _ := json.Marshal("scope.home")
	configs := []capability.Configuration{{
		ID: CapabilityID, Ownership: capability.OwnershipBuiltin, Desired: capability.DesiredEnabled,
		Values: map[string]json.RawMessage{"network_scope_id": raw},
	}}
	scopeID, enabled, err := EnabledScopeID(configs)
	if err != nil || !enabled || scopeID != "scope.home" {
		t.Fatalf("enabled scope = %q enabled=%v err=%v", scopeID, enabled, err)
	}
	configs[0].Desired = capability.DesiredDisabled
	if _, enabled, err := EnabledScopeID(configs); err != nil || enabled {
		t.Fatalf("disabled device watch became enabled: enabled=%v err=%v", enabled, err)
	}
}

type fakeDeviceEvidenceReader struct {
	page storage.DeviceEvidencePage
	err  error
}

func (f fakeDeviceEvidenceReader) ListDeviceEvidence(context.Context, storage.DeviceEvidenceQuery) (storage.DeviceEvidencePage, error) {
	return f.page, f.err
}
