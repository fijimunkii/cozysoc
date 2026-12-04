package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
)

// cycleGatewayRun is a complete automatic gateway run that starts at start.
func cycleGatewayRun(runID string, start time.Time, automatic *gatewayrun.Automatic) []gatewayrun.Event {
	base := gatewayrun.Event{SchemaVersion: gatewayrun.EventSchemaVersion, RunID: runID, ScopeID: "scope.home", InterfaceName: "en0", InterfaceIndex: 11,
		Source: "192.168.1.218", Target: "192.168.1.1", Profile: gatewayrun.Profile, SelectionDigest: strings.Repeat("b", 64), Automatic: automatic}
	auth, admit, terminal := base, base, base
	auth.State, auth.At = "authorized", start
	admit.State, admit.At = "admitted", start.Add(time.Millisecond)
	end := start.Add(3 * time.Second)
	terminal.State, terminal.Outcome, terminal.At = "finished", "completed", end
	rtt := int64(2 * time.Millisecond)
	terminal.Measurement = &gatewayrun.Measurement{StartedAt: admit.At, CompletedAt: &end, SendCalls: 3, AcceptedRequests: 3, Replies: 3, Complete: true, MeanRTTNanoseconds: &rtt}
	return []gatewayrun.Event{auth, admit, terminal}
}

func TestLatestAutomaticCycleReadsOnlyThatCyclesRuns(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	start := time.Now().UTC().Round(0).Add(-time.Minute).Truncate(time.Millisecond)
	s.now = func() time.Time { return start }
	if _, ok, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", start); err != nil || ok {
		t.Fatalf("no authorization: ok=%v err=%v", ok, err)
	}
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", start); err != nil || ok {
		t.Fatalf("no cycle: ok=%v err=%v", ok, err)
	}
	earlier, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return start.Add(time.Second) }
	cycle, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"})
	if err != nil {
		t.Fatal(err)
	}
	runStart := start.Add(2 * time.Second)
	// This cycle's run, an earlier cycle's run, and a one-shot run, all in the window.
	insertHistory(t, s, cycleGatewayRun(strings.Repeat("1", 32), runStart, &gatewayrun.Automatic{AuthorizationID: a.ID, CycleID: cycle.ID}))
	insertHistory(t, s, cycleGatewayRun(strings.Repeat("2", 32), runStart.Add(time.Second), &gatewayrun.Automatic{AuthorizationID: a.ID, CycleID: earlier.ID}))
	insertHistory(t, s, cycleGatewayRun(strings.Repeat("3", 32), runStart.Add(2*time.Second), nil))
	asOf := runStart.Add(10 * time.Second)

	got, ok, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", asOf)
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if got.AuthorizationID != a.ID || got.ResolverIncluded || got.Cycle.ID != cycle.ID || !got.Cycle.FinishedAt.IsZero() || got.ScanTruncated {
		t.Fatalf("cycle = %+v", got)
	}
	if got.Gateway == nil || got.Gateway.RunID != strings.Repeat("1", 32) || got.Gateway.Automatic == nil || got.Gateway.Automatic.CycleID != cycle.ID || got.Resolver != nil {
		t.Fatalf("runs = %+v / %+v", got.Gateway, got.Resolver)
	}

	if err := s.FinishAutomaticCycle(ctx, cycle.ID, json.RawMessage(`{"gateway":"ran","resolver":"not-included"}`)); err != nil {
		t.Fatal(err)
	}
	got, _, err = s.ReadLatestAutomaticCycle(ctx, "scope.home", asOf)
	if err != nil || got.Cycle.FinishedAt.IsZero() || string(got.Cycle.Summary) != `{"gateway":"ran","resolver":"not-included"}` {
		t.Fatalf("finished cycle = %+v, %v", got.Cycle, err)
	}

	// A cycle older than the comparison window is not reported.
	if _, ok, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", start.Add(GatewayHistoryWindow+2*time.Second)); err != nil || ok {
		t.Fatalf("old cycle: ok=%v err=%v", ok, err)
	}
	// Nor after the authorization is revoked.
	if err := s.RevokeAutomaticAuthorization(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", asOf); err != nil || ok {
		t.Fatalf("revoked: ok=%v err=%v", ok, err)
	}
}

