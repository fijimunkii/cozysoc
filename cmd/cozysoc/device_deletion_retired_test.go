package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// retireAndReenroll retires the fixture network and enrolls a new one on
// another interface, as a person changing networks does.
func retireAndReenroll(t *testing.T, s *storage.Store, scopeID string) string {
	t.Helper()
	ctx := context.Background()
	if retired, err := s.RetireDeviceWatchScope(ctx, scopeID); err != nil || !retired {
		t.Fatal("retire", retired, err)
	}
	meta, err := devicewatch.EncodeScopeMetadata(devicewatch.ScopeBinding{InterfaceName: "fixture1", InterfaceIndex: 8, Prefixes: []string{"198.51.100.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	scope, created, err := s.EnrollDeviceWatchScope(ctx, meta)
	if err != nil || !created || scope.ID == scopeID {
		t.Fatal("re-enroll", scope, created, err)
	}
	return scope.ID
}

func TestDeviceInRetiredNetworkIsListedPreviewedAndDeleted(t *testing.T) {
	h, s, scopeID, wakes := deletionHandler(t)
	ctx := context.Background()

	// Before retirement nothing is listed.
	list, err := h.RetiredNetworks(ctx)
	if err != nil || list.SchemaVersion != 1 || len(list.Networks) != 0 || list.Truncated {
		t.Fatal("before retirement", list, err)
	}
	newScope := retireAndReenroll(t, s, scopeID)

	list, err = h.RetiredNetworks(ctx)
	if err != nil || len(list.Networks) != 1 || list.Truncated {
		t.Fatal("retired list", list, err)
	}
	network := list.Networks[0]
	if network.ScopeID != scopeID || network.ScopeID == newScope || network.Interface.InterfaceName != "fixture0" || network.RetiredAt.IsZero() {
		t.Fatalf("network = %+v", network)
	}
	page, err := h.RetiredDevices(ctx, api.RetiredDevicesParams{ScopeID: scopeID})
	if err != nil || page.ScopeID != scopeID || page.NextID != "" {
		t.Fatal("devices", page, err)
	}
	labels := map[string]string{}
	for _, d := range page.Devices {
		labels[d.ID] = d.UserLabel
	}
	if label, ok := labels[deletionDevice]; !ok || label != "Kitchen speaker" || len(labels) != 3 {
		t.Fatalf("devices = %+v", page.Devices)
	}
	// Paging continues after a device ID.
	if next, err := h.RetiredDevices(ctx, api.RetiredDevicesParams{ScopeID: scopeID, AfterID: page.Devices[0].ID}); err != nil || len(next.Devices) != 2 {
		t.Fatal("next page", next, err)
	}
	// Only a retired network's devices are listed this way.
	for _, bad := range []api.RetiredDevicesParams{{ScopeID: newScope}, {ScopeID: "scope.unknown"}} {
		if _, err := h.RetiredDevices(ctx, bad); deletionCode(t, err) != "not_found" {
			t.Fatal(bad, err)
		}
	}
	for _, bad := range []api.RetiredDevicesParams{{ScopeID: "Bad Scope"}, {ScopeID: scopeID, AfterID: "Bad ID"}} {
		if _, err := h.RetiredDevices(ctx, bad); !errors.Is(err, localapi.ErrInvalidMutation) {
			t.Fatal(bad, err)
		}
	}
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	if preview.NetworkRetiredAt == nil || !preview.NetworkRetiredAt.Equal(network.RetiredAt) || preview.ReviewID == "" || preview.Label != "Kitchen speaker" ||
		strings.Join(preview.HardwareAddresses, ",") != deletionMAC || preview.Refusal != nil {
		t.Fatalf("preview = %+v", preview)
	}
	// The saved DNS check that targets the device's address is still named:
	// it keeps the address after the network is retired.
	if len(preview.Settings) != 1 || preview.Settings[0].Kind != storage.DeviceDeletionSettingResolver {
		t.Fatalf("settings = %+v", preview.Settings)
	}
	result, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID})
	if err != nil || result.Outcome != api.DeviceDeleteAccepted || *wakes != 1 {
		t.Fatal(result, err)
	}
	again, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || again.Pending == nil || again.ReviewID != "" || again.NetworkRetiredAt == nil {
		t.Fatalf("pending preview = %+v %v", again, err)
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
	if _, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice}); deletionCode(t, err) != localapi.DeletionNotFound {
		t.Fatal("deleted device previewed", err)
	}
	page, err = h.RetiredDevices(ctx, api.RetiredDevicesParams{ScopeID: scopeID})
	if err != nil || len(page.Devices) != 2 {
		t.Fatal("after deletion", page, err)
	}
}

