package gatewayrun

import (
	"context"
	"errors"
	"testing"
)

func TestRunAutomaticRecordsProvenanceOnEveryPhase(t *testing.T) {
	c, _, audit, calls := fixture(t)
	r := prepare(t, c)
	if _, err := c.RunAutomatic(context.Background(), r.Ticket, Automatic{AuthorizationID: "Not Valid", CycleID: "cycle.1"}, passGuard); !errors.Is(err, ErrConsent) {
		t.Fatalf("malformed provenance: err = %v", err)
	}
	if calls.Load() != 0 || len(audit.copy()) != 0 {
		t.Fatal("malformed provenance authorized work")
	}
	automatic := Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	result, err := c.RunAutomatic(context.Background(), r.Ticket, automatic, passGuard)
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
	if _, err := c.RunAutomatic(context.Background(), r.Ticket, automatic, passGuard); !errors.Is(err, ErrReview) {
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

func passGuard(context.Context) error { return nil }

func TestRunAutomaticRequiresAndAppliesItsGuard(t *testing.T) {
	c, clock, audit, calls := fixture(t)
	r := prepare(t, c)
	automatic := Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	if _, err := c.RunAutomatic(context.Background(), r.Ticket, automatic, nil); !errors.Is(err, ErrConsent) {
		t.Fatalf("no guard: err = %v", err)
	}
	var sawGuard bool
	c.deps.Executor = errorExecutor(clock, func(_ context.Context, s Selection) error {
		sawGuard = s.Guard != nil
		calls.Add(1)
		return nil
	})
	if _, err := c.RunAutomatic(context.Background(), r.Ticket, automatic, passGuard); err != nil || !sawGuard {
		t.Fatalf("guarded run: err = %v, executor saw guard = %v", err, sawGuard)
	}

	clock.add(RunInterval)
	r = prepare(t, c)
	before := calls.Load()
	result, err := c.RunAutomatic(context.Background(), r.Ticket, automatic, func(context.Context) error { return errors.New("network changed") })
	if !errors.Is(err, ErrPreflight) || result.Outcome != "blocked" || calls.Load() != before {
		t.Fatalf("failing guard: %+v, %v (executor calls %d -> %d)", result, err, before, calls.Load())
	}
	last := audit.copy()
	if e := last[len(last)-1]; e.State != "finished" || e.Outcome != "blocked" || e.Reason != "preflight-unavailable" || e.Automatic == nil {
		t.Fatalf("terminal audit = %+v", e)
	}
	for _, e := range last[len(last)-2:] {
		if e.State == "admitted" {
			t.Fatal("a run whose guard failed was admitted")
		}
	}
}

func TestPanickingGuardBlocksTheRunAndFinishesItsAudit(t *testing.T) {
	c, _, audit, calls := fixture(t)
	r := prepare(t, c)
	automatic := Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	result, err := c.RunAutomatic(context.Background(), r.Ticket, automatic, func(context.Context) error { panic("guard bug") })
	if !errors.Is(err, ErrPreflight) || result.Outcome != "blocked" || calls.Load() != 0 {
		t.Fatalf("panicking guard: %+v, %v", result, err)
	}
	last := audit.copy()
	if e := last[len(last)-1]; e.State != "finished" || e.Reason != "preflight-unavailable" {
		t.Fatalf("terminal audit = %+v", e)
	}
}
