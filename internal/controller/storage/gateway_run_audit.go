package storage

import (
	"context"
	"encoding/json"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
)

const GatewayRunAuditKind = "gateway-run"

var _ gatewayrun.Auditor = (*Store)(nil)

// InsertGatewayRunAudit uses the existing durable, quota/retention-controlled
// audit store. It does not persist tickets or grant/recover execution authority.
// One unique row per run/phase avoids silently duplicating lifecycle evidence.
func (s *Store) InsertGatewayRunAudit(ctx context.Context, event gatewayrun.Event) error {
	if s == nil || s.conn == nil {
		return gatewayrun.ErrAudit
	}
	if err := gatewayrun.ValidateEvent(event); err != nil {
		return err
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return gatewayrun.ErrAudit
	}
	// A person approves a one-shot run; a standing authorization's automatic
	// run is authorized by the controller (ADR 0008).
	actor := "controller"
	if event.State == "authorized" && event.Automatic == nil {
		actor = "local-os-user"
	}
	return s.InsertAuditEvent(ctx, domain.AuditEvent{
		ID:   "audit.gateway-run." + event.RunID + "." + event.State,
		Kind: GatewayRunAuditKind, Actor: actor, OccurredAt: event.At.UTC(), SchemaVersion: event.SchemaVersion,
		Payload: payload, Retention: runAuditRetentionFor(event.Automatic != nil),
	})
}

// runAuditRetentionFor is a run audit's retention class. A person-approved
// run keeps the audit retention; an automatic run, about 96 a day per layer,
// is kept for the standard 30 days (ADR 0008 §5).
func runAuditRetentionFor(automatic bool) domain.RetentionClass {
	if automatic {
		return domain.RetentionStandard
	}
	return domain.RetentionAudit
}

// runAuditRetention reports whether a stored run audit's class is one its
// writer could have used. Automatic runs saved before they moved to the
// standard class keep the audit class.
func runAuditRetention(class string, automatic bool) bool {
	return class == string(domain.RetentionAudit) || (automatic && class == string(domain.RetentionStandard))
}
