package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/httpsplan"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverplan"
)

// Restore bounds match the backup format (ADR 0009) and the active-selection
// bounds of the settings tables.
const (
	maxRestoreChecks = 16
	// The settings tables' insert guards: 16 active and 256 lifetime records
	// in one state directory, across every scope.
	maxActiveSettings   = 16
	maxLifetimeSettings = 256
)

var (
	// ErrBackupRestoreInput reports restore content outside the format's
	// bounds or rules. The caller decodes and validates the file first; this
	// is a second check, so it never names the offending value.
	ErrBackupRestoreInput = errors.New("backup restore content is invalid")
	// ErrBackupRestoreLowSpace refuses an apply before anything is written.
	ErrBackupRestoreLowSpace = errors.New("the state directory's disk is low on free space, or its free space cannot be read; nothing was restored")
)

// BackupRestoreOutcome is what restore does, or did, with one saved item.
type BackupRestoreOutcome string

const (
	// RestoreOutcomeRestore sets the label or creates the saved check.
	RestoreOutcomeRestore BackupRestoreOutcome = "restore"
	// RestoreOutcomeUnchanged: the matched device already has this label.
	RestoreOutcomeUnchanged BackupRestoreOutcome = "unchanged"
	// RestoreOutcomeConflict: the matched device has a different label,
	// which restore leaves alone.
	RestoreOutcomeConflict BackupRestoreOutcome = "conflict"
	// RestoreOutcomeAmbiguous: more than one current device could be meant.
	RestoreOutcomeAmbiguous BackupRestoreOutcome = "ambiguous"
	// RestoreOutcomeUnmatched: no current device matches.
	RestoreOutcomeUnmatched BackupRestoreOutcome = "unmatched"
	// RestoreOutcomeExists: an identical active selection is already saved.
	RestoreOutcomeExists BackupRestoreOutcome = "exists"
	// RestoreOutcomeDuplicate: the same settings appear earlier in the file.
	RestoreOutcomeDuplicate BackupRestoreOutcome = "duplicate"
	// RestoreOutcomeSkipped: the check cannot be restored; see the reason.
	RestoreOutcomeSkipped BackupRestoreOutcome = "skipped"
)

// Fixed reasons. They never carry a household value.
const (
	RestoreReasonNoEnrollment = "no-enrollment"
	// The enrolled network's stored binding is not one a saved check can
	// use today; the normal save path refuses it the same way.
	RestoreReasonInvalidEnrollment = "invalid-enrollment"
	RestoreReasonNoMatch           = "no-match"
	RestoreReasonSeveralDevices    = "several-devices"
	RestoreReasonSharedDevice      = "shared-device"
	RestoreReasonSettingsLimit     = "settings-limit"
)

// BackupRestoreMatch says how a saved label found its device.
type BackupRestoreMatch string

const (
	RestoreMatchDeviceID        BackupRestoreMatch = "device-id"
	RestoreMatchHardwareAddress BackupRestoreMatch = "hardware-address"
)

// BackupRestoreInput is the restorable content of a decoded, validated
// backup. Configurations carry no references; restore allocates new ones.
type BackupRestoreInput struct {
	Devices   []BackupDevice
	Resolvers []resolverplan.Configuration
	HTTPS     []httpsplan.Configuration
	// UsableForChecks reports whether saved checks can be created in the
	// enrolled scope, as the normal save path decides; nil allows any scope.
	UsableForChecks func(domain.NetworkScope) bool
}

// BackupRestoreLabel is the decision for one saved label.
type BackupRestoreLabel struct {
	Saved   BackupDevice
	Outcome BackupRestoreOutcome
	// DeviceID is the current device, for restore, unchanged and conflict.
	DeviceID  string
	MatchedBy BackupRestoreMatch
	// CurrentLabel is the label a conflicting device keeps.
	CurrentLabel string
	Reason       string
}

