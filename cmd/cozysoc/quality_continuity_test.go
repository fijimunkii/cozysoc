package main

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
)

const continuityLimitation = qualityContinuityLimitation

// requireContinuityUnknown checks the shape every continuity conclusion shares
// with the other unknown conclusions, and that the browser accepts it.
func requireContinuityUnknown(t *testing.T, out api.QualityDiagnosis, err error, conclusion string) {
	t.Helper()
	if err != nil || out.Conclusion != conclusion || out.Confidence != "unknown" || len(out.Compared) != 0 || out.Compared == nil ||
		len(out.Selected) == 0 || out.EvidenceStart != nil || out.EvidenceEnd != nil || out.SchemaVersion != qualityDiagnosisSchemaVersion {
		t.Fatalf("%+v %v", out, err)
	}
	if (out.ControllerGap != nil) != (conclusion == conclusionObservationGap) || slices.Contains(out.Limitations, continuityLimitation) {
		t.Fatalf("controller gap or limitation inconsistent: %+v", out)
	}
	web, err := projectWebQualityDiagnosis(out)
	if err != nil || web.Conclusion != conclusion || !reflect.DeepEqual(web.ControllerGap, out.ControllerGap) {
		t.Fatalf("projection: %+v %v", web, err)
	}
}

func TestDiagnosisNeedsAdmissionAndTerminalStamps(t *testing.T) {
	for name, edit := range map[string]func(*diagnosisStoreStub){
		"legacy run": func(s *diagnosisStoreStub) {
			g := &s.page.Gateway.Runs[0]
			g.SchemaVersion, g.AuthorizationStamp, g.AdmissionStamp, g.TerminalStamp = 2, nil, nil, nil
		},
		"refused admission stamp": func(s *diagnosisStoreStub) { s.page.Resolver.Runs[0].AdmissionStamp = nil },
		"refused terminal stamp":  func(s *diagnosisStoreStub) { s.page.Gateway.Runs[0].TerminalStamp = nil },
	} {
		t.Run(name, func(t *testing.T) {
			h, s := diagnosisFixture(t)
			edit(s)
			out, err := h.QualityDiagnosis(context.Background())
			requireContinuityUnknown(t, out, err, conclusionContinuityUnknown)
		})
	}
	// Only the authorization stamp is optional.
	h, s := diagnosisFixture(t)
	s.page.Gateway.Runs[0].AuthorizationStamp = nil
	if out, err := h.QualityDiagnosis(context.Background()); err != nil || out.Conclusion != "selected-checks-matched" {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestDiagnosisReportsAControllerRestart(t *testing.T) {
	other := strings.Repeat("cd", 16)
	for name, edit := range map[string]func(*diagnosisStoreStub){
		"later run": func(s *diagnosisStoreStub) {
			relifetime(s.page.Resolver.Runs[0].AdmissionStamp, s.page.Resolver.Runs[0].TerminalStamp, s.page.Resolver.Runs[0].AuthorizationStamp)
		},
		"authorization only": func(s *diagnosisStoreStub) { s.page.Gateway.Runs[0].AuthorizationStamp.Lifetime = other },
		// The controller's clock was reset between one run's admission and its
		// terminal record: a new lifetime, whose counts start from zero.
		"within one run": func(s *diagnosisStoreStub) {
			*s.page.Resolver.Runs[0].TerminalStamp = runstamp.Stamp{Lifetime: other, ElapsedNS: int64(time.Second), ThresholdNS: diagnosisThreshold}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, s := diagnosisFixture(t)
			edit(s)
			out, err := h.QualityDiagnosis(context.Background())
			requireContinuityUnknown(t, out, err, conclusionObservationGap)
			if *out.ControllerGap != (api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted}) {
				t.Fatalf("gap %+v", out.ControllerGap)
			}
		})
	}
}

func relifetime(stamps ...*runstamp.Stamp) {
	for _, s := range stamps {
		s.Lifetime = strings.Repeat("cd", 16)
	}
}

