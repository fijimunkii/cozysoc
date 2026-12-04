package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const (
	deletionDevice = "device.delete-me"
	deletionMAC    = "02:00:00:00:00:71"
)

// addDeletionDevice records one device with a hardware and an IPv4 claim in
// the legacy format, observed a minute ago.
func addDeletionDevice(t *testing.T, s *storage.Store, scopeID, sensorID, deviceID, mac, ip string) {
	t.Helper()
	ctx := context.Background()
	at := time.Now().Add(-time.Minute).Round(0).UTC()
	if err := s.CreateDevice(ctx, domain.Device{ID: deviceID, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	valid := at.Add(10 * time.Minute)
	confidence := 0.9
	for _, claim := range []struct {
		kind  domain.ClaimKind
		value string
	}{{domain.ClaimMAC, mac}, {domain.ClaimIPv4, ip}} {
		id := "claim." + deviceID + "." + string(claim.kind)
		if err := s.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: id, ScopeID: scopeID, Kind: claim.kind, Value: claim.value, ObservedAt: at, ValidUntil: &valid,
			Confidence: &confidence, SourceSensorID: sensorID, Retention: domain.RetentionStandard}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateDeviceClaimLink(ctx, domain.DeviceClaimLink{ID: "link." + id, DeviceID: deviceID, ClaimID: id, ValidFrom: at, ValidUntil: &valid,
			Confidence: &confidence, Authority: domain.LinkInferred, Reason: "fixture", CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
}

// deletionHandler has an enrolled network, a labeled device whose current
// address is a saved DNS check's endpoint, and two further devices.
func deletionHandler(t *testing.T) (*controllerAPIHandler, *storage.Store, string, *int) {
	t.Helper()
	h, s, _ := resolverHandler(t)
	ctx := context.Background()
	scopes, err := s.ListActiveDeviceWatchScopes(ctx)
	if err != nil || len(scopes) != 1 {
		t.Fatal("enrolled scope", err)
	}
	scopeID := scopes[0].ID
	if err := s.CreateSensor(ctx, domain.Sensor{ID: "sensor.deletion", ScopeID: scopeID, Kind: "fixture", Ownership: "builtin",
		RegisteredAt: time.Now().Add(-time.Hour).UTC(), Metadata: json.RawMessage(`{"fixture":true}`)}); err != nil {
		t.Fatal(err)
	}
	addDeletionDevice(t, s, scopeID, "sensor.deletion", deletionDevice, deletionMAC, "192.0.2.53")
	addDeletionDevice(t, s, scopeID, "sensor.deletion", "device.merge-source", "02:00:00:00:00:72", "192.0.2.72")
	addDeletionDevice(t, s, scopeID, "sensor.deletion", "device.merge-target", "02:00:00:00:00:73", "192.0.2.73")
	if changed, err := s.SetDeviceLabel(ctx, scopeID, deletionDevice, "Kitchen speaker"); err != nil || !changed {
		t.Fatal("label", changed, err)
	}
	if _, err := h.SaveResolver(ctx, resolverParams()); err != nil {
		t.Fatal(err)
	}
	wakes := new(int)
	h.deletionWake = func() { *wakes++ }
	return h, s, scopeID, wakes
}

func deletionCode(t *testing.T, err error) string {
	t.Helper()
	var public localapi.PublicError
	if !errors.As(err, &public) {
		t.Fatalf("not a public error: %v", err)
	}
	return public.Code
}

func deletionList(t *testing.T, h *controllerAPIHandler) []api.DeviceDeletionRecord {
	t.Helper()
	list, err := h.DeviceDeletions(context.Background())
	if err != nil || list.SchemaVersion != 1 {
		t.Fatal(list, err)
	}
	return list.Deletions
}

func TestDeviceDeletionPreviewThenDeleteThenComplete(t *testing.T) {
	h, s, _, wakes := deletionHandler(t)
	ctx := context.Background()

	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	if preview.SchemaVersion != 1 || preview.DeviceID != deletionDevice || preview.Label != "Kitchen speaker" || preview.Refusal != nil || preview.Pending != nil ||
		!regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(preview.ReviewID) || preview.ExpiresAt == nil || !preview.ExpiresAt.After(time.Now()) ||
		strings.Join(preview.HardwareAddresses, ",") != deletionMAC || strings.Join(preview.CurrentAddresses, ",") != "192.0.2.53" ||
		preview.Removes.Claims != 2 || len(preview.Removes.Text) == 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.Settings) != 1 || preview.Settings[0].Kind != storage.DeviceDeletionSettingResolver || !strings.Contains(preview.Settings[0].Text, preview.Settings[0].ID) {
		t.Fatalf("settings = %+v", preview.Settings)
	}
	// Every ADR 0010 section 2 item is named, with its text.
	codes := []string{}
	for _, item := range preview.Remains {
		if item.Text == "" {
			t.Errorf("remainder %s has no text", item.Code)
		}
		codes = append(codes, item.Code)
	}
	want := []string{api.DeviceDeletionKeepsAuditHistory, api.DeviceDeletionKeepsSavedChecks, api.DeviceDeletionKeepsOtherSources, api.DeviceDeletionKeepsOtherRecords,
		api.DeviceDeletionKeepsExternalFiles, api.DeviceDeletionKeepsDiskContents, api.DeviceDeletionDeviceCanReappear}
	if strings.Join(codes, ",") != strings.Join(want, ",") || len(storage.DeviceDeletionRemainders()) != len(want) {
		t.Fatalf("remains = %v", codes)
	}
	if len(deletionList(t, h)) != 0 || *wakes != 0 {
		t.Fatal("preview changed something")
	}

	result, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != api.DeviceDeleteAccepted || result.Deletion.DeviceID != deletionDevice || result.Deletion.State != "pending" ||
		result.Deletion.HardwareAddressesKept != 1 || result.Deletion.Removed != nil || *wakes != 1 {
		t.Fatalf("result = %+v, wakes %d", result, *wakes)
	}
	// The review ID is single-use.
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewExpired {
		t.Fatal("review ID reused", err)
	}
	// A new preview reports the pending deletion and issues no review ID.
	again, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || again.Pending == nil || again.Pending.State != "pending" || again.ReviewID != "" || again.Label != "" {
		t.Fatalf("pending preview = %+v %v", again, err)
	}
	list := deletionList(t, h)
	if len(list) != 1 || list[0].State != "pending" || list[0].HardwareAddressesKept != 1 {
		t.Fatalf("status = %+v", list)
	}

	for i := 0; ; i++ {
		step, err := s.RunDeviceDeletionStep(ctx, "")
		if err != nil || i > 8 {
			t.Fatal(step, err)
		}
		if step.Done {
			break
		}
	}
	list = deletionList(t, h)
	if len(list) != 1 || list[0].State != "complete" || list[0].HardwareAddressesKept != 0 || list[0].CompletedAt == nil || list[0].Removed == nil ||
		list[0].Removed.Claims != 2 || list[0].Removed.Links != 2 {
		t.Fatalf("complete status = %+v", list)
	}
	if _, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice}); deletionCode(t, err) != localapi.DeletionNotFound {
		t.Fatal("deleted device previewed", err)
	}
}

func TestDeviceDeletionReviewExpires(t *testing.T) {
	h, _, _, wakes := deletionHandler(t)
	ctx := context.Background()
	elapsed := time.Hour
	h.deletionReviews.elapsed = func() (time.Duration, bool) { return elapsed, true }
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	elapsed += deviceDeletionReviewLifetime
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewExpired {
		t.Fatal("expired review accepted", err)
	}
	// An expired review is consumed too, and an unknown one is refused alike.
	elapsed -= time.Minute
	for _, id := range []string{preview.ReviewID, strings.Repeat("0", 64), "not-hex"} {
		if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: id}); deletionCode(t, err) != localapi.DeletionReviewExpired {
			t.Fatal("review", id, err)
		}
	}
	// An unavailable clock fails closed.
	fresh, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	h.deletionReviews.elapsed = func() (time.Duration, bool) { return 0, false }
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: fresh.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewExpired {
		t.Fatal("review accepted without a clock", err)
	}
	if len(deletionList(t, h)) != 0 || *wakes != 0 {
		t.Fatal("an expired review deleted")
	}
	// Only the most recent reviews are kept.
	h.deletionReviews.elapsed = func() (time.Duration, bool) { return elapsed, true }
	first, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxDeviceDeletionReviews; i++ {
		if _, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: first.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewExpired {
		t.Fatal("superseded review accepted", err)
	}
}

