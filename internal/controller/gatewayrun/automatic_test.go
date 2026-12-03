package gatewayrun

import (
	"context"
	"errors"
	"testing"
)

func TestRunAutomaticRecordsProvenanceOnEveryPhase(t *testing.T) {
	c, _, audit, calls := fixture(t)
	r := prepare(t, c)
	if _, err := c.RunAutomatic(context.Background(), r.Ticket, Automatic{AuthorizationID: "Not Valid", CycleID: "cycle.1"}); !errors.Is(err, ErrConsent) {
		t.Fatalf("malformed provenance: err = %v", err)
	}
	if calls.Load() != 0 || len(audit.copy()) != 0 {
		t.Fatal("malformed provenance authorized work")
	}
	automatic := Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	result, err := c.RunAutomatic(context.Background(), r.Ticket, automatic)
	if err != nil || result.Outcome != "completed" || calls.Load() != 1 {
		t.Fatalf("RunAutomatic = %+v, %v (executor calls %d)", result, err, calls.Load())
	}
	events := audit.copy()
	if len(events) != 3 {
		t.Fatalf("audits = %d; want 3", len(events))
	}
	for _, e := range events {
		if e.Automatic == nil || *e.Automatic != automatic || e.SchemaVersion != EventSchemaVersion {
			t.Fatalf("%s phase provenance = %+v (version %d)", e.State, e.Automatic, e.SchemaVersion)
		}
	}
	if _, err := c.RunAutomatic(context.Background(), r.Ticket, automatic); !errors.Is(err, ErrReview) {
		t.Fatalf("replayed ticket: err = %v", err)
	}
}

func TestOneShotRunsCarryNoProvenance(t *testing.T) {
	c, _, audit, _ := fixture(t)
	r := prepare(t, c)
	if _, err := c.Run(context.Background(), r.Ticket, true); err != nil {
		t.Fatal(err)
	}
	for _, e := range audit.copy() {
		if e.Automatic != nil {
			t.Fatalf("%s phase of a one-shot run carries provenance", e.State)
		}
	}
}