func TestDiagnosisReportsExactControllerPause(t *testing.T) {
	h, s := diagnosisFixture(t)
	g, d := &s.page.Gateway.Runs[0], &s.page.Resolver.Runs[0]
	// Three gaps holding 12 minutes between the gateway's terminal record and
	// the resolver's admission. The resolver's stamps move on accordingly.
	for _, st := range []*runstamp.Stamp{d.AuthorizationStamp, d.AdmissionStamp, d.TerminalStamp} {
		st.ElapsedNS += int64(12 * time.Minute)
		st.GapCount += 3
		st.PausedNS += int64(12 * time.Minute)
	}
	out, err := h.QualityDiagnosis(context.Background())
	requireContinuityUnknown(t, out, err, conclusionObservationGap)
	if *out.ControllerGap != (api.QualityDiagnosisControllerGap{Kind: controllerGapPaused, GapCount: 3, PausedMS: 720000}) {
		t.Fatalf("gap %+v", out.ControllerGap)
	}
	if !strings.Contains(out.Summary, "not network loss") || g.TerminalStamp.GapCount != 2 {
		t.Fatalf("summary %q", out.Summary)
	}
	// Paused time is rounded up to whole milliseconds.
	h, s = diagnosisFixture(t)
	d = &s.page.Resolver.Runs[0]
	for _, st := range []*runstamp.Stamp{d.AuthorizationStamp, d.AdmissionStamp, d.TerminalStamp} {
		st.ElapsedNS += int64(7 * time.Second)
		st.GapCount++
		st.PausedNS += diagnosisThreshold + int64(time.Millisecond)/2
	}
	out, err = h.QualityDiagnosis(context.Background())
	requireContinuityUnknown(t, out, err, conclusionObservationGap)
	if *out.ControllerGap != (api.QualityDiagnosisControllerGap{Kind: controllerGapPaused, GapCount: 1, PausedMS: 6001}) {
		t.Fatalf("gap %+v", out.ControllerGap)
	}
}

func TestDiagnosisWithoutPauseComparesAndSaysSo(t *testing.T) {
	h, _ := diagnosisFixture(t)
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Conclusion != "selected-checks-matched" || out.ControllerGap != nil || !slices.Contains(out.Limitations, continuityLimitation) {
		t.Fatalf("%+v %v", out, err)
	}
	for _, l := range out.Limitations {
		if strings.Contains(l, "do not provide a complete controller-lifetime") {
			t.Fatal("stale limitation kept")
		}
	}
}

func TestDiagnosisCountsOnlyGapsInsideTheSelectedRuns(t *testing.T) {
	h, s := diagnosisFixture(t)
	g := &s.page.Gateway.Runs[0]
	// The fixture's controller recorded two gaps before any selected stamp;
	// they are not counted. An older, unselected run from another controller, with gaps of its own,
	// is not part of the comparison.
	older := *g
	older.RunID = strings.Repeat("e", 32)
	older.LastAuditAt = g.LastAuditAt.Add(-time.Hour)
	m := *g.Measurement
	m.StartedAt = m.StartedAt.Add(-time.Hour)
	end := m.CompletedAt.Add(-time.Hour)
	m.CompletedAt = &end
	older.Measurement = &m
	older.AuthorizationStamp, older.AdmissionStamp, older.TerminalStamp = nil, &runstamp.Stamp{Lifetime: strings.Repeat("cd", 16), ElapsedNS: 50, GapCount: 1, PausedNS: 7, ThresholdNS: 6}, &runstamp.Stamp{Lifetime: strings.Repeat("cd", 16), ElapsedNS: 90, GapCount: 2, PausedNS: 14, ThresholdNS: 6}
	s.page.Gateway.Runs = append(s.page.Gateway.Runs, older)
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Conclusion != "selected-checks-matched" || out.ControllerGap != nil {
		t.Fatalf("%+v %v", out, err)
	}
	// The controller's later gaps, after the latest terminal record, are in
	// no selected stamp and so are not counted either: the stamps alone decide.
	if got, err := diagnoseControllerContinuity([]stampedRun{{{}, {g.AdmittedAt, g.AdmissionStamp}, {g.TerminalAt, g.TerminalStamp}}}); err != nil || got.conclusion != "" {
		t.Fatalf("%+v %v", got, err)
	}
	// A gap between a run's authorization and its admission is inside the
	// checks: the span starts at the earliest stamp, so a suspend around the
	// authorization's wall-clock read is a pause, not a clock change.
	h, s = diagnosisFixture(t)
	g = &s.page.Gateway.Runs[0]
	g.AuthorizedAt = g.AdmittedAt.Add(-9 * time.Minute)
	*g.AuthorizationStamp = runstamp.Stamp{Lifetime: diagnosisLifetime, ElapsedNS: g.AdmissionStamp.ElapsedNS - int64(9*time.Minute), GapCount: 1, PausedNS: int64(time.Minute), ThresholdNS: diagnosisThreshold}
	out, err = h.QualityDiagnosis(context.Background())
	requireContinuityUnknown(t, out, err, conclusionObservationGap)
	if *out.ControllerGap != (api.QualityDiagnosisControllerGap{Kind: controllerGapPaused, GapCount: 1, PausedMS: 540000}) {
		t.Fatalf("gap %+v", out.ControllerGap)
	}
}

