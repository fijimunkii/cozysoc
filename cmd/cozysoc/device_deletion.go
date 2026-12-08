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
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// Device deletion (ADR 0010): a preview issues a single-use review ID bound to
// the device and to a digest of what the preview showed; a delete consumes it,
// re-validates and accepts; the deletion worker removes the evidence.

const (
	deviceDeletionReviewLifetime = 2 * time.Minute
	maxDeviceDeletionReviews     = 8
)

var (
	errDeletionUnavailable = localapi.PublicError{Code: localapi.DeletionUnavailable, Message: "device deletion is unavailable; nothing was changed"}
	errDeletionNotFound    = localapi.PublicError{Code: localapi.DeletionNotFound, Message: "the device is not in the current device view of the enrolled network or of a retired network"}
	errDeletionReview      = localapi.PublicError{Code: localapi.DeletionReviewExpired, Message: "the deletion review is unknown, already used or expired; preview the deletion again"}
	errDeletionChanged     = localapi.PublicError{Code: localapi.DeletionReviewChanged, Message: "the device or what its deletion would leave changed since the preview; preview the deletion again"}
	errDeletionCorrected   = localapi.PublicError{Code: localapi.DeletionRefused, Message: "the device is part of a merge or split; undo the correction first, then preview again"}
	errDeletionTooMany     = localapi.PublicError{Code: localapi.DeletionRefused, Message: "the device has more hardware addresses than a deletion can record"}
)

// deviceDeletionStore is the storage the deletion methods use.
type deviceDeletionStore interface {
	PreviewDeviceDeletion(context.Context, string, string) (storage.DeviceDeletionPreview, error)
	AcceptDeviceDeletion(context.Context, string, string) (storage.DeviceDeletion, bool, error)
	AcceptReviewedDeviceDeletion(context.Context, string, string, func(storage.DeviceDeletionPreview) error) (storage.DeviceDeletion, bool, error)
	DeviceDeletionScopes(context.Context, string) ([]string, error)
	ListDeviceDeletions(context.Context) ([]storage.DeviceDeletion, bool, error)
}

var _ localapi.DeviceDeletionHandler = (*controllerAPIHandler)(nil)

type deviceDeletionReview struct {
	id       [32]byte
	expires  time.Duration
	scopeID  string
	deviceID string
	digest   [32]byte
}

// deviceDeletionReviews holds issued review IDs in controller memory only. A
// restart forgets them. Its zero value is ready to use.
type deviceDeletionReviews struct {
	mu      sync.Mutex
	pending []deviceDeletionReview
	// Tests replace these.
	random  func([]byte) error
	elapsed func() (time.Duration, bool)
}

func (r *deviceDeletionReviews) clock() (time.Duration, bool) {
	if r.elapsed != nil {
		return r.elapsed()
	}
	return core.HostElapsed()
}

// issue records a review and returns its ID and wall-clock expiry. The oldest
// review is dropped past the bound.
func (r *deviceDeletionReviews) issue(scopeID, deviceID string, digest [32]byte) (string, time.Time, error) {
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
	r.pending = append(r.pending, deviceDeletionReview{id: id, expires: now + deviceDeletionReviewLifetime, scopeID: scopeID, deviceID: deviceID, digest: digest})
	if len(r.pending) > maxDeviceDeletionReviews {
		r.pending = r.pending[len(r.pending)-maxDeviceDeletionReviews:]
	}
	r.mu.Unlock()
	return hex.EncodeToString(id[:]), time.Now().Add(deviceDeletionReviewLifetime).UTC(), nil
}