func TestDeviceDeletionReviewIsBoundToWhatThePreviewShowed(t *testing.T) {
	h, s, scopeID, wakes := deletionHandler(t)
	ctx := context.Background()
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDeviceLabel(ctx, scopeID, deletionDevice, "Office speaker"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewChanged {
		t.Fatal("changed label accepted", err)
	}
	// A saved check retired after the preview changes what remains.
	preview, err = h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || len(preview.Settings) != 1 {
		t.Fatal(preview, err)
	}
	if _, err := h.RetireResolver(ctx, api.ResolverIDParams{SelectionID: preview.Settings[0].ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewChanged {
		t.Fatal("changed settings accepted", err)
	}
	if len(deletionList(t, h)) != 0 || *wakes != 0 {
		t.Fatal("a changed review deleted")
	}
	// A review is bound to its device: two reviews of two devices each delete
	// only their own.
	first, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	if result, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: first.ReviewID}); err != nil || result.Deletion.DeviceID != deletionDevice {
		t.Fatal(result, err)
	}
}

func TestDeviceDeletionRefusesCorrectedDevices(t *testing.T) {
	h, s, scopeID, wakes := deletionHandler(t)
	ctx := context.Background()
	// Reviewed before the merge, confirmed after it.
	before, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: "device.merge-target"})
	if err != nil || before.ReviewID == "" {
		t.Fatal(before, err)
	}
	if changed, err := s.MergeDevices(ctx, scopeID, "device.merge-source", "device.merge-target"); err != nil || !changed {
		t.Fatal("merge", changed, err)
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: before.ReviewID}); deletionCode(t, err) != localapi.DeletionRefused {
		t.Fatal("corrected device deleted", err)
	}
	for _, device := range []string{"device.merge-source", "device.merge-target"} {
		preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: device})
		if device == "device.merge-source" && err != nil {
			// A merge source is no longer in the corrected view.
			if deletionCode(t, err) != localapi.DeletionNotFound {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || preview.ReviewID != "" || preview.Refusal == nil || preview.Refusal.Code != api.DeviceDeletionRefusedCorrected ||
			len(preview.Refusal.Corrections) != 1 || preview.Refusal.Corrections[0] != (api.DeviceDeletionCorrection{Kind: "merge",
			SourceDeviceID: "device.merge-source", TargetDeviceID: "device.merge-target"}) {
			t.Fatalf("%s preview = %+v %v", device, preview, err)
		}
	}
	if len(deletionList(t, h)) != 0 || *wakes != 0 {
		t.Fatal("refused deletion recorded")
	}
}