func TestDiagnosisRejectsContradictingStamps(t *testing.T) {
	for name, edit := range map[string]func(*diagnosisStoreStub){
		"fewer gaps later": func(s *diagnosisStoreStub) {
			s.page.Resolver.Runs[0].TerminalStamp.GapCount, s.page.Resolver.Runs[0].TerminalStamp.PausedNS = 1, int64(time.Minute)
		},
		"runs disagree": func(s *diagnosisStoreStub) {
			// The resolver's admission is read before the gateway's terminal
			// record but counts a gap the gateway's terminal record does not.
			d := s.page.Resolver.Runs[0].AdmissionStamp
			d.ElapsedNS = s.page.Gateway.Runs[0].AdmissionStamp.ElapsedNS + int64(time.Second)
			d.GapCount, d.PausedNS = 3, int64(10*time.Minute)+1
		},
		"same instant, different counts": func(s *diagnosisStoreStub) {
			d := s.page.Resolver.Runs[0].AdmissionStamp
			d.GapCount, d.PausedNS = 3, int64(10*time.Minute)+1
		},
		"invalid stamp": func(s *diagnosisStoreStub) { s.page.Resolver.Runs[0].TerminalStamp.PausedNS = 0 },
		"impossible gap": func(s *diagnosisStoreStub) {
			// One more gap and 500 microseconds more paused time, a millisecond
			// later: no gap can be that short, whatever each stamp says alone.
			d := s.page.Resolver.Runs[0]
			d.TerminalStamp.ElapsedNS = d.AdmissionStamp.ElapsedNS + int64(time.Millisecond)
			d.TerminalStamp.GapCount++
			d.TerminalStamp.PausedNS += int64(500 * time.Microsecond)
		},
		"stamped phase without a time": func(s *diagnosisStoreStub) { s.page.Gateway.Runs[0].AdmittedAt = time.Time{} },
		"another threshold": func(s *diagnosisStoreStub) {
			for _, st := range []*runstamp.Stamp{s.page.Resolver.Runs[0].AuthorizationStamp, s.page.Resolver.Runs[0].AdmissionStamp, s.page.Resolver.Runs[0].TerminalStamp} {
				st.ThresholdNS = int64(time.Second)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, s := diagnosisFixture(t)
			edit(s)
			out, err := h.QualityDiagnosis(context.Background())
			if err == nil || !reflect.DeepEqual(out, api.QualityDiagnosis{}) {
				t.Fatalf("published contradicting stamps: %+v %v", out, err)
			}
		})
	}
}

// shiftStamps moves a run's stamps along the controller's clock without
// changing its saved wall times, as a wall-clock step between runs would.
func shiftStamps(d time.Duration, stamps ...*runstamp.Stamp) {
	for _, st := range stamps {
		st.ElapsedNS += int64(d)
	}
}

func TestDiagnosisComparesWallAndControllerTimeBetweenRuns(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shift time.Duration
		want  string
	}{
		{"agreeing", 0, "selected-checks-matched"},
		{"tolerance", stampWallTolerance, "selected-checks-matched"},
		{"tolerance backwards", -stampWallTolerance, "selected-checks-matched"},
		{"beyond tolerance", stampWallTolerance + 1, conclusionClockChanged},
		// The wall clock stepped forward between the runs: more wall time
		// than controller time passed.
		{"forward step", -5 * time.Second, conclusionClockChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s := diagnosisFixture(t)
			d := &s.page.Resolver.Runs[0]
			shiftStamps(tc.shift, d.AuthorizationStamp, d.AdmissionStamp, d.TerminalStamp)
			out, err := h.QualityDiagnosis(context.Background())
			if tc.want == conclusionClockChanged {
				requireContinuityUnknown(t, out, err, tc.want)
				return
			}
			if err != nil || out.Conclusion != tc.want || !slices.Contains(out.Limitations, continuityLimitation) {
				t.Fatalf("%+v %v", out, err)
			}
		})
	}
}

