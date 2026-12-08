package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	sqlite3 "modernc.org/sqlite/lib"
)

// Device deletion (ADR 0010) accepts a deletion in one transaction, then
// removes the device's evidence in bounded steps that each commit on their own
// and leave storage valid. Nothing here exposes deletion through a UI.
const (
	DeviceDeletionAuditKind = "device-deletion"
	// MaxDeviceDeletionHardwareAddresses bounds the addresses a pending
	// deletion records. Device Watch gives a device one hardware address;
	// only identity corrections, which block deletion, could add more.
	MaxDeviceDeletionHardwareAddresses = 64
	// MaxListedDeviceDeletions bounds one status listing.
	MaxListedDeviceDeletions = 64

	// Per-step work bounds. A step rewrites at most this many batches and
	// removes at most this many legacy claims; reaching either is progress,
	// and the next step continues.
	deviceDeletionStepBatches = 64
	deviceDeletionStepLegacy  = 256
	// finding_evidence has no index on observation_id; a step scans it once
	// and refuses (as budget exhaustion) a table larger than this.
	deviceDeletionFindingScanRows = 1 << 18
	// Preview counts stop here and are then reported as "at least".
	deviceDeletionPreviewCap = 4096

	deviceDeletionBaseBackoff = time.Minute
	deviceDeletionMaxBackoff  = 6 * time.Hour
)

// A step inspects at most this many batches of the scope's unlinked groups.
// A larger unlinked history exhausts the budget and leaves the deletion stuck
// rather than unfinished work reported as complete. Tests lower it.
var deviceDeletionUnlinkedScanBatches = 1024

type DeviceDeletionState string

const (
	DeviceDeletionPending  DeviceDeletionState = "pending"
	DeviceDeletionStuck    DeviceDeletionState = "stuck"
	DeviceDeletionComplete DeviceDeletionState = "complete"
)

// DeviceDeletionErrorClass names why a step stopped. It never carries values.
type DeviceDeletionErrorClass string

const (
	DeviceDeletionCorruptEvidence DeviceDeletionErrorClass = "corrupt-evidence"
	DeviceDeletionWorkBudget      DeviceDeletionErrorClass = "work-budget"
	DeviceDeletionStorageError    DeviceDeletionErrorClass = "storage"
)

// DeviceDeletionRemainder is a fixed reason code for something a deletion
// leaves behind (ADR 0010 section 2). The preview lists all of them.
type DeviceDeletionRemainder string

const (
	DeviceDeletionKeepsAuditHistory  DeviceDeletionRemainder = "audit-history"
	DeviceDeletionKeepsSavedChecks   DeviceDeletionRemainder = "saved-checks"
	DeviceDeletionKeepsOtherSources  DeviceDeletionRemainder = "other-sources"
	DeviceDeletionKeepsOtherRecords  DeviceDeletionRemainder = "other-device-records"
	DeviceDeletionKeepsExternalFiles DeviceDeletionRemainder = "files-outside-controller"
	DeviceDeletionKeepsDiskContents  DeviceDeletionRemainder = "disk-contents"
	DeviceDeletionDeviceCanReappear  DeviceDeletionRemainder = "can-reappear"
)

// DeviceDeletionSetting kinds.
const (
	DeviceDeletionSettingResolver         = "resolver-check"
	DeviceDeletionSettingHTTPS            = "https-check"
	DeviceDeletionSettingAutomaticGateway = "automatic-check-gateway"
)

// DeviceDeletionRemainders returns the static list of what a deletion leaves.
func DeviceDeletionRemainders() []DeviceDeletionRemainder {
	return []DeviceDeletionRemainder{
		DeviceDeletionKeepsAuditHistory, DeviceDeletionKeepsSavedChecks, DeviceDeletionKeepsOtherSources,
		DeviceDeletionKeepsOtherRecords, DeviceDeletionKeepsExternalFiles, DeviceDeletionKeepsDiskContents,
		DeviceDeletionDeviceCanReappear,
	}
}

var (
	// ErrDeviceDeletionCorrected refuses a device that is part of a merge or
	// split. DeviceDeletionCorrectionError names the corrections.
	ErrDeviceDeletionCorrected = errors.New("device is part of an identity correction; undo the correction first")
	// ErrDeviceDeletionAddressLimit refuses a device with more hardware
	// addresses than a deletion record holds.
	ErrDeviceDeletionAddressLimit = errors.New("device has more hardware addresses than a deletion can record")
	// ErrDeviceDeletionNotFound reports no deletion record for the device.
	ErrDeviceDeletionNotFound = errors.New("device deletion is not available")
	// ErrDeviceDeletionStuck reports a step that rolled back and recorded a
	// stuck state with backoff. The deletion is not complete.
	ErrDeviceDeletionStuck = errors.New("device deletion step stopped; it will retry later")
	// ErrDeviceDeletionBusy reports a step that could not get the database
	// within the busy timeout, because another writer or a reader held it.
	// The step rolled back and recorded nothing: the deletion is not stuck,
	// and the caller retries later.
	ErrDeviceDeletionBusy = errors.New("device deletion step could not get the database; retry later")
)

