package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// Retention settings (ADR 0011 section 5): a preview issues a single-use review
// ID bound to the setting in force, whether a change is being applied, and the
// target; an apply consumes it, re-reads the setting and applies the change.
// A shortening is then finished in bounded steps by the retention apply
// worker, which storage wakes.

const (
	retentionReviewLifetime = 2 * time.Minute
	maxRetentionReviews     = 8
)

var (
	errRetentionUnavailable = localapi.PublicError{Code: localapi.RetentionUnavailable, Message: "retention settings are unavailable; nothing was changed"}
	errRetentionReview      = localapi.PublicError{Code: localapi.RetentionReviewExpired, Message: "the retention review is unknown, already used or expired; preview the change again"}
	errRetentionChanged     = localapi.PublicError{Code: localapi.RetentionReviewChanged, Message: "the retention setting, or a change being applied, changed since the preview; preview the change again"}
	errRetentionDuration    = localapi.PublicError{Code: localapi.RetentionInvalidDuration, Message: "the standard retention must be one of " + retentionPresetList() + " days"}
)

// retentionSettingsStore is the storage the retention methods use.
type retentionSettingsStore interface {
	RetentionSettings(context.Context) (storage.RetentionSettings, error)
	RetentionApplyHealth(context.Context) (storage.RetentionApplyHealth, error)
	PreviewRetentionChange(context.Context, domain.RetentionClass, time.Duration) (storage.RetentionPreview, error)
	ApplyRetentionChange(context.Context, domain.RetentionClass, time.Duration) (storage.RetentionChange, error)
	RetentionDurations() map[domain.RetentionClass]time.Duration
	Health(context.Context) (storage.Health, error)
}

var _ localapi.RetentionSettingsHandler = (*controllerAPIHandler)(nil)

func retentionPresetList() string {
	days := retentionPresetDays()
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = fmt.Sprint(d)
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
}

func retentionPresetDays() []int {
	presets := storage.RetentionStandardPresets()
	days := make([]int, len(presets))
	for i, preset := range presets {
		days[i] = int(preset / (24 * time.Hour))
	}
	return days
}

func retentionPreset(days int) (time.Duration, bool) {
	for _, preset := range storage.RetentionStandardPresets() {
		if preset == time.Duration(days)*24*time.Hour {
			return preset, true
		}
	}
	return 0, false
}

type retentionReview struct {
	id      [32]byte
	expires time.Duration
	target  time.Duration
	digest  [32]byte
}

// retentionReviews holds issued review IDs in controller memory only. A restart
// forgets them. Its zero value is ready to use. Expiry follows the host's
// elapsed clock, which keeps counting while the Mac sleeps.
type retentionReviews struct {
	mu      sync.Mutex
	pending []retentionReview
	// Tests replace these.
	random  func([]byte) error
	elapsed func() (time.Duration, bool)
}

func (r *retentionReviews) clock() (time.Duration, bool) {
	if r.elapsed != nil {
		return r.elapsed()
	}
	return core.HostElapsed()
}

// issue records a review and returns its ID and wall-clock expiry. The oldest
// review is dropped past the bound.
func (r *retentionReviews) issue(target time.Duration, digest [32]byte) (string, time.Time, error) {
	var id [32]byte
	random := r.random
	if random == nil {
		random = func(b []byte) error { _, err := rand.Read(b); return err }
	}
	if err := random(id[:]); err != nil {
		return "", time.Time{}, err
	}
	now, ok := r.clock()
	if !ok {
		return "", time.Time{}, errors.New("the controller clock is unavailable")
	}
	r.mu.Lock()
	r.pending = append(r.pending, retentionReview{id: id, expires: now + retentionReviewLifetime, target: target, digest: digest})
	if len(r.pending) > maxRetentionReviews {
		r.pending = r.pending[len(r.pending)-maxRetentionReviews:]
	}
	r.mu.Unlock()
	return hex.EncodeToString(id[:]), time.Now().Add(retentionReviewLifetime).UTC(), nil
}

// consume removes the review whatever happens next, so an ID is used at most
// once. It reports false for an unknown or expired ID.
func (r *retentionReviews) consume(id string) (retentionReview, bool) {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 32 {
		return retentionReview{}, false
	}
	now, ok := r.clock()
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, review := range r.pending {
		if subtle.ConstantTimeCompare(review.id[:], decoded) == 1 {
			r.pending = append(r.pending[:i], r.pending[i+1:]...)
			return review, ok && now < review.expires
		}
	}
	return retentionReview{}, false
}