// The wall clock is set back 30 s between a gateway check that completes 3 s
// into the controller's span and a DNS check that completes at 38 s. The saved
// completions look 5 s apart and pass the wall-clock policy, and the
// controller's whole span is short enough that its length alone would not
// reveal the step.
func TestDiagnosisCatchesAWallClockRollbackBetweenRuns(t *testing.T) {
	h, s := diagnosisFixture(t)
	g, d := &s.page.Gateway.Runs[0], &s.page.Resolver.Runs[0]
	base := g.Measurement.StartedAt
	gEnd := base.Add(3 * time.Second)
	g.Measurement.CompletedAt, g.LastAuditAt = &gEnd, gEnd
	gatewayPhases(g).set(base, base, gEnd)
	dStart, dEnd := base.Add(7*time.Second), base.Add(8*time.Second)
	d.Measurement.StartedAt, d.Measurement.CompletedAt, d.LastAuditAt = dStart, dEnd, dEnd
	resolverPhases(d).set(dStart, dStart, dEnd)
	// On the controller's clock the DNS check ran from 37 s to 38 s.
	shiftStamps(30*time.Second, d.AuthorizationStamp, d.AdmissionStamp, d.TerminalStamp)
	out, err := h.QualityDiagnosis(context.Background())
	requireContinuityUnknown(t, out, err, conclusionClockChanged)
	if !strings.Contains(out.Summary, "disagree with the controller's own clock") {
		t.Fatalf("summary %q", out.Summary)
	}
}

// The wall clock jumps 2 s forward during a 2.2 s gateway check. The run stays
// under its time limit, and every later record carries the same shift, so the
// runs' terminal records agree with each other; the gateway's own admission
// and terminal records do not.
func TestDiagnosisCatchesAWallClockStepInsideOneCheck(t *testing.T) {
	h, s := diagnosisFixture(t)
	g, d := &s.page.Gateway.Runs[0], &s.page.Resolver.Runs[0]
	base := g.Measurement.StartedAt
	gEnd := base.Add(4100 * time.Millisecond)
	g.Measurement.CompletedAt, g.LastAuditAt = &gEnd, base.Add(4200*time.Millisecond)
	gatewayPhases(g).set(base, base, g.LastAuditAt)
	shiftStamps(-2*time.Second, g.TerminalStamp)
	dStart, dEnd := g.LastAuditAt.Add(100*time.Millisecond), g.LastAuditAt.Add(1100*time.Millisecond)
	d.Measurement.StartedAt, d.Measurement.CompletedAt, d.LastAuditAt = dStart, dEnd, dEnd
	resolverPhases(d).set(dStart, dStart, dEnd)
	shiftStamps(-2*time.Second, d.AuthorizationStamp, d.AdmissionStamp, d.TerminalStamp)
	// Compared on terminal records alone, the runs agree.
	gTerm, dTerm := stampedEvent{g.TerminalAt, g.TerminalStamp}, stampedEvent{d.TerminalAt, d.TerminalStamp}
	if got, err := diagnoseControllerContinuity([]stampedRun{{{}, gTerm, gTerm}, {{}, dTerm, dTerm}}); err != nil || got.conclusion != "" {
		t.Fatalf("terminal records alone: %+v %v", got, err)
	}
	out, err := h.QualityDiagnosis(context.Background())
	requireContinuityUnknown(t, out, err, conclusionClockChanged)
}

