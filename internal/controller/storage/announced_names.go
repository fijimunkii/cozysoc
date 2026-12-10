package storage

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/bonjournames"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// AnnouncedNameRefresh is how often a kept announced name is rewritten when
// the device keeps announcing the same one.
const AnnouncedNameRefresh = 10 * time.Minute

// ErrAnnouncedName means an announced name was malformed or its device is
// unavailable: retired, being deleted, unknown, or of another scope.
var ErrAnnouncedName = errors.New("announced name is invalid or its device is unavailable")

// RecordAnnouncedName keeps the name a device announced for its own address
// (ADR 0014). The same name at the same address is rewritten at most once
// per AnnouncedNameRefresh. It reports whether it wrote.
func (s *Store) RecordAnnouncedName(ctx context.Context, scopeID, deviceID string, address netip.Addr, name string) (bool, error) {
	if s == nil || s.conn == nil || scopeID == "" || len(scopeID) > 128 || deviceID == "" || len(deviceID) > 128 ||
		!validRouterNameAddress(address) || !bonjournames.ValidName(name) {
		return false, ErrAnnouncedName
	}
	defer s.holdRetention()()
	now := s.now().Round(0).UTC()
	if now.IsZero() || !time.Unix(0, now.UnixNano()).Equal(now) {
		return false, ErrAnnouncedName
	}
	expires, err := s.expiry(domain.RetentionStandard)
	if err != nil || expires <= now.UnixNano() {
		return false, ErrAnnouncedName
	}
	endWrite, tx, err := s.beginWrite(ctx)
	if err != nil {
		return false, wrapWrite("begin announced name", err)
	}
	defer endWrite()
	defer tx.Rollback()
	usable, err := routerNameDeviceUsable(ctx, tx, scopeID, deviceID)
	if err != nil {
		return false, wrapWrite("check announced name device", err)
	}
	if !usable {
		return false, ErrAnnouncedName
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO device_announced_names (device_id, scope_id, address, name, observed_at_ns, expires_at_ns)
 VALUES (?1, ?2, ?3, ?4, ?5, ?6)
 ON CONFLICT (device_id, address) DO UPDATE SET scope_id = excluded.scope_id, name = excluded.name,
  observed_at_ns = excluded.observed_at_ns, expires_at_ns = excluded.expires_at_ns
 WHERE device_announced_names.name != excluded.name OR device_announced_names.observed_at_ns <= ?7`,
		deviceID, scopeID, address.String(), name, now.UnixNano(), expires, now.Add(-AnnouncedNameRefresh).UnixNano())
	if err != nil {
		return false, wrapWrite("record announced name", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, wrapWrite("record announced name", err)
	}
	return n == 1, wrapWrite("commit announced name", tx.Commit())
}