// isSQLiteBusy reports SQLITE_BUSY or SQLITE_LOCKED, including their extended
// codes.
func isSQLiteBusy(err error) bool {
	var coded sqliteCodeError
	if !errors.As(err, &coded) {
		return false
	}
	code := coded.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

// DeviceDeletionCorrection is one identity correction that blocks deletion.
type DeviceDeletionCorrection struct {
	Kind           string // "merge" or "split"
	ScopeID        string
	SourceDeviceID string
	TargetDeviceID string
	ObservationID  string // split only
}

type DeviceDeletionCorrectionError struct{ Corrections []DeviceDeletionCorrection }

func (e *DeviceDeletionCorrectionError) Error() string { return ErrDeviceDeletionCorrected.Error() }
func (e *DeviceDeletionCorrectionError) Is(target error) bool {
	return target == ErrDeviceDeletionCorrected
}

// DeviceDeletionSetting is a saved setting whose target address is one of the
// device's current addresses. Deletion does not change it.
type DeviceDeletionSetting struct {
	Kind string
	ID   string
}

type DeviceDeletionCounts struct {
	Observations, Claims, Links, Findings int
}

// DeviceDeletionPreview is a read-only snapshot of what deleting a device
// would remove and leave. Pending is set, and nothing else is computed, when
// the device already has an accepted deletion. A non-empty Corrections means
// the deletion is refused until they are undone.
type DeviceDeletionPreview struct {
	ScopeID, DeviceID string
	// ScopeRetiredAt is set when the device's network was retired: its
	// enrollment was withdrawn and Device Watch no longer collects in it.
	ScopeRetiredAt *time.Time
	// PendingScopeRetiredAt is ScopeRetiredAt for a preview that reports a
	// pending deletion, which is not reviewed again.
	PendingScopeRetiredAt *time.Time
	Label                 string
	CreatedAt             time.Time
	Corrections           []DeviceDeletionCorrection
	HardwareAddresses     []string
	CurrentAddresses      []string
	// Linked evidence, in both formats. CountsAtLeast marks lower bounds.
	Observations, Claims int
	CountsAtLeast        bool
	// Unlinked sightings in the scope whose hardware claim carries one of
	// HardwareAddresses. Other devices that share an address lose them too.
	UnlinkedSightings int
	UnlinkedAtLeast   bool
	Settings          []DeviceDeletionSetting
	Remains           []DeviceDeletionRemainder
	Pending           *DeviceDeletion
}

// DeviceDeletion is a stored deletion record. Removed is reported only once
// the deletion is complete. HardwareAddresses counts the addresses the record
// still keeps; completion clears them.
type DeviceDeletion struct {
	DeviceID, ScopeID string
	RequestedAt       time.Time
	State             DeviceDeletionState
	HardwareAddresses int
	ErrorClass        DeviceDeletionErrorClass
	Attempts          int
	NextAttemptAt     time.Time
	Removed           DeviceDeletionCounts
	CompletedAt       *time.Time
}

// DeviceDeletionStep reports one bounded step. Removed counts this step only.
type DeviceDeletionStep struct {
	Found      bool
	DeviceID   string
	State      DeviceDeletionState
	Removed    DeviceDeletionCounts
	ErrorClass DeviceDeletionErrorClass
	Done       bool
}

// PreviewDeviceDeletion reads one snapshot on the read-only pool. It writes
// nothing.
func (s *Store) PreviewDeviceDeletion(ctx context.Context, scopeID, deviceID string) (DeviceDeletionPreview, error) {
	if s == nil || s.gatewayHistoryDB == nil || s.now == nil {
		return DeviceDeletionPreview{}, fmt.Errorf("storage is unavailable")
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DeviceDeletionPreview{}, fmt.Errorf("begin device deletion preview: %w", err)
	}
	defer tx.Rollback()
	return previewDeviceDeletion(ctx, tx, s.now().Round(0).UTC(), scopeID, deviceID)
}

// AcceptDeviceDeletion re-validates exactly as the preview, retires the
// device, records the pending deletion with its hardware addresses and writes
// the accept audit, in one transaction on a dedicated writer. Accepting a
// device that already has a pending or stuck deletion returns that record and
// false.
func (s *Store) AcceptDeviceDeletion(ctx context.Context, scopeID, deviceID string) (DeviceDeletion, bool, error) {
	return s.AcceptReviewedDeviceDeletion(ctx, scopeID, deviceID, nil)
}

// AcceptReviewedDeviceDeletion is AcceptDeviceDeletion with a check of the
// preview it re-reads inside the write transaction, before anything is
// written. A check error rolls back and is returned, so what a person reviewed
// cannot change between the check and the write.
func (s *Store) AcceptReviewedDeviceDeletion(ctx context.Context, scopeID, deviceID string, check func(DeviceDeletionPreview) error) (DeviceDeletion, bool, error) {
	if s == nil || s.conn == nil || s.now == nil {
		return DeviceDeletion{}, false, fmt.Errorf("storage is unavailable")
	}
	now := s.now().Round(0).UTC()
	auditExpiry, err := s.expiry(domain.RetentionAudit)
	if err != nil {
		return DeviceDeletion{}, false, err
	}
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		return DeviceDeletion{}, false, fmt.Errorf("open device deletion writer: %w", err)
	}
	defer writer.Close()
	tx, err := writer.conn.BeginTx(ctx, nil)
	if err != nil {
		return DeviceDeletion{}, false, fmt.Errorf("begin device deletion: %w", err)
	}
	defer tx.Rollback()
	preview, err := previewDeviceDeletion(ctx, tx, now, scopeID, deviceID)
	if err != nil {
		return DeviceDeletion{}, false, err
	}
	if preview.Pending != nil {
		return *preview.Pending, false, nil
	}
	if len(preview.Corrections) != 0 {
		return DeviceDeletion{}, false, &DeviceDeletionCorrectionError{Corrections: preview.Corrections}
	}
	if check != nil {
		if err := check(preview); err != nil {
			return DeviceDeletion{}, false, err
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE devices SET retired_at_ns=max(?,created_at_ns) WHERE id=? AND retired_at_ns IS NULL`, now.UnixNano(), deviceID)
	if err != nil {
		return DeviceDeletion{}, false, wrapWrite("retire deleted device", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return DeviceDeletion{}, false, errors.Join(ErrDeviceNotInScope, err)
	}
	addresses, err := json.Marshal(preview.HardwareAddresses)
	if err != nil {
		return DeviceDeletion{}, false, err
	}
	// A completed record can share the ID of a device recreated later; a new
	// deletion replaces it. A pending or stuck record was returned above.
	result, err = tx.ExecContext(ctx, `INSERT INTO device_deletions
		(device_id,scope_id,requested_at_ns,hardware_addresses,state,next_attempt_at_ns,audit_expires_at_ns)
		VALUES(?,?,?,?,'pending',?,?)
		ON CONFLICT(device_id) DO UPDATE SET scope_id=excluded.scope_id,requested_at_ns=excluded.requested_at_ns,
		hardware_addresses=excluded.hardware_addresses,state='pending',error_class=NULL,attempts=0,
		next_attempt_at_ns=excluded.next_attempt_at_ns,removed_observations=0,removed_claims=0,removed_links=0,
		removed_findings=0,completed_at_ns=NULL,audit_expires_at_ns=excluded.audit_expires_at_ns
		WHERE device_deletions.state='complete'`,
		deviceID, scopeID, now.UnixNano(), string(addresses), now.UnixNano(), auditExpiry)
	if err != nil {
		return DeviceDeletion{}, false, wrapWrite("record device deletion", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return DeviceDeletion{}, false, errors.Join(ErrEvidenceBatchData, err)
	}
	if err := appendDeviceDeletionAudit(ctx, tx, now, auditExpiry, map[string]any{
		"state": "accepted", "scope_id": scopeID, "device_id": deviceID,
	}); err != nil {
		return DeviceDeletion{}, false, err
	}
	record, err := readDeviceDeletion(ctx, tx, deviceID)
	if err != nil {
		return DeviceDeletion{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return DeviceDeletion{}, false, wrapWrite("commit device deletion", err)
	}
	return record, true, nil
}

// RunDeviceDeletionStep runs one bounded removal step for deviceID, or for
// the next due pending or stuck deletion when deviceID is empty, on its own
// dedicated writer. The step commits on its own. When nothing names the device
// and no unlinked claim in its scope carries a recorded hardware address, the
// same transaction deletes the device row, clears the addresses, marks the
// record complete and writes the completion audit. Corrupt evidence or an
// exhausted work budget rolls the step back, then records a stuck state with
// backoff in a separate transaction and returns ErrDeviceDeletionStuck.
func (s *Store) RunDeviceDeletionStep(ctx context.Context, deviceID string) (DeviceDeletionStep, error) {
	if s == nil || s.conn == nil || s.now == nil {
		return DeviceDeletionStep{}, fmt.Errorf("storage is unavailable")
	}
	if deviceID != "" {
		if err := validateQueryID("device id", deviceID); err != nil {
			return DeviceDeletionStep{}, err
		}
	}
	now := s.now().Round(0).UTC()
	auditExpiry, err := s.expiry(domain.RetentionAudit)
	if err != nil {
		return DeviceDeletionStep{}, err
	}
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		return DeviceDeletionStep{}, deviceDeletionBusy(fmt.Errorf("open device deletion writer: %w", err))
	}
	defer writer.Close()
	tx, err := writer.conn.BeginTx(ctx, nil)
	if err != nil {
		return DeviceDeletionStep{}, deviceDeletionBusy(fmt.Errorf("begin device deletion step: %w", err))
	}
	defer tx.Rollback()
	// A record whose stored data is invalid is still found: it ends stuck
	// with backoff below, so the next due deletion is picked after it.
	work, found, err := loadDeviceDeletionWork(ctx, tx, deviceID, now)
	if err != nil && !found {
		return DeviceDeletionStep{}, deviceDeletionBusy(err)
	}
	if !found {
		if deviceID != "" {
			return DeviceDeletionStep{}, ErrDeviceDeletionNotFound
		}
		return DeviceDeletionStep{}, nil
	}
	step := DeviceDeletionStep{Found: true, DeviceID: work.deviceID, State: work.state}
	if work.state == DeviceDeletionComplete {
		step.Done = true
		return step, nil
	}
	var counts DeviceDeletionCounts
	var done bool
	if err == nil {
		counts, done, err = runDeviceDeletionWork(ctx, tx, work)
	}
	if err == nil && done {
		err = finishDeviceDeletion(ctx, tx, work, counts, now, auditExpiry)
	}
	if err == nil && !done {
		_, err = tx.ExecContext(ctx, `UPDATE device_deletions SET state='pending',error_class=NULL,attempts=0,next_attempt_at_ns=?,
			removed_observations=removed_observations+?,removed_claims=removed_claims+?,removed_links=removed_links+?,removed_findings=removed_findings+?
			WHERE device_id=? AND state IN ('pending','stuck')`, now.UnixNano(), counts.Observations, counts.Claims, counts.Links, counts.Findings, work.deviceID)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		_ = tx.Rollback()
		if ctx.Err() != nil {
			return DeviceDeletionStep{}, ctx.Err()
		}
		// Contention is not a stuck deletion: nothing was recorded, and the
		// next attempt is left to the caller without backoff. The step names
		// the deletion, so a caller can escalate one that is always busy
		// with MarkDeviceDeletionContended.
		if isSQLiteBusy(err) {
			return step, deviceDeletionBusy(err)
		}
		class := classifyDeviceDeletionError(err)
		if markErr := markDeviceDeletionStuck(ctx, writer.conn, work.deviceID, class, now); markErr != nil {
			return DeviceDeletionStep{}, errors.Join(err, markErr)
		}
		step.State, step.ErrorClass = DeviceDeletionStuck, class
		return step, fmt.Errorf("%w (%s): %w", ErrDeviceDeletionStuck, class, err)
	}
	step.Removed, step.Done = counts, done
	step.State = DeviceDeletionPending
	if done {
		step.State = DeviceDeletionComplete
	}
	return step, nil
}

// MarkDeviceDeletionContended records a pending or stuck deletion whose steps
// keep failing because the database is busy as stuck, with the storage error
// class and the normal backoff, so it stops holding up the deletions behind
// it. The caller decides when contention has lasted long enough. A busy
// database here returns ErrDeviceDeletionBusy and records nothing.
func (s *Store) MarkDeviceDeletionContended(ctx context.Context, deviceID string) error {
	if s == nil || s.conn == nil || s.now == nil {
		return fmt.Errorf("storage is unavailable")
	}
	if err := validateQueryID("device id", deviceID); err != nil {
		return err
	}
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		return deviceDeletionBusy(fmt.Errorf("open device deletion writer: %w", err))
	}
	defer writer.Close()
	if err := markDeviceDeletionStuck(ctx, writer.conn, deviceID, DeviceDeletionStorageError, s.now().Round(0).UTC()); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDeviceDeletionNotFound
		}
		return deviceDeletionBusy(fmt.Errorf("mark contended device deletion: %w", err))
	}
	return nil
}

// DeviceDeletionHealth summarizes unfinished deletions for storage health. It
// carries no device IDs or addresses.
type DeviceDeletionHealth struct {
	Pending, Stuck int
	// OldestStuckRequestedAt is when the oldest stuck deletion was accepted.
	OldestStuckRequestedAt *time.Time
	// StuckErrorClasses lists each class among stuck deletions once, sorted.
	StuckErrorClasses []DeviceDeletionErrorClass
}

// DeviceDeletionHealth reads the summary from one read-only snapshot.
func (s *Store) DeviceDeletionHealth(ctx context.Context) (DeviceDeletionHealth, error) {
	if s == nil || s.gatewayHistoryDB == nil {
		return DeviceDeletionHealth{}, fmt.Errorf("storage is unavailable")
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DeviceDeletionHealth{}, fmt.Errorf("begin device deletion health: %w", err)
	}
	defer tx.Rollback()
	var health DeviceDeletionHealth
	var oldest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE state='pending'), count(*) FILTER (WHERE state='stuck'),
		min(requested_at_ns) FILTER (WHERE state='stuck') FROM device_deletions`).Scan(&health.Pending, &health.Stuck, &oldest); err != nil {
		return DeviceDeletionHealth{}, fmt.Errorf("read device deletion health: %w", err)
	}
	if oldest.Valid {
		at := time.Unix(0, oldest.Int64).UTC()
		health.OldestStuckRequestedAt = &at
	}
	// error_class is bounded by its CHECK constraint to three values.
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT error_class FROM device_deletions WHERE state='stuck' ORDER BY 1 LIMIT 8`)
	if err != nil {
		return DeviceDeletionHealth{}, fmt.Errorf("read device deletion health: %w", err)
	}
	defer rows.Close()
	health.StuckErrorClasses = []DeviceDeletionErrorClass{}
	for rows.Next() {
		var class string
		if err := rows.Scan(&class); err != nil {
			return DeviceDeletionHealth{}, err
		}
		health.StuckErrorClasses = append(health.StuckErrorClasses, DeviceDeletionErrorClass(class))
	}
	if err := rows.Err(); err != nil {
		return DeviceDeletionHealth{}, fmt.Errorf("read device deletion health: %w", err)
	}
	return health, nil
}

// ListDeviceDeletions reports pending and stuck deletions, then recently
// completed ones whose audit retention has not expired, bounded in total.
func (s *Store) ListDeviceDeletions(ctx context.Context) ([]DeviceDeletion, bool, error) {
	if s == nil || s.gatewayHistoryDB == nil || s.now == nil {
		return nil, false, fmt.Errorf("storage is unavailable")
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, fmt.Errorf("begin device deletion status: %w", err)
	}
	defer tx.Rollback()
	now := s.now().UTC().UnixNano()
	result := make([]DeviceDeletion, 0)
	for _, q := range []struct {
		query string
		args  []any
	}{
		{deviceDeletionSelect + ` WHERE state IN ('pending','stuck') ORDER BY requested_at_ns,device_id LIMIT ?`, nil},
		{deviceDeletionSelect + ` WHERE state='complete' AND audit_expires_at_ns>? ORDER BY completed_at_ns DESC,device_id LIMIT ?`, []any{now}},
	} {
		if len(result) > MaxListedDeviceDeletions {
			break
		}
		rows, err := tx.QueryContext(ctx, q.query, append(q.args, MaxListedDeviceDeletions+1-len(result))...)
		if err != nil {
			return nil, false, fmt.Errorf("read device deletions: %w", err)
		}
		for rows.Next() {
			record, err := scanDeviceDeletion(rows)
			if err != nil {
				rows.Close()
				return nil, false, err
			}
			result = append(result, record)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, false, fmt.Errorf("read device deletions: %w", err)
		}
	}
	truncated := len(result) > MaxListedDeviceDeletions
	if truncated {
		result = result[:MaxListedDeviceDeletions]
	}
	return result, truncated, nil
}

const deviceDeletionSelect = `SELECT device_id,scope_id,requested_at_ns,
 CASE WHEN hardware_addresses IS NULL THEN 0 ELSE json_array_length(hardware_addresses) END,
 state,error_class,attempts,next_attempt_at_ns,removed_observations,removed_claims,removed_links,removed_findings,completed_at_ns
 FROM device_deletions`

type deviceDeletionScanner interface{ Scan(...any) error }

func scanDeviceDeletion(row deviceDeletionScanner) (DeviceDeletion, error) {
	var record DeviceDeletion
	var requested, next int64
	var class sql.NullString
	var completed sql.NullInt64
	var state string
	if err := row.Scan(&record.DeviceID, &record.ScopeID, &requested, &record.HardwareAddresses, &state, &class, &record.Attempts, &next,
		&record.Removed.Observations, &record.Removed.Claims, &record.Removed.Links, &record.Removed.Findings, &completed); err != nil {
		return DeviceDeletion{}, err
	}
	record.State = DeviceDeletionState(state)
	record.RequestedAt = time.Unix(0, requested).UTC()
	record.NextAttemptAt = time.Unix(0, next).UTC()
	record.ErrorClass = DeviceDeletionErrorClass(class.String)
	if completed.Valid {
		at := time.Unix(0, completed.Int64).UTC()
		record.CompletedAt = &at
	} else {
		// Counts are reported only once the deletion is complete.
		record.Removed = DeviceDeletionCounts{}
	}
	if validateQueryID("device id", record.DeviceID) != nil || validateQueryID("scope id", record.ScopeID) != nil {
		return DeviceDeletion{}, ErrEvidenceBatchData
	}
	return record, nil
}

func readDeviceDeletion(ctx context.Context, tx *sql.Tx, deviceID string) (DeviceDeletion, error) {
	return scanDeviceDeletion(tx.QueryRowContext(ctx, deviceDeletionSelect+` WHERE device_id=?`, deviceID))
}

func previewDeviceDeletion(ctx context.Context, tx *sql.Tx, now time.Time, scopeID, deviceID string) (DeviceDeletionPreview, error) {
	preview := DeviceDeletionPreview{ScopeID: scopeID, DeviceID: deviceID, Remains: DeviceDeletionRemainders()}
	if err := validateQueryID("scope id", scopeID); err != nil {
		return preview, err
	}
	if err := validateQueryID("device id", deviceID); err != nil {
		return preview, err
	}
	if !batchTimeFits(now) {
		return preview, ErrEvidenceBatchData
	}
	existing, err := readDeviceDeletion(ctx, tx, deviceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return preview, err
	}
	if err == nil && existing.State != DeviceDeletionComplete {
		if existing.ScopeID != scopeID {
			return preview, ErrDeviceNotInScope
		}
		var retired sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT retired_at_ns FROM network_scopes WHERE id=?`, scopeID).Scan(&retired); err != nil {
			return preview, err
		}
		if retired.Valid {
			at := time.Unix(0, retired.Int64).UTC()
			preview.PendingScopeRetiredAt = &at
		}
		preview.Pending = &existing
		return preview, nil
	}
	// The scope is the enrolled Device Watch network or a retired one: a
	// device recorded only in a retired network can still be deleted.
	var retiredAt sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT retired_at_ns FROM network_scopes WHERE id=? AND kind='lan'`, scopeID).Scan(&retiredAt)
	if errors.Is(err, sql.ErrNoRows) {
		return preview, ErrDeviceNotInScope
	}
	if err != nil {
		return preview, err
	}
	if retiredAt.Valid {
		at := time.Unix(0, retiredAt.Int64).UTC()
		preview.ScopeRetiredAt = &at
	}
	// The worker removes the device's evidence by device ID, in every
	// network. A device another network also names is not previewed here,
	// because the preview would show one network and the deletion reach two.
	scopes, err := deviceScopeIDs(ctx, tx, deviceID)
	if err != nil {
		return preview, err
	}
	for _, id := range scopes {
		if id != scopeID {
			return preview, ErrDeviceNotInScope
		}
	}
	if preview.Corrections, err = deviceDeletionCorrections(ctx, tx, deviceID); err != nil {
		return preview, err
	}
	if len(preview.Corrections) != 0 {
		// Corrections are reported in the network that holds them. A device
		// corrected only in another network is not in this one, so the
		// caller can look for it there.
		for _, c := range preview.Corrections {
			if c.ScopeID == scopeID {
				return preview, nil
			}
		}
		preview.Corrections = nil
		return preview, ErrDeviceNotInScope
	}
	snapshot, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		return preview, err
	}
	detail, err := snapshot.GetDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: scopeID, DeviceID: deviceID, AsOf: now, Limit: MaxDeviceDetailEvidence})
	if errors.Is(err, ErrDeviceEvidenceNotFound) {
		return preview, fmt.Errorf("%w: %s", ErrDeviceNotInScope, deviceID)
	}
	if err != nil {
		return preview, err
	}
	preview.Label = detail.Summary.Device.UserLabel
	preview.CreatedAt = detail.Summary.Device.CreatedAt
	preview.CurrentAddresses = currentDeviceAddresses(detail.Evidence)
	if preview.HardwareAddresses, err = deviceHardwareAddresses(ctx, tx, deviceID); err != nil {
		return preview, err
	}
	if err := countDeviceDeletionEvidence(ctx, tx, deviceID, &preview); err != nil {
		return preview, err
	}
	macs := addressSet(preview.HardwareAddresses)
	legacy, more, err := legacyUnlinkedDeviceClaims(ctx, tx, scopeID, preview.HardwareAddresses, deviceDeletionPreviewCap)
	if err != nil {
		return preview, err
	}
	preview.UnlinkedSightings = len(legacy)
	preview.UnlinkedAtLeast = more
	unlinked, err := processUnlinkedDeviceEvidence(ctx, tx, scopeID, macs, false)
	if errors.Is(err, ErrEvidenceBatchQueryLimit) {
		preview.UnlinkedAtLeast = true
	} else if err != nil {
		return preview, err
	}
	preview.UnlinkedSightings += unlinked.records
	if preview.Settings, err = deviceDeletionSettings(ctx, tx, scopeID, preview.ScopeRetiredAt != nil, preview.CurrentAddresses); err != nil {
		return preview, err
	}
	return preview, nil
}

// MaxRetiredDeviceDeletionScopes bounds DeviceDeletionScopes and
// RetiredCorrectionScopes. A device is recorded in one network; more than one
// candidate is refused.
const MaxRetiredDeviceDeletionScopes = 2

// DeviceDeletionScopes lists every network that names the device: through its
// linked evidence in either format, a merge or split, or a deletion that is
// not complete. It reads one snapshot on the read-only pool, writes nothing and
// returns at most MaxRetiredDeviceDeletionScopes+1 scope IDs, sorted.
func (s *Store) DeviceDeletionScopes(ctx context.Context, deviceID string) ([]string, error) {
	if s == nil || s.gatewayHistoryDB == nil {
		return nil, fmt.Errorf("storage is unavailable")
	}
	if err := validateQueryID("device id", deviceID); err != nil {
		return nil, err
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin deletion scope read: %w", err)
	}
	defer tx.Rollback()
	return deviceScopeIDs(ctx, tx, deviceID)
}

// deviceScopeIDs is DeviceDeletionScopes in the caller's transaction.
func deviceScopeIDs(ctx context.Context, tx *sql.Tx, deviceID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT scope_id FROM (
		SELECT c.scope_id FROM device_claim_links l JOIN identity_claims c ON c.id=l.claim_id WHERE l.device_id=?
		UNION SELECT s.scope_id FROM evidence_batch_identity_routes r INDEXED BY evidence_batch_identity_device
			JOIN evidence_batch_identity_groups g ON g.id=r.group_id JOIN evidence_batch_sources s ON s.id=g.source_id
			WHERE r.device_id=?
		UNION SELECT scope_id FROM device_identity_merges WHERE source_device_id=? OR target_device_id=?
		UNION SELECT scope_id FROM device_identity_splits WHERE source_device_id=? OR target_device_id=?
		UNION SELECT scope_id FROM device_deletions WHERE device_id=? AND state<>'complete')
		ORDER BY scope_id LIMIT ?`, deviceID, deviceID, deviceID, deviceID, deviceID, deviceID, deviceID, MaxRetiredDeviceDeletionScopes+1)
	if err != nil {
		return nil, fmt.Errorf("read deletion scopes: %w", err)
	}
	defer rows.Close()
	var scopes []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		scopes = append(scopes, id)
	}
	return scopes, rows.Err()
}