// A slow HTTPS timeout is not a clock change: the controller's span from the
// HTTPS admission to the DNS terminal record is 41 s, but wall and controller
// time agree between every pair of runs.
func TestDiagnosisDoesNotMistakeASlowHTTPSTimeoutForAClockChange(t *testing.T) {
	h, s := httpsDiagnosisFixture(t)
	base := h.now().Add(-2 * time.Minute)
	r := &s.page.HTTPS.Runs[0]
	r.Measurement.StartedAt, r.Measurement.CompletedAt = base, base.Add(12*time.Second)
	r.Measurement.Exchange, r.Measurement.StatusCode, r.Measurement.ResponseTimeNanoseconds = nq.HTTPSTimeout, 0, nil
	r.LastAuditAt = base.Add(12*time.Second + 100*time.Millisecond)
	httpsPhases(r).set(base, base, r.LastAuditAt)
	refreshHTTPSDiagnosisFixture(t, h, s)
	g := &s.page.Gateway.Runs[0]
	gStart, gEnd := base.Add(35*time.Second), base.Add(38*time.Second)
	g.Measurement.StartedAt, g.Measurement.CompletedAt, g.LastAuditAt = gStart, &gEnd, gEnd.Add(100*time.Millisecond)
	gatewayPhases(g).set(gStart, gStart, g.LastAuditAt)
	d := &s.page.Resolver.Runs[0]
	dStart, dEnd := base.Add(40*time.Second), base.Add(41*time.Second)
	d.Measurement.StartedAt, d.Measurement.CompletedAt, d.LastAuditAt = dStart, dEnd, dEnd.Add(100*time.Millisecond)
	resolverPhases(d).set(dStart, dStart, d.LastAuditAt)
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil || out.Conclusion != "external-check-issue-with-responses" || len(out.Compared) != 3 || out.ControllerGap != nil {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := projectWebQualityDiagnosis(out); err != nil {
		t.Fatal(err)
	}
}

func TestWebDiagnosisValidatesContinuityShapes(t *testing.T) {
	paused := func(t *testing.T) api.QualityDiagnosis {
		h, s := diagnosisFixture(t)
		for _, st := range []*runstamp.Stamp{s.page.Resolver.Runs[0].AdmissionStamp, s.page.Resolver.Runs[0].TerminalStamp} {
			st.ElapsedNS += int64(time.Minute)
			st.GapCount++
			st.PausedNS += int64(time.Minute)
		}
		out, err := h.QualityDiagnosis(context.Background())
		if err != nil || out.Conclusion != conclusionObservationGap {
			t.Fatalf("%+v %v", out, err)
		}
		return out
	}
	unknown := func(t *testing.T) api.QualityDiagnosis {
		h, s := diagnosisFixture(t)
		s.page.Resolver.Runs[0].AdmissionStamp = nil
		out, err := h.QualityDiagnosis(context.Background())
		if err != nil || out.Conclusion != conclusionContinuityUnknown {
			t.Fatalf("%+v %v", out, err)
		}
		return out
	}
	accepted := map[string]func(*api.QualityDiagnosis){
		"paused": func(v *api.QualityDiagnosis) {},
		"restarted": func(v *api.QualityDiagnosis) {
			v.ControllerGap = &api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted}
		},
		"largest count": func(v *api.QualityDiagnosis) {
			v.ControllerGap.GapCount, v.ControllerGap.PausedMS = maxControllerGapCount, maxControllerPausedMS
		},
		"clock changed": func(v *api.QualityDiagnosis) { v.Conclusion, v.ControllerGap = conclusionClockChanged, nil },
		"unknown":       func(v *api.QualityDiagnosis) { v.Conclusion, v.ControllerGap = conclusionContinuityUnknown, nil },
	}
	for name, edit := range accepted {
		t.Run("accepts "+name, func(t *testing.T) {
			v := paused(t)
			edit(&v)
			out, err := projectWebQualityDiagnosis(v)
			if err != nil || out.Conclusion != v.Conclusion || !reflect.DeepEqual(out.ControllerGap, v.ControllerGap) {
				t.Fatalf("%+v %v", out, err)
			}
			if v.ControllerGap != nil {
				v.ControllerGap.GapCount = 99
				if out.ControllerGap.GapCount == 99 {
					t.Fatal("projection aliases the controller gap")
				}
			}
		})
	}
	rejected := map[string]func(*api.QualityDiagnosis){
		"gap missing":         func(v *api.QualityDiagnosis) { v.ControllerGap = nil },
		"unknown kind":        func(v *api.QualityDiagnosis) { v.ControllerGap.Kind = "slept" },
		"paused without gaps": func(v *api.QualityDiagnosis) { v.ControllerGap.GapCount = 0 },
		"paused without time": func(v *api.QualityDiagnosis) { v.ControllerGap.PausedMS = 0 },
		"negative time":       func(v *api.QualityDiagnosis) { v.ControllerGap.PausedMS = -1 },
		"too many gaps":       func(v *api.QualityDiagnosis) { v.ControllerGap.GapCount = maxControllerGapCount + 1 },
		"too much time":       func(v *api.QualityDiagnosis) { v.ControllerGap.PausedMS = maxControllerPausedMS + 1 },
		"restarted with count": func(v *api.QualityDiagnosis) {
			v.ControllerGap = &api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted, GapCount: 1}
		},
		"restarted with time": func(v *api.QualityDiagnosis) {
			v.ControllerGap = &api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted, PausedMS: 1}
		},
		"gap on clock change": func(v *api.QualityDiagnosis) { v.Conclusion = conclusionClockChanged },
		"gap on unknown":      func(v *api.QualityDiagnosis) { v.Conclusion = conclusionContinuityUnknown },
		"gap on a comparison": func(v *api.QualityDiagnosis) { v.Conclusion = "selected-checks-matched" },
		"limited confidence":  func(v *api.QualityDiagnosis) { v.Confidence = "limited" },
		"compared runs": func(v *api.QualityDiagnosis) {
			v.Compared = []api.QualityDiagnosisReference{v.Selected[0].QualityDiagnosisReference}
		},
		"evidence interval": func(v *api.QualityDiagnosis) {
			v.EvidenceStart, v.EvidenceEnd = v.Selected[0].StartedAt, v.Selected[1].CompletedAt
		},
		"history incomplete":     func(v *api.QualityDiagnosis) { v.Truncated = true },
		"precondition not met":   func(v *api.QualityDiagnosis) { v.Selected = v.Selected[:1] },
		"older diagnosis schema": func(v *api.QualityDiagnosis) { v.SchemaVersion = 2 },
	}
	for name, edit := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			v := paused(t)
			edit(&v)
			if _, err := projectWebQualityDiagnosis(v); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	t.Run("rejects gap on a comparison", func(t *testing.T) {
		h, _ := diagnosisFixture(t)
		v, err := h.QualityDiagnosis(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		v.ControllerGap = &api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted}
		if _, err := projectWebQualityDiagnosis(v); err == nil {
			t.Fatal("accepted")
		}
	})
	t.Run("rejects continuity unknown with a gap", func(t *testing.T) {
		v := unknown(t)
		v.ControllerGap = &api.QualityDiagnosisControllerGap{Kind: controllerGapRestarted}
		if _, err := projectWebQualityDiagnosis(v); err == nil {
			t.Fatal("accepted")
		}
	})
}