func TestRetiredNetworkDeletionWithoutAnyEnrollment(t *testing.T) {
	h, s, scopeID, _ := deletionHandler(t)
	ctx := context.Background()
	if retired, err := s.RetireDeviceWatchScope(ctx, scopeID); err != nil || !retired {
		t.Fatal(retired, err)
	}
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || preview.NetworkRetiredAt == nil || preview.ReviewID == "" {
		t.Fatalf("preview = %+v %v", preview, err)
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); err != nil {
		t.Fatal(err)
	}
	// With no network enrolled, an unknown correction is not found.
	if _, err := h.UnmergeDevices(ctx, api.DeviceUnmergeParams{SourceDeviceID: "device.unknown"}); !errors.Is(err, localapi.ErrMutationTargetNotFound) {
		t.Fatal(err)
	}
	if _, err := h.UnsplitDeviceObservation(ctx, api.DeviceUnsplitParams{ObservationID: "observation.unknown"}); !errors.Is(err, localapi.ErrMutationTargetNotFound) {
		t.Fatal(err)
	}
}

// A review issued while the network was enrolled stays bound to it: the
// network being retired before the delete changes what the person reviewed.
func TestDeviceDeletionReviewChangesWhenTheNetworkIsRetired(t *testing.T) {
	h, s, scopeID, wakes := deletionHandler(t)
	ctx := context.Background()
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil || preview.NetworkRetiredAt != nil {
		t.Fatal(preview, err)
	}
	retireAndReenroll(t, s, scopeID)
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); deletionCode(t, err) != localapi.DeletionReviewChanged {
		t.Fatal("stale review accepted", err)
	}
	if len(deletionList(t, h)) != 0 || *wakes != 0 {
		t.Fatal("stale review deleted")
	}
}

// A merge in a retired network blocks deletion until it is undone, and the
// undo command finds it there while another network is enrolled. Splits use
// the same lookup (storage tests cover finding one in a retired network).
func TestRetiredNetworkCorrectionsCanBeUndoneThenTheDeviceDeleted(t *testing.T) {
	h, s, scopeID, _ := deletionHandler(t)
	ctx := context.Background()
	if _, err := s.MergeDevices(ctx, scopeID, "device.merge-source", "device.merge-target"); err != nil {
		t.Fatal(err)
	}
	retireAndReenroll(t, s, scopeID)
	// Device Watch is off: undo follows the enrollment, as deletion does.
	h.deviceWatch = &fakeDeviceWatchAPIControl{}

	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: "device.merge-target"})
	if err != nil || preview.Refusal == nil || preview.Refusal.Code != api.DeviceDeletionRefusedCorrected || preview.ReviewID != "" ||
		len(preview.Refusal.Corrections) != 1 || preview.NetworkRetiredAt == nil {
		t.Fatalf("preview = %+v %v", preview, err)
	}
	dir := startRestoreServer(t, h)
	out, read := outputFile(t)
	if err := run(ctx, []string{"device", "delete", "--state-dir", dir, "device.merge-target"}, out, out); err != nil {
		t.Fatal(err)
	}
	if text := read(); !strings.Contains(text, "cozysoc device-unmerge device.merge-source") || !strings.Contains(text, "Nothing was changed") {
		t.Fatalf("refusal:\n%s", text)
	}

	// The enrolled network has no such merge, so the retired one is undone.
	if result, err := h.UnmergeDevices(ctx, api.DeviceUnmergeParams{SourceDeviceID: "device.merge-source"}); err != nil || !result.Changed {
		t.Fatal("unmerge", result, err)
	}
	if result, err := h.UnmergeDevices(ctx, api.DeviceUnmergeParams{SourceDeviceID: "device.merge-source"}); err != nil || result.Changed {
		t.Fatal("repeat unmerge", result, err)
	}
	// An observation no network has split changes nothing in the enrolled one.
	if result, err := h.UnsplitDeviceObservation(ctx, api.DeviceUnsplitParams{ObservationID: "observation.unknown"}); err != nil || result.Changed {
		t.Fatal("unsplit", result, err)
	}
	for _, device := range []string{"device.merge-target", deletionDevice} {
		preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: device})
		if err != nil || preview.Refusal != nil || preview.ReviewID == "" {
			t.Fatalf("%s preview = %+v %v", device, preview, err)
		}
		if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); err != nil {
			t.Fatal(device, err)
		}
	}
}

