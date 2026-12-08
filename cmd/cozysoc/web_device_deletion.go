package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// Browser device deletion (ADR 0010 §5) uses the same native methods as
// `cozysoc device delete`. The controller's review ID stays in this process;
// the browser holds only a random review ID that one confirmation consumes.
// Everything the browser shows is rebuilt here from allowlisted codes and
// counts: no controller prose or error message reaches it.

const (
	// webDeviceDeletionTimeout covers the controller's 15-second bound for a
	// deletion request and the socket round trip.
	webDeviceDeletionTimeout = 21 * time.Second
	maxWebDeletionResponse   = 256 * 1024
	maxWebDeletionLabelBytes = 160
)

type webDeviceDeletionReviewState struct {
	id, controllerReviewID, deviceID string
	expiresAt                        time.Time
}

type webDeviceDeletionPreview struct {
	DeviceID          string                     `json:"device_id"`
	State             string                     `json:"state"` // "ready", "refused" or "pending"
	ReviewID          string                     `json:"review_id,omitempty"`
	ExpiresAt         *time.Time                 `json:"expires_at,omitempty"`
	Label             string                     `json:"label,omitempty"`
	CreatedAt         *time.Time                 `json:"created_at,omitempty"`
	HardwareAddresses []string                   `json:"hardware_addresses"`
	CurrentAddresses  []string                   `json:"current_addresses"`
	Removes           *webDeviceDeletionRemoves  `json:"removes,omitempty"`
	Remains           []webDeviceDeletionText    `json:"remains"`
	Settings          []webDeviceDeletionSetting `json:"settings"`
	Refusal           *webDeviceDeletionRefusal  `json:"refusal,omitempty"`
	Pending           *webDeviceDeletionRecord   `json:"pending,omitempty"`
}

type webDeviceDeletionRemoves struct {
	Observations      int      `json:"observations"`
	Claims            int      `json:"claims"`
	CountsAtLeast     bool     `json:"counts_at_least"`
	UnlinkedSightings int      `json:"unlinked_sightings"`
	UnlinkedAtLeast   bool     `json:"unlinked_at_least"`
	Text              []string `json:"text"`
}

type webDeviceDeletionText struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

type webDeviceDeletionSetting struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Text string `json:"text"`
}

type webDeviceDeletionRefusal struct {
	Code        string                       `json:"code"`
	Message     string                       `json:"message"`
	Corrections []webDeviceDeletionCorrected `json:"corrections"`
}

type webDeviceDeletionCorrected struct {
	Kind           string `json:"kind"`
	SourceDeviceID string `json:"source_device_id"`
	TargetDeviceID string `json:"target_device_id"`
	ObservationID  string `json:"observation_id,omitempty"`
}

type webDeviceDeletionRecord struct {
	DeviceID              string                    `json:"device_id"`
	State                 string                    `json:"state"`
	RequestedAt           time.Time                 `json:"requested_at"`
	HardwareAddressesKept int                       `json:"hardware_addresses_kept"`
	ErrorClass            string                    `json:"error_class,omitempty"`
	Attempts              int                       `json:"attempts,omitempty"`
	NextAttemptAt         *time.Time                `json:"next_attempt_at,omitempty"`
	Removed               *webDeviceDeletionRemoved `json:"removed,omitempty"`
	CompletedAt           *time.Time                `json:"completed_at,omitempty"`
}

type webDeviceDeletionRemoved struct {
	Observations int `json:"observations"`
	Claims       int `json:"claims"`
	Links        int `json:"links"`
	Findings     int `json:"findings"`
}

type webDeviceDeleteResult struct {
	Outcome  string                  `json:"outcome"` // "accepted" or "already_pending"
	Deletion webDeviceDeletionRecord `json:"deletion"`
}

type webDeviceDeletionList struct {
	Deletions []webDeviceDeletionRecord `json:"deletions"`
	Truncated bool                      `json:"truncated"`
}