// BackupRestoreResolver is the decision for one saved DNS check.
type BackupRestoreResolver struct {
	Configuration resolverplan.Configuration
	Outcome       BackupRestoreOutcome
	Reason        string
	// SelectionID is set only after an apply created the selection.
	SelectionID string
}

// BackupRestoreHTTPS is the decision for one saved HTTPS check.
type BackupRestoreHTTPS struct {
	Configuration httpsplan.Configuration
	Outcome       BackupRestoreOutcome
	Reason        string
	SelectionID   string
}

// BackupRestorePlan is one restore decision over one database state. Preview
// and apply compute it with the same function; apply computes it again inside
// its write transaction and carries out exactly what it says.
type BackupRestorePlan struct {
	PlannedAt time.Time
	// Scope is the current active enrollment, or nil. Restore never creates,
	// changes or retires it.
	Scope     *domain.NetworkScope
	Labels    []BackupRestoreLabel
	Resolvers []BackupRestoreResolver
	HTTPS     []BackupRestoreHTTPS
	Applied   bool
}

// restoreStorageHealth reads free space before an apply; tests replace it.
var restoreStorageHealth = func(ctx context.Context, s *Store) (Health, error) { return s.Health(ctx) }

// PlanBackupRestore previews a restore from one read-only snapshot on the
// read-only pool. It writes nothing.
func (s *Store) PlanBackupRestore(ctx context.Context, input BackupRestoreInput) (BackupRestorePlan, error) {
	if s == nil || s.gatewayHistoryDB == nil || s.now == nil {
		return BackupRestorePlan{}, fmt.Errorf("storage is unavailable")
	}
	input, err := normalizeBackupRestoreInput(input)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return BackupRestorePlan{}, fmt.Errorf("begin backup restore preview: %w", err)
	}
	defer tx.Rollback()
	return planBackupRestore(ctx, tx, s.now().Round(0).UTC(), input)
}

// ApplyBackupRestore checks free space, then plans and writes the restore in
// one SQLite transaction on a dedicated writer connection. Labels go through the same
// authorization and audit as SetDeviceLabel and saved checks through the same
// creation path as resolver-save and the HTTPS settings save. Any failure
// rolls back everything.
//
// It never enrolls or retires a network, enables a capability, creates an
// automatic-check authorization or registers a sensor.
func (s *Store) ApplyBackupRestore(ctx context.Context, input BackupRestoreInput) (BackupRestorePlan, error) {
	if s == nil || s.conn == nil || s.now == nil {
		return BackupRestorePlan{}, fmt.Errorf("storage is unavailable")
	}
	input, err := normalizeBackupRestoreInput(input)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	health, err := restoreStorageHealth(ctx, s)
	if err != nil || !restoreSpaceAvailable(health) {
		return BackupRestorePlan{}, ErrBackupRestoreLowSpace
	}
	now := s.now().Round(0).UTC()
	expiresAt, err := s.expiry(domain.RetentionAudit)
	if err != nil {
		return BackupRestorePlan{}, err
	}

	// The transaction runs on its own pinned writer connection, as batch
	// ingestion does, so that it cannot absorb the shared writer's concurrent
	// autocommit writes, such as run audits, and roll them back with a failed
	// restore. _txlock=immediate takes the write lock before planning, so the
	// plan and the writes see one database state.
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", s.now)
	if err != nil {
		return BackupRestorePlan{}, fmt.Errorf("open backup restore writer: %w", err)
	}
	defer writer.Close()
	tx, err := writer.conn.BeginTx(ctx, nil)
	if err != nil {
		return BackupRestorePlan{}, fmt.Errorf("begin backup restore: %w", err)
	}
	defer tx.Rollback()
	plan, err := planBackupRestore(ctx, tx, now, input)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	if plan.Scope != nil {
		scopeID := plan.Scope.ID
		for _, item := range plan.Labels {
			if item.Outcome != RestoreOutcomeRestore {
				continue
			}
			changed, err := setDeviceLabelTx(ctx, tx, now, expiresAt, scopeID, item.DeviceID, item.Saved.Label)
			if err != nil {
				return BackupRestorePlan{}, fmt.Errorf("restore device label: %w", err)
			}
			if !changed {
				return BackupRestorePlan{}, fmt.Errorf("restore device label: the planned change did not apply")
			}
		}
		for i, item := range plan.Resolvers {
			if item.Outcome != RestoreOutcomeRestore {
				continue
			}
			created, err := s.createResolverConfiguration(ctx, tx, scopeID, item.Configuration)
			if err != nil {
				return BackupRestorePlan{}, fmt.Errorf("restore saved DNS check: %w", err)
			}
			plan.Resolvers[i].SelectionID = created.Disclosure().Selection.ID
		}
		for i, item := range plan.HTTPS {
			if item.Outcome != RestoreOutcomeRestore {
				continue
			}
			created, err := s.createHTTPSConfiguration(ctx, tx, scopeID, item.Configuration)
			if err != nil {
				return BackupRestorePlan{}, fmt.Errorf("restore saved HTTPS check: %w", err)
			}
			plan.HTTPS[i].SelectionID = created.Disclosure().Selection.ID
		}
	}
	if err := tx.Commit(); err != nil {
		return BackupRestorePlan{}, wrapWrite("commit backup restore", err)
	}
	plan.Applied = true
	return plan, nil
}

