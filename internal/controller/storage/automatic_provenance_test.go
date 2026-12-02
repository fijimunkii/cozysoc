package storage

import (
	"context"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
)

func auditActor(t *testing.T, s *Store, id string) string {
	t.Helper()
	var actor string
	if err := s.conn.QueryRowContext(context.Background(), `SELECT actor FROM audit_events WHERE id = ?`, id).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	return actor
}

func TestAutomaticGatewayRunsAreAttributedToTheController(t *testing.T) {
	s, q, events := historyStore(t)
	automatic := &gatewayrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	for i := range events {
		events[i].SchemaVersion = gatewayrun.EventSchemaVersion
		events[i].Automatic = automatic
	}
	insertHistory(t, s, events)
	if got := auditActor(t, s, "audit.gateway-run."+events[0].RunID+".authorized"); got != "controller" {
		t.Fatalf("authorized actor = %q; want controller", got)
	}
	page, err := s.ReadGatewayHistory(context.Background(), q)
	if err != nil || len(page.Runs) != 1 || page.Runs[0].Automatic == nil || *page.Runs[0].Automatic != *automatic {
		t.Fatalf("history = %+v, %v", page, err)
	}
}

func TestOneShotGatewayRunsKeepThePersonAsApprover(t *testing.T) {
	s, q, events := historyStore(t)
	for i := range events {
		events[i].SchemaVersion = gatewayrun.EventSchemaVersion
	}
	insertHistory(t, s, events)
	if got := auditActor(t, s, "audit.gateway-run."+events[0].RunID+".authorized"); got != "local-os-user" {
		t.Fatalf("authorized actor = %q; want local-os-user", got)
	}
	page, err := s.ReadGatewayHistory(context.Background(), q)
	if err != nil || len(page.Runs) != 1 || page.Runs[0].Automatic != nil {
		t.Fatalf("history = %+v, %v", page, err)
	}
}

func TestGatewayRunWithMixedProvenanceIsRejected(t *testing.T) {
	s, q, events := historyStore(t)
	for i := range events {
		events[i].SchemaVersion = gatewayrun.EventSchemaVersion
	}
	events[2].Automatic = &gatewayrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	insertHistory(t, s, events)
	if page, err := s.ReadGatewayHistory(context.Background(), q); err == nil && len(page.Runs) == 1 {
		t.Fatalf("a run whose phases disagree on provenance was accepted: %+v", page.Runs[0])
	}
}

func TestAutomaticProvenanceNeedsTheNewEventVersion(t *testing.T) {
	_, _, events := historyStore(t)
	e := events[0]
	e.Automatic = &gatewayrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	e.SchemaVersion = gatewayrun.EventSchemaVersion - 1
	if gatewayrun.ValidateEvent(e) == nil {
		t.Fatal("an older gateway event version carried automatic provenance")
	}
	e.SchemaVersion = gatewayrun.EventSchemaVersion
	e.Automatic = &gatewayrun.Automatic{AuthorizationID: "Bad ID", CycleID: "cycle.4567"}
	if gatewayrun.ValidateEvent(e) == nil {
		t.Fatal("a malformed authorization ID was accepted")
	}

	_, _, dns := dnsHistoryStore(t)
	d := dns[0]
	d.Automatic = &resolverrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	d.SchemaVersion = resolverrun.EventSchemaVersion - 1
	if resolverrun.ValidateEvent(d) == nil {
		t.Fatal("an older resolver event version carried automatic provenance")
	}
}

func TestAutomaticResolverRunsAreAttributedToTheController(t *testing.T) {
	s, q, events := dnsHistoryStore(t)
	automatic := &resolverrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	for i := range events {
		events[i].SchemaVersion = resolverrun.EventSchemaVersion
		events[i].Automatic = automatic
	}
	insertDNSHistory(t, s, events)
	if got := auditActor(t, s, "audit.resolver-run."+events[0].RunID+".authorized"); got != "controller" {
		t.Fatalf("authorized actor = %q; want controller", got)
	}
	page, err := s.ReadResolverHistory(context.Background(), q)
	if err != nil || len(page.Runs) != 1 || page.Runs[0].Automatic == nil || *page.Runs[0].Automatic != *automatic {
		t.Fatalf("history = %+v, %v", page, err)
	}
}