// RetiredCorrectionScopes lists the retired Device Watch networks that hold a
// merge whose source is sourceDeviceID, or a split of observationID; exactly
// one of the two is given. It returns at most MaxRetiredDeviceDeletionScopes+1
// scope IDs, sorted, and writes nothing.
func (s *Store) RetiredCorrectionScopes(ctx context.Context, sourceDeviceID, observationID string) ([]string, error) {
	if s == nil || s.gatewayHistoryDB == nil {
		return nil, fmt.Errorf("storage is unavailable")
	}
	query, key := `SELECT scope_id FROM device_identity_merges WHERE source_device_id=?`, sourceDeviceID
	if observationID != "" {
		query, key = `SELECT scope_id FROM device_identity_splits WHERE observation_id=?`, observationID
	}
	if (sourceDeviceID == "") == (observationID == "") {
		return nil, fmt.Errorf("give a source device or an observation")
	}
	if err := validateQueryID("correction key", key); err != nil {
		return nil, err
	}
	rows, err := s.gatewayHistoryDB.QueryContext(ctx, `SELECT n.id FROM network_scopes n WHERE n.retired_at_ns IS NOT NULL
		AND n.kind='lan' AND json_type(n.metadata,'$.device_watch')='object' AND n.id IN (`+query+`)
		ORDER BY n.id LIMIT ?`, key, MaxRetiredDeviceDeletionScopes+1)
	if err != nil {
		return nil, fmt.Errorf("read retired correction scopes: %w", err)
	}
	defer rows.Close()
	var scopes []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		scopes = append(scopes, id)
	}
	return scopes, rows.Err()
}