// restoreSpaceAvailable refuses a database at its quota, and a volume under
// the same free-space pressure threshold the storage health report uses or
// whose free space cannot be read. A platform without capacity introspection
// is not refused.
func restoreSpaceAvailable(health Health) bool {
	if health.QuotaState == HealthAtQuota {
		return false
	}
	return !health.FilesystemSupported || health.FilesystemState == FilesystemCapacityCurrent
}

// normalizeBackupRestoreInput checks the bounds and rules again and copies
// the input, with saved-check names lowercased as the save paths store them.
func normalizeBackupRestoreInput(input BackupRestoreInput) (BackupRestoreInput, error) {
	if len(input.Devices) > MaxBackupDevices || len(input.Resolvers) > maxRestoreChecks || len(input.HTTPS) > maxRestoreChecks {
		return BackupRestoreInput{}, ErrBackupRestoreInput
	}
	out := BackupRestoreInput{
		Devices:         make([]BackupDevice, 0, len(input.Devices)),
		Resolvers:       make([]resolverplan.Configuration, 0, len(input.Resolvers)),
		HTTPS:           make([]httpsplan.Configuration, 0, len(input.HTTPS)),
		UsableForChecks: input.UsableForChecks,
	}
	seenDevices := map[string]bool{}
	for _, device := range input.Devices {
		if validateQueryID("device id", device.ID) != nil || seenDevices[device.ID] || device.Label == "" || ValidateDeviceLabel(device.Label) != nil ||
			len(device.HardwareAddresses) > MaxBackupHardwareAddresses {
			return BackupRestoreInput{}, ErrBackupRestoreInput
		}
		seenDevices[device.ID] = true
		addresses := make([]string, 0, len(device.HardwareAddresses))
		seen := map[string]bool{}
		for _, address := range device.HardwareAddresses {
			canonical, err := domain.NormalizeClaimValue(domain.ClaimMAC, address)
			if err != nil || canonical != address || seen[address] {
				return BackupRestoreInput{}, ErrBackupRestoreInput
			}
			seen[address] = true
			addresses = append(addresses, address)
		}
		out.Devices = append(out.Devices, BackupDevice{ID: device.ID, Label: device.Label, HardwareAddresses: addresses})
	}
	for _, config := range input.Resolvers {
		if config.Selection.ID != "" || config.Selection.ResolverID != "" || config.Selection.QueryID != "" {
			return BackupRestoreInput{}, ErrBackupRestoreInput
		}
		check := config
		check.Selection.ID, check.Selection.ResolverID, check.Selection.QueryID = "validation", "validation", "validation"
		if resolverplan.ValidateConfiguration(check) != nil {
			return BackupRestoreInput{}, ErrBackupRestoreInput
		}
		config.Name = strings.ToLower(config.Name)
		out.Resolvers = append(out.Resolvers, config)
	}
	for _, config := range input.HTTPS {
		if config.Selection.ID != "" || config.Selection.EndpointID != "" || config.Selection.RequestID != "" {
			return BackupRestoreInput{}, ErrBackupRestoreInput
		}
		check := config
		check.Selection.ID, check.Selection.EndpointID, check.Selection.RequestID = "validation", "validation", "validation"
		if httpsplan.ValidateConfiguration(check) != nil {
			return BackupRestoreInput{}, ErrBackupRestoreInput
		}
		config.ServerName = strings.ToLower(config.ServerName)
		out.HTTPS = append(out.HTTPS, config)
	}
	return out, nil
}