func TestLatestAutomaticCycleRejectsTwoRunsOfOneLayer(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	start := time.Now().UTC().Round(0).Add(-time.Minute).Truncate(time.Millisecond)
	s.now = func() time.Time { return start }
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	cycle, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"})
	if err != nil {
		t.Fatal(err)
	}
	automatic := &gatewayrun.Automatic{AuthorizationID: a.ID, CycleID: cycle.ID}
	insertHistory(t, s, cycleGatewayRun(strings.Repeat("1", 32), start.Add(time.Second), automatic))
	insertHistory(t, s, cycleGatewayRun(strings.Repeat("2", 32), start.Add(5*time.Second), automatic))
	if _, _, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", start.Add(20*time.Second)); !errors.Is(err, ErrQualityHistory) {
		t.Fatalf("two gateway runs in one cycle: %v", err)
	}
}

func TestLatestAutomaticCycleReadsItsDNSRun(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	start := time.Now().UTC().Round(0).Add(-time.Minute).Truncate(time.Millisecond)
	s.now = func() time.Time { return start }
	selection, err := s.CreateResolverConfiguration(ctx, "scope.home", resolverSettings())
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(selection.Disclosure().Selection.ID))
	if err != nil {
		t.Fatal(err)
	}
	cycle, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"})
	if err != nil {
		t.Fatal(err)
	}
	insertHistory(t, s, cycleGatewayRun(strings.Repeat("1", 32), start.Add(time.Second), &gatewayrun.Automatic{AuthorizationID: a.ID, CycleID: cycle.ID}))
	at := start.Add(5 * time.Second)
	base := resolverrun.Event{SchemaVersion: resolverrun.EventSchemaVersion, RunID: strings.Repeat("4", 32), Profile: resolverrun.Profile,
		Selection: nq.ResolverSelection{ID: "selection-v1", ResolverID: "resolver-v1", QueryID: "query-v1", Family: nq.FamilyIPv4, Transport: nq.DNSUDP, QueryType: nq.DNSQueryA, Expect: nq.DNSExpectAnswer},
		Observer:  nq.Observer{ScopeID: "scope.home", SensorID: "local", InterfaceName: "en0", InterfaceIndex: 11},
		Automatic: &resolverrun.Automatic{AuthorizationID: a.ID, CycleID: cycle.ID}}
	auth, admit, terminal := base, base, base
	auth.State, auth.At = "authorized", at
	admit.State, admit.At = "admitted", at
	terminal.State, terminal.Outcome, terminal.At = "finished", "completed", at.Add(3*time.Second)
	terminal.Measurement = &resolverrun.Measurement{StartedAt: at, CompletedAt: at.Add(3 * time.Second), Request: nq.DNSRequestAccepted, Exchange: nq.DNSTimeout}
	other := base
	other.RunID, other.State, other.At, other.Automatic = strings.Repeat("5", 32), "authorized", at, &resolverrun.Automatic{AuthorizationID: a.ID, CycleID: "cycle.other"}
	for _, e := range []resolverrun.Event{auth, admit, terminal, other} {
		if err := s.InsertResolverRunAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.ReadLatestAutomaticCycle(ctx, "scope.home", at.Add(10*time.Second))
	if err != nil || !ok || !got.ResolverIncluded || got.Gateway == nil || got.Resolver == nil || got.Resolver.RunID != strings.Repeat("4", 32) ||
		!got.Resolver.TerminalRetained || got.Resolver.Automatic.CycleID != cycle.ID {
		t.Fatalf("ok=%v err=%v cycle=%+v resolver=%+v", ok, err, got, got.Resolver)
	}
}