// deviceDeletionCorrections lists merges and splits, in any scope, that name
// the device. Both tables are bounded per scope; the listing is bounded too.
func deviceDeletionCorrections(ctx context.Context, tx *sql.Tx, deviceID string) ([]DeviceDeletionCorrection, error) {
	const limit = 2 * MaxDeviceMergesPerScope
	rows, err := tx.QueryContext(ctx, `SELECT 'merge',scope_id,source_device_id,target_device_id,'' FROM device_identity_merges
		WHERE source_device_id=? OR target_device_id=?
		UNION ALL SELECT 'split',scope_id,source_device_id,target_device_id,observation_id FROM device_identity_splits
		WHERE source_device_id=? OR target_device_id=?
		ORDER BY 1,2,3,4,5 LIMIT ?`, deviceID, deviceID, deviceID, deviceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []DeviceDeletionCorrection
	for rows.Next() {
		var c DeviceDeletionCorrection
		if err := rows.Scan(&c.Kind, &c.ScopeID, &c.SourceDeviceID, &c.TargetDeviceID, &c.ObservationID); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

// currentDeviceAddresses returns, for each IP family, the addresses of the
// device's most recent evidence. Earlier addresses are not named.
func currentDeviceAddresses(evidence []DeviceIdentityEvidence) []string {
	latest := map[domain.ClaimKind]time.Time{}
	for _, e := range evidence {
		if (e.Kind == domain.ClaimIPv4 || e.Kind == domain.ClaimIPv6) && e.ObservedAt.After(latest[e.Kind]) {
			latest[e.Kind] = e.ObservedAt
		}
	}
	seen := map[string]bool{}
	result := make([]string, 0, 2)
	for _, e := range evidence {
		if at, ok := latest[e.Kind]; ok && e.ObservedAt.Equal(at) && !seen[e.Value] {
			seen[e.Value] = true
			result = append(result, e.Value)
		}
	}
	sort.Strings(result)
	return result
}

// deviceHardwareAddresses returns every hardware address linked to the
// device, in both formats and every scope, normalized and sorted.
func deviceHardwareAddresses(ctx context.Context, tx *sql.Tx, deviceID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT CAST(substr(CAST(value AS BLOB),1,513) AS TEXT) FROM (
		SELECT c.value FROM device_claim_links l JOIN identity_claims c ON c.id=l.claim_id WHERE l.device_id=? AND c.kind='mac'
		UNION SELECT value FROM evidence_batch_identity_routes INDEXED BY evidence_batch_identity_device WHERE device_id=? AND kind='mac')
		LIMIT ?`, deviceID, deviceID, MaxDeviceDeletionHardwareAddresses+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		normalized, err := domain.NormalizeClaimValue(domain.ClaimMAC, value)
		if err != nil {
			return nil, ErrEvidenceBatchData
		}
		set[normalized] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(set) > MaxDeviceDeletionHardwareAddresses {
		return nil, ErrDeviceDeletionAddressLimit
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result, nil
}

func addressSet(values []string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[v] = true
	}
	return set
}

// countDeviceDeletionEvidence counts linked observations and claims without
// decoding batches. Every record in a batch carries its group's routes, so a
// batch contributes its entries times its routes to the device.
func countDeviceDeletionEvidence(ctx context.Context, tx *sql.Tx, deviceID string, preview *DeviceDeletionPreview) error {
	var claims, observations int
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM (SELECT DISTINCT claim_id FROM device_claim_links WHERE device_id=? LIMIT ?)),
		(SELECT count(*) FROM (SELECT DISTINCT c.source_observation_id FROM device_claim_links l JOIN identity_claims c ON c.id=l.claim_id
		 WHERE l.device_id=? AND c.source_observation_id IS NOT NULL LIMIT ?))`,
		deviceID, deviceDeletionPreviewCap+1, deviceID, deviceDeletionPreviewCap+1).Scan(&claims, &observations); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT b.entries,
		(SELECT count(*) FROM evidence_batch_lookup k WHERE k.batch_id=b.id),
		(SELECT count(*) FROM evidence_batch_identity_routes r WHERE r.group_id=b.identity_group AND r.device_id=?)
		FROM evidence_batches b WHERE b.identity_group IN
		(SELECT group_id FROM evidence_batch_identity_routes INDEXED BY evidence_batch_identity_device WHERE device_id=?)
		LIMIT ?`, deviceID, deviceID, deviceDeletionPreviewCap+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	batches := 0
	for rows.Next() {
		var entries, lookups, routes int
		if err := rows.Scan(&entries, &lookups, &routes); err != nil {
			return err
		}
		batches++
		observations += lookups
		claims += entries * routes
	}
	if err := rows.Err(); err != nil {
		return err
	}
	preview.Observations, preview.Claims = observations, claims
	preview.CountsAtLeast = batches > deviceDeletionPreviewCap || claims > deviceDeletionPreviewCap || observations > deviceDeletionPreviewCap
	return nil
}

// deviceDeletionSettings names saved checks and the automatic-check
// authorization in the scope whose target is one of the current addresses.
//
// In a retired network the saved checks are no longer run, but their targets
// and history stay: it names those that were not retired themselves, and the
// automatic-check authorization that the network's retirement revoked.
func deviceDeletionSettings(ctx context.Context, tx *sql.Tx, scopeID string, scopeRetired bool, addresses []string) ([]DeviceDeletionSetting, error) {
	current := map[netip.Addr]bool{}
	for _, value := range addresses {
		if addr, err := netip.ParseAddr(value); err == nil {
			current[addr.Unmap().WithZone("")] = true
		}
	}
	if len(current) == 0 {
		return nil, nil
	}
	matches := func(addr netip.Addr) bool { return current[addr.Unmap().WithZone("")] }
	var result []DeviceDeletionSetting
	resolvers, err := listScopeResolverConfigurations(ctx, tx, scopeID, scopeRetired)
	if err != nil {
		return nil, err
	}
	for _, item := range resolvers {
		config := item.Disclosure()
		if matches(config.Endpoint.Addr()) {
			result = append(result, DeviceDeletionSetting{Kind: DeviceDeletionSettingResolver, ID: config.Selection.ID})
		}
	}
	https, err := listScopeHTTPSConfigurations(ctx, tx, scopeID, scopeRetired)
	if err != nil {
		return nil, err
	}
	for _, item := range https {
		config := item.Disclosure()
		if matches(config.Endpoint.Addr()) {
			result = append(result, DeviceDeletionSetting{Kind: DeviceDeletionSettingHTTPS, ID: config.Selection.ID})
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,gateway FROM automatic_check_authorizations
		WHERE scope_id=? AND (revoked_at_ns IS NULL OR (? AND revoked_reason='scope-retired')) ORDER BY id LIMIT 2`, scopeID, scopeRetired)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, gateway string
		if err := rows.Scan(&id, &gateway); err != nil {
			return nil, err
		}
		if addr, err := netip.ParseAddr(gateway); err == nil && matches(addr) {
			result = append(result, DeviceDeletionSetting{Kind: DeviceDeletionSettingAutomaticGateway, ID: id})
		}
	}
	return result, rows.Err()
}