// Undo acts on the enrolled network while Device Watch is off.
func TestUndoInTheEnrolledNetworkWhileDeviceWatchIsOff(t *testing.T) {
	h, s, scopeID, _ := deletionHandler(t)
	ctx := context.Background()
	if _, err := s.MergeDevices(ctx, scopeID, "device.merge-source", "device.merge-target"); err != nil {
		t.Fatal(err)
	}
	h.deviceWatch = &fakeDeviceWatchAPIControl{}
	if result, err := h.UnmergeDevices(ctx, api.DeviceUnmergeParams{SourceDeviceID: "device.merge-source"}); err != nil || !result.Changed {
		t.Fatal(result, err)
	}
}

func TestRetiredNetworksCLIAndDeletePreviewNameTheNetwork(t *testing.T) {
	h, s, scopeID, _ := deletionHandler(t)
	retireAndReenroll(t, s, scopeID)
	dir := startRestoreServer(t, h)
	ctx := context.Background()
	out, read := outputFile(t)
	if err := run(ctx, []string{"retired-networks", "--state-dir", dir}, out, out); err != nil {
		t.Fatal(err)
	}
	if text := read(); !strings.Contains(text, scopeID) || strings.Contains(text, deletionDevice) {
		t.Fatalf("retired-networks:\n%s", text)
	}
	devicesOut, readDevices := outputFile(t)
	if err := run(ctx, []string{"retired-networks", "--state-dir", dir, "--network", scopeID}, devicesOut, devicesOut); err != nil {
		t.Fatal(err)
	}
	if text := readDevices(); !strings.Contains(text, deletionDevice) || !strings.Contains(text, "Kitchen speaker") {
		t.Fatalf("retired-networks --network:\n%s", text)
	}
	if err := run(ctx, []string{"retired-networks", "--state-dir", dir, "--after", deletionDevice}, out, out); err == nil {
		t.Fatal("--after without --network accepted")
	}
	previewOut, readPreview := outputFile(t)
	if err := run(ctx, []string{"device", "delete", "--state-dir", dir, deletionDevice}, previewOut, previewOut); err != nil {
		t.Fatal(err)
	}
	if text := readPreview(); !strings.Contains(text, "network: retired ") || !strings.Contains(text, "Nothing was changed") {
		t.Fatalf("preview:\n%s", text)
	}
	// A pending deletion's preview names the retired network too.
	preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: deletionDevice})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); err != nil {
		t.Fatal(err)
	}
	pendingOut, readPending := outputFile(t)
	if err := run(ctx, []string{"device", "delete", "--state-dir", dir, deletionDevice}, pendingOut, pendingOut); err != nil {
		t.Fatal(err)
	}
	if text := readPending(); !strings.Contains(text, "already has a deletion in progress") || !strings.Contains(text, "network: retired ") {
		t.Fatalf("pending:\n%s", text)
	}
}
