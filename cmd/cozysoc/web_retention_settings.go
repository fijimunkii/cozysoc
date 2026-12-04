package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// The browser reads and changes the standard retention duration (ADR 0011
// section 5) through the same native methods as `cozysoc storage retention`.
// The controller's review ID stays in this process; the browser holds only a
// random review ID that one confirmation consumes. A new preview withdraws the
// pending one.

// webRetentionTimeout covers the controller's own bound on an apply, which
// waits for evidence writes in flight before it commits.
const webRetentionTimeout = 20 * time.Second

var webRetentionNativeReviewID = regexp.MustCompile(`^[0-9a-f]{64}$`)

type webRetentionReviewState struct {
	id, nativeID string
	targetDays   int
	expiresAt    time.Time
}

// webRetentionSettings carries no controller prose. The browser renders the
// explanation from these fields.
type webRetentionSettings struct {
	StandardSeconds int64                     `json:"standard_seconds"`
	Saved           bool                      `json:"saved"`
	DefaultDays     int                       `json:"default_days"`
	PresetDays      []int                     `json:"preset_days"`
	PreviousSeconds int64                     `json:"previous_seconds,omitempty"`
	ChangedAt       *time.Time                `json:"changed_at,omitempty"`
	Fixed           []api.StorageRetention    `json:"fixed"`
	Apply           api.StorageRetentionApply `json:"apply"`
}

type webRetentionPreview struct {
	ReviewID         string                    `json:"review_id,omitempty"`
	ExpiresAt        *time.Time                `json:"expires_at,omitempty"`
	AsOf             time.Time                 `json:"as_of"`
	CurrentSeconds   int64                     `json:"current_seconds"`
	TargetDays       int                       `json:"target_days"`
	Direction        string                    `json:"direction"`
	ReplacesApplying bool                      `json:"replaces_applying"`
	Expiring         *api.RetentionExpiring    `json:"expiring,omitempty"`
	Database         *api.RetentionDatabaseUse `json:"database,omitempty"`
}

type webRetentionApplyResult struct {
	Outcome         string               `json:"outcome"`
	PreviousSeconds int64                `json:"previous_seconds"`
	StandardSeconds int64                `json:"standard_seconds"`
	Shortened       bool                 `json:"shortened"`
	Replaced        bool                 `json:"replaced"`
	Clamping        bool                 `json:"clamping"`
	Settings        webRetentionSettings `json:"settings"`
}

var errWebRetention = errors.New("invalid retention settings")

func configureWebRetentionSettings(h *webHandler, stateDir string) {
	client := localapi.NewClient(stateDir)
	call := func(ctx context.Context, method string, params, target any) error {
		raw, err := client.CallRetentionSettings(ctx, method, params)
		if err != nil {
			return err
		}
		if len(raw) > 16*1024 || json.Unmarshal(raw, target) != nil {
			return errWebRetention
		}
		return nil
	}
	h.loadRetentionSettings = func(ctx context.Context) (api.RetentionSettingsView, error) {
		var view api.RetentionSettingsView
		return view, call(ctx, api.MethodStorageRetention, struct{}{}, &view)
	}
	h.previewRetention = func(ctx context.Context, days int) (api.RetentionPreview, error) {
		var preview api.RetentionPreview
		return preview, call(ctx, api.MethodStorageRetentionPreview, api.StorageRetentionPreviewParams{StandardDays: days}, &preview)
	}
	h.applyRetention = func(ctx context.Context, reviewID string) (api.RetentionApplyResult, error) {
		var result api.RetentionApplyResult
		return result, call(ctx, api.MethodStorageRetentionApply, api.StorageRetentionApplyParams{ReviewID: reviewID}, &result)
	}
}

const maxRetentionSeconds = 3650 * 86400