// consume removes the review whatever happens next, so an ID is used at most
// once. It reports false for an unknown or expired ID.
func (r *deviceDeletionReviews) consume(id string) (deviceDeletionReview, bool) {
	decoded, err := hex.DecodeString(id)
	if err != nil || len(decoded) != 32 {
		return deviceDeletionReview{}, false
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
	return deviceDeletionReview{}, false
}

// deviceDeletionDigest digests what a person reviews and what decides what a
// deletion removes or leaves: the device, its label, its hardware addresses
// (which select unlinked sightings other devices lose too), whether any such
// unlinked sightings exist (the preview warns about them only then), the
// settings that keep its current address, and its corrections. Evidence
// counts, which grow with every sighting, are left out.
func deviceDeletionDigest(p storage.DeviceDeletionPreview) [32]byte {
	encoded, _ := json.Marshal(struct {
		ScopeID, DeviceID, Label string
		ScopeRetired             bool
		CreatedAt                int64
		HardwareAddresses        []string
		UnlinkedSightings        bool
		Settings                 []storage.DeviceDeletionSetting
		Corrections              []storage.DeviceDeletionCorrection
		Pending                  bool
	}{p.ScopeID, p.DeviceID, p.Label, p.ScopeRetiredAt != nil, p.CreatedAt.UnixNano(), p.HardwareAddresses, p.UnlinkedSightings > 0 || p.UnlinkedAtLeast,
		p.Settings, p.Corrections, p.Pending != nil})
	return sha256.Sum256(encoded)
}

// deletionPreview resolves the device's network and previews its deletion
// there. Deletion follows the enrollment, not Device Watch: a person can
// delete a device after turning Device Watch off. The enrolled network is
// tried first. A device it does not have is looked up in the retired Device
// Watch networks that name it; it must be named by exactly one.
func (h *controllerAPIHandler) deletionPreview(ctx context.Context, deviceID string) (deviceDeletionStore, storage.DeviceDeletionPreview, error) {
	store, ok := h.store.(deviceDeletionStore)
	if !ok {
		return nil, storage.DeviceDeletionPreview{}, errDeletionUnavailable
	}
	scopes, err := h.store.ListActiveDeviceWatchScopes(ctx)
	if err != nil {
		return nil, storage.DeviceDeletionPreview{}, err
	}
	if len(scopes) > 1 {
		return nil, storage.DeviceDeletionPreview{}, fmt.Errorf("multiple active Device Watch scopes violate the v0.1 enrollment invariant")
	}
	if len(scopes) == 1 {
		preview, err := store.PreviewDeviceDeletion(ctx, scopes[0].ID, deviceID)
		if !errors.Is(err, storage.ErrDeviceNotInScope) {
			return store, preview, err
		}
	}
	named, err := store.DeviceDeletionScopes(ctx, deviceID)
	if err != nil {
		return nil, storage.DeviceDeletionPreview{}, err
	}
	if len(named) != 1 {
		return nil, storage.DeviceDeletionPreview{}, storage.ErrDeviceNotInScope
	}
	preview, err := store.PreviewDeviceDeletion(ctx, named[0], deviceID)
	// Only a retired network is looked up this way; any other network that
	// is not enrolled is not offered.
	if err == nil && preview.Pending == nil && preview.ScopeRetiredAt == nil {
		return nil, storage.DeviceDeletionPreview{}, storage.ErrDeviceNotInScope
	}
	return store, preview, err
}

func (h *controllerAPIHandler) DeviceDeletePreview(ctx context.Context, p api.DeviceDeletePreviewParams) (api.DeviceDeletionPreview, error) {
	if !deviceIDPattern.MatchString(p.DeviceID) {
		return api.DeviceDeletionPreview{}, errDeletionNotFound
	}
	_, preview, err := h.deletionPreview(ctx, p.DeviceID)
	switch {
	case errors.Is(err, storage.ErrDeviceDeletionAddressLimit):
		out := newDeviceDeletionPreview(p.DeviceID)
		out.Refusal = &api.DeviceDeletionRefusal{Code: api.DeviceDeletionRefusedAddressLimit, Message: errDeletionTooMany.Message}
		if preview.ScopeRetiredAt != nil {
			retired := preview.ScopeRetiredAt.UTC()
			out.NetworkRetiredAt = &retired
		}
		return out, nil
	case errors.Is(err, storage.ErrDeviceNotInScope):
		return api.DeviceDeletionPreview{}, errDeletionNotFound
	case err != nil:
		return api.DeviceDeletionPreview{}, err
	}
	out := projectDeviceDeletionPreview(preview)
	if out.Pending != nil || out.Refusal != nil {
		return out, nil
	}
	id, expires, err := h.deletionReviews.issue(preview.ScopeID, p.DeviceID, deviceDeletionDigest(preview))
	if err != nil {
		return api.DeviceDeletionPreview{}, err
	}
	out.ReviewID, out.ExpiresAt = id, &expires
	return out, nil
}

func (h *controllerAPIHandler) DeviceDelete(ctx context.Context, p api.DeviceDeleteParams) (api.DeviceDeleteResult, error) {
	review, ok := h.deletionReviews.consume(p.ReviewID)
	if !ok {
		return api.DeviceDeleteResult{}, errDeletionReview
	}
	store, preview, err := h.deletionPreview(ctx, review.deviceID)
	if err := deletionRefusal(err); err != nil {
		return api.DeviceDeleteResult{}, err
	}
	// The device must still resolve to the network the preview showed.
	if preview.ScopeID != review.scopeID {
		return api.DeviceDeleteResult{}, errDeletionChanged
	}
	if preview.Pending != nil {
		h.wakeDeletionWorker()
		return api.DeviceDeleteResult{SchemaVersion: 1, Outcome: api.DeviceDeleteAlreadyPending, Deletion: projectDeviceDeletion(*preview.Pending)}, nil
	}
	if len(preview.Corrections) != 0 {
		return api.DeviceDeleteResult{}, errDeletionCorrected
	}
	if deviceDeletionDigest(preview) != review.digest {
		return api.DeviceDeleteResult{}, errDeletionChanged
	}
	// Accept re-reads the preview in its own write transaction, in the same
	// network, and checks it against the review there, so a change such as
	// the network being retired cannot land between this check and the write.
	record, created, err := store.AcceptReviewedDeviceDeletion(ctx, review.scopeID, review.deviceID, func(current storage.DeviceDeletionPreview) error {
		if deviceDeletionDigest(current) != review.digest {
			return errDeletionChanged
		}
		return nil
	})
	if errors.Is(err, errDeletionChanged) {
		return api.DeviceDeleteResult{}, errDeletionChanged
	}
	if err := deletionRefusal(err); err != nil {
		return api.DeviceDeleteResult{}, err
	}
	h.wakeDeletionWorker()
	outcome := api.DeviceDeleteAccepted
	if !created {
		outcome = api.DeviceDeleteAlreadyPending
	}
	return api.DeviceDeleteResult{SchemaVersion: 1, Outcome: outcome, Deletion: projectDeviceDeletion(record)}, nil
}

// deletionRefusal maps storage refusals to public errors and passes any other
// error through, for the local API to report as unavailable.
func deletionRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrDeviceDeletionCorrected):
		return errDeletionCorrected
	case errors.Is(err, storage.ErrDeviceDeletionAddressLimit):
		return errDeletionTooMany
	case errors.Is(err, storage.ErrDeviceNotInScope):
		return errDeletionNotFound
	}
	return err
}

