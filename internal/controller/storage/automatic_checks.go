package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// AutomaticCheckInterval is the only interval an authorization may name.
const AutomaticCheckInterval = 15 * time.Minute

var (
	// ErrAutomaticAuthorization means an authorization could not be created or
	// read: another is active, a referenced scope or selection is not active,
	// or the record is malformed.
	ErrAutomaticAuthorization = errors.New("automatic check authorization is invalid or unavailable")
	// ErrAutomaticAuthorizationInactive means the authorization is revoked, or
	// its scope is retired, so it authorizes nothing.
	ErrAutomaticAuthorizationInactive = errors.New("automatic check authorization is not active")
	// ErrAutomaticCycle means a cycle record could not be written or read.
	ErrAutomaticCycle = errors.New("automatic check cycle is invalid or unavailable")
)

// Revocation reasons recorded with a revoked authorization.
const (
	RevokedByUser          = "user"
	RevokedScopeRetired    = "scope-retired"
	RevokedSelectionRetire = "selection-retired"
)

// AutomaticAuthorization is a standing authorization for automatic checks
// (ADR 0008). It stores a keyed digest of the network attachment, never the
// router's MAC address. A record read from storage is not authority by itself:
// the scheduler re-reads the active record before every run.
type AutomaticAuthorization struct {
	ID                  string
	ScopeID             string
	ResolverSelectionID string // empty when the resolver check is not included
	RouterNames         bool   // whether router names are included (ADR 0013)
	Gateway             netip.Addr
	AttachmentKey       [32]byte `json:"-"`
	AttachmentDigest    [32]byte
	Fingerprint         [32]byte
	Interval            time.Duration
	CreatedAt           time.Time
	RevokedAt           time.Time
	RevokedReason       string
}

// String and GoString keep the attachment key out of logs.
func (a AutomaticAuthorization) String() string {
	return "[automatic check authorization " + a.ID + "]"
}
func (a AutomaticAuthorization) GoString() string { return a.String() }

// AutomaticCycle is one cycle's start record and, once finished, its summary.
type AutomaticCycle struct {
	ID              string
	AuthorizationID string
	ScopeID         string
	StartedAt       time.Time
	BootSession     string
	Uptime          time.Duration
	FinishedAt      time.Time
	Summary         json.RawMessage
}

// CreateAutomaticAuthorization inserts a new authorization with a fresh ID.
// The insert fails if another authorization is active, or if its scope or
// resolver selection is no longer active, all checked in the same statement.
func (s *Store) CreateAutomaticAuthorization(ctx context.Context, a AutomaticAuthorization) (AutomaticAuthorization, error) {
	return s.createAutomaticAuthorization(ctx, a, "")
}