func TestDeviceDeletionAlreadyPendingReturnsTheRecord(t *testing.T) {
	h, _, _, wakes := deletionHandler(t)
	ctx := context.Background()
	var reviews []string
	for i := 0; i < 2; i++ {
		preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
		if err != nil {
			t.Fatal(err)
		}
		reviews = append(reviews, preview.ReviewID)
	}
	first, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: reviews[0]})
	if err != nil || first.Outcome != api.DeviceDeleteAccepted {
		t.Fatal(first, err)
	}
	second, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: reviews[1]})
	if err != nil || second.Outcome != api.DeviceDeleteAlreadyPending || second.Deletion != first.Deletion {
		t.Fatalf("second = %+v %v", second, err)
	}
	if len(deletionList(t, h)) != 1 || *wakes != 2 {
		t.Fatal("status", *wakes)
	}
}

func TestDeviceDeletionNotFoundAndUnavailable(t *testing.T) {
	h, _, _, _ := deletionHandler(t)
	ctx := context.Background()
	for _, id := range []string{"device.unknown", "Device.Bad", ""} {
		if _, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: id}); deletionCode(t, err) != localapi.DeletionNotFound {
			t.Fatal(id, err)
		}
	}
	// No enrolled network.
	s, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	empty := &controllerAPIHandler{store: s}
	if _, err := empty.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice}); deletionCode(t, err) != localapi.DeletionNotFound {
		t.Fatal("no enrollment", err)
	}
	if list, err := empty.DeviceDeletions(ctx); err != nil || len(list.Deletions) != 0 {
		t.Fatal(list, err)
	}
	// A store without deletion support.
	unsupported := &controllerAPIHandler{store: &fakeDeviceStore{}}
	if _, err := unsupported.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice}); deletionCode(t, err) != localapi.DeletionUnavailable {
		t.Fatal(err)
	}
	if _, err := unsupported.DeviceDeletions(ctx); deletionCode(t, err) != localapi.DeletionUnavailable {
		t.Fatal(err)
	}
}