func (h *controllerAPIHandler) DeviceDeletions(ctx context.Context) (api.DeviceDeletionList, error) {
	store, ok := h.store.(deviceDeletionStore)
	if !ok {
		return api.DeviceDeletionList{}, errDeletionUnavailable
	}
	list, truncated, err := store.ListDeviceDeletions(ctx)
	if err != nil {
		return api.DeviceDeletionList{}, err
	}
	out := api.DeviceDeletionList{SchemaVersion: 1, Deletions: make([]api.DeviceDeletionRecord, 0, len(list)), Truncated: truncated}
	for _, record := range list {
		out.Deletions = append(out.Deletions, projectDeviceDeletion(record))
	}
	return out, nil
}

func (h *controllerAPIHandler) wakeDeletionWorker() {
	if h.deletionWake != nil {
		h.deletionWake()
	}
}

// --- Projection --------------------------------------------------------------

// deviceDeletionRemainderText is the fixed text for each ADR 0010 section 2
// reason code. The CLI and the browser show the same text.
var deviceDeletionRemainderText = map[storage.DeviceDeletionRemainder]string{
	storage.DeviceDeletionKeepsAuditHistory: "Audit history keeps its records until they expire (180 days by default). Label, identity-correction and deletion audits name this device ID; " +
		"split and acknowledgement audits name an observation or a finding. These IDs are digests of what was observed, not addresses, but anyone who already has an address could confirm a guess against them.",
	storage.DeviceDeletionKeepsSavedChecks: "Saved DNS and HTTPS checks and automatic checks keep their target addresses and run history. Those that target one of this device's current addresses are listed; " +
		"an address it used earlier can remain in run history without being listed. Deleting the device does not retire them.",
	storage.DeviceDeletionKeepsOtherSources: "Router neighbor reports and DNS query observations are matched to devices by address when they are read, not stored with the device. " +
		"They are not deleted; they expire on their own retention.",
	storage.DeviceDeletionKeepsOtherRecords: "Device Watch makes a new device record after a seven-day gap. An earlier or later record that shares a hardware address is a separate device and keeps it.",
	storage.DeviceDeletionKeepsExternalFiles: "Files outside the controller, such as saved exports and backups, are yours to delete. " +
		"Restoring a backup made before this deletion applies its label again to a device that has one of the same hardware addresses.",
	storage.DeviceDeletionKeepsDiskContents: "Copies can remain on disk: earlier copies of rewritten evidence in free pages of the database file until the space is reused, " +
		"rollback-journal blocks, APFS snapshots and Time Machine. Pages freed from now on are overwritten. This is not forensic erasure.",
	storage.DeviceDeletionDeviceCanReappear: "It can come back. If Device Watch is on and the device is still on the network, its next sighting creates a new, unlabeled device, " +
		"usually with a new ID, and may raise a new arrival finding. Deletion does not block a device.",
}