// retentionDigest digests what a person reviews: the standard duration in
// force, whether it was saved and when it last changed, the apply state
// (whether a change is still being applied, which the preview says a new change
// replaces, and whether it is stuck), and the target. A stuck apply that a
// retry moves on, or one that finishes, therefore needs a new preview.
// Expiring counts, which move with time, are left out.
func retentionDigest(s storage.RetentionSettings, target time.Duration) [32]byte {
	var changed int64
	if !s.ChangedAt.IsZero() {
		changed = s.ChangedAt.UnixNano()
	}
	encoded, _ := json.Marshal(struct {
		Standard  int64
		Saved     bool
		ChangedAt int64
		Applying  bool
		Stuck     bool
		Target    int64
	}{int64(s.Standard), s.Saved, changed, s.Applying, s.Stuck, int64(target)})
	return sha256.Sum256(encoded)
}

func (h *controllerAPIHandler) retentionStore() (retentionSettingsStore, error) {
	if h.retentionSettings == nil {
		return nil, errRetentionUnavailable
	}
	return h.retentionSettings, nil
}

// projectRetentionSettings builds the view of a settings read. The apply state
// comes from a separate read; if that fails it is marked unavailable.
func projectRetentionSettings(ctx context.Context, store retentionSettingsStore, s storage.RetentionSettings) (api.RetentionSettingsView, error) {
	durations := store.RetentionDurations()
	view := api.RetentionSettingsView{SchemaVersion: 1, StandardSeconds: int64(s.Standard / time.Second), Saved: s.Saved,
		DefaultDays: int(storage.DefaultStandardRetention / (24 * time.Hour)), PresetDays: retentionPresetDays(), Fixed: make([]api.StorageRetention, 0, 3),
		Apply: api.StorageRetentionApply{Unavailable: true}}
	if s.Previous > 0 {
		view.PreviousSeconds = int64(s.Previous / time.Second)
	}
	if !s.ChangedAt.IsZero() {
		at := s.ChangedAt.UTC()
		view.ChangedAt = &at
	}
	for _, class := range []domain.RetentionClass{domain.RetentionEphemeral, domain.RetentionShort, domain.RetentionAudit} {
		duration := durations[class]
		if duration <= 0 {
			return api.RetentionSettingsView{}, fmt.Errorf("storage retention policy is incomplete")
		}
		view.Fixed = append(view.Fixed, api.StorageRetention{Class: string(class), DurationSeconds: int64(duration / time.Second)})
	}
	if s.Standard <= 0 {
		return api.RetentionSettingsView{}, fmt.Errorf("storage retention policy is incomplete")
	}
	if health, err := store.RetentionApplyHealth(ctx); err == nil {
		view.Apply = projectRetentionApplyHealth(health)
	}
	return view, nil
}

func (h *controllerAPIHandler) StorageRetention(ctx context.Context) (api.RetentionSettingsView, error) {
	store, err := h.retentionStore()
	if err != nil {
		return api.RetentionSettingsView{}, err
	}
	settings, err := store.RetentionSettings(ctx)
	if err != nil {
		return api.RetentionSettingsView{}, err
	}
	return projectRetentionSettings(ctx, store, settings)
}

