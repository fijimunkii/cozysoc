package storage

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func automaticAuthorization(selection string) AutomaticAuthorization {
	return AutomaticAuthorization{
		ScopeID:             "scope.home",
		ResolverSelectionID: selection,
		Gateway:             netip.MustParseAddr("192.168.1.1"),
		AttachmentKey:       [32]byte{1},
		AttachmentDigest:    [32]byte{2},
		Fingerprint:         [32]byte{3},
		Interval:            AutomaticCheckInterval,
	}
}

func auditStates(t *testing.T, s *Store, kind string) []string {
	t.Helper()
	rows, err := s.conn.QueryContext(context.Background(), `SELECT actor || ':' || json_extract(payload, '$.state') || ':' || coalesce(json_extract(payload, '$.reason'), '')
 FROM audit_events WHERE kind = ? ORDER BY occurred_at_ns, id`, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var states []string
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			t.Fatal(err)
		}
		states = append(states, state)
	}
	return states
}

func TestAutomaticAuthorizationLifecycle(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	if _, ok, err := s.ActiveAutomaticAuthorization(ctx); err != nil || ok {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	selection, err := s.CreateResolverConfiguration(ctx, "scope.home", resolverSettings())
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(selection.Disclosure().Selection.ID))
	if err != nil {
		t.Fatal(err)
	}
	active, ok, err := s.ActiveAutomaticAuthorization(ctx)
	if err != nil || !ok || active.ID != created.ID || active.ResolverSelectionID != selection.Disclosure().Selection.ID ||
		active.Gateway != created.Gateway || active.AttachmentKey != created.AttachmentKey || active.Fingerprint != created.Fingerprint {
		t.Fatalf("active = %+v, %v, %v", active, ok, err)
	}
	if got := active.String(); got != "[automatic check authorization "+created.ID+"]" {
		t.Fatalf("String leaks or misnames: %q", got)
	}
	if _, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization("")); !errors.Is(err, ErrAutomaticAuthorization) {
		t.Fatalf("second active authorization: err = %v", err)
	}
	if err := s.RevokeAutomaticAuthorization(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAutomaticAuthorization(ctx, created.ID); !errors.Is(err, ErrAutomaticAuthorizationInactive) {
		t.Fatalf("second revoke: err = %v", err)
	}
	if _, ok, err := s.ActiveAutomaticAuthorization(ctx); err != nil || ok {
		t.Fatalf("after revoke: ok=%v err=%v", ok, err)
	}
	revoked, ok, err := s.AutomaticAuthorizationByID(ctx, created.ID)
	if err != nil || !ok || revoked.RevokedReason != RevokedByUser || revoked.RevokedAt.Before(revoked.CreatedAt) {
		t.Fatalf("revoked record = %+v, %v, %v", revoked, ok, err)
	}
	if _, ok, err := s.AutomaticAuthorizationByID(ctx, "missing"); err != nil || ok {
		t.Fatalf("missing record: ok=%v err=%v", ok, err)
	}
	if got := auditStates(t, s, "automatic-check-authorization"); len(got) != 2 || got[0] != "local-os-user:created:" || got[1] != "local-os-user:revoked:user" {
		t.Fatalf("audits = %q", got)
	}
	again, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil || again.ID == created.ID {
		t.Fatalf("new authorization after revoke: %+v, %v", again, err)
	}
}