var deviceDeletionSettingText = map[string]string{
	storage.DeviceDeletionSettingResolver:         "Saved DNS check %s sends to one of this device's current addresses; it and its run history keep that address.",
	storage.DeviceDeletionSettingHTTPS:            "Saved HTTPS check %s connects to one of this device's current addresses; it and its run history keep that address.",
	storage.DeviceDeletionSettingAutomaticGateway: "Automatic checks (authorization %s) use one of this device's current addresses as the gateway; they and their run history keep that address.",
}

func newDeviceDeletionPreview(deviceID string) api.DeviceDeletionPreview {
	return api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: deviceID, HardwareAddresses: []string{}, CurrentAddresses: []string{},
		Removes: api.DeviceDeletionRemoves{Text: []string{}}, Remains: []api.DeviceDeletionRemainder{}, Settings: []api.DeviceDeletionSetting{}}
}

func projectDeviceDeletionPreview(p storage.DeviceDeletionPreview) api.DeviceDeletionPreview {
	out := newDeviceDeletionPreview(p.DeviceID)
	for _, code := range p.Remains {
		text, ok := deviceDeletionRemainderText[code]
		if !ok {
			continue
		}
		out.Remains = append(out.Remains, api.DeviceDeletionRemainder{Code: string(code), Text: text})
	}
	if p.Pending != nil {
		record := projectDeviceDeletion(*p.Pending)
		out.Pending = &record
		out.NetworkRetiredAt = p.PendingScopeRetiredAt
		return out
	}
	if p.ScopeRetiredAt != nil {
		retired := p.ScopeRetiredAt.UTC()
		out.NetworkRetiredAt = &retired
	}
	if len(p.Corrections) != 0 {
		out.Refusal = &api.DeviceDeletionRefusal{Code: api.DeviceDeletionRefusedCorrected, Message: errDeletionCorrected.Message}
		for _, c := range p.Corrections {
			out.Refusal.Corrections = append(out.Refusal.Corrections, api.DeviceDeletionCorrection{Kind: c.Kind, SourceDeviceID: c.SourceDeviceID,
				TargetDeviceID: c.TargetDeviceID, ObservationID: c.ObservationID})
		}
		return out
	}
	out.Label = p.Label
	if !p.CreatedAt.IsZero() {
		created := p.CreatedAt.UTC()
		out.CreatedAt = &created
	}
	out.HardwareAddresses = append(out.HardwareAddresses, p.HardwareAddresses...)
	out.CurrentAddresses = append(out.CurrentAddresses, p.CurrentAddresses...)
	out.Removes = api.DeviceDeletionRemoves{Observations: p.Observations, Claims: p.Claims, CountsAtLeast: p.CountsAtLeast,
		UnlinkedSightings: p.UnlinkedSightings, UnlinkedAtLeast: p.UnlinkedAtLeast, Text: deviceDeletionRemovesText(p)}
	for _, setting := range p.Settings {
		format, ok := deviceDeletionSettingText[setting.Kind]
		if !ok {
			format = "Saved setting %s targets one of this device's current addresses and keeps it."
		}
		out.Settings = append(out.Settings, api.DeviceDeletionSetting{Kind: setting.Kind, ID: setting.ID, Text: fmt.Sprintf(format, setting.ID)})
	}
	return out
}

