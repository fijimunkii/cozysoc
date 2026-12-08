package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// The active checks whose availability is a stored opt-in (ADR 0012). An
// opt-in makes a check's native protocol available; every run still needs its
// own approval.
const (
	CheckGateway  = "gateway"
	CheckResolver = "resolver"
	CheckHTTPS    = "https"
)

// Who stored an opt-in. A serve flag only ever turns a check on, and never
// replaces the local user's choice.
const (
	CheckOptInSourceFlag = "serve-flag"
	CheckOptInSourceUser = "local-user"
)

// CheckOptInAuditKind is the audit kind of every stored opt-in change.
const CheckOptInAuditKind = "check-opt-in"

// CheckNames lists the checks in their fixed order.
var CheckNames = []string{CheckGateway, CheckResolver, CheckHTTPS}

var ErrUnknownCheck = errors.New("unknown check")

// CheckOptIn is one check's stored opt-in. Chosen is false when none is
// stored, and the check is then off.
type CheckOptIn struct {
	Check     string
	Enabled   bool
	Chosen    bool
	Source    string
	ChangedAt time.Time
}

func knownCheck(check string) bool {
	for _, name := range CheckNames {
		if check == name {
			return true
		}
	}
	return false
}

// CheckOptIns returns the stored opt-in of every check, in CheckNames order.
func (s *Store) CheckOptIns(ctx context.Context) ([]CheckOptIn, error) {
	if s == nil || s.conn == nil {
		return nil, fmt.Errorf("storage is unavailable")
	}
	return readCheckOptIns(ctx, s.conn)
}

type checkOptInReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readCheckOptIns(ctx context.Context, reader checkOptInReader) ([]CheckOptIn, error) {
	rows, err := reader.QueryContext(ctx, `SELECT check_name, enabled, source, changed_at_ns FROM check_opt_ins`)
	if err != nil {
		return nil, fmt.Errorf("read check opt-ins: %w", err)
	}
	defer rows.Close()
	stored := map[string]CheckOptIn{}
	for rows.Next() {
		var (
			row     CheckOptIn
			enabled int
			changed int64
		)
		if err := rows.Scan(&row.Check, &enabled, &row.Source, &changed); err != nil {
			return nil, fmt.Errorf("read check opt-ins: %w", err)
		}
		row.Enabled, row.Chosen, row.ChangedAt = enabled == 1, true, time.Unix(0, changed).UTC()
		stored[row.Check] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read check opt-ins: %w", err)
	}
	out := make([]CheckOptIn, 0, len(CheckNames))
	for _, name := range CheckNames {
		row, ok := stored[name]
		if !ok {
			row = CheckOptIn{Check: name}
		}
		out = append(out, row)
	}
	return out, nil
}

// CheckOptInOverrideAuditKind records a run in which a serve flag made a check
// available although the local user stored it as off.
const CheckOptInOverrideAuditKind = "check-opt-in-override"

