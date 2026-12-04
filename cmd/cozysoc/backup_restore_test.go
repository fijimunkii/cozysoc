package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/backup"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

var _ localapi.BackupRestoreHandler = (*controllerAPIHandler)(nil)

// restoreSourceFile exports a backup from the standard backup fixture: one
// labeled device with MAC 02:00:00:00:00:61, one saved DNS check, one saved
// HTTPS check and an automatic-check authorization.
func restoreSourceFile(t *testing.T) []byte {
	t.Helper()
	h, _, _ := backupHandler(t)
	raw, err := h.ExportBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// restoreTargetHandler is a "new Mac": the same network enrolled, the same
// hardware seen under a new device ID, and nothing saved or labeled.
func restoreTargetHandler(t *testing.T) (*controllerAPIHandler, *storage.Store) {
	t.Helper()
	h, s, _ := resolverHandler(t)
	ctx := context.Background()
	scopes, err := s.ListActiveDeviceWatchScopes(ctx)
	if err != nil || len(scopes) != 1 {
		t.Fatal("enrolled scope", err)
	}
	at := time.Now().Add(-time.Minute).Round(0).UTC()
	if err := s.CreateSensor(ctx, domain.Sensor{ID: "sensor.new-mac", ScopeID: scopes[0].ID, Kind: "fixture", Ownership: "builtin", RegisteredAt: at, Metadata: json.RawMessage(`{"fixture":true}`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDevice(ctx, domain.Device{ID: "device.new-mac", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	valid := at.Add(10 * time.Minute)
	confidence := 0.9
	if err := s.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: "claim.new-mac", ScopeID: scopes[0].ID, Kind: domain.ClaimMAC, Value: "02:00:00:00:00:61", ObservedAt: at, ValidUntil: &valid,
		Confidence: &confidence, SourceSensorID: "sensor.new-mac", Retention: domain.RetentionStandard}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDeviceClaimLink(ctx, domain.DeviceClaimLink{ID: "link.new-mac", DeviceID: "device.new-mac", ClaimID: "claim.new-mac", ValidFrom: at, ValidUntil: &valid,
		Confidence: &confidence, Authority: domain.LinkInferred, Reason: "fixture", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	return h, s
}

// restoredState reports the target's labels and saved checks, and whether any
// trust state appeared.
func restoredState(t *testing.T, s *storage.Store) (labels []string, dns, https int) {
	t.Helper()
	ctx := context.Background()
	snapshot, err := s.ReadBackupSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range snapshot.Devices {
		labels = append(labels, device.ID+"="+device.Label)
	}
	if _, ok, err := s.ActiveAutomaticAuthorization(ctx); err != nil || ok {
		t.Fatal("restore created an automatic-check authorization", ok, err)
	}
	if scopes, err := s.ListActiveDeviceWatchScopes(ctx); err != nil || len(scopes) != 1 {
		t.Fatal("restore changed the enrollment", len(scopes), err)
	}
	return labels, len(snapshot.Resolvers), len(snapshot.HTTPS)
}

func TestBackupRestoreHandlerPreviewsThenApplies(t *testing.T) {
	source := restoreSourceFile(t)
	h, s := restoreTargetHandler(t)
	ctx := context.Background()

	preview, err := h.PreviewBackupRestore(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if preview.SchemaVersion != 1 || preview.Mode != "preview" || preview.EnrollmentDiffers || preview.CurrentEnrollment == nil || preview.CurrentEnrollment.InterfaceName != "fixture0" ||
		preview.File.Enrollment == nil || preview.File.ControllerVersion != "v0.1-test" {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.Labels) != 1 || !reflect.DeepEqual(preview.Labels[0], api.BackupRestoreLabel{SavedDeviceID: "device.backup-fixture", Label: "Living room TV",
		HardwareAddresses: []string{"02:00:00:00:00:61"}, Outcome: "restore", DeviceID: "device.new-mac", MatchedBy: "hardware-address"}) {
		t.Fatalf("preview labels = %+v", preview.Labels)
	}
	if len(preview.DNSChecks) != 1 || preview.DNSChecks[0].Outcome != "restore" || preview.DNSChecks[0].SelectionID != "" ||
		len(preview.HTTPSChecks) != 1 || preview.HTTPSChecks[0].Outcome != "restore" {
		t.Fatalf("preview checks = %+v %+v", preview.DNSChecks, preview.HTTPSChecks)
	}
	if labels, dns, https := restoredState(t, s); len(labels) != 0 || dns != 0 || https != 0 {
		t.Fatal("preview wrote", labels, dns, https)
	}

	applied, err := h.ApplyBackupRestore(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Mode != "applied" || len(applied.Labels) != 1 || applied.Labels[0].Outcome != "restore" || applied.DNSChecks[0].SelectionID == "" || applied.HTTPSChecks[0].SelectionID == "" {
		t.Fatalf("applied = %+v", applied)
	}
	labels, dns, https := restoredState(t, s)
	if len(labels) != 1 || labels[0] != "device.new-mac=Living room TV" || dns != 1 || https != 1 {
		t.Fatal("applied state", labels, dns, https)
	}
	// The result names no scope, sensor or authorization.
	encoded, err := json.Marshal(applied)
	if err != nil {
		t.Fatal(err)
	}
	scopes, _ := s.ListActiveDeviceWatchScopes(ctx)
	for _, private := range []string{scopes[0].ID, "sensor", "authoriz", "approv", "secret"} {
		if strings.Contains(strings.ToLower(string(encoded)), strings.ToLower(private)) {
			t.Errorf("restore result contains %q", private)
		}
	}

	// A file from a different network is restored the same way, and the
	// difference is reported.
	file, err := backup.DecodeBytes(source)
	if err != nil {
		t.Fatal(err)
	}
	file.Content.Enrollment = &backup.Enrollment{InterfaceName: "en9", Prefixes: []string{"198.51.100.0/24"}}
	elsewhere, err := backup.Encode(file.Content)
	if err != nil {
		t.Fatal(err)
	}
	differs, err := h.PreviewBackupRestore(ctx, elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if !differs.EnrollmentDiffers || differs.File.Enrollment.InterfaceName != "en9" || differs.Labels[0].Outcome != "unchanged" ||
		differs.DNSChecks[0].Outcome != "exists" || differs.HTTPSChecks[0].Outcome != "exists" {
		t.Fatalf("different-network preview = %+v", differs)
	}
}

type countingRestoreStore struct {
	*fakeDeviceStore
	calls int
}

func (s *countingRestoreStore) PlanBackupRestore(context.Context, storage.BackupRestoreInput) (storage.BackupRestorePlan, error) {
	s.calls++
	return storage.BackupRestorePlan{}, nil
}

func (s *countingRestoreStore) ApplyBackupRestore(context.Context, storage.BackupRestoreInput) (storage.BackupRestorePlan, error) {
	s.calls++
	return storage.BackupRestorePlan{}, nil
}

// badBackupFiles derives refused files from a valid one.
func badBackupFiles(t *testing.T, valid []byte) map[string][]byte {
	t.Helper()
	replace := func(old, new string) []byte {
		if !bytes.Contains(valid, []byte(old)) {
			t.Fatalf("fixture lacks %q", old)
		}
		return bytes.Replace(valid, []byte(old), []byte(new), 1)
	}
	return map[string][]byte{
		"corrupt":         valid[:len(valid)/2],
		"newer version":   replace(`"version": 1`, `"version": 2`),
		"oversize":        append(bytes.Repeat([]byte(" "), backup.MaxFileBytes), valid...),
		"digest mismatch": replace("Living room TV", "Living room XX"),
		"unknown field":   replace(`"format"`, `"credentials": "x", "format"`),
		"not a backup":    []byte(`{"format":"something-else","version":1}`),
	}
}

func TestBackupRestoreHandlerRefusesBadFilesBeforeReadingState(t *testing.T) {
	valid := restoreSourceFile(t)
	store := &countingRestoreStore{fakeDeviceStore: &fakeDeviceStore{}}
	h := &controllerAPIHandler{store: store}
	for name, data := range badBackupFiles(t, valid) {
		for _, call := range []func(context.Context, []byte) (api.BackupRestoreResult, error){h.PreviewBackupRestore, h.ApplyBackupRestore} {
			if _, err := call(context.Background(), data); !errors.Is(err, localapi.ErrInvalidMutation) {
				t.Errorf("%s: err = %v", name, err)
			}
		}
	}
	if store.calls != 0 {
		t.Fatal("a refused file reached storage", store.calls)
	}
	if _, err := h.PreviewBackupRestore(context.Background(), valid); err != nil || store.calls != 1 {
		t.Fatal("valid file", err, store.calls)
	}
}

type restorePromptTerminal struct {
	writes []string
	line   string
	reads  int
}

func (t *restorePromptTerminal) Write(_ context.Context, s string) error {
	t.writes = append(t.writes, s)
	return nil
}
func (t *restorePromptTerminal) FlushInput() error { return nil }
func (t *restorePromptTerminal) ReadLine(context.Context) (string, error) {
	t.reads++
	return t.line, nil
}
func (t *restorePromptTerminal) Close() error { return nil }

func startRestoreServer(t *testing.T, h *controllerAPIHandler) string {
	t.Helper()
	dir := t.TempDir()
	server, err := localapi.NewServer(dir, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx) }()
	t.Cleanup(func() { cancel(); _ = server.Close(); <-done })
	return dir
}

func writeRestoreFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "household.cozysoc-backup.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func outputFile(t *testing.T) (*os.File, func() string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, func() string {
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func TestRestoreCLIConfirm(t *testing.T) {
	path := writeRestoreFile(t, restoreSourceFile(t))
	h, s := restoreTargetHandler(t)
	dir := startRestoreServer(t, h)
	ctx := context.Background()

	// Preview: counts and per-category lists, and nothing changes.
	out, read := outputFile(t)
	if err := run(ctx, []string{"backup", "restore", "--state-dir", dir, path}, out, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	for _, want := range []string{"restore preview (nothing has been changed)", "Device labels: 1 to restore, 0 unchanged, 0 conflicts, 0 ambiguous, 0 unmatched",
		`"Living room TV" on device.new-mac (matched by hardware address)`, "Saved DNS checks: 1 to restore", "Saved HTTPS checks: 1 to restore",
		"enrolled network now: fixture0 192.0.2.0/24, fe80::/64", "Restore never enrolls a network", "Nothing was changed"} {
		if !strings.Contains(text, want) {
			t.Errorf("preview lacks %q:\n%s", want, text)
		}
	}
	if labels, dns, https := restoredState(t, s); len(labels) != 0 || dns != 0 || https != 0 {
		t.Fatal("preview wrote", labels, dns, https)
	}

	original := openBackupRestoreTerminal
	t.Cleanup(func() { openBackupRestoreTerminal = original })
	// Anything other than the confirmation word cancels.
	for _, line := range []string{"", "yes", "RESTORE", "restore now"} {
		terminal := &restorePromptTerminal{line: line + "\n"}
		openBackupRestoreTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) { return terminal, nil }
		if err := run(ctx, []string{"backup", "restore", "--state-dir", dir, "--apply", path}, out, out); err == nil || !strings.Contains(err.Error(), "nothing was restored") {
			t.Fatalf("confirmation %q accepted: %v", line, err)
		}
		if terminal.reads != 1 || !strings.Contains(strings.Join(terminal.writes, ""), `"Living room TV" on device.new-mac`) ||
			!strings.Contains(strings.Join(terminal.writes, ""), `Type "restore" to apply`) {
			t.Fatalf("terminal did not show the preview and prompt: %q", terminal.writes)
		}
	}
	if labels, dns, https := restoredState(t, s); len(labels) != 0 || dns != 0 || https != 0 {
		t.Fatal("cancelled apply wrote", labels, dns, https)
	}

	terminal := &restorePromptTerminal{line: "restore\n"}
	openBackupRestoreTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) { return terminal, nil }
	applyOut, readApply := outputFile(t)
	if err := run(ctx, []string{"backup", "restore", "--apply", "--state-dir", dir, path}, applyOut, applyOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cozy SOC backup restored", "Device labels: 1 restored", "Saved DNS checks: 1 restored", "Saved HTTPS checks: 1 restored"} {
		if !strings.Contains(readApply(), want) {
			t.Errorf("apply output lacks %q:\n%s", want, readApply())
		}
	}
	if labels, dns, https := restoredState(t, s); len(labels) != 1 || labels[0] != "device.new-mac=Living room TV" || dns != 1 || https != 1 {
		t.Fatal("applied state", labels, dns, https)
	}
}

func TestRestoreCLINoTerminal(t *testing.T) {
	path := writeRestoreFile(t, restoreSourceFile(t))
	out, _ := outputFile(t)
	// No controller runs in this state directory: the refusal must come
	// before any connection attempt.
	stateDir := t.TempDir()
	if err := run(context.Background(), []string{"backup", "restore", "--state-dir", stateDir, "--apply", path}, out, out); !errors.Is(err, errBackupRestoreTerminal) {
		t.Fatal("apply without a terminal", err)
	}

	// Against a running controller, a refused apply writes nothing.
	h, s := restoreTargetHandler(t)
	dir := startRestoreServer(t, h)
	if err := run(context.Background(), []string{"backup", "restore", "--state-dir", dir, "--apply", path}, out, out); !errors.Is(err, errBackupRestoreTerminal) {
		t.Fatal("apply without a terminal", err)
	}
	if labels, dns, https := restoredState(t, s); len(labels) != 0 || dns != 0 || https != 0 {
		t.Fatal("refused apply wrote", labels, dns, https)
	}
}

func TestBackupRestoreCLIRefusesBadFilesBeforeContactingController(t *testing.T) {
	valid := restoreSourceFile(t)
	out, _ := outputFile(t)
	stateDir := t.TempDir()
	for name, data := range badBackupFiles(t, valid) {
		err := run(context.Background(), []string{"backup", "restore", "--state-dir", stateDir, writeRestoreFile(t, data)}, out, out)
		if err == nil || !strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "connect") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	for _, args := range [][]string{
		{"backup", "restore"}, {"backup", "restore", "a", "b"}, {"backup", "restore", ""}, {"backup", "restore", "--yes", "x"},
		{"backup", "restore", "--state-dir", stateDir, t.TempDir()}, {"backup", "restore", "--state-dir", stateDir, filepath.Join(t.TempDir(), "missing")},
	} {
		if err := run(context.Background(), args, out, out); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

type inputCapturingRestoreStore struct {
	*fakeDeviceStore
	input storage.BackupRestoreInput
}

func (s *inputCapturingRestoreStore) PlanBackupRestore(_ context.Context, in storage.BackupRestoreInput) (storage.BackupRestorePlan, error) {
	s.input = in
	return storage.BackupRestorePlan{}, nil
}

func (s *inputCapturingRestoreStore) ApplyBackupRestore(_ context.Context, in storage.BackupRestoreInput) (storage.BackupRestorePlan, error) {
	s.input = in
	return storage.BackupRestorePlan{Applied: true}, nil
}

// The controller lets the plan skip saved checks for an enrolled network the
// save path refuses, and reporting after an apply never fails on it.
func TestBackupRestoreNeverReportsFailureAfterAnApply(t *testing.T) {
	h, _ := restoreTargetHandler(t)
	stub := &inputCapturingRestoreStore{fakeDeviceStore: &fakeDeviceStore{}}
	h.store = stub
	if _, err := h.ApplyBackupRestore(context.Background(), restoreSourceFile(t)); err != nil {
		t.Fatal(err)
	}
	unreadable := domain.NetworkScope{ID: "scope.old", Kind: "lan", Metadata: json.RawMessage(`{"device_watch":{"interface_name":"en0","interface_index":0,"prefixes":[]}}`)}
	if stub.input.UsableForChecks == nil || stub.input.UsableForChecks(unreadable) {
		t.Fatal("an unreadable enrollment was usable for saved checks")
	}
	result := projectBackupRestore(backup.Content{}, storage.BackupRestorePlan{Applied: true, Scope: &unreadable})
	if result.Mode != "applied" || result.CurrentEnrollment != nil {
		t.Fatalf("applied result = %+v", result)
	}
	if _, err := h.PreviewBackupRestore(context.Background(), restoreSourceFile(t)); err != nil || stub.input.UsableForChecks == nil || stub.input.UsableForChecks(unreadable) {
		t.Fatal("preview did not pass the same check", err)
	}
}
