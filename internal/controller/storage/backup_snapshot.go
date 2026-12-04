package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

const (
	// MaxBackupDevices bounds the labeled devices one backup holds.
	MaxBackupDevices = 1024
	// MaxBackupHardwareAddresses bounds the MAC addresses kept per device.
	MaxBackupHardwareAddresses = 8
	// maxBackupLabelCandidates bounds the labeled device rows inspected,
	// including labeled devices outside the enrolled scope.
	maxBackupLabelCandidates = 4 * MaxBackupDevices
)

var ErrBackupTooLarge = errors.New("too many labeled devices for one backup")

// BackupDevice is one labeled device as the Devices page shows it: the
// corrected identity (merges and splits applied) and its label, with the MAC
// addresses linked to it in retained evidence, most recently observed first.
type BackupDevice struct {
	ID                string
	Label             string
	HardwareAddresses []string
}

// BackupSnapshot is what a settings and label backup is built from. It holds
// no credentials, evidence, history, approvals, Device Watch enablement,
// sensors or secrets.
type BackupSnapshot struct {
	ReadAt        time.Time
	SchemaVersion int
	// Scope is the one active Device Watch enrollment, or nil. Without it
	// there are no devices or saved checks to export.
	Scope     *domain.NetworkScope
	Devices   []BackupDevice
	Resolvers []ResolverConfiguration
	HTTPS     []HTTPSConfiguration
}

// ReadBackupSnapshot reads everything a backup needs from one read-only
// snapshot on the read-only pool, so a concurrent label, merge, split, batch
// rewrite or settings change cannot split the backup across database states.
//
// Devices are the labeled, unretired devices that the corrected identity view
// shows in the enrolled scope, read through the same GetDeviceEvidenceDetail
// that authorizes a label change. A merge source is not exported; its target
// carries the merged evidence and its own label.
func (s *Store) ReadBackupSnapshot(ctx context.Context) (BackupSnapshot, error) {
	if s == nil || s.gatewayHistoryDB == nil || s.now == nil {
		return BackupSnapshot{}, fmt.Errorf("storage is unavailable")
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return BackupSnapshot{}, fmt.Errorf("begin backup snapshot: %w", err)
	}
	defer tx.Rollback()
	now := s.now().UTC()
	snapshot, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		return BackupSnapshot{}, err
	}
	result := BackupSnapshot{ReadAt: now, Devices: []BackupDevice{}, Resolvers: []ResolverConfiguration{}, HTTPS: []HTTPSConfiguration{}}
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&result.SchemaVersion); err != nil {
		return BackupSnapshot{}, fmt.Errorf("read storage schema version: %w", err)
	}
	scopes, err := listActiveDeviceWatchScopes(ctx, tx)
	if err != nil {
		return BackupSnapshot{}, err
	}
	if len(scopes) > 1 {
		return BackupSnapshot{}, fmt.Errorf("multiple active Device Watch scopes violate the v0.1 enrollment invariant")
	}
	if len(scopes) == 0 {
		return result, nil
	}
	scope := scopes[0]
	result.Scope = &scope
	if result.Devices, err = readBackupDevices(ctx, tx, snapshot, scope.ID, now); err != nil {
		return BackupSnapshot{}, err
	}
	if result.Resolvers, err = listActiveResolverConfigurations(ctx, tx, scope.ID); err != nil {
		return BackupSnapshot{}, err
	}
	if result.HTTPS, err = listActiveHTTPSConfigurations(ctx, tx, scope.ID); err != nil {
		return BackupSnapshot{}, err
	}
	return result, nil
}

func readBackupDevices(ctx context.Context, tx *sql.Tx, snapshot *MixedIdentitySnapshot, scopeID string, now time.Time) ([]BackupDevice, error) {
	merges, err := loadDeviceMerges(ctx, tx, scopeID)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM devices
		WHERE user_label IS NOT NULL AND user_label != '' AND retired_at_ns IS NULL
		ORDER BY id LIMIT ?`, maxBackupLabelCandidates+1)
	if err != nil {
		return nil, fmt.Errorf("list labeled devices: %w", err)
	}
	var candidates []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan labeled device: %w", err)
		}
		candidates = append(candidates, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("iterate labeled devices: %w", err)
	}
	if len(candidates) > maxBackupLabelCandidates {
		return nil, ErrBackupTooLarge
	}

	devices := make([]BackupDevice, 0, len(candidates))
	for _, id := range candidates {
		if merges.bySource[id] != "" {
			continue
		}
		detail, err := snapshot.GetDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: scopeID, DeviceID: id, AsOf: now, Limit: MaxDeviceDetailEvidence})
		if errors.Is(err, ErrDeviceEvidenceNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolve labeled device evidence: %w", err)
		}
		device := detail.Summary.Device
		if device.ID != id || device.RetiredAt != nil || device.UserLabel == "" {
			continue
		}
		if err := ValidateDeviceLabel(device.UserLabel); err != nil {
			return nil, fmt.Errorf("stored device label is invalid: %w", err)
		}
		addresses, err := backupHardwareAddresses(detail.Evidence)
		if err != nil {
			return nil, err
		}
		devices = append(devices, BackupDevice{ID: id, Label: device.UserLabel, HardwareAddresses: addresses})
		if len(devices) > MaxBackupDevices {
			return nil, ErrBackupTooLarge
		}
	}
	return devices, nil
}

// backupHardwareAddresses keeps the distinct MAC claims linked to the device
// in its retained evidence, most recently observed first, at most
// MaxBackupHardwareAddresses. A claim whose presence interval has ended still
// counts: a device that left the network an hour ago keeps its addresses.
func backupHardwareAddresses(evidence []DeviceIdentityEvidence) ([]string, error) {
	type observed struct {
		value string
		at    time.Time
	}
	var claims []observed
	for _, item := range evidence {
		if item.Kind != domain.ClaimMAC {
			continue
		}
		value, err := domain.NormalizeClaimValue(domain.ClaimMAC, item.Value)
		if err != nil {
			return nil, fmt.Errorf("retained hardware address is invalid")
		}
		claims = append(claims, observed{value: value, at: item.ObservedAt})
	}
	sort.SliceStable(claims, func(i, j int) bool {
		if !claims[i].at.Equal(claims[j].at) {
			return claims[i].at.After(claims[j].at)
		}
		return claims[i].value < claims[j].value
	})
	addresses := []string{}
	seen := map[string]bool{}
	for _, claim := range claims {
		if seen[claim.value] {
			continue
		}
		seen[claim.value] = true
		addresses = append(addresses, claim.value)
		if len(addresses) == MaxBackupHardwareAddresses {
			break
		}
	}
	return addresses, nil
}
