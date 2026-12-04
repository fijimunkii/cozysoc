package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
)

const (
	// AutomaticCycleRunWindow bounds where a cycle's run audits can be: the
	// cycle deadline is 30 seconds, and each audit write has its own timeout.
	AutomaticCycleRunWindow = 2 * time.Minute
	// MaxAutomaticCycleScan bounds the audit rows inspected per layer.
	MaxAutomaticCycleScan = 64
)

// AutomaticCycleRuns is the latest cycle of the active automatic-check
// authorization in a scope, with the runs that name it (ADR 0008 §5).
type AutomaticCycleRuns struct {
	AuthorizationID  string
	ResolverIncluded bool
	Cycle            AutomaticCycle
	Gateway          *gatewayrun.RetainedRun
	Resolver         *resolverrun.RetainedRun
	// ScanTruncated means the bounded audit read filled up, so a run of this
	// cycle may not have been found.
	ScanTruncated bool
}

// ReadLatestAutomaticCycle reads, in one read-only snapshot, the scope's
// active authorization, its latest committed cycle (by commit order) and the
// gateway and resolver runs whose every phase names that authorization and
// cycle. It reports false when no authorization is active, none of its cycles
// is retained, or the latest one started outside the 24-hour window before
// asOf. It never writes, probes or restores approval.
func (s *Store) ReadLatestAutomaticCycle(ctx context.Context, scopeID string, asOf time.Time) (AutomaticCycleRuns, bool, error) {
	if s == nil || s.gatewayHistoryDB == nil || s.now == nil || validateQueryID("scope", scopeID) != nil ||
		asOf.IsZero() || !time.Unix(0, asOf.UnixNano()).Equal(asOf) {
		return AutomaticCycleRuns{}, false, ErrQualityHistory
	}
	retainedAt := max(s.now().UnixNano(), asOf.UnixNano())
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	defer tx.Rollback()
	out, ok, err := readLatestAutomaticCycleTx(ctx, tx, scopeID, asOf, retainedAt)
	if err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	return out, ok, nil
}

func readLatestAutomaticCycleTx(ctx context.Context, tx *sql.Tx, scopeID string, asOf time.Time, retainedAt int64) (AutomaticCycleRuns, bool, error) {
	var out AutomaticCycleRuns
	var resolver sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT id, resolver_selection_id FROM automatic_check_authorizations
 WHERE scope_id = ? AND revoked_at_ns IS NULL`, scopeID).Scan(&out.AuthorizationID, &resolver)
	if errors.Is(err, sql.ErrNoRows) {
		return AutomaticCycleRuns{}, false, nil
	}
	if err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	out.ResolverIncluded = resolver.Valid
	var started, uptime, expires int64
	var finished sql.NullInt64
	var summary sql.NullString
	c := &out.Cycle
	err = tx.QueryRowContext(ctx, `SELECT id, authorization_id, scope_id, started_at_ns, boot_session, uptime_ns, finished_at_ns, summary, expires_at_ns
 FROM automatic_check_cycles WHERE scope_id = ? AND authorization_id = ? ORDER BY rowid DESC LIMIT 1`, scopeID, out.AuthorizationID).
		Scan(&c.ID, &c.AuthorizationID, &c.ScopeID, &started, &c.BootSession, &uptime, &finished, &summary, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return AutomaticCycleRuns{}, false, nil
	}
	if err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	// A cycle record past its retention is not evidence, even before pruning.
	if expires <= retainedAt {
		return AutomaticCycleRuns{}, false, nil
	}
	c.StartedAt, c.Uptime = time.Unix(0, started).UTC(), time.Duration(uptime)
	if finished.Valid {
		if !summary.Valid || !json.Valid([]byte(summary.String)) {
			return AutomaticCycleRuns{}, false, ErrQualityHistory
		}
		c.FinishedAt, c.Summary = time.Unix(0, finished.Int64).UTC(), json.RawMessage(summary.String)
	}
	if c.StartedAt.Before(asOf.Add(-GatewayHistoryWindow)) || c.StartedAt.After(asOf) {
		return AutomaticCycleRuns{}, false, nil
	}
	from, until := started, min(started+int64(AutomaticCycleRunWindow), asOf.UnixNano())

	gatewayEvents := map[string][]gatewayrun.Event{}
	truncated, err := scanCycleAudits(ctx, tx, gatewayHistoryColumns, from, until, func(row *sql.Rows) error {
		a, err := scanGatewayAudit(row)
		if err != nil {
			return err
		}
		if a.kind != GatewayRunAuditKind || a.expires <= retainedAt {
			return nil
		}
		e, err := a.event()
		if err != nil {
			return err
		}
		if e.Automatic != nil && e.Automatic.AuthorizationID == out.AuthorizationID && e.Automatic.CycleID == c.ID {
			if e.ScopeID != scopeID {
				return ErrQualityHistory
			}
			gatewayEvents[e.RunID] = append(gatewayEvents[e.RunID], e)
		}
		return nil
	})
	if err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	out.ScanTruncated = truncated
	resolverEvents := map[string][]resolverrun.Event{}
	truncated, err = scanCycleAudits(ctx, tx, resolverHistoryColumns, from, until, func(row *sql.Rows) error {
		a, err := scanResolverAudit(row)
		if err != nil {
			return err
		}
		if a.kind != ResolverRunAuditKind || a.expires <= retainedAt {
			return nil
		}
		e, err := a.event()
		if err != nil {
			return err
		}
		if e.Automatic != nil && e.Automatic.AuthorizationID == out.AuthorizationID && e.Automatic.CycleID == c.ID {
			if e.Observer.ScopeID != scopeID {
				return ErrQualityHistory
			}
			resolverEvents[e.RunID] = append(resolverEvents[e.RunID], e)
		}
		return nil
	})
	if err != nil {
		return AutomaticCycleRuns{}, false, err
	}
	out.ScanTruncated = out.ScanTruncated || truncated
	// A cycle runs each layer at most once.
	if len(gatewayEvents) > 1 || len(resolverEvents) > 1 {
		return AutomaticCycleRuns{}, false, ErrQualityHistory
	}
	for _, events := range gatewayEvents {
		run, err := gatewayrun.DescribeRetainedRun(events, asOf)
		if err != nil {
			return AutomaticCycleRuns{}, false, err
		}
		out.Gateway = &run
	}
	for _, events := range resolverEvents {
		run, err := resolverrun.DescribeRetainedRun(events, asOf)
		if err != nil {
			return AutomaticCycleRuns{}, false, err
		}
		out.Resolver = &run
	}
	return out, true, nil
}

// scanCycleAudits visits at most MaxAutomaticCycleScan audit rows in
// [from, until] through the audit-time index and reports whether more exist.
func scanCycleAudits(ctx context.Context, tx *sql.Tx, columns string, from, until int64, visit func(*sql.Rows) error) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM audit_events INDEXED BY audit_events_time_idx
 WHERE occurred_at_ns >= ? AND occurred_at_ns <= ? ORDER BY occurred_at_ns ASC, id ASC LIMIT ?`, from, until, MaxAutomaticCycleScan+1)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if count > MaxAutomaticCycleScan {
			return true, rows.Err()
		}
		if err := visit(rows); err != nil {
			return false, err
		}
	}
	return false, rows.Err()
}