// --- CLI ---------------------------------------------------------------------

func TestDeviceDeleteCLIPreviewsWithoutChanging(t *testing.T) {
	h, _, _, _ := deletionHandler(t)
	dir := startRestoreServer(t, h)
	ctx := context.Background()
	out, read := outputFile(t)
	if err := run(ctx, []string{"device", "delete", "--state-dir", dir, deletionDevice}, out, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	for _, want := range []string{"device deletion preview (nothing has been changed)", "device: " + deletionDevice, `label: "Kitchen speaker"`,
		"hardware addresses: " + deletionMAC, "current IP addresses: 192.0.2.53", "2 identity claims", "Saved DNS check selection.",
		"Audit history keeps", "It can come back. If Device Watch is on", "not forensic erasure", "Nothing was changed"} {
		if !strings.Contains(text, want) {
			t.Errorf("preview lacks %q:\n%s", want, text)
		}
	}
	if regexp.MustCompile(`[0-9a-f]{64}`).MatchString(text) {
		t.Errorf("preview shows the review ID:\n%s", text)
	}
	if len(deletionList(t, h)) != 0 {
		t.Fatal("preview deleted")
	}
	// Status before anything is deleted.
	statusOut, readStatus := outputFile(t)
	if err := run(ctx, []string{"device", "deletions", "--state-dir", dir}, statusOut, statusOut); err != nil || !strings.Contains(readStatus(), "No device deletions") {
		t.Fatal(readStatus(), err)
	}
}

func TestDeviceDeleteCLIShowsARefusal(t *testing.T) {
	h, s, scopeID, _ := deletionHandler(t)
	if _, err := s.MergeDevices(context.Background(), scopeID, "device.merge-source", "device.merge-target"); err != nil {
		t.Fatal(err)
	}
	dir := startRestoreServer(t, h)
	out, read := outputFile(t)
	if err := run(context.Background(), []string{"device", "delete", "--state-dir", dir, "device.merge-target"}, out, out); err != nil {
		t.Fatal(err)
	}
	text := read()
	for _, want := range []string{"cannot delete device device.merge-target", "merge of device.merge-source into device.merge-target",
		"cozysoc device-unmerge device.merge-source", "Nothing was changed"} {
		if !strings.Contains(text, want) {
			t.Errorf("refusal lacks %q:\n%s", want, text)
		}
	}
	// With --apply, a refusal is an error before any prompt.
	original := openDeviceDeleteTerminal
	t.Cleanup(func() { openDeviceDeleteTerminal = original })
	terminal := &restorePromptTerminal{line: "delete\n"}
	openDeviceDeleteTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) { return terminal, nil }
	if err := run(context.Background(), []string{"device", "delete", "--state-dir", dir, "--apply", "device.merge-target"}, out, out); err == nil ||
		!strings.Contains(err.Error(), "nothing was deleted") || terminal.reads != 0 {
		t.Fatal("refused apply", err, terminal.reads)
	}
	if len(deletionList(t, h)) != 0 {
		t.Fatal("refused device deleted")
	}
}