type deviceDeletionWork struct {
	deviceID, scopeID string
	state             DeviceDeletionState
	macs              []string
}

func loadDeviceDeletionWork(ctx context.Context, tx *sql.Tx, deviceID string, now time.Time) (deviceDeletionWork, bool, error) {
	var work deviceDeletionWork
	var state string
	var addresses sql.NullString
	var row *sql.Row
	if deviceID != "" {
		row = tx.QueryRowContext(ctx, `SELECT device_id,scope_id,state,hardware_addresses FROM device_deletions WHERE device_id=?`, deviceID)
	} else {
		row = tx.QueryRowContext(ctx, `SELECT device_id,scope_id,state,hardware_addresses FROM device_deletions
			WHERE state IN ('pending','stuck') AND next_attempt_at_ns<=? ORDER BY next_attempt_at_ns,device_id LIMIT 1`, now.UnixNano())
	}
	err := row.Scan(&work.deviceID, &work.scopeID, &state, &addresses)
	if errors.Is(err, sql.ErrNoRows) {
		return work, false, nil
	}
	if err != nil {
		return work, false, err
	}
	work.state = DeviceDeletionState(state)
	if work.state == DeviceDeletionComplete {
		return work, true, nil
	}
	// From here the record is found, and invalid data is reported with it so
	// the caller can mark it stuck by its stored key.
	if validateQueryID("device id", work.deviceID) != nil || validateQueryID("scope id", work.scopeID) != nil {
		return work, true, ErrEvidenceBatchData
	}
	if !addresses.Valid || json.Unmarshal([]byte(addresses.String), &work.macs) != nil || len(work.macs) > MaxDeviceDeletionHardwareAddresses {
		return work, true, ErrEvidenceBatchData
	}
	for _, mac := range work.macs {
		if normalized, err := domain.NormalizeClaimValue(domain.ClaimMAC, mac); err != nil || normalized != mac {
			return work, true, ErrEvidenceBatchData
		}
	}
	return work, true, nil
}

