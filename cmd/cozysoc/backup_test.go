package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/backup"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// backupHandler returns a handler over a real store with one enrolled
// network, one labeled device with a MAC and an IPv4 claim, one saved DNS
// check, one saved HTTPS check and an automatic-check authorization.
func backupHandler(t *testing.T) (*controllerAPIHandler, *storage.Store, []string) {
	t.Helper()
	h, s, _ := resolverHandler(t)
	h.controller = core.New("v0.1-test", 1, time.Second, nil)
	ctx := context.Background()
	scopes, err := s.ListActiveDeviceWatchScopes(ctx)
	if err != nil || len(scopes) != 1 {
		t.Fatal("enrolled scope", err)
	}
	scopeID := scopes[0].ID
	at := time.Now().Add(-time.Minute).Round(0).UTC()
	if err := s.CreateSensor(ctx, domain.Sensor{ID: "sensor.backup-fixture", ScopeID: scopeID, Kind: "fixture", Ownership: "builtin", RegisteredAt: at, Metadata: json.RawMessage(`{"fixture":true}`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDevice(ctx, domain.Device{ID: "device.backup-fixture", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	valid := at.Add(10 * time.Minute)
	confidence := 0.9
	for _, claim := range []struct {
		id    string
		kind  domain.ClaimKind
		value string
	}{{"claim.backup-mac", domain.ClaimMAC, "02:00:00:00:00:61"}, {"claim.backup-ip", domain.ClaimIPv4, "192.0.2.61"}} {
		if err := s.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: claim.id, ScopeID: scopeID, Kind: claim.kind, Value: claim.value, ObservedAt: at, ValidUntil: &valid,
			Confidence: &confidence, SourceSensorID: "sensor.backup-fixture", Retention: domain.RetentionStandard}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateDeviceClaimLink(ctx, domain.DeviceClaimLink{ID: "link." + claim.id, DeviceID: "device.backup-fixture", ClaimID: claim.id, ValidFrom: at, ValidUntil: &valid,
			Confidence: &confidence, Authority: domain.LinkInferred, Reason: "fixture", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := s.SetDeviceLabel(ctx, scopeID, "device.backup-fixture", "Living room TV"); err != nil || !changed {
		t.Fatal("label", changed, err)
	}
	resolver, err := h.SaveResolver(ctx, resolverParams())
	if err != nil {
		t.Fatal(err)
	}
	https, err := h.SaveHTTPS(ctx, httpsParams())
	if err != nil {
		t.Fatal(err)
	}
	authorization, err := s.CreateAutomaticAuthorization(ctx, storage.AutomaticAuthorization{ScopeID: scopeID, ResolverSelectionID: resolver.Items[0].SelectionID,
		Gateway: netip.MustParseAddr("192.168.77.1"), AttachmentKey: [32]byte{0xab}, AttachmentDigest: [32]byte{0xcd}, Fingerprint: [32]byte{0xef}, Interval: storage.AutomaticCheckInterval})
	if err != nil {
		t.Fatal(err)
	}
	private := []string{scopeID, "sensor.backup-fixture", "192.0.2.61", resolver.Items[0].SelectionID, resolver.Items[0].ResolverID, resolver.Items[0].QueryID,
		https.Items[0].SelectionID, https.Items[0].EndpointID, https.Items[0].RequestID, authorization.ID, "192.168.77.1", "ab00000000", "cd00000000", "ef00000000",
		"secret", "credential", "password", "consent", "approv", "authoriz", "sensor", "evidence", "observation", "audit", "device_watch", "enabled"}
	return h, s, private
}

func TestExportBackupBuildsValidatedDocumentWithoutAuthority(t *testing.T) {
	h, _, private := backupHandler(t)
	raw, err := h.ExportBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	file, err := backup.DecodeBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	content := file.Content
	if content.Provenance.ControllerVersion != "v0.1-test" || content.Provenance.StorageSchemaVersion < 8 || content.Provenance.WrittenAt.IsZero() {
		t.Fatalf("provenance = %+v", content.Provenance)
	}
	if content.Enrollment == nil || content.Enrollment.InterfaceName != "fixture0" || !reflect.DeepEqual(content.Enrollment.Prefixes, []string{"192.0.2.0/24", "fe80::/64"}) {
		t.Fatalf("enrollment = %+v", content.Enrollment)
	}
	if !reflect.DeepEqual(content.Devices, []backup.Device{{DeviceID: "device.backup-fixture", Label: "Living room TV", HardwareAddresses: []string{"02:00:00:00:00:61"}}}) {
		t.Fatalf("devices = %+v", content.Devices)
	}
	wantDNS := resolverParams()
	wantDNS.Name = strings.ToLower(wantDNS.Name)
	wantHTTPS := httpsParams()
	wantHTTPS.ServerName = strings.ToLower(wantHTTPS.ServerName)
	if len(content.DNSChecks) != 1 || content.DNSChecks[0] != wantDNS || len(content.HTTPSChecks) != 1 || content.HTTPSChecks[0] != wantHTTPS {
		t.Fatalf("saved checks = %+v %+v", content.DNSChecks, content.HTTPSChecks)
	}
	// The saved checks are in the exact shape the save methods accept.
	if _, err := resolverConfiguration(content.DNSChecks[0]); err != nil {
		t.Fatal("exported DNS check is not accepted by resolver-save", err)
	}
	if _, err := httpsConfiguration(content.HTTPSChecks[0]); err != nil {
		t.Fatal("exported HTTPS check is not accepted by https-save", err)
	}
	lower := strings.ToLower(string(raw))
	for _, value := range private {
		if strings.Contains(lower, strings.ToLower(value)) {
			t.Errorf("backup contains %q", value)
		}
	}
}

func TestExportBackupRequiresSnapshotStoreAndController(t *testing.T) {
	h, _, _ := backupHandler(t)
	h.controller = nil
	if _, err := h.ExportBackup(context.Background()); err == nil {
		t.Fatal("export without controller version")
	}
	h2, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), &fakeDeviceStore{}, &fakeDeviceWatchAPIControl{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h2.ExportBackup(context.Background()); err == nil {
		t.Fatal("export without a snapshot reader")
	}
}

func TestBackupExportCLIWritesPrivateFileAndNeverOverwrites(t *testing.T) {
	h, _, private := backupHandler(t)
	dir := t.TempDir()
	server, err := localapi.NewServer(dir, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx) }()
	defer func() { cancel(); _ = server.Close(); <-done }()
	secret, err := os.ReadFile(filepath.Join(dir, localapi.AuthFilename))
	if err != nil || len(bytes.TrimSpace(secret)) == 0 {
		t.Fatal("session secret", err)
	}

	out := filepath.Join(t.TempDir(), "household.cozysoc-backup.json")
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	if err := run(ctx, []string{"backup", "export", "--state-dir", dir, out}, stdout, stdout); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(out)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup file mode = %v err=%v", info.Mode(), err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	file, err := backup.DecodeBytes(data)
	if err != nil || len(file.Content.Devices) != 1 || len(file.Content.DNSChecks) != 1 || len(file.Content.HTTPSChecks) != 1 {
		t.Fatal("written backup", err)
	}
	if canonical, err := backup.Encode(file.Content); err != nil || !bytes.Equal(canonical, data) {
		t.Fatal("written backup is not canonical", err)
	}
	lower := strings.ToLower(string(data))
	for _, value := range append(private, string(bytes.TrimSpace(secret))) {
		if strings.Contains(lower, strings.ToLower(value)) {
			t.Errorf("backup file contains %q", value)
		}
	}
	summary, err := os.ReadFile(stdout.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"device labels: 1", "saved DNS checks: 1", "saved HTTPS checks: 1", "fixture0 192.0.2.0/24, fe80::/64", "device names and hardware (MAC) addresses", "no passwords, keys or other credentials"} {
		if !strings.Contains(string(summary), want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}
	if strings.Contains(string(summary), "Living room TV") || strings.Contains(string(summary), "02:00:00:00:00:61") {
		t.Error("summary printed household identifiers")
	}

	// A second export to the same path is refused and leaves the file alone.
	if err := os.WriteFile(out, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"backup", "export", "--state-dir", dir, out}, stdout, stdout); !errors.Is(err, errBackupFileExists) {
		t.Fatal("overwrite not refused", err)
	}
	if kept, _ := os.ReadFile(out); string(kept) != "keep" {
		t.Fatal("existing file was changed")
	}
	// A symbolic link, even a dangling one, is never followed.
	target := filepath.Join(t.TempDir(), "target")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"backup", "export", "--state-dir", dir, link}, stdout, stdout); !errors.Is(err, errBackupFileExists) {
		t.Fatal("symlink not refused", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("export followed a symbolic link", err)
	}
}

func TestWriteNewBackupFileIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.json")
	if err := writeNewBackupFile(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeNewBackupFile(path, []byte("second")); !errors.Is(err, errBackupFileExists) {
		t.Fatal("exclusive create replaced a file", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "first" {
		t.Fatal("file changed", string(data))
	}
	if err := writeNewBackupFile(filepath.Join(t.TempDir(), "missing", "backup.json"), []byte("x")); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
}

func TestBackupCommandArguments(t *testing.T) {
	out, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stateDir := t.TempDir()
	for _, args := range [][]string{{"backup"}, {"backup", "import"}, {"backup", "restore", "x"}, {"backup", "export"}, {"backup", "export", "a", "b"}, {"backup", "export", ""}, {"backup", "export", "--force", "x"}} {
		if err := run(context.Background(), args, out, out); err == nil {
			t.Fatal("accepted invalid command", args)
		}
	}
	if err := run(context.Background(), []string{"backup", "export", "--help"}, out, out); err != nil {
		t.Fatal(err)
	}
	// An existing file is refused before the controller is contacted.
	existing := filepath.Join(t.TempDir(), "existing.json")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"backup", "export", "--state-dir", stateDir, existing}, out, out); !errors.Is(err, errBackupFileExists) {
		t.Fatal("existing file not refused first", err)
	}
	// Without a controller nothing is written.
	missing := filepath.Join(t.TempDir(), "new.json")
	if err := run(context.Background(), []string{"backup", "export", "--state-dir", stateDir, missing}, out, out); err == nil {
		t.Fatal("export without a controller succeeded")
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed export created a file", err)
	}
}