func TestDeviceDeleteCLIRequiresTypedConfirmation(t *testing.T) {
	h, _, _, _ := deletionHandler(t)
	dir := startRestoreServer(t, h)
	ctx := context.Background()
	out, _ := outputFile(t)
	original := openDeviceDeleteTerminal
	t.Cleanup(func() { openDeviceDeleteTerminal = original })
	for _, line := range []string{"", "yes", "DELETE", "delete it", deletionDevice} {
		terminal := &restorePromptTerminal{line: line + "\n"}
		openDeviceDeleteTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) { return terminal, nil }
		if err := run(ctx, []string{"device", "delete", "--state-dir", dir, "--apply", deletionDevice}, out, out); err == nil || !strings.Contains(err.Error(), "nothing was deleted") {
			t.Fatalf("confirmation %q accepted: %v", line, err)
		}
		shown := strings.Join(terminal.writes, "")
		if terminal.reads != 1 || !strings.Contains(shown, `label: "Kitchen speaker"`) || !strings.Contains(shown, `Type "delete" to delete this device`) ||
			!strings.Contains(shown, "It can come back") {
			t.Fatalf("terminal did not show the preview and prompt: %q", terminal.writes)
		}
	}
	if len(deletionList(t, h)) != 0 {
		t.Fatal("cancelled apply deleted")
	}

	terminal := &restorePromptTerminal{line: "delete\n"}
	openDeviceDeleteTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) { return terminal, nil }
	applyOut, readApply := outputFile(t)
	if err := run(ctx, []string{"device", "delete", "--apply", "--state-dir", dir, deletionDevice}, applyOut, applyOut); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Device deletion accepted", deletionDevice + ": pending", "keeps 1 hardware address.", "cozysoc device deletions"} {
		if !strings.Contains(readApply(), want) {
			t.Errorf("apply output lacks %q:\n%s", want, readApply())
		}
	}
	list := deletionList(t, h)
	if len(list) != 1 || list[0].State != "pending" {
		t.Fatalf("status = %+v", list)
	}
	statusOut, readStatus := outputFile(t)
	if err := run(ctx, []string{"device", "deletions", "--state-dir", dir}, statusOut, statusOut); err != nil || !strings.Contains(readStatus(), deletionDevice+": pending") {
		t.Fatal(readStatus(), err)
	}
}