// planBackupRestore makes every restore decision through the caller's
// transaction: the read-only preview snapshot or the apply's write
// transaction. It writes nothing.
func planBackupRestore(ctx context.Context, tx *sql.Tx, now time.Time, input BackupRestoreInput) (BackupRestorePlan, error) {
	plan := BackupRestorePlan{
		PlannedAt: now,
		Labels:    make([]BackupRestoreLabel, 0, len(input.Devices)),
		Resolvers: make([]BackupRestoreResolver, 0, len(input.Resolvers)),
		HTTPS:     make([]BackupRestoreHTTPS, 0, len(input.HTTPS)),
	}
	scopes, err := listActiveDeviceWatchScopes(ctx, tx)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	if len(scopes) > 1 {
		return BackupRestorePlan{}, fmt.Errorf("multiple active Device Watch scopes violate the v0.1 enrollment invariant")
	}
	if len(scopes) == 0 {
		for _, device := range input.Devices {
			plan.Labels = append(plan.Labels, BackupRestoreLabel{Saved: device, Outcome: RestoreOutcomeUnmatched, Reason: RestoreReasonNoEnrollment})
		}
		for _, config := range input.Resolvers {
			plan.Resolvers = append(plan.Resolvers, BackupRestoreResolver{Configuration: config, Outcome: RestoreOutcomeSkipped, Reason: RestoreReasonNoEnrollment})
		}
		for _, config := range input.HTTPS {
			plan.HTTPS = append(plan.HTTPS, BackupRestoreHTTPS{Configuration: config, Outcome: RestoreOutcomeSkipped, Reason: RestoreReasonNoEnrollment})
		}
		return plan, nil
	}
	scope := scopes[0]
	plan.Scope = &scope
	if plan.Labels, err = planRestoreLabels(ctx, tx, now, scope.ID, input.Devices); err != nil {
		return BackupRestorePlan{}, err
	}
	if input.UsableForChecks != nil && !input.UsableForChecks(scope) {
		for _, config := range input.Resolvers {
			plan.Resolvers = append(plan.Resolvers, BackupRestoreResolver{Configuration: config, Outcome: RestoreOutcomeSkipped, Reason: RestoreReasonInvalidEnrollment})
		}
		for _, config := range input.HTTPS {
			plan.HTTPS = append(plan.HTTPS, BackupRestoreHTTPS{Configuration: config, Outcome: RestoreOutcomeSkipped, Reason: RestoreReasonInvalidEnrollment})
		}
		return plan, nil
	}
	if plan.Resolvers, err = planRestoreResolvers(ctx, tx, scope.ID, input.Resolvers); err != nil {
		return BackupRestorePlan{}, err
	}
	if plan.HTTPS, err = planRestoreHTTPS(ctx, tx, scope.ID, input.HTTPS); err != nil {
		return BackupRestorePlan{}, err
	}
	return plan, nil
}

type restoreLabelTarget struct {
	available bool
	label     string
}