func deviceDeletionRemovesText(p storage.DeviceDeletionPreview) []string {
	count := func(n int, atLeast bool, one, many string) string {
		noun := many
		if n == 1 && !atLeast {
			noun = one
		}
		if atLeast {
			return fmt.Sprintf("at least %d %s", n, noun)
		}
		return fmt.Sprintf("%d %s", n, noun)
	}
	lines := []string{
		"The device record and its label.",
		fmt.Sprintf("%s and %s (hardware and IP addresses) linked to it, in both evidence formats.",
			count(p.Observations, p.CountsAtLeast, "observation", "observations"), count(p.Claims, p.CountsAtLeast, "identity claim", "identity claims")),
	}
	if p.UnlinkedSightings > 0 || p.UnlinkedAtLeast {
		lines = append(lines, fmt.Sprintf("%s in this network that carry one of its hardware addresses. Device Watch could not assign them because more than one device matched; "+
			"any other device that shares the address loses them too.", count(p.UnlinkedSightings, p.UnlinkedAtLeast, "unlinked sighting", "unlinked sightings")))
	}
	return append(lines,
		"Findings that cite a removed observation, such as arrival findings.",
		"The device disappears from every view at once. Its evidence is removed in the background in steps; until that completes, the deletion record keeps its hardware addresses.")
}

func projectDeviceDeletion(d storage.DeviceDeletion) api.DeviceDeletionRecord {
	out := api.DeviceDeletionRecord{DeviceID: d.DeviceID, State: string(d.State), RequestedAt: d.RequestedAt.UTC(), HardwareAddressesKept: d.HardwareAddresses}
	switch d.State {
	case storage.DeviceDeletionStuck:
		next := d.NextAttemptAt.UTC()
		out.ErrorClass, out.Attempts, out.NextAttemptAt = string(d.ErrorClass), d.Attempts, &next
	case storage.DeviceDeletionComplete:
		if d.CompletedAt != nil {
			completed := d.CompletedAt.UTC()
			out.CompletedAt = &completed
			out.Removed = &api.DeviceDeletionCounts{Observations: d.Removed.Observations, Claims: d.Removed.Claims, Links: d.Removed.Links, Findings: d.Removed.Findings}
		}
	}
	return out
}