func TestDeviceDeleteCLIRefusesWithoutATerminal(t *testing.T) {
	out, _ := outputFile(t)
	// No controller runs in this state directory: the refusal comes before
	// any connection attempt.
	if err := run(context.Background(), []string{"device", "delete", "--state-dir", t.TempDir(), "--apply", deletionDevice}, out, out); !errors.Is(err, errDeviceDeleteTerminal) {
		t.Fatal("apply without a terminal", err)
	}
	h, _, _, _ := deletionHandler(t)
	dir := startRestoreServer(t, h)
	if err := run(context.Background(), []string{"device", "delete", "--state-dir", dir, "--apply", deletionDevice}, out, out); !errors.Is(err, errDeviceDeleteTerminal) {
		t.Fatal("apply without a terminal", err)
	}
	if len(deletionList(t, h)) != 0 {
		t.Fatal("refused apply deleted")
	}
	for _, args := range [][]string{
		{"device"}, {"device", "remove", "x"}, {"device", "delete"}, {"device", "delete", "a", "b"}, {"device", "delete", "Device.Bad"},
		{"device", "delete", "--yes", deletionDevice}, {"device", "deletions", "extra"},
	} {
		if err := run(context.Background(), args, out, out); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestFormatDeviceDeletionRecords(t *testing.T) {
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	next := at.Add(2 * time.Minute)
	text := formatDeviceDeletions(api.DeviceDeletionList{SchemaVersion: 1, Truncated: true, Deletions: []api.DeviceDeletionRecord{
		{DeviceID: "device.a", State: "stuck", RequestedAt: at, HardwareAddressesKept: 2, ErrorClass: "work-budget", Attempts: 2, NextAttemptAt: &next},
		{DeviceID: "device.b", State: "complete", RequestedAt: at, CompletedAt: &next, Removed: &api.DeviceDeletionCounts{Observations: 3, Claims: 6, Links: 6, Findings: 1}},
	}})
	for _, want := range []string{"device.a: stuck (work-budget)", "2 failed attempts, next retry at 2026-12-04T10:02:00Z", "It is not complete",
		"keeps 2 hardware addresses", "device.b: complete at 2026-12-04T10:02:00Z; removed 3 observations, 6 identity claims, 6 links and 1 findings",
		"More deletions exist"} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}
}

// After the typed confirmation, a lost or unreadable answer leaves the outcome
// unknown; only a controller error code means nothing was deleted.
func TestDeviceDeleteCLIUnknownOutcome(t *testing.T) {
	ctx := context.Background()
	out, _ := outputFile(t)
	originalTerminal, originalCall := openDeviceDeleteTerminal, callDeviceDeletion
	t.Cleanup(func() { openDeviceDeleteTerminal, callDeviceDeletion = originalTerminal, originalCall })
	openDeviceDeleteTerminal = func(_, _ *os.File) (gatewayCheckTerminal, error) {
		return &restorePromptTerminal{line: "delete\n"}, nil
	}
	// apply confirms a deletion on a fresh controller whose answer to
	// device.delete is replaced after the real call.
	apply := func(after func(json.RawMessage, error) (json.RawMessage, error)) ([]api.DeviceDeletionRecord, error) {
		h, _, _, _ := deletionHandler(t)
		dir := startRestoreServer(t, h)
		callDeviceDeletion = func(ctx context.Context, client *localapi.Client, method string, params any) (json.RawMessage, error) {
			raw, err := client.CallDeviceDeletion(ctx, method, params)
			if method != api.MethodDeviceDelete {
				return raw, err
			}
			return after(raw, err)
		}
		err := run(ctx, []string{"device", "delete", "--state-dir", dir, "--apply", deletionDevice}, out, out)
		return deletionList(t, h), err
	}

	// A controller error code is decided before the commit.
	_, err := apply(func(json.RawMessage, error) (json.RawMessage, error) {
		return nil, &localapi.ResponseError{Code: localapi.DeletionReviewExpired, Message: "expired"}
	})
	if err == nil || !strings.Contains(err.Error(), "nothing was deleted") || errors.Is(err, errDeviceDeleteOutcomeUnknown) {
		t.Fatal("error code", err)
	}
	for name, lost := range map[string]func(json.RawMessage, error) (json.RawMessage, error){
		"connection dropped": func(json.RawMessage, error) (json.RawMessage, error) { return nil, io.ErrUnexpectedEOF },
		"timeout":            func(json.RawMessage, error) (json.RawMessage, error) { return nil, context.DeadlineExceeded },
		"unreadable result": func(json.RawMessage, error) (json.RawMessage, error) {
			return json.RawMessage(`{"schema_version":1}`), nil
		},
		"encoding failure": func(json.RawMessage, error) (json.RawMessage, error) {
			return nil, &localapi.ResponseError{Code: "internal_error", Message: "unable to encode response"}
		},
	} {
		list, err := apply(lost)
		if !errors.Is(err, errDeviceDeleteOutcomeUnknown) || !strings.Contains(err.Error(), "cozysoc device deletions") || strings.Contains(err.Error(), "nothing was deleted") {
			t.Fatal(name, err)
		}
		// Each answer was lost after the deletion committed.
		if len(list) != 1 || list[0].State != "pending" {
			t.Fatalf("%s: status = %+v", name, list)
		}
	}
}

// Every identifier and address from the controller is escaped before it
// reaches the terminal, as the label is.
func TestFormatDeviceDeletionEscapesControllerValues(t *testing.T) {
	escape := "\x1b]0;owned\a"
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	texts := []string{
		formatDeviceDeletionPreview(api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device." + escape, Label: "TV" + escape,
			HardwareAddresses: []string{"02:00:00:00:00:01", escape}, CurrentAddresses: []string{"192.0.2.1" + escape},
			Settings: []api.DeviceDeletionSetting{{Kind: "resolver-check", ID: escape, Text: "check " + escape}}}),
		formatDeviceDeletionPreview(api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device." + escape, Refusal: &api.DeviceDeletionRefusal{
			Code: api.DeviceDeletionRefusedCorrected, Message: "refused" + escape, Corrections: []api.DeviceDeletionCorrection{
				{Kind: "merge", SourceDeviceID: "device.a" + escape, TargetDeviceID: "device.b" + escape},
				{Kind: "split", SourceDeviceID: "device.a" + escape, TargetDeviceID: "device.b" + escape, ObservationID: "observation." + escape}}}}),
		formatDeviceDeletionPreview(api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: "device." + escape, Pending: &api.DeviceDeletionRecord{DeviceID: "device." + escape, State: "pending", RequestedAt: at}}),
		formatDeviceDeletions(api.DeviceDeletionList{SchemaVersion: 1, Deletions: []api.DeviceDeletionRecord{
			{DeviceID: "device." + escape, State: "stuck", RequestedAt: at, ErrorClass: escape},
			{DeviceID: "device." + escape, State: "complete", RequestedAt: at, CompletedAt: &at, Removed: &api.DeviceDeletionCounts{}},
			{DeviceID: "device." + escape, State: "complete", RequestedAt: at},
			{DeviceID: "device." + escape, State: escape, RequestedAt: at},
		}}),
	}
	for _, text := range texts {
		if strings.ContainsAny(text, "\x1b\a") || !strings.Contains(text, `\x1b]0;owned\a`) {
			t.Errorf("unescaped output:\n%q", text)
		}
	}
	if !strings.Contains(texts[0], `02:00:00:00:00:01, "\x1b]0;owned\a"`) {
		t.Errorf("addresses not escaped one by one:\n%s", texts[0])
	}
}