// projectWebRetentionSettings accepts only settings the controller could have
// sent: a positive standard duration, increasing presets in whole days, and
// exactly the three fixed classes.
func projectWebRetentionSettings(v api.RetentionSettingsView) (webRetentionSettings, error) {
	if v.SchemaVersion != 1 || v.StandardSeconds <= 0 || v.StandardSeconds > maxRetentionSeconds || v.PreviousSeconds < 0 || v.PreviousSeconds > maxRetentionSeconds ||
		len(v.PresetDays) == 0 || len(v.PresetDays) > 16 || !slices.Contains(v.PresetDays, v.DefaultDays) || len(v.Fixed) != 3 {
		return webRetentionSettings{}, errWebRetention
	}
	for i, days := range v.PresetDays {
		if days < 1 || days > 3650 || (i > 0 && days <= v.PresetDays[i-1]) {
			return webRetentionSettings{}, errWebRetention
		}
	}
	for i, class := range []string{"ephemeral", "short", "audit"} {
		if v.Fixed[i].Class != class || v.Fixed[i].DurationSeconds <= 0 || v.Fixed[i].DurationSeconds > maxRetentionSeconds {
			return webRetentionSettings{}, errWebRetention
		}
	}
	out := webRetentionSettings{StandardSeconds: v.StandardSeconds, Saved: v.Saved, DefaultDays: v.DefaultDays, PresetDays: slices.Clone(v.PresetDays),
		PreviousSeconds: v.PreviousSeconds, Fixed: slices.Clone(v.Fixed), Apply: webStorageRetentionApply(v.Apply)}
	if v.ChangedAt != nil {
		at := v.ChangedAt.UTC()
		out.ChangedAt = &at
	}
	return out, nil
}

// projectWebRetentionPreview accepts only a preview of the requested days
// whose direction, counts and review match each other.
func projectWebRetentionPreview(p api.RetentionPreview, days int, now time.Time) (webRetentionPreview, error) {
	target := int64(days) * 86400
	if p.SchemaVersion != 1 || p.TargetDays != days || p.CurrentSeconds <= 0 || p.CurrentSeconds > maxRetentionSeconds {
		return webRetentionPreview{}, errWebRetention
	}
	out := webRetentionPreview{AsOf: p.AsOf.UTC(), CurrentSeconds: p.CurrentSeconds, TargetDays: days, Direction: p.Direction, ReplacesApplying: p.ReplacesApplying}
	switch p.Direction {
	case api.RetentionSame:
		if p.CurrentSeconds != target || p.ReviewID != "" || p.Expiring != nil || p.Database != nil {
			return webRetentionPreview{}, errWebRetention
		}
		return out, nil
	case api.RetentionShorter:
		e := p.Expiring
		if p.CurrentSeconds <= target || e == nil || p.Database != nil || min(e.Observations, e.IdentityClaims, e.Findings, e.AuditEvents,
			e.AutomaticCheckCycles, e.BatchObservations, e.BatchClaims) < 0 {
			return webRetentionPreview{}, errWebRetention
		}
		expiring := *e
		out.Expiring = &expiring
	case api.RetentionLonger:
		d := p.Database
		if p.CurrentSeconds >= target || d == nil || p.Expiring != nil || d.MaxBytes <= 0 || d.UsedBytes < 0 || d.UsedBytes > d.MaxBytes {
			return webRetentionPreview{}, errWebRetention
		}
		switch d.QuotaState {
		case "current", "pressure", "at-quota":
		default:
			return webRetentionPreview{}, errWebRetention
		}
		database := *d
		out.Database = &database
	default:
		return webRetentionPreview{}, errWebRetention
	}
	if !webRetentionNativeReviewID.MatchString(p.ReviewID) || p.ExpiresAt == nil || !p.ExpiresAt.After(now) ||
		p.ExpiresAt.After(now.Add(retentionReviewLifetime+time.Second)) {
		return webRetentionPreview{}, errWebRetention
	}
	return out, nil
}

func projectWebRetentionApplyResult(r api.RetentionApplyResult, days int) (webRetentionApplyResult, error) {
	if r.SchemaVersion != 1 || r.StandardSeconds != int64(days)*86400 || r.PreviousSeconds <= 0 || r.PreviousSeconds > maxRetentionSeconds ||
		(r.Outcome != api.RetentionApplyChanged && r.Outcome != api.RetentionApplyUnchanged) {
		return webRetentionApplyResult{}, errWebRetention
	}
	out := webRetentionApplyResult{Outcome: r.Outcome, PreviousSeconds: r.PreviousSeconds, StandardSeconds: r.StandardSeconds,
		Shortened: r.Shortened, Replaced: r.Replaced, Clamping: r.Clamping}
	settings, err := projectWebRetentionSettings(r.Settings)
	if err != nil || settings.StandardSeconds != r.StandardSeconds {
		return webRetentionApplyResult{}, errWebRetention
	}
	out.Settings = settings
	return out, nil
}

func retentionErrorCode(err error) string {
	var response *localapi.ResponseError
	if errors.As(err, &response) {
		return response.Code
	}
	return ""
}