// planRestoreLabels matches each saved label to a current device: the device
// with the same ID when the corrected view shows it in the enrolled scope,
// otherwise the one device there linked to any of the saved hardware
// addresses. A device that two saved labels would both reach is ambiguous for
// both, so the result never depends on file order.
func planRestoreLabels(ctx context.Context, tx *sql.Tx, now time.Time, scopeID string, devices []BackupDevice) ([]BackupRestoreLabel, error) {
	snapshot, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		return nil, err
	}
	merges, err := loadDeviceMerges(ctx, tx, scopeID)
	if err != nil {
		return nil, err
	}
	targets := map[string]restoreLabelTarget{}
	// target reports whether SetDeviceLabel would accept deviceID now, and its
	// current label: the same merge and corrected-view checks.
	target := func(deviceID string) (restoreLabelTarget, error) {
		if cached, ok := targets[deviceID]; ok {
			return cached, nil
		}
		result := restoreLabelTarget{}
		if merges.bySource[deviceID] == "" {
			detail, err := snapshot.GetDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: scopeID, DeviceID: deviceID, AsOf: now, Limit: 1})
			switch {
			case errors.Is(err, ErrDeviceEvidenceNotFound):
			case err != nil:
				return restoreLabelTarget{}, fmt.Errorf("resolve restore device evidence: %w", err)
			case detail.Summary.Device.ID == deviceID && detail.Summary.Device.RetiredAt == nil:
				result = restoreLabelTarget{available: true, label: detail.Summary.Device.UserLabel}
			}
		}
		targets[deviceID] = result
		return result, nil
	}
	since := now.Add(-MaxQueryWindow)

	labels := make([]BackupRestoreLabel, 0, len(devices))
	for _, saved := range devices {
		item := BackupRestoreLabel{Saved: saved}
		same, err := target(saved.ID)
		if err != nil {
			return nil, err
		}
		if same.available {
			item.DeviceID, item.MatchedBy = saved.ID, RestoreMatchDeviceID
		} else {
			candidates := map[string]bool{}
			for _, address := range saved.HardwareAddresses {
				found, err := snapshot.FindRecentDevicesByClaim(ctx, scopeID, domain.ClaimMAC, address, since, now)
				if err != nil {
					return nil, fmt.Errorf("match restore hardware address: %w", err)
				}
				for _, device := range found {
					candidate, err := target(device.ID)
					if err != nil {
						return nil, err
					}
					if candidate.available {
						candidates[device.ID] = true
					}
				}
			}
			switch len(candidates) {
			case 0:
				item.Outcome, item.Reason = RestoreOutcomeUnmatched, RestoreReasonNoMatch
			case 1:
				for id := range candidates {
					item.DeviceID, item.MatchedBy = id, RestoreMatchHardwareAddress
				}
			default:
				item.Outcome, item.Reason = RestoreOutcomeAmbiguous, RestoreReasonSeveralDevices
			}
		}
		labels = append(labels, item)
	}

	claims := map[string]int{}
	for _, item := range labels {
		if item.DeviceID != "" {
			claims[item.DeviceID]++
		}
	}
	for i := range labels {
		item := &labels[i]
		if item.DeviceID == "" {
			continue
		}
		if claims[item.DeviceID] > 1 {
			item.DeviceID, item.MatchedBy = "", ""
			item.Outcome, item.Reason = RestoreOutcomeAmbiguous, RestoreReasonSharedDevice
			continue
		}
		current := targets[item.DeviceID].label
		switch {
		case current == item.Saved.Label:
			item.Outcome = RestoreOutcomeUnchanged
		case current != "":
			item.Outcome, item.CurrentLabel = RestoreOutcomeConflict, current
		default:
			item.Outcome = RestoreOutcomeRestore
		}
	}
	return labels, nil
}