// webDeletionControllerReview is the form of a controller review ID; it never
// leaves this process.
var webDeletionControllerReview = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Fixed browser text for the controller's refusal codes.
var webDeviceDeletionRefusalText = map[string]string{
	api.DeviceDeletionRefusedCorrected:    "This device is part of a merge or split. Undo each correction listed here first, then preview the deletion again.",
	api.DeviceDeletionRefusedAddressLimit: "This device has more hardware addresses than a deletion can record, so it cannot be deleted.",
}

func configureWebDeviceDeletion(h *webHandler, stateDir string) {
	client := localapi.NewClient(stateDir)
	call := func(ctx context.Context, method string, params any, out any) error {
		raw, err := client.CallDeviceDeletion(ctx, method, params)
		if err != nil {
			return err
		}
		if len(raw) > maxWebDeletionResponse || json.Unmarshal(raw, out) != nil {
			return errors.New("invalid device deletion response")
		}
		return nil
	}
	h.previewDeviceDeletion = func(ctx context.Context, deviceID string) (api.DeviceDeletionPreview, error) {
		var out api.DeviceDeletionPreview
		err := call(ctx, api.MethodDeviceDeletePreview, api.DeviceDeletePreviewParams{DeviceID: deviceID}, &out)
		return out, err
	}
	h.confirmDeviceDeletion = func(ctx context.Context, reviewID string) (api.DeviceDeleteResult, error) {
		var out api.DeviceDeleteResult
		err := call(ctx, api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: reviewID}, &out)
		return out, err
	}
	h.loadDeviceDeletions = func(ctx context.Context) (api.DeviceDeletionList, error) {
		var out api.DeviceDeletionList
		err := call(ctx, api.MethodDeviceDeletions, struct{}{}, &out)
		return out, err
	}
}

var errWebDeletionProjection = errors.New("invalid device deletion projection")

func projectWebDeletionRecord(r api.DeviceDeletionRecord) (webDeviceDeletionRecord, error) {
	if !deviceIDPattern.MatchString(r.DeviceID) || r.RequestedAt.IsZero() || r.HardwareAddressesKept < 0 ||
		r.HardwareAddressesKept > storage.MaxDeviceDeletionHardwareAddresses || r.Attempts < 0 {
		return webDeviceDeletionRecord{}, errWebDeletionProjection
	}
	out := webDeviceDeletionRecord{DeviceID: r.DeviceID, State: r.State, RequestedAt: r.RequestedAt.UTC(), HardwareAddressesKept: r.HardwareAddressesKept}
	switch storage.DeviceDeletionState(r.State) {
	case storage.DeviceDeletionPending:
		if r.ErrorClass != "" || r.Removed != nil || r.CompletedAt != nil {
			return webDeviceDeletionRecord{}, errWebDeletionProjection
		}
	case storage.DeviceDeletionStuck:
		switch storage.DeviceDeletionErrorClass(r.ErrorClass) {
		case storage.DeviceDeletionCorruptEvidence, storage.DeviceDeletionWorkBudget, storage.DeviceDeletionStorageError:
		default:
			return webDeviceDeletionRecord{}, errWebDeletionProjection
		}
		if r.Removed != nil || r.CompletedAt != nil {
			return webDeviceDeletionRecord{}, errWebDeletionProjection
		}
		out.ErrorClass, out.Attempts = r.ErrorClass, r.Attempts
		if r.NextAttemptAt != nil {
			next := r.NextAttemptAt.UTC()
			out.NextAttemptAt = &next
		}
	case storage.DeviceDeletionComplete:
		if r.ErrorClass != "" || (r.Removed == nil) != (r.CompletedAt == nil) {
			return webDeviceDeletionRecord{}, errWebDeletionProjection
		}
		if r.Removed != nil {
			c := *r.Removed
			if c.Observations < 0 || c.Claims < 0 || c.Links < 0 || c.Findings < 0 {
				return webDeviceDeletionRecord{}, errWebDeletionProjection
			}
			completed := r.CompletedAt.UTC()
			out.Removed = &webDeviceDeletionRemoved{Observations: c.Observations, Claims: c.Claims, Links: c.Links, Findings: c.Findings}
			out.CompletedAt = &completed
		}
	default:
		return webDeviceDeletionRecord{}, errWebDeletionProjection
	}
	return out, nil
}

