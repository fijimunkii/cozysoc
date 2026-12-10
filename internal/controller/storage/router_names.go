package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
)

// RouterNameLookupInterval is how long a device and address pair waits after
// any answer before it is asked again (ADR 0013 §2).
const RouterNameLookupInterval = 24 * time.Hour

// MaxRouterNameLookupRows bounds the pacing rows one read returns.
const MaxRouterNameLookupRows = 4096

var (
	// ErrRouterNameLookup means a lookup result was malformed or could not be
	// stored: the device is retired, being deleted, or unknown.
	ErrRouterNameLookup = errors.New("router name lookup result is invalid or its device is unavailable")
)

// RouterName is the newest name the router reported for a device, at the
// address it was asked about. It is a report, not identity evidence.
type RouterName struct {
	Name       string    `json:"name"`
	Address    string    `json:"address"`
	ObservedAt time.Time `json:"observed_at"`
}

// RouterNameOutcome is what one lookup learned.
type RouterNameOutcome string

const (
	RouterNameFound    RouterNameOutcome = "name"
	RouterNameNone     RouterNameOutcome = "no-name"
	RouterNameNoAnswer RouterNameOutcome = "no-answer"
)

// RouterNameLookup is one completed lookup.
type RouterNameLookup struct {
	ScopeID  string
	DeviceID string
	Address  netip.Addr
	Outcome  RouterNameOutcome
	Name     string // set only for RouterNameFound
}

// RouterNamePair identifies a device and the address it was asked about.
type RouterNamePair struct {
	DeviceID string
	Address  netip.Addr
}

func validRouterNameAddress(a netip.Addr) bool {
	return a.Is4() && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLoopback()
}

// RecordRouterNameLookup records when a pair was asked and, for a name,
// keeps it. It refuses a device that is retired, has a deletion record, or
// does not exist, so a name never outlives a deletion.
func (s *Store) RecordRouterNameLookup(ctx context.Context, l RouterNameLookup) error {
	if s == nil || s.conn == nil || l.ScopeID == "" || len(l.ScopeID) > 128 || l.DeviceID == "" || len(l.DeviceID) > 128 || !validRouterNameAddress(l.Address) {
		return ErrRouterNameLookup
	}
	switch l.Outcome {
	case RouterNameFound:
		if !resolverwire.HostLabel(l.Name) {
			return ErrRouterNameLookup
		}
	case RouterNameNone, RouterNameNoAnswer:
		if l.Name != "" {
			return ErrRouterNameLookup
		}
	default:
		return ErrRouterNameLookup
	}
	// A name carries a standard-retention expiry; a retention change waits
	// for this write.
	defer s.holdRetention()()
	now := s.now().Round(0).UTC()
	if now.IsZero() || !time.Unix(0, now.UnixNano()).Equal(now) {
		return ErrRouterNameLookup
	}
	expires, err := s.expiry(domain.RetentionStandard)
	if err != nil || expires <= now.UnixNano() {
		return ErrRouterNameLookup
	}
	// Its own connection: on the store's connection, another caller's
	// statement, such as a revocation, would run inside this transaction and
	// be rolled back with it.
	endWrite, tx, err := s.beginWrite(ctx)
	if err != nil {
		return wrapWrite("begin router name lookup", err)
	}
	defer endWrite()
	defer tx.Rollback()
	usable, err := routerNameDeviceUsable(ctx, tx, l.ScopeID, l.DeviceID)
	if err != nil {
		return wrapWrite("check router name device", err)
	}
	if !usable {
		return ErrRouterNameLookup
	}
	address := l.Address.String()
	if _, err := tx.ExecContext(ctx, `INSERT INTO router_name_lookups (device_id, scope_id, address, asked_at_ns) VALUES (?, ?, ?, ?)
 ON CONFLICT (device_id, address) DO UPDATE SET scope_id = excluded.scope_id, asked_at_ns = excluded.asked_at_ns`,
		l.DeviceID, l.ScopeID, address, now.UnixNano()); err != nil {
		return wrapWrite("record router name lookup", err)
	}
	if l.Outcome == RouterNameFound {
		if _, err := tx.ExecContext(ctx, `INSERT INTO device_router_names (device_id, scope_id, address, name, observed_at_ns, expires_at_ns) VALUES (?, ?, ?, ?, ?, ?)
 ON CONFLICT (device_id, address) DO UPDATE SET scope_id = excluded.scope_id, name = excluded.name, observed_at_ns = excluded.observed_at_ns,
 expires_at_ns = excluded.expires_at_ns`,
			l.DeviceID, l.ScopeID, address, l.Name, now.UnixNano(), expires); err != nil {
			return wrapWrite("record router name", err)
		}
	}
	return wrapWrite("commit router name lookup", tx.Commit())
}

