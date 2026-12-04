package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

type identityQueryWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// LegacyRepairStore confines reconciliation to the original retained observation
// and the caller's transaction. It never replaces the observation or commits.
type LegacyRepairStore struct {
	tx        *sql.Tx
	original  domain.Observation
	reader    *MixedIdentitySnapshot
	retention map[domain.RetentionClass]time.Duration
	claims    map[string]bool
}

// NewLegacyRepairStore resolves the immutable source tuple, ignoring retry IDs,
// payloads and timestamps. Missing/expired originals return false without repair,
// and so does an original that belongs to a device being deleted (see
// legacyOriginalBeingDeleted): its deletion, not a repair, handles it.
// The owner must roll back any error and use a dedicated transaction connection.
func NewLegacyRepairStore(ctx context.Context, tx *sql.Tx, limits Limits, retry domain.Observation) (*LegacyRepairStore, bool, error) {
	if tx == nil {
		return nil, false, ErrEvidenceBatchData
	}
	if err := domain.ValidateObservation(retry); err != nil {
		return nil, false, err
	}
	limits, err := normalizeLimits(limits)
	if err != nil {
		return nil, false, err
	}
	now := time.Now().UTC()
	var scope string
	if err := tx.QueryRowContext(ctx, `SELECT scope_id FROM sensors WHERE id=?`, retry.SensorID).Scan(&scope); err != nil {
		return nil, false, err
	}
	if scope != retry.ScopeID {
		return nil, false, ErrEvidenceBatchData
	}
	// A one-byte-over-limit prefix bounds text allocation while ensuring domain
	// validation rejects oversized values instead of accepting truncated evidence.
	text := func(column string) string { return "CAST(substr(CAST(" + column + " AS BLOB),1,513) AS TEXT)" }
	columns := []string{text("id"), text("scope_id"), text("sensor_id"), text("kind"), text("source_stream"), text("source_key"), text("source_event_id"), "source_time_ns", "ingested_at_ns", "schema_version", "confidence", text("attribution"), "CASE WHEN length(CAST(payload AS BLOB))<=65536 THEN payload ELSE NULL END", text("retention_class")}
	row := tx.QueryRowContext(ctx, "SELECT "+strings.Join(columns, ",")+` FROM observations WHERE scope_id=? AND sensor_id=? AND source_stream=? AND source_key=? AND expires_at_ns>?`, retry.ScopeID, retry.SensorID, retry.SourceStream, retry.SourceKey, now.UnixNano())
	original, err := scanObservation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := domain.ValidateObservation(original); err != nil {
		return nil, false, err
	}
	deleting, err := legacyOriginalBeingDeleted(ctx, tx, original)
	if err != nil || deleting {
		return nil, false, err
	}
	reader, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		return nil, false, err
	}
	return &LegacyRepairStore{tx: tx, original: original, reader: reader, retention: limits.Retention, claims: map[string]bool{}}, true, nil
}
func (s *LegacyRepairStore) Observation() domain.Observation {
	return cloneBatchObservation(s.original)
}
func (s *LegacyRepairStore) FindRecentDevicesByClaim(ctx context.Context, scope string, kind domain.ClaimKind, value string, since, until time.Time) ([]domain.Device, error) {
	if scope != s.original.ScopeID {
		return nil, ErrEvidenceBatchData
	}
	return s.reader.FindRecentDevicesByClaim(ctx, scope, kind, value, since, until)
}
func (s *LegacyRepairStore) EnsureDevice(ctx context.Context, d domain.Device) error {
	at := s.original.IngestedAt
	if s.original.SourceTime != nil {
		at = *s.original.SourceTime
	}
	if !d.CreatedAt.Equal(at) || d.UserLabel != "" || d.RetiredAt != nil {
		return ErrEvidenceBatchData
	}
	return ensureIdentityDevice(ctx, s.tx, d)
}
func (s *LegacyRepairStore) EnsureIdentityClaim(ctx context.Context, c domain.IdentityClaim) (string, error) {
	if c.ScopeID != s.original.ScopeID || c.SourceSensorID != s.original.SensorID || c.SourceObservationID != s.original.ID || len(s.claims) >= EvidenceBatchMaxAssociations {
		return "", ErrEvidenceBatchData
	}
	id, err := ensureIdentityClaim(ctx, s.tx, c, func(class domain.RetentionClass) (int64, error) {
		duration, ok := s.retention[class]
		if !ok || duration <= 0 {
			return 0, ErrEvidenceBatchData
		}
		at := time.Now().UTC().Add(duration)
		if !batchTimeFits(at) {
			return 0, ErrEvidenceBatchData
		}
		return at.UnixNano(), nil
	})
	if err == nil {
		s.claims[id] = true
	}
	return id, err
}
func (s *LegacyRepairStore) EnsureDeviceClaimLink(ctx context.Context, l domain.DeviceClaimLink) error {
	if l.EvidenceObservationID != s.original.ID || !s.claims[l.ClaimID] {
		return ErrEvidenceBatchData
	}
	return ensureIdentityLink(ctx, s.tx, l)
}

// legacyOriginalBeingDeleted reports whether a retained legacy original
// belongs to a device whose deletion was accepted: a claim of it links to a
// retired device, or its hardware address (from a stored claim or the
// original payload) is recorded by a pending or stuck deletion in its scope.
// Repairing it would re-plan identity without the retired device and could
// link the old sighting to a new or another device, so the deletion worker
// would keep it. Such an original is left for the worker to remove.
func legacyOriginalBeingDeleted(ctx context.Context, tx *sql.Tx, original domain.Observation) (bool, error) {
	var retired bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM identity_claims c
		JOIN device_claim_links l ON l.claim_id=c.id JOIN devices d ON d.id=l.device_id
		WHERE c.source_observation_id=? AND d.retired_at_ns IS NOT NULL)`, original.ID).Scan(&retired); err != nil || retired {
		return retired, err
	}
	addresses := map[string]bool{}
	var payload struct {
		HardwareAddress string `json:"hardware_address"`
	}
	if json.Unmarshal(original.Payload, &payload) == nil {
		if value, err := domain.NormalizeClaimValue(domain.ClaimMAC, payload.HardwareAddress); err == nil {
			addresses[value] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT value FROM identity_claims WHERE source_observation_id=? AND kind='mac' LIMIT ?`, original.ID, EvidenceBatchMaxAssociations+1)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			rows.Close()
			return false, err
		}
		if normalized, err := domain.NormalizeClaimValue(domain.ClaimMAC, value); err == nil {
			addresses[normalized] = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	for address := range addresses {
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM device_deletions d, json_each(d.hardware_addresses) a
			WHERE d.scope_id=? AND d.state IN ('pending','stuck') AND a.value=?)`, original.ScopeID, address).Scan(&pending); err != nil || pending {
			return pending, err
		}
	}
	return false, nil
}