// projectWebDeletionPreview accepts only a preview the controller could have
// issued for deviceID, and rebuilds every line of text from codes and counts.
func projectWebDeletionPreview(p api.DeviceDeletionPreview, deviceID string, now time.Time) (webDeviceDeletionPreview, error) {
	invalid := errWebDeletionProjection
	if p.SchemaVersion != 1 || p.DeviceID != deviceID {
		return webDeviceDeletionPreview{}, invalid
	}
	out := webDeviceDeletionPreview{DeviceID: deviceID, HardwareAddresses: []string{}, CurrentAddresses: []string{},
		Remains: []webDeviceDeletionText{}, Settings: []webDeviceDeletionSetting{}}
	switch {
	case p.Pending != nil:
		if p.Refusal != nil || p.ReviewID != "" || p.Pending.DeviceID != deviceID {
			return webDeviceDeletionPreview{}, invalid
		}
		record, err := projectWebDeletionRecord(*p.Pending)
		if err != nil {
			return webDeviceDeletionPreview{}, err
		}
		out.State, out.Pending = "pending", &record
		return out, nil
	case p.Refusal != nil:
		message, ok := webDeviceDeletionRefusalText[p.Refusal.Code]
		if !ok || p.ReviewID != "" || len(p.Refusal.Corrections) > 64 ||
			(p.Refusal.Code == api.DeviceDeletionRefusedCorrected) != (len(p.Refusal.Corrections) != 0) {
			return webDeviceDeletionPreview{}, invalid
		}
		refusal := &webDeviceDeletionRefusal{Code: p.Refusal.Code, Message: message, Corrections: []webDeviceDeletionCorrected{}}
		for _, c := range p.Refusal.Corrections {
			if !deviceIDPattern.MatchString(c.SourceDeviceID) || !deviceIDPattern.MatchString(c.TargetDeviceID) {
				return webDeviceDeletionPreview{}, invalid
			}
			switch {
			case c.Kind == "merge" && c.ObservationID == "":
			case c.Kind == "split" && deviceIDPattern.MatchString(c.ObservationID):
			default:
				return webDeviceDeletionPreview{}, invalid
			}
			refusal.Corrections = append(refusal.Corrections, webDeviceDeletionCorrected{Kind: c.Kind, SourceDeviceID: c.SourceDeviceID,
				TargetDeviceID: c.TargetDeviceID, ObservationID: c.ObservationID})
		}
		out.State, out.Refusal = "refused", refusal
		return out, nil
	}
	if !webDeletionControllerReview.MatchString(p.ReviewID) || p.ExpiresAt == nil || !p.ExpiresAt.After(now) ||
		p.ExpiresAt.After(now.Add(deviceDeletionReviewLifetime+time.Second)) {
		return webDeviceDeletionPreview{}, invalid
	}
	if len(p.Label) > maxWebDeletionLabelBytes || !utf8.ValidString(p.Label) {
		return webDeviceDeletionPreview{}, invalid
	}
	out.State, out.Label = "ready", p.Label
	if p.CreatedAt != nil {
		created := p.CreatedAt.UTC()
		out.CreatedAt = &created
	}
	if len(p.HardwareAddresses) > storage.MaxDeviceDeletionHardwareAddresses || len(p.CurrentAddresses) > 64 {
		return webDeviceDeletionPreview{}, invalid
	}
	for _, value := range p.HardwareAddresses {
		if normalized, err := domain.NormalizeClaimValue(domain.ClaimMAC, value); err != nil || normalized != value {
			return webDeviceDeletionPreview{}, invalid
		}
		out.HardwareAddresses = append(out.HardwareAddresses, value)
	}
	for _, value := range p.CurrentAddresses {
		if addr, err := netip.ParseAddr(value); err != nil || addr.String() != value {
			return webDeviceDeletionPreview{}, invalid
		}
		out.CurrentAddresses = append(out.CurrentAddresses, value)
	}
	r := p.Removes
	if r.Observations < 0 || r.Claims < 0 || r.UnlinkedSightings < 0 {
		return webDeviceDeletionPreview{}, invalid
	}
	out.Removes = &webDeviceDeletionRemoves{Observations: r.Observations, Claims: r.Claims, CountsAtLeast: r.CountsAtLeast,
		UnlinkedSightings: r.UnlinkedSightings, UnlinkedAtLeast: r.UnlinkedAtLeast,
		Text: deviceDeletionRemovesText(storage.DeviceDeletionPreview{Observations: r.Observations, Claims: r.Claims, CountsAtLeast: r.CountsAtLeast,
			UnlinkedSightings: r.UnlinkedSightings, UnlinkedAtLeast: r.UnlinkedAtLeast})}
	// A confirmable preview names everything the deletion leaves, in order.
	expected := storage.DeviceDeletionRemainders()
	if len(p.Remains) != len(expected) {
		return webDeviceDeletionPreview{}, invalid
	}
	for i, item := range p.Remains {
		if item.Code != string(expected[i]) {
			return webDeviceDeletionPreview{}, invalid
		}
		out.Remains = append(out.Remains, webDeviceDeletionText{Code: item.Code, Text: deviceDeletionRemainderText[expected[i]]})
	}
	if len(p.Settings) > 64 {
		return webDeviceDeletionPreview{}, invalid
	}
	for _, setting := range p.Settings {
		format, ok := deviceDeletionSettingText[setting.Kind]
		if !ok || !deviceIDPattern.MatchString(setting.ID) {
			return webDeviceDeletionPreview{}, invalid
		}
		out.Settings = append(out.Settings, webDeviceDeletionSetting{Kind: setting.Kind, ID: setting.ID, Text: fmt.Sprintf(format, setting.ID)})
	}
	return out, nil
}