// RecordCheckOptInFlags stores each named check as on, chosen by a serve flag,
// when nothing is stored for it yet, and returns the checks it stored. A check
// already stored by either source is left alone. A check the local user stored
// as off is returned in overridden: the flag makes it available for this run
// anyway, and an override audit event records that. Every audit event commits
// in the same transaction as the opt-ins.
func (s *Store) RecordCheckOptInFlags(ctx context.Context, checks []string) (recorded, overridden []string, err error) {
	if s == nil || s.conn == nil {
		return nil, nil, fmt.Errorf("storage is unavailable")
	}
	for _, check := range checks {
		if !knownCheck(check) {
			return nil, nil, ErrUnknownCheck
		}
	}
	if len(checks) == 0 {
		return nil, nil, nil
	}
	now := s.now().UTC()
	expiresAt, err := s.expiry(domain.RetentionAudit)
	if err != nil {
		return nil, nil, err
	}
	pinned, tx, err := s.beginWrite(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin check opt-in transaction: %w", err)
	}
	defer pinned.Close()
	defer tx.Rollback()
	stored, err := readCheckOptIns(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	current := map[string]CheckOptIn{}
	for _, row := range stored {
		current[row.Check] = row
	}
	for _, check := range checks {
		row := current[check]
		switch {
		case !row.Chosen:
			if _, err := tx.ExecContext(ctx, `INSERT INTO check_opt_ins (check_name, enabled, source, changed_at_ns) VALUES (?, 1, ?, ?)`,
				check, CheckOptInSourceFlag, now.UnixNano()); err != nil {
				return nil, nil, wrapWrite("save check opt-in", err)
			}
			if err := appendCheckOptInAudit(ctx, tx, now, expiresAt, check, false, true, CheckOptInSourceFlag); err != nil {
				return nil, nil, err
			}
			recorded = append(recorded, check)
		case !row.Enabled:
			if err := appendCheckOptInEvent(ctx, tx, now, expiresAt, CheckOptInOverrideAuditKind, "audit.check-opt-in-override",
				map[string]any{"check": check, "stored_enabled": false, "stored_source": row.Source, "available_this_run": true, "by": CheckOptInSourceFlag}); err != nil {
				return nil, nil, err
			}
			overridden = append(overridden, check)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, wrapWrite("commit check opt-in transaction", err)
	}
	return recorded, overridden, nil
}

// SetCheckOptIn stores the local user's choice for one check, with an audit
// event, and returns the opt-in before and after. Choosing what is already
// stored as the user's choice changes nothing and writes no audit.
func (s *Store) SetCheckOptIn(ctx context.Context, check string, enabled bool) (previous, current CheckOptIn, err error) {
	if s == nil || s.conn == nil {
		return CheckOptIn{}, CheckOptIn{}, fmt.Errorf("storage is unavailable")
	}
	if !knownCheck(check) {
		return CheckOptIn{}, CheckOptIn{}, ErrUnknownCheck
	}
	now := s.now().UTC()
	expiresAt, err := s.expiry(domain.RetentionAudit)
	if err != nil {
		return CheckOptIn{}, CheckOptIn{}, err
	}
	pinned, tx, err := s.beginWrite(ctx)
	if err != nil {
		return CheckOptIn{}, CheckOptIn{}, fmt.Errorf("begin check opt-in transaction: %w", err)
	}
	defer pinned.Close()
	defer tx.Rollback()
	all, err := readCheckOptIns(ctx, tx)
	if err != nil {
		return CheckOptIn{}, CheckOptIn{}, err
	}
	for _, row := range all {
		if row.Check == check {
			previous = row
		}
	}
	if previous.Chosen && previous.Source == CheckOptInSourceUser && previous.Enabled == enabled {
		return previous, previous, nil
	}
	value := 0
	if enabled {
		value = 1
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO check_opt_ins (check_name, enabled, source, changed_at_ns) VALUES (?, ?, ?, ?)
		ON CONFLICT (check_name) DO UPDATE SET enabled = excluded.enabled, source = excluded.source, changed_at_ns = excluded.changed_at_ns`,
		check, value, CheckOptInSourceUser, now.UnixNano()); err != nil {
		return CheckOptIn{}, CheckOptIn{}, wrapWrite("save check opt-in", err)
	}
	if err := appendCheckOptInAudit(ctx, tx, now, expiresAt, check, previous.Enabled, enabled, CheckOptInSourceUser); err != nil {
		return CheckOptIn{}, CheckOptIn{}, err
	}
	if err := tx.Commit(); err != nil {
		return CheckOptIn{}, CheckOptIn{}, wrapWrite("commit check opt-in transaction", err)
	}
	current = CheckOptIn{Check: check, Enabled: enabled, Chosen: true, Source: CheckOptInSourceUser, ChangedAt: time.Unix(0, now.UnixNano()).UTC()}
	return previous, current, nil
}

func appendCheckOptInAudit(ctx context.Context, tx *sql.Tx, now time.Time, expiresAt int64, check string, previous, enabled bool, source string) error {
	return appendCheckOptInEvent(ctx, tx, now, expiresAt, CheckOptInAuditKind, "audit.check-opt-in",
		map[string]any{"check": check, "previous_enabled": previous, "enabled": enabled, "source": source})
}

func appendCheckOptInEvent(ctx context.Context, tx *sql.Tx, now time.Time, expiresAt int64, kind, idPrefix string, fields map[string]any) error {
	payload, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("encode check opt-in audit payload: %w", err)
	}
	id, err := randomID(idPrefix)
	if err != nil {
		return err
	}
	event := domain.AuditEvent{ID: id, Kind: kind, Actor: "local-os-user", OccurredAt: now, SchemaVersion: 1, Payload: payload, Retention: domain.RetentionAudit}
	if err := domain.ValidateAuditEvent(event); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events (id, kind, actor, occurred_at_ns, schema_version, payload, retention_class, expires_at_ns)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, event.ID, event.Kind, event.Actor, unixNanos(now), event.SchemaVersion, string(payload), event.Retention, expiresAt); err != nil {
		return wrapWrite("insert check opt-in audit event", err)
	}
	return nil
}