func (h *controllerAPIHandler) StorageRetentionPreview(ctx context.Context, p api.StorageRetentionPreviewParams) (api.RetentionPreview, error) {
	target, ok := retentionPreset(p.StandardDays)
	if !ok {
		return api.RetentionPreview{}, errRetentionDuration
	}
	store, err := h.retentionStore()
	if err != nil {
		return api.RetentionPreview{}, err
	}
	settings, err := store.RetentionSettings(ctx)
	if err != nil {
		return api.RetentionPreview{}, err
	}
	preview, err := store.PreviewRetentionChange(ctx, domain.RetentionStandard, target)
	if errors.Is(err, storage.ErrRetentionDuration) || errors.Is(err, storage.ErrRetentionClassFixed) {
		return api.RetentionPreview{}, errRetentionDuration
	}
	if err != nil {
		return api.RetentionPreview{}, err
	}
	// The setting and the counts come from two reads; a change between them
	// would bind the review to something the preview did not show.
	if preview.Current != settings.Standard || preview.Applying != settings.Applying {
		return api.RetentionPreview{}, localapi.PublicError{Code: localapi.RetentionReviewChanged, Message: "the retention setting changed during the preview; preview the change again"}
	}
	out := api.RetentionPreview{SchemaVersion: 1, AsOf: preview.AsOf.UTC(), CurrentSeconds: int64(settings.Standard / time.Second),
		TargetDays: p.StandardDays, Direction: api.RetentionSame, ReplacesApplying: settings.Applying}
	switch {
	case target < settings.Standard:
		out.Direction = api.RetentionShorter
		out.Expiring = &api.RetentionExpiring{
			Observations: preview.Expiring["observations"], IdentityClaims: preview.Expiring["identity_claims"],
			Findings: preview.Expiring["findings"], AuditEvents: preview.Expiring["audit_events"],
			AutomaticCheckCycles: preview.Expiring["automatic_check_cycles"], BatchObservations: preview.Expiring["batch_observations"],
			BatchClaims: preview.Expiring["batch_claims"], BatchCountsAtLeast: preview.BatchCountsAtLeast,
		}
	case target > settings.Standard:
		out.Direction = api.RetentionLonger
		health, err := store.Health(ctx)
		if err != nil {
			return api.RetentionPreview{}, err
		}
		out.Database = &api.RetentionDatabaseUse{UsedBytes: health.UsedBytes, MaxBytes: health.MaxBytes, QuotaState: string(health.QuotaState)}
	default:
		// The duration in force: nothing to confirm.
		return out, nil
	}
	id, expires, err := h.retentionReviews.issue(target, retentionDigest(settings, target))
	if err != nil {
		return api.RetentionPreview{}, err
	}
	out.ReviewID, out.ExpiresAt = id, &expires
	return out, nil
}

func (h *controllerAPIHandler) StorageRetentionApply(ctx context.Context, p api.StorageRetentionApplyParams) (api.RetentionApplyResult, error) {
	review, ok := h.retentionReviews.consume(p.ReviewID)
	if !ok {
		return api.RetentionApplyResult{}, errRetentionReview
	}
	store, err := h.retentionStore()
	if err != nil {
		return api.RetentionApplyResult{}, err
	}
	// Changes go through this handler only; holding the lock from the check to
	// the commit keeps another apply from changing the setting in between.
	h.retentionMu.Lock()
	defer h.retentionMu.Unlock()
	settings, err := store.RetentionSettings(ctx)
	if err != nil {
		return api.RetentionApplyResult{}, err
	}
	if retentionDigest(settings, review.target) != review.digest {
		return api.RetentionApplyResult{}, errRetentionChanged
	}
	change, err := store.ApplyRetentionChange(ctx, domain.RetentionStandard, review.target)
	if errors.Is(err, storage.ErrRetentionDuration) || errors.Is(err, storage.ErrRetentionClassFixed) {
		return api.RetentionApplyResult{}, errRetentionDuration
	}
	if err != nil {
		return api.RetentionApplyResult{}, err
	}
	// The change is committed: from here on the result is always returned, so
	// the caller never mistakes a committed change for a refused one.
	out := api.RetentionApplyResult{SchemaVersion: 1, Outcome: api.RetentionApplyUnchanged, PreviousSeconds: int64(change.Previous / time.Second),
		StandardSeconds: int64(change.Current / time.Second), Shortened: change.Shortened, Replaced: change.Replaced, Clamping: change.Clamping}
	if change.Changed {
		out.Outcome = api.RetentionApplyChanged
	}
	after, err := store.RetentionSettings(ctx)
	if err != nil {
		// Without a fresh read, report the change itself.
		after = storage.RetentionSettings{Standard: change.Current, Saved: true}
	}
	if out.Settings, err = projectRetentionSettings(ctx, store, after); err != nil {
		out.Settings = api.RetentionSettingsView{SchemaVersion: 1, StandardSeconds: out.StandardSeconds, Saved: true,
			DefaultDays: int(storage.DefaultStandardRetention / (24 * time.Hour)), PresetDays: retentionPresetDays(), Fixed: []api.StorageRetention{},
			Apply: api.StorageRetentionApply{Unavailable: true}}
	}
	return out, nil
}