func TestAutomaticAuthorizationIsImmutableAndBound(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	for name, mutate := range map[string]func(*AutomaticAuthorization){
		"caller ID":         func(a *AutomaticAuthorization) { a.ID = "chosen" },
		"public gateway":    func(a *AutomaticAuthorization) { a.Gateway = netip.MustParseAddr("8.8.8.8") },
		"IPv6 gateway":      func(a *AutomaticAuthorization) { a.Gateway = netip.MustParseAddr("fd00::1") },
		"other interval":    func(a *AutomaticAuthorization) { a.Interval = time.Minute },
		"empty key":         func(a *AutomaticAuthorization) { a.AttachmentKey = [32]byte{} },
		"empty digest":      func(a *AutomaticAuthorization) { a.AttachmentDigest = [32]byte{} },
		"empty fingerprint": func(a *AutomaticAuthorization) { a.Fingerprint = [32]byte{} },
		"already revoked":   func(a *AutomaticAuthorization) { a.RevokedReason = RevokedByUser },
		"unknown scope":     func(a *AutomaticAuthorization) { a.ScopeID = "scope.other" },
		"unknown selection": func(a *AutomaticAuthorization) { a.ResolverSelectionID = "selection.missing" },
	} {
		a := automaticAuthorization("")
		mutate(&a)
		if _, err := s.CreateAutomaticAuthorization(ctx, a); !errors.Is(err, ErrAutomaticAuthorization) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	created, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	for name, statement := range map[string]string{
		"change gateway":      `UPDATE automatic_check_authorizations SET gateway = '192.168.1.2' WHERE id = ?`,
		"change digest":       `UPDATE automatic_check_authorizations SET attachment_digest = zeroblob(32) WHERE id = ?`,
		"revive":              `UPDATE automatic_check_authorizations SET revoked_at_ns = NULL, revoked_reason = NULL WHERE id = ?`,
		"delete":              `DELETE FROM automatic_check_authorizations WHERE id = ?`,
		"reason without time": `UPDATE automatic_check_authorizations SET revoked_reason = 'user' WHERE id = ?`,
	} {
		if _, err := s.conn.ExecContext(ctx, statement, created.ID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := s.RevokeAutomaticAuthorization(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE automatic_check_authorizations SET revoked_at_ns = NULL, revoked_reason = NULL WHERE id = ?`, created.ID); err == nil {
		t.Fatal("revived a revoked authorization")
	}
}

func TestRetirementRevokesTheAuthorizationInTheSameStatement(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	selection, err := s.CreateResolverConfiguration(ctx, "scope.home", resolverSettings())
	if err != nil {
		t.Fatal(err)
	}
	id := selection.Disclosure().Selection.ID
	created, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RetireResolverConfiguration(ctx, id); err != nil {
		t.Fatal(err)
	}
	revoked, _, err := s.AutomaticAuthorizationByID(ctx, created.ID)
	if err != nil || revoked.RevokedReason != RevokedSelectionRetire {
		t.Fatalf("after selection retirement = %+v, %v", revoked, err)
	}
	if got := auditStates(t, s, "automatic-check-authorization"); len(got) != 2 || got[1] != "controller:revoked:selection-retired" {
		t.Fatalf("audits = %q", got)
	}

	gatewayOnly, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE network_scopes SET retired_at_ns = ? WHERE id = 'scope.home'`, time.Now().UnixNano()); err != nil {
		t.Fatal(err)
	}
	revoked, _, err = s.AutomaticAuthorizationByID(ctx, gatewayOnly.ID)
	if err != nil || revoked.RevokedReason != RevokedScopeRetired {
		t.Fatalf("after scope retirement = %+v, %v", revoked, err)
	}
	if _, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization("")); !errors.Is(err, ErrAutomaticAuthorization) {
		t.Fatalf("authorization on a retired scope: err = %v", err)
	}
}

func TestAutomaticCycles(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	a, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.LatestAutomaticCycle(ctx, "scope.home", a.ID); err != nil || ok {
		t.Fatalf("no cycles: ok=%v err=%v", ok, err)
	}
	first, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1", Uptime: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	latest, ok, err := s.LatestAutomaticCycle(ctx, "scope.home", a.ID)
	if err != nil || !ok || latest.ID != first.ID || !latest.FinishedAt.IsZero() || latest.Summary != nil || latest.Uptime != time.Hour {
		t.Fatalf("unfinished latest = %+v, %v, %v", latest, ok, err)
	}
	summary := json.RawMessage(`{"gateway":"ran","resolver":"skipped"}`)
	if err := s.FinishAutomaticCycle(ctx, first.ID, summary); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAutomaticCycle(ctx, first.ID, summary); !errors.Is(err, ErrAutomaticCycle) {
		t.Fatalf("second finish: err = %v", err)
	}
	latest, _, _ = s.LatestAutomaticCycle(ctx, "scope.home", a.ID)
	if latest.FinishedAt.IsZero() || string(latest.Summary) != string(summary) {
		t.Fatalf("finished latest = %+v", latest)
	}
	for name, c := range map[string]AutomaticCycle{
		"other scope":     {AuthorizationID: a.ID, ScopeID: "scope.other", BootSession: "boot-1"},
		"no boot session": {AuthorizationID: a.ID, ScopeID: "scope.home"},
		"negative uptime": {AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "b", Uptime: -1},
		"unknown":         {AuthorizationID: "missing", ScopeID: "scope.home", BootSession: "b"},
	} {
		if _, err := s.StartAutomaticCycle(ctx, c); !errors.Is(err, ErrAutomaticCycle) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := s.FinishAutomaticCycle(ctx, first.ID, json.RawMessage(`not json`)); !errors.Is(err, ErrAutomaticCycle) {
		t.Fatalf("invalid summary: err = %v", err)
	}
	if err := s.RevokeAutomaticAuthorization(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartAutomaticCycle(ctx, AutomaticCycle{AuthorizationID: a.ID, ScopeID: "scope.home", BootSession: "boot-1"}); !errors.Is(err, ErrAutomaticCycle) {
		t.Fatalf("cycle for a revoked authorization: err = %v", err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE automatic_check_cycles SET started_at_ns = 1 WHERE id = ?`, first.ID); err == nil {
		t.Fatal("rewrote a cycle's start")
	}
	if counts, err := s.PruneExpired(ctx, time.Now().Add(31*24*time.Hour), 100); err != nil || counts["automatic_check_cycles"] != 1 {
		t.Fatalf("prune = %v, %v", counts, err)
	}
}