// ReplaceAutomaticAuthorization revokes the active authorization replaced and
// creates a in one transaction (ADR 0013 §1). It fails, changing nothing, if
// replaced is not the active authorization or a could not be created.
func (s *Store) ReplaceAutomaticAuthorization(ctx context.Context, replaced string, a AutomaticAuthorization) (AutomaticAuthorization, error) {
	if replaced == "" || len(replaced) > 128 {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	return s.createAutomaticAuthorization(ctx, a, replaced)
}

func (s *Store) createAutomaticAuthorization(ctx context.Context, a AutomaticAuthorization, replaced string) (AutomaticAuthorization, error) {
	if s == nil || s.conn == nil || a.ID != "" || a.ScopeID == "" || len(a.ScopeID) > 128 || len(a.ResolverSelectionID) > 128 ||
		!a.Gateway.Is4() || !a.Gateway.IsPrivate() || a.Interval != AutomaticCheckInterval || !a.RevokedAt.IsZero() || a.RevokedReason != "" ||
		a.AttachmentKey == ([32]byte{}) || a.AttachmentDigest == ([32]byte{}) || a.Fingerprint == ([32]byte{}) {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	id, err := randomID("automatic-checks")
	if err != nil {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	now := s.now().Round(0).UTC()
	if now.IsZero() || !time.Unix(0, now.UnixNano()).Equal(now) {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	expires, err := s.expiry(domain.RetentionAudit)
	if err != nil || expires <= now.UnixNano() {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	var selection any
	if a.ResolverSelectionID != "" {
		selection = a.ResolverSelectionID
	}
	names := 0
	if a.RouterNames {
		names = 1
	}
	// Its own connection: on the store's connection, another caller's
	// statement, such as a revocation, would run inside this transaction.
	endWrite, tx, err := s.beginWrite(ctx)
	if err != nil {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	defer endWrite()
	defer tx.Rollback()
	if replaced != "" {
		result, err := tx.ExecContext(ctx, `UPDATE automatic_check_authorizations
 SET revoked_at_ns = max(?1, created_at_ns), revoked_reason = 'user',
 audit_expires_at_ns = max(?1, created_at_ns) + (audit_expires_at_ns - created_at_ns)
 WHERE id = ?2 AND revoked_at_ns IS NULL`, now.UnixNano(), replaced)
		if err != nil {
			return AutomaticAuthorization{}, ErrAutomaticAuthorization
		}
		if rows, err := result.RowsAffected(); err != nil || rows != 1 {
			return AutomaticAuthorization{}, ErrAutomaticAuthorizationInactive
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO automatic_check_authorizations
 (id, scope_id, resolver_selection_id, gateway, attachment_key, attachment_digest, fingerprint, interval_ns, created_at_ns, audit_expires_at_ns, router_names)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, a.ScopeID, selection, a.Gateway.String(), a.AttachmentKey[:], a.AttachmentDigest[:],
		a.Fingerprint[:], int64(a.Interval), now.UnixNano(), expires, names)
	if err != nil {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	if err := tx.Commit(); err != nil {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	a.ID, a.CreatedAt = id, now
	return a, nil
}

// RevokeAutomaticAuthorization revokes an active authorization. Revoking one
// that is already revoked returns ErrAutomaticAuthorizationInactive and
// changes nothing.
func (s *Store) RevokeAutomaticAuthorization(ctx context.Context, id string) error {
	if s == nil || s.conn == nil || id == "" || len(id) > 128 {
		return ErrAutomaticAuthorization
	}
	now := s.now().Round(0).UTC()
	if now.IsZero() || !time.Unix(0, now.UnixNano()).Equal(now) {
		return ErrAutomaticAuthorization
	}
	result, err := s.conn.ExecContext(ctx, `UPDATE automatic_check_authorizations
 SET revoked_at_ns = max(?1, created_at_ns), revoked_reason = 'user',
 audit_expires_at_ns = max(?1, created_at_ns) + (audit_expires_at_ns - created_at_ns)
 WHERE id = ?2 AND revoked_at_ns IS NULL`, now.UnixNano(), id)
	if err != nil {
		return wrapWrite("revoke automatic check authorization", err)
	}
	if rows, err := result.RowsAffected(); err != nil {
		return wrapWrite("revoke automatic check authorization", err)
	} else if rows != 1 {
		return ErrAutomaticAuthorizationInactive
	}
	return nil
}

const automaticAuthorizationSelect = `SELECT a.id, a.scope_id, a.resolver_selection_id, a.gateway, a.attachment_key, a.attachment_digest,
 a.fingerprint, a.interval_ns, a.created_at_ns, a.revoked_at_ns, a.revoked_reason, a.router_names
 FROM automatic_check_authorizations a JOIN network_scopes n ON n.id = a.scope_id`

// ActiveAutomaticAuthorization returns the active authorization on an
// unretired LAN scope, if any. Call it before every run.
func (s *Store) ActiveAutomaticAuthorization(ctx context.Context) (AutomaticAuthorization, bool, error) {
	if s == nil || s.gatewayHistoryDB == nil {
		return AutomaticAuthorization{}, false, ErrAutomaticAuthorization
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	rows, err := s.gatewayHistoryDB.QueryContext(ctx, automaticAuthorizationSelect+
		` WHERE a.revoked_at_ns IS NULL AND n.retired_at_ns IS NULL AND n.kind = 'lan' ORDER BY a.created_at_ns, a.id LIMIT 2`)
	if err != nil {
		return AutomaticAuthorization{}, false, ErrAutomaticAuthorization
	}
	defer rows.Close()
	var found []AutomaticAuthorization
	for rows.Next() {
		a, err := scanAutomaticAuthorization(rows)
		if err != nil {
			return AutomaticAuthorization{}, false, err
		}
		found = append(found, a)
	}
	if rows.Err() != nil || len(found) > 1 {
		return AutomaticAuthorization{}, false, ErrAutomaticAuthorization
	}
	if len(found) == 0 {
		return AutomaticAuthorization{}, false, nil
	}
	return found[0], true, nil
}

// AutomaticAuthorizationByID reads one authorization, active or not. It is for
// reconciling a stop marker at startup, not for admission.
func (s *Store) AutomaticAuthorizationByID(ctx context.Context, id string) (AutomaticAuthorization, bool, error) {
	if s == nil || s.gatewayHistoryDB == nil || id == "" || len(id) > 128 {
		return AutomaticAuthorization{}, false, ErrAutomaticAuthorization
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	a, err := scanAutomaticAuthorization(s.gatewayHistoryDB.QueryRowContext(ctx, automaticAuthorizationSelect+` WHERE a.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return AutomaticAuthorization{}, false, nil
	}
	if err != nil {
		return AutomaticAuthorization{}, false, err
	}
	return a, true, nil
}

type rowScanner interface{ Scan(...any) error }

func scanAutomaticAuthorization(row rowScanner) (AutomaticAuthorization, error) {
	var (
		a                        AutomaticAuthorization
		selection, reason        sql.NullString
		gateway                  string
		key, digest, fingerprint []byte
		interval, created        int64
		revoked                  sql.NullInt64
		names                    int64
	)
	if err := row.Scan(&a.ID, &a.ScopeID, &selection, &gateway, &key, &digest, &fingerprint, &interval, &created, &revoked, &reason, &names); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AutomaticAuthorization{}, err
		}
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	addr, err := netip.ParseAddr(gateway)
	if err != nil || !addr.Is4() || addr.String() != gateway || len(key) != 32 || len(digest) != 32 || len(fingerprint) != 32 ||
		time.Duration(interval) != AutomaticCheckInterval || created <= 0 || revoked.Valid != reason.Valid || (names != 0 && names != 1) {
		return AutomaticAuthorization{}, ErrAutomaticAuthorization
	}
	a.ResolverSelectionID = selection.String
	a.RouterNames = names == 1
	a.Gateway = addr
	copy(a.AttachmentKey[:], key)
	copy(a.AttachmentDigest[:], digest)
	copy(a.Fingerprint[:], fingerprint)
	a.Interval = time.Duration(interval)
	a.CreatedAt = time.Unix(0, created).UTC()
	if revoked.Valid {
		a.RevokedAt, a.RevokedReason = time.Unix(0, revoked.Int64).UTC(), reason.String
	}
	return a, nil
}

// StartAutomaticCycle commits a cycle's start record before its first send.
// It fails unless the authorization is active on an unretired scope.
func (s *Store) StartAutomaticCycle(ctx context.Context, c AutomaticCycle) (AutomaticCycle, error) {
	if s == nil || s.conn == nil || c.ID != "" || c.AuthorizationID == "" || c.ScopeID == "" || c.BootSession == "" ||
		len(c.BootSession) > 64 || c.Uptime < 0 || !c.FinishedAt.IsZero() || c.Summary != nil {
		return AutomaticCycle{}, ErrAutomaticCycle
	}
	id, err := randomID("cycle")
	if err != nil {
		return AutomaticCycle{}, ErrAutomaticCycle
	}
	defer s.holdRetention()()
	now := s.now().Round(0).UTC()
	if now.IsZero() || !time.Unix(0, now.UnixNano()).Equal(now) {
		return AutomaticCycle{}, ErrAutomaticCycle
	}
	expires, err := s.expiry(domain.RetentionStandard)
	if err != nil || expires <= now.UnixNano() {
		return AutomaticCycle{}, ErrAutomaticCycle
	}
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO automatic_check_cycles
 (id, authorization_id, scope_id, started_at_ns, boot_session, uptime_ns, expires_at_ns) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, c.AuthorizationID, c.ScopeID, now.UnixNano(), c.BootSession, int64(c.Uptime), expires); err != nil {
		return AutomaticCycle{}, ErrAutomaticCycle
	}
	c.ID, c.StartedAt = id, now
	return c, nil
}

// FinishAutomaticCycle records a cycle's summary once.
func (s *Store) FinishAutomaticCycle(ctx context.Context, id string, summary json.RawMessage) error {
	if s == nil || s.conn == nil || id == "" || len(id) > 128 || len(summary) == 0 || len(summary) > 4096 || !json.Valid(summary) {
		return ErrAutomaticCycle
	}
	now := s.now().Round(0).UTC()
	if now.IsZero() || !time.Unix(0, now.UnixNano()).Equal(now) {
		return ErrAutomaticCycle
	}
	result, err := s.conn.ExecContext(ctx, `UPDATE automatic_check_cycles SET finished_at_ns = max(?, started_at_ns), summary = ?
 WHERE id = ? AND finished_at_ns IS NULL`, now.UnixNano(), string(summary), id)
	if err != nil {
		return ErrAutomaticCycle
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 1 {
		return ErrAutomaticCycle
	}
	return nil
}

// LatestScopeAutomaticCycle returns the most recently committed cycle start
// for a scope under any authorization. Spacing uses it, so a replaced
// authorization's last cycle still spaces its replacement's first.
func (s *Store) LatestScopeAutomaticCycle(ctx context.Context, scopeID string) (AutomaticCycle, bool, error) {
	if s == nil || s.gatewayHistoryDB == nil || scopeID == "" {
		return AutomaticCycle{}, false, ErrAutomaticCycle
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var (
		c               AutomaticCycle
		started, uptime int64
		finished        sql.NullInt64
		summary         sql.NullString
	)
	err := s.gatewayHistoryDB.QueryRowContext(ctx, `SELECT id, authorization_id, scope_id, started_at_ns, boot_session, uptime_ns, finished_at_ns, summary
 FROM automatic_check_cycles WHERE scope_id = ? ORDER BY rowid DESC LIMIT 1`, scopeID).Scan(&c.ID, &c.AuthorizationID, &c.ScopeID, &started, &c.BootSession, &uptime, &finished, &summary)
	if errors.Is(err, sql.ErrNoRows) {
		return AutomaticCycle{}, false, nil
	}
	if err != nil {
		return AutomaticCycle{}, false, ErrAutomaticCycle
	}
	c.StartedAt, c.Uptime = time.Unix(0, started).UTC(), time.Duration(uptime)
	if finished.Valid {
		c.FinishedAt, c.Summary = time.Unix(0, finished.Int64).UTC(), json.RawMessage(summary.String)
	}
	return c, true, nil
}

// LatestAutomaticCycle returns the most recently committed cycle start for one
// scope and authorization. It orders by insertion, not by the wall-clock start
// time, so a clock step cannot make an older cycle look like the latest.
func (s *Store) LatestAutomaticCycle(ctx context.Context, scopeID, authorizationID string) (AutomaticCycle, bool, error) {
	if s == nil || s.gatewayHistoryDB == nil || scopeID == "" || authorizationID == "" {
		return AutomaticCycle{}, false, ErrAutomaticCycle
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	rows, err := s.gatewayHistoryDB.QueryContext(ctx, `SELECT id, authorization_id, scope_id, started_at_ns, boot_session, uptime_ns, finished_at_ns, summary
 FROM automatic_check_cycles WHERE scope_id = ? AND authorization_id = ? ORDER BY rowid DESC LIMIT 1`, scopeID, authorizationID)
	if err != nil {
		return AutomaticCycle{}, false, ErrAutomaticCycle
	}
	defer rows.Close()
	var found []AutomaticCycle
	for rows.Next() {
		var (
			c               AutomaticCycle
			started, uptime int64
			finished        sql.NullInt64
			summary         sql.NullString
		)
		if err := rows.Scan(&c.ID, &c.AuthorizationID, &c.ScopeID, &started, &c.BootSession, &uptime, &finished, &summary); err != nil {
			return AutomaticCycle{}, false, ErrAutomaticCycle
		}
		c.StartedAt, c.Uptime = time.Unix(0, started).UTC(), time.Duration(uptime)
		if finished.Valid {
			c.FinishedAt, c.Summary = time.Unix(0, finished.Int64).UTC(), json.RawMessage(summary.String)
		}
		found = append(found, c)
	}
	if rows.Err() != nil {
		return AutomaticCycle{}, false, ErrAutomaticCycle
	}
	if len(found) == 0 {
		return AutomaticCycle{}, false, nil
	}
	return found[0], true, nil
}