// restoreSettingsCounts reads the global active and lifetime record counts
// that a settings table's insert guard enforces.
func restoreSettingsCounts(ctx context.Context, tx *sql.Tx, table string) (active, lifetime int, err error) {
	var query string
	switch table {
	case "resolver_configurations":
		query = `SELECT count(*), coalesce(sum(retired_at_ns IS NULL), 0) FROM resolver_configurations`
	case "https_configurations":
		query = `SELECT count(*), coalesce(sum(retired_at_ns IS NULL), 0) FROM https_configurations`
	default:
		return 0, 0, fmt.Errorf("unknown settings table")
	}
	if err := tx.QueryRowContext(ctx, query).Scan(&lifetime, &active); err != nil {
		return 0, 0, fmt.Errorf("count saved checks: %w", err)
	}
	return active, lifetime, nil
}

// restoreCheckOutcome decides one saved check: an identical active selection
// in the enrolled scope, a repeat earlier in the file, the settings tables'
// limits, or restore.
func restoreCheckOutcome(exists, repeated bool, active, lifetime, planned int) (BackupRestoreOutcome, string) {
	switch {
	case exists:
		return RestoreOutcomeExists, ""
	case repeated:
		return RestoreOutcomeDuplicate, ""
	case active+planned >= maxActiveSettings || lifetime+planned >= maxLifetimeSettings:
		return RestoreOutcomeSkipped, RestoreReasonSettingsLimit
	default:
		return RestoreOutcomeRestore, ""
	}
}

func planRestoreResolvers(ctx context.Context, tx *sql.Tx, scopeID string, configs []resolverplan.Configuration) ([]BackupRestoreResolver, error) {
	existing, err := listActiveResolverConfigurations(ctx, tx, scopeID)
	if err != nil {
		return nil, err
	}
	active, lifetime, err := restoreSettingsCounts(ctx, tx, "resolver_configurations")
	if err != nil {
		return nil, err
	}
	key := func(c resolverplan.Configuration) resolverplan.Configuration {
		c.Selection.ID, c.Selection.ResolverID, c.Selection.QueryID = "", "", ""
		c.Name = strings.ToLower(c.Name)
		return c
	}
	saved := map[resolverplan.Configuration]bool{}
	for _, item := range existing {
		saved[key(item.Disclosure())] = true
	}
	seen := map[resolverplan.Configuration]bool{}
	planned := 0
	result := make([]BackupRestoreResolver, 0, len(configs))
	for _, config := range configs {
		k := key(config)
		outcome, reason := restoreCheckOutcome(saved[k], seen[k], active, lifetime, planned)
		seen[k] = true
		if outcome == RestoreOutcomeRestore {
			planned++
		}
		result = append(result, BackupRestoreResolver{Configuration: config, Outcome: outcome, Reason: reason})
	}
	return result, nil
}

func planRestoreHTTPS(ctx context.Context, tx *sql.Tx, scopeID string, configs []httpsplan.Configuration) ([]BackupRestoreHTTPS, error) {
	existing, err := listActiveHTTPSConfigurations(ctx, tx, scopeID)
	if err != nil {
		return nil, err
	}
	active, lifetime, err := restoreSettingsCounts(ctx, tx, "https_configurations")
	if err != nil {
		return nil, err
	}
	key := func(c httpsplan.Configuration) httpsplan.Configuration {
		c.Selection.ID, c.Selection.EndpointID, c.Selection.RequestID = "", "", ""
		c.ServerName = strings.ToLower(c.ServerName)
		return c
	}
	saved := map[httpsplan.Configuration]bool{}
	for _, item := range existing {
		saved[key(item.Disclosure())] = true
	}
	seen := map[httpsplan.Configuration]bool{}
	planned := 0
	result := make([]BackupRestoreHTTPS, 0, len(configs))
	for _, config := range configs {
		k := key(config)
		outcome, reason := restoreCheckOutcome(saved[k], seen[k], active, lifetime, planned)
		seen[k] = true
		if outcome == RestoreOutcomeRestore {
			planned++
		}
		result = append(result, BackupRestoreHTTPS{Configuration: config, Outcome: outcome, Reason: reason})
	}
	return result, nil
}