func (h *webHandler) handleDeviceDeletePreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct {
		DeviceID string `json:"device_id"`
	}
	if !decodeWebCheckBody(w, r, &input, "device deletion") {
		return
	}
	if !deviceIDPattern.MatchString(input.DeviceID) {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "device deletion request is invalid")
		return
	}
	unavailable := func() {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "the deletion preview is unavailable; nothing was changed")
	}
	if h.previewDeviceDeletion == nil {
		unavailable()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webDeviceDeletionTimeout)
	defer cancel()
	native, err := h.previewDeviceDeletion(ctx, input.DeviceID)
	if err != nil || ctx.Err() != nil {
		if automaticErrorCode(err) == localapi.DeletionNotFound {
			writeWebError(w, http.StatusNotFound, "not_found", "this device is not in the current device view of the enrolled network")
			return
		}
		unavailable()
		return
	}
	// The browser shows only the enrolled network's devices, so it does not
	// offer a device whose network was retired; that is the command line's.
	if native.NetworkRetiredAt != nil {
		writeWebError(w, http.StatusNotFound, "not_found", "this device is not in the current device view of the enrolled network")
		return
	}
	preview, err := projectWebDeletionPreview(native, input.DeviceID, time.Now())
	if err != nil {
		unavailable()
		return
	}
	if preview.State == "ready" {
		id, err := newWebToken()
		if err != nil {
			unavailable()
			return
		}
		expires := native.ExpiresAt.UTC()
		h.deviceDeletionReviewMu.Lock()
		// A newer preview supersedes the previous one.
		h.deviceDeletionReview = &webDeviceDeletionReviewState{id: id, controllerReviewID: native.ReviewID, deviceID: input.DeviceID, expiresAt: expires}
		h.deviceDeletionReviewMu.Unlock()
		preview.ReviewID, preview.ExpiresAt = id, &expires
	}
	writeWebJSON(w, http.StatusOK, preview)
}