func (h *webHandler) handleRetentionSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if !validateParameterlessWebRead(w, r, "retention settings") {
		return
	}
	if h.loadRetentionSettings == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "retention settings are unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRetentionTimeout)
	defer cancel()
	native, err := h.loadRetentionSettings(ctx)
	if err != nil || ctx.Err() != nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "retention settings are unavailable")
		return
	}
	out, err := projectWebRetentionSettings(native)
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "retention settings are unavailable")
		return
	}
	writeWebJSON(w, http.StatusOK, out)
}

func (h *webHandler) handleRetentionPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct {
		StandardDays *int `json:"standard_days"`
	}
	if !decodeWebCheckBody(w, r, &input, "retention") {
		return
	}
	if input.StandardDays == nil || *input.StandardDays < 1 || *input.StandardDays > 3650 {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "retention request is invalid")
		return
	}
	days := *input.StandardDays
	// Any new preview withdraws the pending review, whatever it shows.
	h.retentionReviewMu.Lock()
	h.retentionReview = nil
	h.retentionReviewMu.Unlock()
	if h.previewRetention == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "the retention preview is unavailable; nothing was changed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRetentionTimeout)
	defer cancel()
	native, err := h.previewRetention(ctx, days)
	if err != nil || ctx.Err() != nil {
		switch retentionErrorCode(err) {
		case localapi.RetentionInvalidDuration:
			writeWebError(w, http.StatusBadRequest, "invalid_duration", "choose one of the standard retention presets; nothing was changed")
		case localapi.RetentionReviewChanged:
			writeWebError(w, http.StatusConflict, "review_changed", "the retention setting changed during the preview; preview again")
		default:
			writeWebError(w, http.StatusServiceUnavailable, "unavailable", "the retention preview is unavailable; nothing was changed")
		}
		return
	}
	now := time.Now()
	preview, err := projectWebRetentionPreview(native, days, now)
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "the retention preview is unavailable; nothing was changed")
		return
	}
	if preview.Direction == api.RetentionSame {
		writeWebJSON(w, http.StatusOK, preview)
		return
	}
	id, err := newWebToken()
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "the retention preview is unavailable; nothing was changed")
		return
	}
	expires := native.ExpiresAt.UTC()
	h.retentionReviewMu.Lock()
	h.retentionReview = &webRetentionReviewState{id: id, nativeID: native.ReviewID, targetDays: days, expiresAt: expires}
	h.retentionReviewMu.Unlock()
	preview.ReviewID, preview.ExpiresAt = id, &expires
	writeWebJSON(w, http.StatusOK, preview)
}

func (h *webHandler) handleRetentionApply(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct {
		ReviewID string `json:"review_id"`
	}
	if !decodeWebCheckBody(w, r, &input, "retention") {
		return
	}
	if !webGatewayReviewIDPattern.MatchString(input.ReviewID) {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "retention confirmation is invalid")
		return
	}
	h.retentionReviewMu.Lock()
	pending := h.retentionReview
	if pending == nil || len(pending.id) != len(input.ReviewID) || subtle.ConstantTimeCompare([]byte(pending.id), []byte(input.ReviewID)) != 1 || !time.Now().Before(pending.expiresAt) {
		h.retentionReviewMu.Unlock()
		writeWebError(w, http.StatusConflict, "review_expired", "the review is unavailable or expired; nothing was changed. Preview the change again")
		return
	}
	h.retentionReview = nil // A confirmation consumes the review before any controller call.
	h.retentionReviewMu.Unlock()
	if h.applyRetention == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "retention settings are unavailable; nothing was changed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRetentionTimeout)
	defer cancel()
	native, err := h.applyRetention(ctx, pending.nativeID)
	if err != nil || ctx.Err() != nil {
		// The controller decides each of these codes before the change
		// commits. Anything else may have come after it.
		switch retentionErrorCode(err) {
		case localapi.RetentionReviewExpired:
			writeWebError(w, http.StatusConflict, "review_expired", "the review expired or was already used; nothing was changed. Preview the change again")
		case localapi.RetentionReviewChanged:
			writeWebError(w, http.StatusConflict, "review_changed", "the retention setting or a change being applied changed since the preview; nothing was changed. Preview the change again")
		case localapi.RetentionInvalidDuration:
			writeWebError(w, http.StatusBadRequest, "invalid_duration", "choose one of the standard retention presets; nothing was changed")
		case localapi.RetentionUnavailable:
			writeWebError(w, http.StatusServiceUnavailable, "unavailable", "retention settings are unavailable; nothing was changed")
		default:
			writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the retention setting to see whether it changed")
		}
		return
	}
	out, err := projectWebRetentionApplyResult(native, pending.targetDays)
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the retention setting to see whether it changed")
		return
	}
	writeWebJSON(w, http.StatusOK, out)
}
