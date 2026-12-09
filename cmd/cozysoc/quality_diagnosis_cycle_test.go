package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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
	// The cycle's runs have their own IDs; the one-shot pair stays listed.
	g.RunID, d.RunID = strings.Repeat("c", 32), strings.Repeat("d", 32)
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
	h, _ := cycleFixture(t)
	// The one-shot pair is still listed and comparable; only the cycle's runs are used.
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Basis != "automatic-cycle" || out.Conclusion != "selected-checks-matched" || len(out.Compared) != 2 {
		t.Fatalf("%+v %v", out, err)
	}
	for _, ref := range out.Compared {
		if ref.RunID != strings.Repeat("c", 32) && ref.RunID != strings.Repeat("d", 32) {
			t.Fatalf("compared a run outside the cycle: %+v", out.Compared)
		}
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

func TestDiagnosisNeverFillsASkippedLayerFromOneShotRuns(t *testing.T) {
	h, s := cycleFixture(t)
	s.cycle.Cycle.Summary, s.cycle.Resolver = json.RawMessage(`{"gateway":"ran","resolver":"skipped"}`), nil
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Basis != "automatic-cycle" || out.Conclusion != "insufficient-evidence" || out.Cycle.Resolver != "skipped" {
		t.Fatalf("%+v %v", out, err)
	}
	for _, r := range out.Selected {
		if r.Kind == "resolver" {
			t.Fatalf("selected a one-shot DNS run for a skipped layer: %+v", r)
		}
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
		"missing resolver": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","names":"ran"}`)
		},
		"bad names result": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","resolver":"ran","names":"named"}`)
		},
		"names ran without counts": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","resolver":"ran","names":"ran"}`)
		},
		"counts without a names result": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","resolver":"ran","names_asked":"1"}`)
		},
		"more outcomes than questions": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","resolver":"ran","names":"ran","names_asked":"1","names_named":"1","names_no_name":"1","names_no_answer":"0"}`)
		},
		"names ran after a skipped gateway": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"skipped","resolver":"ran","names":"ran","names_asked":"0","names_named":"0","names_no_name":"0","names_no_answer":"0"}`)
		},
		"bad names count": func(s *cycleDiagnosisStub) {
			s.cycle.Cycle.Summary = json.RawMessage(`{"gateway":"ran","resolver":"ran","names":"ran","names_asked":"12"}`)
		},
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

// A cycle of an approval with router names (ADR 0013) records that layer and
// its counts too; the comparison still uses the cycle's gateway and DNS runs.
func TestDiagnosisComparesACycleThatAlsoAskedForNames(t *testing.T) {
	for _, summary := range []string{
		`{"gateway":"ran","resolver":"ran","names":"ran","names_asked":"3","names_named":"2","names_no_name":"1","names_no_answer":"0"}`,
		`{"gateway":"ran","resolver":"ran","names":"disabled"}`,
	} {
		h, s := cycleFixture(t)
		s.cycle.Cycle.Summary = json.RawMessage(summary)
		out, err := h.QualityDiagnosis(context.Background())
		if err != nil || out.Basis != "automatic-cycle" || out.Conclusion != "selected-checks-matched" || out.Cycle == nil || !out.Cycle.Finished {
			t.Fatalf("%s: %+v %v", summary, out, err)
		}
	}
}