type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func routerNameDeviceUsable(ctx context.Context, q rowQueryer, scopeID, deviceID string) (bool, error) {
	var usable int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM devices d
 JOIN network_scopes n ON n.id = ?2 AND n.retired_at_ns IS NULL
 WHERE d.id = ?1 AND d.retired_at_ns IS NULL AND NOT EXISTS (SELECT 1 FROM device_deletions x WHERE x.device_id = d.id)`,
		deviceID, scopeID).Scan(&usable); err != nil {
		return false, err
	}
	return usable == 1, nil
}

// RouterNameDeviceUsable reports whether a device may be asked about: it
// exists, is not retired, has no deletion record, and its scope is active.
func (s *Store) RouterNameDeviceUsable(ctx context.Context, scopeID, deviceID string) (bool, error) {
	if s == nil || s.gatewayHistoryDB == nil || scopeID == "" || deviceID == "" || len(scopeID) > 128 || len(deviceID) > 128 {
		return false, ErrRouterNameLookup
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return routerNameDeviceUsable(ctx, s.gatewayHistoryDB, scopeID, deviceID)
}

// RouterNameLookupTimes returns when each pair in the scope was last asked,
// for pairs asked within RouterNameLookupInterval. A pair asked "in the
// future" by the wall clock is returned too; the caller treats it as due.
func (s *Store) RouterNameLookupTimes(ctx context.Context, scopeID string) (map[RouterNamePair]time.Time, error) {
	if s == nil || s.gatewayHistoryDB == nil || scopeID == "" || len(scopeID) > 128 {
		return nil, ErrRouterNameLookup
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	since := s.now().UTC().Add(-RouterNameLookupInterval).UnixNano()
	rows, err := s.gatewayHistoryDB.QueryContext(ctx, `SELECT device_id, address, asked_at_ns FROM router_name_lookups
 WHERE scope_id = ? AND asked_at_ns > ? ORDER BY asked_at_ns DESC LIMIT ?`, scopeID, since, MaxRouterNameLookupRows)
	if err != nil {
		return nil, ErrRouterNameLookup
	}
	defer rows.Close()
	out := map[RouterNamePair]time.Time{}
	for rows.Next() {
		var (
			device, address string
			asked           int64
		)
		if err := rows.Scan(&device, &address, &asked); err != nil {
			return nil, ErrRouterNameLookup
		}
		a, err := netip.ParseAddr(address)
		if err != nil || !validRouterNameAddress(a) || a.String() != address {
			return nil, ErrRouterNameLookup
		}
		out[RouterNamePair{DeviceID: device, Address: a}] = time.Unix(0, asked).UTC()
	}
	if rows.Err() != nil {
		return nil, ErrRouterNameLookup
	}
	return out, nil
}

// attachRouterNames sets each listed device's router name: the newest name
// kept for the device or a device merged into it, observed after since and
// no later than asOf, not expired at asOf, at an
// IPv4 address the row still lists. A name asked at an address the device no
// longer lists, as after a split moved it, is not shown.
func attachRouterNames(ctx context.Context, tx *sql.Tx, scopeID string, since, asOf time.Time, devices []DeviceEvidenceSummary) error {
	return attachKeptNames(ctx, tx, "device_router_names", resolverwire.HostLabel, scopeID, since, asOf, devices,
		func(d *DeviceEvidenceSummary, n *RouterName) { d.RouterName = n })
}

// attachKeptNames reads one name table (router names or announced names)
// and sets, through set, each listed device's newest name that the device or
// a device merged into it has at an IPv4 address the row still lists. table
// is one of the package's own constant table names.
func attachKeptNames(ctx context.Context, tx *sql.Tx, table string, valid func(string) bool, scopeID string, since, asOf time.Time, devices []DeviceEvidenceSummary, set func(*DeviceEvidenceSummary, *RouterName)) error {
	if len(devices) == 0 {
		return nil
	}
	merges, err := loadDeviceMerges(ctx, tx, scopeID)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT device_id, address, name, observed_at_ns FROM `+table+`
 WHERE scope_id = ? AND observed_at_ns > ? AND observed_at_ns <= ? AND expires_at_ns > ?`, scopeID, since.UnixNano(), asOf.UnixNano(), asOf.UnixNano())
	if err != nil {
		return err
	}
	defer rows.Close()
	byDevice := map[string][]RouterName{}
	for rows.Next() {
		var (
			device, address, name string
			observed              int64
		)
		if err := rows.Scan(&device, &address, &name, &observed); err != nil {
			return err
		}
		if a, err := netip.ParseAddr(address); err != nil || a.String() != address || !valid(name) {
			continue // a malformed row names nothing
		}
		byDevice[device] = append(byDevice[device], RouterName{Name: name, Address: address, ObservedAt: time.Unix(0, observed).UTC()})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range devices {
		listed := map[string]bool{}
		for _, a := range devices[i].Addresses {
			if a.Kind == domain.ClaimIPv4 {
				listed[a.Value] = true
			}
		}
		id := devices[i].Device.ID
		candidates := append([]RouterName(nil), byDevice[id]...)
		for _, source := range merges.sourcesByTarget[id] {
			candidates = append(candidates, byDevice[source]...)
		}
		var best *RouterName
		for j := range candidates {
			c := candidates[j]
			if !listed[c.Address] {
				continue
			}
			if best == nil || c.ObservedAt.After(best.ObservedAt) || c.ObservedAt.Equal(best.ObservedAt) && c.Name < best.Name {
				best = &c
			}
		}
		set(&devices[i], best)
	}
	return nil
}