// An unlinked sighting that carries the device's hardware address, arriving
// after the preview, adds the warning that other devices lose it too, so the
// earlier review no longer matches.
func TestDeviceDeletionReviewChangesWhenUnlinkedSightingsAppear(t *testing.T) {
	h, s, scopeID, wakes := deletionHandler(t)
	ctx := context.Background()
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || preview.Removes.UnlinkedSightings != 0 || strings.Contains(strings.Join(preview.Removes.Text, " "), "unlinked") {
		t.Fatal(preview, err)
	}
	at := time.Now().Add(-30 * time.Second).Round(0).UTC()
	valid := at.Add(10 * time.Minute)
	confidence := 0.5
	if err := s.InsertIdentityClaim(ctx, domain.IdentityClaim{ID: "claim.ambiguous", ScopeID: scopeID, Kind: domain.ClaimMAC, Value: deletionMAC, ObservedAt: at,
		ValidUntil: &valid, Confidence: &confidence, SourceSensorID: "sensor.deletion", Retention: domain.RetentionStandard}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewChanged {
		t.Fatal("review without the unlinked warning accepted", err)
	}
	again, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || again.Removes.UnlinkedSightings != 1 || !strings.Contains(strings.Join(again.Removes.Text, " "), "1 unlinked sighting in this network") {
		t.Fatal(again, err)
	}
	if result, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: again.ReviewID}); err != nil || result.Outcome != api.DeviceDeleteAccepted || *wakes != 1 {
		t.Fatal(result, err)
	}
}
