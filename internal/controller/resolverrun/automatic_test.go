package resolverrun

import (
	"context"
	"errors"
	"testing"
)

func TestRunAutomaticRecordsProvenanceOnEveryPhase(t *testing.T) {
	h := setup(t)
	r := h.prepare(t)
	if _, err := h.control.RunAutomatic(context.Background(), r.Ticket, Automatic{AuthorizationID: "Not Valid", CycleID: "cycle.1"}); !errors.Is(err, ErrConsent) {
		t.Fatalf("malformed provenance: err = %v", err)
	}
	if h.calls.Load() != 0 || len(h.audit.all()) != 0 {
		t.Fatal("malformed provenance authorized work")
	}
	automatic := Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	result, err := h.control.RunAutomatic(context.Background(), r.Ticket, automatic)
	if err != nil || result.Outcome != "completed" || h.calls.Load() != 1 {
		t.Fatalf("RunAutomatic = %+v, %v (executor calls %d)", result, err, h.calls.Load())
	}
	events := h.audit.all()
	if len(events) != 3 {
		t.Fatalf("audits = %d; want 3", len(events))
	}
	for _, e := range events {
		if e.Automatic == nil || *e.Automatic != automatic || e.SchemaVersion != EventSchemaVersion {
			t.Fatalf("%s phase provenance = %+v (version %d)", e.State, e.Automatic, e.SchemaVersion)
		}
	}
	if _, err := h.control.RunAutomatic(context.Background(), r.Ticket, automatic); !errors.Is(err, ErrReview) {
		t.Fatalf("replayed ticket: err = %v", err)
	}
}

func TestOneShotRunsCarryNoProvenance(t *testing.T) {
	h := setup(t)
	r := h.prepare(t)
	if _, err := h.control.Run(context.Background(), r.Ticket, true); err != nil {
		t.Fatal(err)
	}
	for _, e := range h.audit.all() {
		if e.Automatic != nil {
			t.Fatalf("%s phase of a one-shot run carries provenance", e.State)
		}
	}
}