// deviceDeletionBusy marks a busy or locked database as ErrDeviceDeletionBusy.
func deviceDeletionBusy(err error) error {
	if isSQLiteBusy(err) {
		return fmt.Errorf("%w: %w", ErrDeviceDeletionBusy, err)
	}
	return err
}

func classifyDeviceDeletionError(err error) DeviceDeletionErrorClass {
	switch {
	case errors.Is(err, ErrEvidenceBatchQueryLimit):
		return DeviceDeletionWorkBudget
	case errors.Is(err, ErrEvidenceBatchData), errors.Is(err, ErrEvidenceBatchFormat), errors.Is(err, ErrEvidenceBatchLimit):
		return DeviceDeletionCorruptEvidence
	default:
		return DeviceDeletionStorageError
	}
}

func markDeviceDeletionStuck(ctx context.Context, conn *sql.Conn, deviceID string, class DeviceDeletionErrorClass, now time.Time) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var attempts int
	if err := tx.QueryRowContext(ctx, `SELECT attempts FROM device_deletions WHERE device_id=? AND state IN ('pending','stuck')`, deviceID).Scan(&attempts); err != nil {
		return err
	}
	attempts++
	delay := deviceDeletionBaseBackoff
	for i := 1; i < attempts && delay < deviceDeletionMaxBackoff; i++ {
		delay *= 2
	}
	delay = min(delay, deviceDeletionMaxBackoff)
	if _, err := tx.ExecContext(ctx, `UPDATE device_deletions SET state='stuck',error_class=?,attempts=?,next_attempt_at_ns=?
		WHERE device_id=? AND state IN ('pending','stuck')`, string(class), attempts, now.Add(delay).UnixNano(), deviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// runDeviceDeletionWork removes one bounded step of evidence. It reports done
// only when no link or route names the device, no legacy claim linked to it
// remains, and a complete scan of the scope's unlinked evidence found no claim
// carrying a recorded hardware address left after this step.
func runDeviceDeletionWork(ctx context.Context, tx *sql.Tx, work deviceDeletionWork) (DeviceDeletionCounts, bool, error) {
	var total DeviceDeletionCounts
	if err := requireEvidenceBatchForeignKeys(ctx, tx); err != nil {
		return total, false, err
	}
	removed := make([]string, 0)
	add := func(r deviceDeletionRemoval) {
		total.Observations += r.counts.Observations
		total.Claims += r.counts.Claims
		total.Links += r.counts.Links
		removed = append(removed, r.observations...)
	}
	linked, more, err := removeLinkedBatchEvidence(ctx, tx, work.deviceID, deviceDeletionStepBatches)
	if err != nil {
		return total, false, err
	}
	add(linked)
	legacy, legacyMore, err := removeLinkedLegacyEvidence(ctx, tx, work.deviceID, deviceDeletionStepLegacy)
	if err != nil {
		return total, false, err
	}
	add(legacy)
	more = more || legacyMore
	if !more {
		unlinkedLegacy, legacyMore, err := removeUnlinkedLegacyEvidence(ctx, tx, work.scopeID, work.macs, deviceDeletionStepLegacy)
		if err != nil {
			return total, false, err
		}
		add(unlinkedLegacy)
		unlinked, err := processUnlinkedDeviceEvidence(ctx, tx, work.scopeID, addressSet(work.macs), true)
		if err != nil {
			return total, false, err
		}
		add(unlinked)
		more = legacyMore || unlinked.more
	}
	findings, err := removeDeviceDeletionFindings(ctx, tx, removed)
	if err != nil {
		return total, false, err
	}
	total.Findings = findings
	if more {
		return total, false, nil
	}
	var remaining bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM evidence_batch_identity_routes WHERE device_id=?)
		OR EXISTS(SELECT 1 FROM device_claim_links WHERE device_id=?)`, work.deviceID, work.deviceID).Scan(&remaining); err != nil {
		return total, false, err
	}
	if remaining {
		return total, false, ErrEvidenceBatchData
	}
	return total, true, nil
}

func finishDeviceDeletion(ctx context.Context, tx *sql.Tx, work deviceDeletionWork, step DeviceDeletionCounts, now time.Time, auditExpiry int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM devices WHERE id=? AND retired_at_ns IS NOT NULL`, work.deviceID); err != nil {
		return wrapWrite("delete device", err)
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM devices WHERE id=?)`, work.deviceID).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrEvidenceBatchData
	}
	result, err := tx.ExecContext(ctx, `UPDATE device_deletions SET state='complete',hardware_addresses=NULL,error_class=NULL,
		attempts=0,next_attempt_at_ns=?,completed_at_ns=max(?,requested_at_ns),audit_expires_at_ns=max(?,requested_at_ns+1),
		removed_observations=removed_observations+?,removed_claims=removed_claims+?,removed_links=removed_links+?,removed_findings=removed_findings+?
		WHERE device_id=? AND state IN ('pending','stuck')`, now.UnixNano(), now.UnixNano(), auditExpiry,
		step.Observations, step.Claims, step.Links, step.Findings, work.deviceID)
	if err != nil {
		return wrapWrite("complete device deletion", err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrEvidenceBatchData, err)
	}
	var counts DeviceDeletionCounts
	if err := tx.QueryRowContext(ctx, `SELECT removed_observations,removed_claims,removed_links,removed_findings FROM device_deletions WHERE device_id=?`, work.deviceID).
		Scan(&counts.Observations, &counts.Claims, &counts.Links, &counts.Findings); err != nil {
		return err
	}
	return appendDeviceDeletionAudit(ctx, tx, now, auditExpiry, map[string]any{
		"state": "complete", "scope_id": work.scopeID, "device_id": work.deviceID,
		"removed_observations": counts.Observations, "removed_claims": counts.Claims,
		"removed_links": counts.Links, "removed_findings": counts.Findings,
	})
}

func appendDeviceDeletionAudit(ctx context.Context, tx *sql.Tx, now time.Time, expiresAt int64, fields map[string]any) error {
	fields["schema_version"] = 1
	payload, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	id, err := randomID("audit.device-deletion")
	if err != nil {
		return err
	}
	event := domain.AuditEvent{ID: id, Kind: DeviceDeletionAuditKind, Actor: "local-os-user", OccurredAt: now, SchemaVersion: 1, Payload: payload, Retention: domain.RetentionAudit}
	if fields["state"] == "complete" {
		event.Actor = "controller"
	}
	if err := domain.ValidateAuditEvent(event); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_events(id,kind,actor,occurred_at_ns,schema_version,payload,retention_class,expires_at_ns)
		VALUES(?,?,?,?,?,?,?,?)`, id, event.Kind, event.Actor, now.UnixNano(), event.SchemaVersion, string(payload), event.Retention, expiresAt)
	return wrapWrite("insert device deletion audit", err)
}