func (h *webHandler) handleDeviceDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct {
		ReviewID string `json:"review_id"`
		DeviceID string `json:"device_id"`
	}
	if !decodeWebCheckBody(w, r, &input, "device deletion") {
		return
	}
	if !webGatewayReviewIDPattern.MatchString(input.ReviewID) || !deviceIDPattern.MatchString(input.DeviceID) {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "device deletion request is invalid")
		return
	}
	h.deviceDeletionReviewMu.Lock()
	pending := h.deviceDeletionReview
	if pending == nil || len(pending.id) != len(input.ReviewID) || subtle.ConstantTimeCompare([]byte(pending.id), []byte(input.ReviewID)) != 1 {
		h.deviceDeletionReviewMu.Unlock()
		writeWebError(w, http.StatusConflict, "review_expired", "the review is unknown, already used or expired; nothing was deleted. Preview the deletion again")
		return
	}
	h.deviceDeletionReview = nil // A confirmation consumes the review before any controller call.
	h.deviceDeletionReviewMu.Unlock()
	if !time.Now().Before(pending.expiresAt) || pending.deviceID != input.DeviceID {
		writeWebError(w, http.StatusConflict, "review_expired", "the review is unknown, already used or expired; nothing was deleted. Preview the deletion again")
		return
	}
	if h.confirmDeviceDeletion == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "device deletion is unavailable; nothing was deleted")
		return
	}
	unknown := func() {
		writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "whether the device was deleted is unknown; read the deletion status before trying again")
	}
	ctx, cancel := context.WithTimeout(r.Context(), webDeviceDeletionTimeout)
	defer cancel()
	native, err := h.confirmDeviceDeletion(ctx, pending.controllerReviewID)
	if err != nil {
		// The controller decides every error code before the deletion commits,
		// except internal_error. Anything that is not a controller answer, such
		// as a dropped connection or a timeout, may have come after the commit.
		var response *localapi.ResponseError
		if !errors.As(err, &response) || response.Code == "internal_error" {
			unknown()
			return
		}
		switch response.Code {
		case localapi.DeletionReviewExpired:
			writeWebError(w, http.StatusConflict, "review_expired", "the review is unknown, already used or expired; nothing was deleted. Preview the deletion again")
		case localapi.DeletionReviewChanged:
			writeWebError(w, http.StatusConflict, "review_changed", "the device or what its deletion would leave changed since the preview; nothing was deleted. Preview the deletion again")
		case localapi.DeletionRefused:
			writeWebError(w, http.StatusConflict, "refused", "the controller refused this deletion; nothing was deleted. Preview the deletion again to see why")
		case localapi.DeletionNotFound:
			writeWebError(w, http.StatusNotFound, "not_found", "this device is not in the current device view of the enrolled network; nothing was deleted")
		default:
			writeWebError(w, http.StatusServiceUnavailable, "unavailable", "device deletion is unavailable; nothing was deleted")
		}
		return
	}
	if ctx.Err() != nil || native.SchemaVersion != 1 || native.Deletion.DeviceID != pending.deviceID ||
		(native.Outcome != api.DeviceDeleteAccepted && native.Outcome != api.DeviceDeleteAlreadyPending) {
		unknown()
		return
	}
	record, err := projectWebDeletionRecord(native.Deletion)
	if err != nil {
		unknown()
		return
	}
	writeWebJSON(w, http.StatusOK, webDeviceDeleteResult{Outcome: native.Outcome, Deletion: record})
}

func (h *webHandler) handleDeviceDeletions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if !validateParameterlessWebRead(w, r, "device deletion status") {
		return
	}
	if r.URL.ForceQuery || r.ContentLength < 0 {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "device deletion status takes no query or body")
		return
	}
	unavailable := func() {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "device deletion status is unavailable")
	}
	if h.loadDeviceDeletions == nil {
		unavailable()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webDeviceDeletionTimeout)
	defer cancel()
	native, err := h.loadDeviceDeletions(ctx)
	if err != nil || ctx.Err() != nil || native.SchemaVersion != 1 || len(native.Deletions) > storage.MaxListedDeviceDeletions {
		unavailable()
		return
	}
	out := webDeviceDeletionList{Deletions: make([]webDeviceDeletionRecord, 0, len(native.Deletions)), Truncated: native.Truncated}
	for _, record := range native.Deletions {
		projected, err := projectWebDeletionRecord(record)
		if err != nil {
			unavailable()
			return
		}
		out.Deletions = append(out.Deletions, projected)
	}
	writeWebJSON(w, http.StatusOK, out)
}