// simulatedController is a real controller on a clock the test moves. Its
// wall clock keeps pace with its monotonic clock, as a host's does through a
// suspend or a stalled process.
type simulatedController struct {
	elapsed time.Duration
	wall0   time.Time
	c       *core.Controller
}

func newSimulatedController(t *testing.T, wall0 time.Time) *simulatedController {
	t.Helper()
	s := &simulatedController{elapsed: time.Hour, wall0: wall0}
	s.c = core.NewWithClocks("test", 1, 2*time.Second, nil, func() (time.Duration, bool) { return s.elapsed, true }, s.wall)
	s.advance(time.Second)
	s.c.RecordTick() // Measurement begins.
	// Every later tick and stamp reads an advanced clock: an equal reading
	// can break the controller's timeline.
	s.advance(500 * time.Millisecond)
	return s
}

func (s *simulatedController) wall() time.Time { return s.wall0.Add(s.elapsed - time.Hour) }

// advance moves time on without a tick: a suspend or stall when longer than
// the controller's gap threshold.
func (s *simulatedController) advance(d time.Duration) { s.elapsed += d }

func (s *simulatedController) stamp(t *testing.T) *runstamp.Stamp {
	t.Helper()
	st, ok := s.c.Stamp()
	if !ok {
		t.Fatal("controller refused a stamp")
	}
	return &st
}

// record saves one phase as the run controls do: it reads the wall clock
// between two stamps, with stall run after the read. An authorized or
// admitted event keeps the stamp before the read and a finished event the one
// after, and an event whose stamps do not bracket the read keeps none.
func (s *simulatedController) record(t *testing.T, finished bool, stall func()) (time.Time, *runstamp.Stamp) {
	t.Helper()
	before := s.stamp(t)
	at := s.wall()
	if stall != nil {
		stall()
	}
	s.advance(time.Millisecond)
	after := s.stamp(t)
	if !runstamp.Bracketed(before, after) {
		return at, nil
	}
	if finished {
		return at, after
	}
	return at, before
}