type deviceDeletionRemoval struct {
	counts       DeviceDeletionCounts
	records      int
	observations []string
	more         bool
}

// removeDeviceFromBatchRecords removes whole observations from records that
// link to the device or, when macs is set, unlinked records carrying one of
// its hardware addresses. A targeted record loses its links to the device and
// every claim no other link names; if no claim is left, the record and its
// observation go. Records linked to other devices keep those claims, links
// and the observation exactly.
func removeDeviceFromBatchRecords(records []EvidenceBatchRecord, deviceID string, macs map[string]bool) ([]EvidenceBatchRecord, deviceDeletionRemoval, bool, error) {
	var removal deviceDeletionRemoval
	retained := make([]EvidenceBatchRecord, 0, len(records))
	changed := false
	for _, r := range records {
		targeted := false
		for _, l := range r.Links {
			if l.DeviceID == deviceID {
				targeted = true
			}
		}
		if !targeted && macs != nil && len(r.Links) == 0 {
			for _, c := range r.Claims {
				if c.Claim.Kind != domain.ClaimMAC {
					continue
				}
				value, err := domain.NormalizeClaimValue(c.Claim.Kind, c.Claim.Value)
				if err != nil {
					return nil, removal, false, ErrEvidenceBatchData
				}
				if macs[value] {
					targeted = true
				}
			}
		}
		if !targeted {
			retained = append(retained, r)
			continue
		}
		changed = true
		removal.records++
		links := make([]domain.DeviceClaimLink, 0, len(r.Links))
		linked := map[string]bool{}
		for _, l := range r.Links {
			if l.DeviceID == deviceID {
				removal.counts.Links++
				continue
			}
			links = append(links, l)
			linked[l.ClaimID] = true
		}
		claims := make([]RetainedIdentityClaim, 0, len(r.Claims))
		for _, c := range r.Claims {
			if !linked[c.Claim.ID] {
				removal.counts.Claims++
				continue
			}
			claims = append(claims, c)
		}
		if len(claims) == 0 {
			if r.Observation != nil {
				removal.counts.Observations++
				removal.observations = append(removal.observations, r.Observation.ID)
			}
			continue
		}
		r.Claims, r.Links = claims, links
		retained = append(retained, r)
	}
	return retained, removal, changed, nil
}

// removeLinkedBatchEvidence rewrites up to limit batches routed to the device.
func removeLinkedBatchEvidence(ctx context.Context, tx *sql.Tx, deviceID string, limit int) (deviceDeletionRemoval, bool, error) {
	var total deviceDeletionRemoval
	first := true
	var cursor int64
	for rewritten := 0; ; rewritten++ {
		var b evidenceBatchCandidate
		var scope string
		err := tx.QueryRowContext(ctx, batchDeviceDeleteCandidateSQL, deviceID, first, cursor).Scan(&b.ID, &b.SourceID, &b.GroupID, &b.Entries, &b.NextExpiry, &b.FirstClaim, &b.LastClaim, &b.LastClaimExpiry, &b.Data, &b.Sensor, &b.Stream, &scope)
		if errors.Is(err, sql.ErrNoRows) {
			return total, false, nil
		}
		if err != nil {
			return total, false, err
		}
		if rewritten >= limit {
			return total, true, nil
		}
		records, err := b.records(ctx, tx, scope)
		if err != nil {
			return total, false, err
		}
		if err := validateEvidenceBatchObservationBounds(ctx, tx, b.ID, records); err != nil {
			return total, false, err
		}
		retained, removal, changed, err := removeDeviceFromBatchRecords(records, deviceID, nil)
		if err != nil {
			return total, false, err
		}
		if !changed {
			// The group routes this device, so some record must link it.
			return total, false, ErrEvidenceBatchData
		}
		if err := rewriteEvidenceBatchRecords(ctx, tx, b.ID, b.SourceID, b.GroupID, retained); err != nil {
			return total, false, err
		}
		mergeDeviceDeletionRemoval(&total, removal)
		first, cursor = false, b.ID
	}
}

func mergeDeviceDeletionRemoval(total *deviceDeletionRemoval, r deviceDeletionRemoval) {
	total.counts.Observations += r.counts.Observations
	total.counts.Claims += r.counts.Claims
	total.counts.Links += r.counts.Links
	total.records += r.records
	total.observations = append(total.observations, r.observations...)
}