// pruneRouterNames removes names older than the standard retention and
// pacing rows older than the lookup interval. It is part of the retention
// sweep, so a shortened retention takes effect at the next sweep and is
// already applied by every read.
func pruneRouterNames(ctx context.Context, writer identityQueryWriter, now time.Time, standard time.Duration, maxRows int) (map[string]int64, error) {
	counts := map[string]int64{}
	for _, step := range []struct {
		table, column string
		before        time.Time
	}{
		{"device_router_names", "observed_at_ns", now.Add(-standard)},
		{"device_router_names", "expires_at_ns", now},
		{"router_name_lookups", "asked_at_ns", now.Add(-RouterNameLookupInterval)},
		{"device_announced_names", "observed_at_ns", now.Add(-standard)},
		{"device_announced_names", "expires_at_ns", now},
	} {
		result, err := writer.ExecContext(ctx, `DELETE FROM `+step.table+` WHERE rowid IN (SELECT rowid FROM `+step.table+
			` WHERE `+step.column+` <= ? ORDER BY `+step.column+` LIMIT ?)`, unixNanos(step.before), maxRows)
		if err != nil {
			return nil, wrapWrite("prune "+step.table, err)
		}
		if n, err := result.RowsAffected(); err == nil && n > 0 {
			counts[step.table] = n
		}
	}
	return counts, nil
}

// RouterNamesSettingAuditKind is the audit kind of a device-names setting change.
const RouterNamesSettingAuditKind = "router-names-setting"

// RouterNamesEnabled reports the device-names setting: on unless the local
// user turned it off.
func (s *Store) RouterNamesEnabled(ctx context.Context) (bool, error) {
	if s == nil || s.gatewayHistoryDB == nil {
		return false, fmt.Errorf("storage is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var enabled int
	if err := s.gatewayHistoryDB.QueryRowContext(ctx, `SELECT enabled FROM router_names_setting WHERE id = 1`).Scan(&enabled); err != nil {
		return false, fmt.Errorf("read device-names setting: %w", err)
	}
	return enabled == 1, nil
}

// SetRouterNamesEnabled stores the local user's choice with an audit event.
// Choosing what is stored changes nothing and writes no audit.
func (s *Store) SetRouterNamesEnabled(ctx context.Context, enabled bool) error {
	if s == nil || s.conn == nil {
		return fmt.Errorf("storage is unavailable")
	}
	now := s.now().UTC()
	expiresAt, err := s.expiry(domain.RetentionAudit)
	if err != nil {
		return err
	}
	endWrite, tx, err := s.beginWrite(ctx)
	if err != nil {
		return fmt.Errorf("begin device-names setting: %w", err)
	}
	defer endWrite()
	defer tx.Rollback()
	var current int
	if err := tx.QueryRowContext(ctx, `SELECT enabled FROM router_names_setting WHERE id = 1`).Scan(&current); err != nil {
		return fmt.Errorf("read device-names setting: %w", err)
	}
	value := 0
	if enabled {
		value = 1
	}
	if current == value {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE router_names_setting SET enabled = ?, changed_at_ns = ? WHERE id = 1`, value, now.UnixNano()); err != nil {
		return wrapWrite("save device-names setting", err)
	}
	if err := appendCheckOptInEvent(ctx, tx, now, expiresAt, RouterNamesSettingAuditKind, "audit.router-names-setting",
		map[string]any{"previous_enabled": current == 1, "enabled": enabled, "source": CheckOptInSourceUser}); err != nil {
		return err
	}
	return wrapWrite("commit device-names setting", tx.Commit())
}
