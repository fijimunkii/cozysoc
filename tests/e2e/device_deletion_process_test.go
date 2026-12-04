package e2e

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// The controller process previews a deletion, accepts it with the review ID,
// and its worker finishes it without anything else asking.
func TestControllerProcessDeletesDevice(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Unix controller process evidence")
	}
	binary := os.Getenv(e2eBinaryEnv)
	if binary == "" {
		t.Skipf("set %s to a built cozysoc binary to run process E2E", e2eBinaryEnv)
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "state")
	seedDeviceDeletionFixture(t, dir)
	controller := startController(t, binary, dir)
	waitForReady(t, binary, dir, controller)

	preview := runCLIText(t, binary, "device", "delete", "--state-dir", dir, "device.e2e-delete")
	for _, want := range []string{"device deletion preview (nothing has been changed)", `label: "Hall speaker"`, "02:00:00:00:00:51", "It can come back", "Nothing was changed"} {
		if !strings.Contains(preview, want) {
			t.Fatalf("preview lacks %q:\n%s", want, preview)
		}
	}
	// A process without a terminal cannot confirm.
	assertCLIErrorContains(t, binary, "foreground terminal", "device", "delete", "--state-dir", dir, "--apply", "device.e2e-delete")
	assertCLIErrorContains(t, binary, "not_found", "device", "delete", "--state-dir", dir, "device.unknown")

	client := localapi.NewClient(dir)
	ctx := context.Background()
	raw, err := client.CallDeviceDeletion(ctx, api.MethodDeviceDeletePreview, api.DeviceDeletePreviewParams{DeviceID: "device.e2e-delete"})
	if err != nil {
		t.Fatal(err)
	}
	var reviewed api.DeviceDeletionPreview
	if err := json.Unmarshal(raw, &reviewed); err != nil || reviewed.ReviewID == "" {
		t.Fatal("preview", err, string(raw))
	}
	raw, err = client.CallDeviceDeletion(ctx, api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: reviewed.ReviewID})
	if err != nil {
		t.Fatal(err)
	}
	var accepted api.DeviceDeleteResult
	if err := json.Unmarshal(raw, &accepted); err != nil || accepted.Outcome != api.DeviceDeleteAccepted || accepted.Deletion.DeviceID != "device.e2e-delete" {
		t.Fatal("delete", err, string(raw))
	}
	if _, err := client.CallDeviceDeletion(ctx, api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: reviewed.ReviewID}); err == nil ||
		!strings.Contains(err.Error(), localapi.DeletionReviewExpired) {
		t.Fatal("review ID reused", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		status := runCLIText(t, binary, "device", "deletions", "--state-dir", dir)
		if strings.Contains(status, "device.e2e-delete: complete at") {
			if !strings.Contains(status, "removed 0 observations, 2 identity claims, 2 links") {
				t.Fatalf("status = %s", status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deletion did not complete:\n%s\n%s", status, controller.logs())
		}
		time.Sleep(50 * time.Millisecond)
	}
	stopWithInterrupt(t, controller)
	logs := controller.logs()
	if !strings.Contains(logs, "device_deletion_complete") {
		t.Fatalf("worker did not log completion:\n%s", logs)
	}
	for _, private := range []string{"device.e2e-delete", "02:00:00:00:00:51", "192.0.2.51", "Hall speaker"} {
		if strings.Contains(logs, private) {
			t.Fatalf("controller logs contain %q", private)
		}
	}
	assertDeviceDeletionStored(t, filepath.Join(dir, storage.Filename))
}

func runCLIText(t *testing.T, binary string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, binary, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("command %v failed: %v: %s", args, err, output)
	}
	return string(output)
}

func seedDeviceDeletionFixture(t *testing.T, dir string) {
	t.Helper()
	s, err := storage.Open(dir, storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	valid := now.Add(10 * time.Minute)
	confidence := 0.9
	scope := domain.NetworkScope{ID: "scope.e2e", Kind: "lan", EnrolledAt: now.Add(-time.Hour),
		Metadata: json.RawMessage(`{"device_watch":{"interface_name":"fixture0","interface_index":7,"prefixes":["192.0.2.0/24"]}}`)}
	operations := []func() error{
		func() error { return s.CreateNetworkScope(ctx, scope) },
		func() error {
			return s.CreateSensor(ctx, domain.Sensor{ID: "sensor.e2e", ScopeID: scope.ID, Kind: "fixture", Ownership: "builtin", RegisteredAt: now, Metadata: json.RawMessage(`{"fixture":true}`)})
		},
		func() error { return s.CreateDevice(ctx, domain.Device{ID: "device.e2e-delete", CreatedAt: now}) },
	}
	for _, claim := range []struct {
		kind  domain.ClaimKind
		value string
	}{{domain.ClaimMAC, "02:00:00:00:00:51"}, {domain.ClaimIPv4, "192.0.2.51"}} {
		id := "claim.e2e-" + string(claim.kind)
		operations = append(operations,
			func() error {
				return s.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: id, ScopeID: scope.ID, Kind: claim.kind, Value: claim.value, ObservedAt: now, ValidUntil: &valid,
					Confidence: &confidence, SourceSensorID: "sensor.e2e", Retention: domain.RetentionStandard})
			},
			func() error {
				return s.CreateDeviceClaimLink(ctx, domain.DeviceClaimLink{ID: "link." + id, DeviceID: "device.e2e-delete", ClaimID: id, ValidFrom: now, ValidUntil: &valid,
					Confidence: &confidence, Authority: domain.LinkInferred, Reason: "e2e-fixture", CreatedAt: now})
			})
	}
	operations = append(operations, func() error {
		_, err := s.SetDeviceLabel(ctx, scope.ID, "device.e2e-delete", "Hall speaker")
		return err
	})
	for _, operation := range operations {
		if err := operation(); err != nil {
			t.Fatal(err)
		}
	}
}

func assertDeviceDeletionStored(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var devices, claims, audits, kept int
	if err := db.QueryRow(`SELECT
		(SELECT count(*) FROM devices WHERE id='device.e2e-delete'),
		(SELECT count(*) FROM identity_claims WHERE value IN ('02:00:00:00:00:51','192.0.2.51')),
		(SELECT count(*) FROM audit_events WHERE kind='device-deletion'),
		(SELECT count(*) FROM device_deletions WHERE hardware_addresses IS NOT NULL)`).Scan(&devices, &claims, &audits, &kept); err != nil {
		t.Fatal(err)
	}
	if devices != 0 || claims != 0 || audits != 2 || kept != 0 {
		t.Fatal("stored state after deletion", devices, claims, audits, kept)
	}
}