// processUnlinkedDeviceEvidence scans every batch of each unlinked group
// (routing "[]") of every source in the scope for records carrying one of the
// hardware addresses. With apply, it removes them, rewriting at most
// deviceDeletionStepBatches batches; more reports remaining matches. Without
// apply, it only counts. Inspecting more than the scan budget fails with
// ErrEvidenceBatchQueryLimit and no partial result.
func processUnlinkedDeviceEvidence(ctx context.Context, tx *sql.Tx, scopeID string, macs map[string]bool, apply bool) (deviceDeletionRemoval, error) {
	var total deviceDeletionRemoval
	if len(macs) == 0 {
		return total, nil
	}
	var last sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(id) FROM evidence_batches`).Scan(&last); err != nil || !last.Valid {
		return total, err
	}
	groups, err := unlinkedEvidenceGroups(ctx, tx, scopeID)
	if err != nil {
		return total, err
	}
	inspected, rewritten := 0, 0
	for _, group := range groups {
		var cursor int64
		for {
			var b evidenceBatchCandidate
			var scope string
			err := tx.QueryRowContext(ctx, unlinkedBatchCandidateSQL, group, cursor, last.Int64).Scan(&b.ID, &b.SourceID, &b.GroupID, &b.Entries, &b.NextExpiry, &b.FirstClaim, &b.LastClaim, &b.LastClaimExpiry, &b.Data, &b.Sensor, &b.Stream, &scope)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return deviceDeletionRemoval{}, err
			}
			if inspected >= deviceDeletionUnlinkedScanBatches {
				return deviceDeletionRemoval{}, ErrEvidenceBatchQueryLimit
			}
			inspected++
			cursor = b.ID
			if scope != scopeID {
				return deviceDeletionRemoval{}, ErrEvidenceBatchData
			}
			records, err := b.records(ctx, tx, scope)
			if err != nil {
				return deviceDeletionRemoval{}, err
			}
			retained, removal, changed, err := removeDeviceFromBatchRecords(records, "", macs)
			if err != nil {
				return deviceDeletionRemoval{}, err
			}
			if !changed {
				continue
			}
			if !apply {
				mergeDeviceDeletionRemoval(&total, removal)
				continue
			}
			if rewritten >= deviceDeletionStepBatches {
				total.more = true
				continue
			}
			if err := validateEvidenceBatchObservationBounds(ctx, tx, b.ID, records); err != nil {
				return deviceDeletionRemoval{}, err
			}
			if err := rewriteEvidenceBatchRecords(ctx, tx, b.ID, b.SourceID, b.GroupID, retained); err != nil {
				return deviceDeletionRemoval{}, err
			}
			rewritten++
			mergeDeviceDeletionRemoval(&total, removal)
		}
	}
	return total, nil
}

// Batches of one identity group, in ID order, through the group index. Batch
// IDs at or below the frozen upper bound only: a rewrite that repartitions
// allocates new IDs, and those records were already checked.
const unlinkedBatchCandidateSQL = `SELECT b.id,b.source_id,b.identity_group,b.entries,b.next_expiry_ns,
 b.first_claim_ns,b.last_claim_ns,b.last_claim_expiry_ns,
 CASE WHEN length(b.data)<=1048576 THEN b.data ELSE NULL END,
 CAST(substr(CAST(s.sensor_id AS BLOB),1,513) AS TEXT),CAST(substr(CAST(s.stream AS BLOB),1,513) AS TEXT),
 CAST(substr(CAST(s.scope_id AS BLOB),1,129) AS TEXT)
 FROM evidence_batches b INDEXED BY evidence_batches_identity_group JOIN evidence_batch_sources s ON s.id=b.source_id
 WHERE b.identity_group=? AND b.id>? AND b.id<=? ORDER BY b.id LIMIT 1`

func unlinkedEvidenceGroups(ctx context.Context, tx *sql.Tx, scopeID string) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT g.id FROM evidence_batch_sources s
		JOIN evidence_batch_identity_groups g ON g.source_id=s.id AND g.routing=?
		WHERE s.scope_id=? ORDER BY g.id LIMIT ?`, []byte("[]"), scopeID, deviceDeletionUnlinkedScanBatches+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		groups = append(groups, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(groups) > deviceDeletionUnlinkedScanBatches {
		return nil, ErrEvidenceBatchQueryLimit
	}
	return groups, nil
}

type legacyDeviceClaim struct {
	claimID       string
	observationID sql.NullString
}

// removeLinkedLegacyEvidence removes up to limit legacy claims linked to the
// device, whole observation by whole observation.
func removeLinkedLegacyEvidence(ctx context.Context, tx *sql.Tx, deviceID string, limit int) (deviceDeletionRemoval, bool, error) {
	claims, more, err := queryLegacyDeviceClaims(ctx, tx, limit, `SELECT DISTINCT c.id,c.source_observation_id
		FROM device_claim_links l JOIN identity_claims c ON c.id=l.claim_id WHERE l.device_id=? ORDER BY c.id LIMIT ?`, deviceID)
	if err != nil {
		return deviceDeletionRemoval{}, false, err
	}
	removal, err := removeLegacyClaims(ctx, tx, deviceID, claims)
	return removal, more, err
}

// legacyUnlinkedDeviceClaims lists legacy claims in the scope that carry one
// of the hardware addresses and have no link at all.
func legacyUnlinkedDeviceClaims(ctx context.Context, tx *sql.Tx, scopeID string, macs []string, limit int) ([]legacyDeviceClaim, bool, error) {
	var result []legacyDeviceClaim
	for _, mac := range macs {
		claims, more, err := queryLegacyDeviceClaims(ctx, tx, limit-len(result), `SELECT c.id,c.source_observation_id FROM identity_claims c
			WHERE c.scope_id=? AND c.kind='mac' AND c.value=? AND NOT EXISTS(SELECT 1 FROM device_claim_links l WHERE l.claim_id=c.id)
			ORDER BY c.id LIMIT ?`, scopeID, mac)
		if err != nil {
			return nil, false, err
		}
		result = append(result, claims...)
		if more || len(result) >= limit {
			return result, true, nil
		}
	}
	return result, false, nil
}

func removeUnlinkedLegacyEvidence(ctx context.Context, tx *sql.Tx, scopeID string, macs []string, limit int) (deviceDeletionRemoval, bool, error) {
	claims, more, err := legacyUnlinkedDeviceClaims(ctx, tx, scopeID, macs, limit)
	if err != nil {
		return deviceDeletionRemoval{}, false, err
	}
	removal, err := removeLegacyClaims(ctx, tx, "", claims)
	return removal, more, err
}

func queryLegacyDeviceClaims(ctx context.Context, tx *sql.Tx, limit int, query string, args ...any) ([]legacyDeviceClaim, bool, error) {
	if limit < 1 {
		return nil, true, nil
	}
	rows, err := tx.QueryContext(ctx, query, append(args, limit+1)...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var claims []legacyDeviceClaim
	for rows.Next() {
		var c legacyDeviceClaim
		if err := rows.Scan(&c.claimID, &c.observationID); err != nil {
			return nil, false, err
		}
		claims = append(claims, c)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(claims) > limit {
		return claims[:limit], true, nil
	}
	return claims, false, nil
}

// removeLegacyClaims removes whole legacy observations: for each observation
// that supplied a selected claim, its links to the device and then every
// claim of it that no other link names; the observation goes once no claim is
// left. A claim whose observation already expired is handled on its own.
// deviceID is empty for unlinked claims.
func removeLegacyClaims(ctx context.Context, tx *sql.Tx, deviceID string, claims []legacyDeviceClaim) (deviceDeletionRemoval, error) {
	var removal deviceDeletionRemoval
	exec := func(query string, args ...any) (int, error) {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		return int(n), err
	}
	done := map[string]bool{}
	for _, c := range claims {
		if !c.observationID.Valid {
			links, err := exec(`DELETE FROM device_claim_links WHERE device_id=? AND claim_id=?`, deviceID, c.claimID)
			if err != nil {
				return removal, err
			}
			n, err := exec(`DELETE FROM identity_claims WHERE id=? AND NOT EXISTS(SELECT 1 FROM device_claim_links WHERE claim_id=?)`, c.claimID, c.claimID)
			if err != nil {
				return removal, err
			}
			removal.counts.Links += links
			removal.counts.Claims += n
			continue
		}
		observation := c.observationID.String
		if done[observation] {
			continue
		}
		done[observation] = true
		links, err := exec(`DELETE FROM device_claim_links WHERE device_id=? AND claim_id IN (SELECT id FROM identity_claims WHERE source_observation_id=?)`, deviceID, observation)
		if err != nil {
			return removal, err
		}
		n, err := exec(`DELETE FROM identity_claims WHERE source_observation_id=? AND NOT EXISTS(SELECT 1 FROM device_claim_links l WHERE l.claim_id=identity_claims.id)`, observation)
		if err != nil {
			return removal, err
		}
		removal.counts.Links += links
		removal.counts.Claims += n
		gone, err := exec(`DELETE FROM observations WHERE id=? AND NOT EXISTS(SELECT 1 FROM identity_claims WHERE source_observation_id=?)`, observation, observation)
		if err != nil {
			return removal, err
		}
		if gone == 1 {
			removal.counts.Observations++
			removal.observations = append(removal.observations, observation)
		}
	}
	return removal, nil
}

// removeDeviceDeletionFindings removes findings whose evidence names a
// removed observation. finding_evidence has no observation index, so the step
// scans it once, after refusing a table larger than its budget.
func removeDeviceDeletionFindings(ctx context.Context, tx *sql.Tx, observations []string) (int, error) {
	if len(observations) == 0 {
		return 0, nil
	}
	var rows int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM finding_evidence LIMIT ?)`, deviceDeletionFindingScanRows+1).Scan(&rows); err != nil {
		return 0, err
	}
	if rows > deviceDeletionFindingScanRows {
		return 0, ErrEvidenceBatchQueryLimit
	}
	ids, err := json.Marshal(observations)
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM findings WHERE id IN (SELECT finding_id FROM finding_evidence
		WHERE observation_id IN (SELECT value FROM json_each(?)))`, string(ids))
	if err != nil {
		return 0, wrapWrite("delete device findings", err)
	}
	n, err := result.RowsAffected()
	return int(n), err
}
