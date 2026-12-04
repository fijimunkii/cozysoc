package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
	"time"
)

type cycleDiagnosisStub struct {
	*diagnosisStoreStub
	cycle storage.AutomaticCycleRuns
	found bool
	err   error
}

func (s *cycleDiagnosisStub) ReadLatestAutomaticCycle(_ context.Context, scope string, _ time.Time) (storage.AutomaticCycleRuns, bool, error) {
	if scope != "scope.home" {
		return storage.AutomaticCycleRuns{}, false, errors.New("wrong scope")
	}
	return s.cycle, s.found, s.err
}

// cycleFixture is a finished cycle whose gateway and DNS runs are the
// fixture's comparable one-shot pair, marked as that cycle's.
func cycleFixture(t *testing.T) (*controllerAPIHandler, *cycleDiagnosisStub) {
	t.Helper()
	h, s := diagnosisFixture(t)
	g, d := s.page.Gateway.Runs[0], s.page.Resolver.Runs[0]
	g.Automatic = &gatewayrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	d.Automatic = &resolverrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	started := g.LastAuditAt.Add(-5 * time.Second)
	stub := &cycleDiagnosisStub{diagnosisStoreStub: s, found: true, cycle: storage.AutomaticCycleRuns{AuthorizationID: "automatic-checks.0123", ResolverIncluded: true,
		Cycle:   storage.AutomaticCycle{ID: "cycle.4567", StartedAt: started, FinishedAt: d.LastAuditAt, Summary: json.RawMessage(`{"gateway":"ran","resolver":"ran"}`)},
		Gateway: &g, Resolver: &d}}
	h.store = stub
	return h, stub
}

func TestDiagnosisComparesTheLatestCycleAsAUnit(t *testing.T) {
	h, s := cycleFixture(t)
	// The one-shot list holds an unrelated, newer pair that must not be used.
	s.page.Gateway.Runs, s.page.Resolver.Runs = nil, nil
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Basis != "automatic-cycle" || out.Conclusion != "selected-checks-matched" || len(out.Compared) != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	if c := out.Cycle; c == nil || c.ID != "cycle.4567" || !c.Finished || c.Gateway != "ran" || c.Resolver != "ran" {
		t.Fatalf("cycle = %+v", out.Cycle)
	}
}

func TestDiagnosisNeverFillsAnUnfinishedCycleFromEarlierRuns(t *testing.T) {
	h, s := cycleFixture(t)
	s.cycle.Cycle.FinishedAt, s.cycle.Cycle.Summary, s.cycle.Resolver = time.Time{}, nil, nil
	// The one-shot list still has a usable DNS run; it must not be used.
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Basis != "automatic-cycle" || out.Conclusion != "insufficient-evidence" {
		t.Fatalf("%+v %v", out, err)
	}
	if c := out.Cycle; c.Finished || c.Gateway != "unknown" || c.Resolver != "unknown" {
		t.Fatalf("cycle = %+v", c)
	}
}

func TestDiagnosisUsesOneShotRunsForAGatewayOnlyApproval(t *testing.T) {
	h, s := cycleFixture(t)
	s.cycle.ResolverIncluded, s.cycle.Resolver = false, nil
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Basis != "one-shot" || out.Cycle != nil || out.Conclusion != "selected-checks-matched" {
		t.Fatalf("%+v %v", out, err)
	}
	s.found = false
	if out, err := h.QualityDiagnosis(context.Background()); err != nil || out.Basis != "one-shot" {
		t.Fatalf("no cycle: %+v %v", out, err)
	}
}

func TestDiagnosisRejectsAMalformedCycle(t *testing.T) {
	for name, edit := range map[string]func(*cycleDiagnosisStub){
		"read error": func(s *cycleDiagnosisStub) { s.err = storage.ErrQualityHistory },
		"extra layer": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","resolver":"ran","https":"ran"}`)
		},
		"unknown result": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"healthy","resolver":"ran"}`)
		},
		"not an object": func(s *cycleDiagnosisStub) { s.cycle.Cycle.Summary = json.RawMessage(`["ran"]`) },
	} {
		t.Run(name, func(t *testing.T) {
			h, s := cycleFixture(t)
			edit(s)
			if _, err := h.QualityDiagnosis(context.Background()); err == nil {
				t.Fatal("accepted a malformed cycle")
			}
		})
	}
}