// simulateChecks saves a gateway check and then a resolver check through the
// real controller's stamps, with between elapsing in between and no tick, and
// returns the diagnosis of what was saved.
func simulateChecks(t *testing.T, between time.Duration, terminalStall func(*simulatedController)) api.QualityDiagnosis {
	t.Helper()
	h, s := diagnosisFixture(t)
	sim := newSimulatedController(t, h.now().Add(-2*time.Minute))
	zero := int64(0)

	g := &s.page.Gateway.Runs[0]
	g.AuthorizedAt, g.AuthorizationStamp = sim.record(t, false, nil)
	sim.advance(100 * time.Millisecond)
	g.AdmittedAt, g.AdmissionStamp = sim.record(t, false, nil)
	start := g.AdmittedAt
	sim.advance(1500 * time.Millisecond)
	sim.c.RecordTick()
	sim.advance(1500 * time.Millisecond)
	end := sim.wall()
	sim.advance(100 * time.Millisecond)
	g.TerminalAt, g.TerminalStamp = sim.record(t, true, nil)
	g.LastAuditAt = g.TerminalAt
	g.Measurement = &gatewayrun.Measurement{StartedAt: start, CompletedAt: &end, SendCalls: 3, AcceptedRequests: 3, Replies: 3, Complete: true, MeanRTTNanoseconds: &zero}
	if gatewayrun.ValidateMeasurement(*g.Measurement, g.LastAuditAt) != nil {
		t.Fatal("simulated gateway sample is invalid")
	}

	sim.advance(between)
	d := &s.page.Resolver.Runs[0]
	d.AuthorizedAt, d.AuthorizationStamp = sim.record(t, false, nil)
	sim.advance(100 * time.Millisecond)
	d.AdmittedAt, d.AdmissionStamp = sim.record(t, false, nil)
	at := d.AdmittedAt
	sim.advance(time.Second)
	dend := sim.wall()
	sim.advance(100 * time.Millisecond)
	var stall func()
	if terminalStall != nil {
		stall = func() { terminalStall(sim) }
	}
	d.TerminalAt, d.TerminalStamp = sim.record(t, true, stall)
	d.LastAuditAt = d.TerminalAt
	d.Measurement = &resolverrun.Measurement{StartedAt: at, CompletedAt: dend, Exchange: nq.DNSResponseReceived, Request: nq.DNSRequestAccepted, Reply: &nq.DNSReply{RCode: 3}, ResponseTimeNanoseconds: &zero}
	out, err := h.QualityDiagnosis(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projectWebQualityDiagnosis(out); err != nil {
		t.Fatalf("projection: %v", err)
	}
	return out
}

func TestDiagnosisOfARealControllerThroughASuspend(t *testing.T) {
	// Twelve seconds without a tick, well inside the wall-clock comparison
	// window, is one recorded gap from the gateway's terminal stamp, the last
	// tick, to the resolver's authorization stamp, which closes it.
	out := simulateChecks(t, 12*time.Second, nil)
	requireContinuityUnknown(t, out, nil, conclusionObservationGap)
	if *out.ControllerGap != (api.QualityDiagnosisControllerGap{Kind: controllerGapPaused, GapCount: 1, PausedMS: 12000}) {
		t.Fatalf("gap %+v", out.ControllerGap)
	}
	// Without the suspend the same checks are compared.
	out = simulateChecks(t, time.Second, nil)
	if out.Conclusion != "selected-checks-matched" || out.ControllerGap != nil || !slices.Contains(out.Limitations, continuityLimitation) {
		t.Fatalf("%+v", out)
	}
}

// The host sleeps inside the last terminal record's bracket, after its
// wall-clock read: 8 s at once, or as two suspends under the gap threshold
// with a health tick between them, which together add 10 s to the stamp
// without recording a gap and could otherwise hide a 10 s wall-clock step.
// Either way the stamps no longer bracket the read, the terminal record is
// saved without a stamp, and nothing is compared.
func TestDiagnosisOfARealControllerStalledInsideATerminalBracket(t *testing.T) {
	for name, stall := range map[string]func(*simulatedController){
		"one suspend": func(s *simulatedController) { s.advance(8 * time.Second) },
		"two short suspends": func(s *simulatedController) {
			s.advance(5 * time.Second)
			s.c.RecordTick()
			s.advance(5 * time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := simulateChecks(t, time.Second, stall)
			requireContinuityUnknown(t, out, nil, conclusionContinuityUnknown)
		})
	}
	// A stall within the bracket keeps the stamp, and the checks compare.
	out := simulateChecks(t, time.Second, func(s *simulatedController) { s.advance(50 * time.Millisecond) })
	if out.Conclusion != "selected-checks-matched" || !slices.Contains(out.Limitations, continuityLimitation) {
		t.Fatalf("%+v", out)
	}
}