func TestAutomaticRunAuditsKeepTheStandardRetention(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	start := time.Now().UTC().Round(0).Add(-time.Minute).Truncate(time.Millisecond)
	s.now = func() time.Time { return start }
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	cycle, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"})
	if err != nil {
		t.Fatal(err)
	}
	automatic, oneShot := strings.Repeat("1", 32), strings.Repeat("2", 32)
	insertHistory(t, s, cycleGatewayRun(automatic, start.Add(time.Second), &gatewayrun.Automatic{AuthorizationID: a.ID, CycleID: cycle.ID}))
	insertHistory(t, s, cycleGatewayRun(oneShot, start.Add(10*time.Second), nil))
	class := func(run string) (string, time.Duration) {
		var retention string
		var expires int64
		if err := s.conn.QueryRowContext(ctx, `SELECT retention_class, expires_at_ns FROM audit_events WHERE id = ?`, "audit.gateway-run."+run+".finished").Scan(&retention, &expires); err != nil {
			t.Fatal(err)
		}
		return retention, time.Duration(expires - start.UnixNano())
	}
	if c, life := class(automatic); c != "standard" || life > 31*24*time.Hour {
		t.Fatalf("automatic run audit kept as %s for %v", c, life)
	}
	if c, life := class(oneShot); c != "audit" || life < 179*24*time.Hour {
		t.Fatalf("one-shot run audit kept as %s for %v", c, life)
	}
	decodes := func(id string) bool {
		row, err := scanGatewayAudit(s.conn.QueryRowContext(ctx, `SELECT `+gatewayHistoryColumns+` FROM audit_events WHERE id = ?`, id))
		if err != nil {
			t.Fatal(err)
		}
		_, err = row.event()
		return err == nil
	}
	if !decodes("audit.gateway-run."+automatic+".finished") || !decodes("audit.gateway-run."+oneShot+".finished") ||
		!decodes("audit.gateway-run."+automatic+".authorized") || !decodes("audit.gateway-run."+oneShot+".authorized") {
		t.Fatal("a run audit as written does not read")
	}
	// An automatic run saved before the change keeps the audit class and still reads.
	if _, err := s.conn.ExecContext(ctx, `UPDATE audit_events SET retention_class = 'audit' WHERE id = ?`, "audit.gateway-run."+automatic+".finished"); err != nil {
		t.Fatal(err)
	}
	if !decodes("audit.gateway-run." + automatic + ".finished") {
		t.Fatal("legacy automatic audit does not read")
	}
	// A one-shot run audit in the standard class is not one its writer made.
	if _, err := s.conn.ExecContext(ctx, `UPDATE audit_events SET retention_class = 'standard' WHERE id = ?`, "audit.gateway-run."+oneShot+".finished"); err != nil {
		t.Fatal(err)
	}
	if decodes("audit.gateway-run." + oneShot + ".finished") {
		t.Fatal("read a one-shot run audit in the standard class")
	}
}

func TestAutomaticResolverRunAuditsKeepTheStandardRetention(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Round(0).Add(-time.Minute).Truncate(time.Millisecond)
	s.now = func() time.Time { return at }
	base := resolverrun.Event{SchemaVersion: resolverrun.EventSchemaVersion, Profile: resolverrun.Profile,
		Selection: nq.ResolverSelection{ID: "selection-v1", ResolverID: "resolver-v1", QueryID: "query-v1", Family: nq.FamilyIPv4, Transport: nq.DNSUDP, QueryType: nq.DNSQueryA, Expect: nq.DNSExpectAnswer},
		Observer:  nq.Observer{ScopeID: "scope.home", SensorID: "local", InterfaceName: "en0", InterfaceIndex: 11}, State: "authorized", At: at}
	automatic, oneShot := base, base
	automatic.RunID, automatic.Automatic = strings.Repeat("6", 32), &resolverrun.Automatic{AuthorizationID: "automatic-checks.0123", CycleID: "cycle.4567"}
	oneShot.RunID = strings.Repeat("7", 32)
	for _, e := range []resolverrun.Event{automatic, oneShot} {
		if err := s.InsertResolverRunAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	read := func(run string) (string, bool) {
		id := "audit.resolver-run." + run + ".authorized"
		row, err := scanResolverAudit(s.conn.QueryRowContext(ctx, `SELECT `+resolverHistoryColumns+` FROM audit_events WHERE id = ?`, id))
		if err != nil {
			t.Fatal(err)
		}
		_, err = row.event()
		return row.retention, err == nil
	}
	if class, ok := read(automatic.RunID); class != "standard" || !ok {
		t.Fatalf("automatic resolver audit: %s, reads=%v", class, ok)
	}
	if class, ok := read(oneShot.RunID); class != "audit" || !ok {
		t.Fatalf("one-shot resolver audit: %s, reads=%v", class, ok)
	}
	for run, class := range map[string]string{automatic.RunID: "audit", oneShot.RunID: "standard"} {
		if _, err := s.conn.ExecContext(ctx, `UPDATE audit_events SET retention_class = ? WHERE id = ?`, class, "audit.resolver-run."+run+".authorized"); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := read(automatic.RunID); !ok {
		t.Fatal("legacy automatic resolver audit does not read")
	}
	if _, ok := read(oneShot.RunID); ok {
		t.Fatal("read a one-shot resolver audit in the standard class")
	}
}
