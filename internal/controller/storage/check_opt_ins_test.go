package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func checkOptInAudits(t *testing.T, s *Store) []map[string]any {
	t.Helper()
	return auditsOfKind(t, s, CheckOptInAuditKind)
}

func overrideAudits(t *testing.T, s *Store) []map[string]any {
	t.Helper()
	return auditsOfKind(t, s, CheckOptInOverrideAuditKind)
}

func auditsOfKind(t *testing.T, s *Store, kind string) []map[string]any {
	t.Helper()
	rows, err := s.conn.QueryContext(context.Background(), `SELECT actor, payload FROM audit_events WHERE kind = ? ORDER BY rowid`, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var actor, payload string
		if err := rows.Scan(&actor, &payload); err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil || actor != "local-os-user" {
			t.Fatalf("audit %q %q", actor, payload)
		}
		out = append(out, decoded)
	}
	return out
}

func optInStates(t *testing.T, s *Store) map[string]CheckOptIn {
	t.Helper()
	all, err := s.CheckOptIns(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].Check != CheckGateway || all[1].Check != CheckResolver || all[2].Check != CheckHTTPS {
		t.Fatalf("opt-ins out of order: %+v", all)
	}
	out := map[string]CheckOptIn{}
	for _, row := range all {
		out[row.Check] = row
	}
	return out
}

func TestCheckOptInsStartUnchosenAndFlagsStoreOnlyNewChecks(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	for name, row := range optInStates(t, s) {
		if row.Chosen || row.Enabled || row.Source != "" || !row.ChangedAt.IsZero() {
			t.Fatalf("%s starts %+v", name, row)
		}
	}
	recorded, overridden, err := s.RecordCheckOptInFlags(ctx, []string{CheckGateway, CheckHTTPS})
	if err != nil || len(recorded) != 2 || len(overridden) != 0 {
		t.Fatal(recorded, overridden, err)
	}
	states := optInStates(t, s)
	if !states[CheckGateway].Enabled || states[CheckGateway].Source != CheckOptInSourceFlag || states[CheckResolver].Chosen || !states[CheckHTTPS].Enabled {
		t.Fatalf("after flags: %+v", states)
	}
	// A later run with the same flags stores nothing new and audits nothing.
	if recorded, overridden, err := s.RecordCheckOptInFlags(ctx, []string{CheckGateway, CheckHTTPS}); err != nil || len(recorded) != 0 || len(overridden) != 0 {
		t.Fatal(recorded, overridden, err)
	}
	if n := overrideAudits(t, s); len(n) != 0 {
		t.Fatalf("a flag matching a stored on wrote an override: %+v", n)
	}
	if audits := checkOptInAudits(t, s); len(audits) != 2 || audits[0]["check"] != CheckGateway || audits[0]["source"] != CheckOptInSourceFlag || audits[0]["enabled"] != true {
		t.Fatalf("audits %+v", audits)
	}
	if _, _, err := s.RecordCheckOptInFlags(ctx, []string{"dns"}); !errors.Is(err, ErrUnknownCheck) {
		t.Fatal("unknown check accepted", err)
	}
	if _, _, err := s.SetCheckOptIn(ctx, "dns", true); !errors.Is(err, ErrUnknownCheck) {
		t.Fatal("unknown check accepted", err)
	}
}

func TestCheckOptInUserChoiceIsNeverReplacedByAFlag(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, _, err := s.RecordCheckOptInFlags(ctx, []string{CheckGateway}); err != nil {
		t.Fatal(err)
	}
	previous, current, err := s.SetCheckOptIn(ctx, CheckGateway, false)
	if err != nil || !previous.Enabled || previous.Source != CheckOptInSourceFlag || current.Enabled || current.Source != CheckOptInSourceUser {
		t.Fatal(previous, current, err)
	}
	recorded, overridden, err := s.RecordCheckOptInFlags(ctx, []string{CheckGateway})
	if err != nil || len(recorded) != 0 || len(overridden) != 1 || overridden[0] != CheckGateway {
		t.Fatal("a flag replaced the user's choice or the override went unrecorded", recorded, overridden, err)
	}
	// Each run with the flag records its own override; the payload names the
	// check and the stored choice, nothing else.
	if _, _, err := s.RecordCheckOptInFlags(ctx, []string{CheckGateway}); err != nil {
		t.Fatal(err)
	}
	overrides := overrideAudits(t, s)
	if len(overrides) != 2 || overrides[0]["check"] != CheckGateway || overrides[0]["stored_enabled"] != false ||
		overrides[0]["stored_source"] != CheckOptInSourceUser || overrides[0]["available_this_run"] != true || len(overrides[0]) != 5 {
		t.Fatalf("override audits %+v", overrides)
	}
	if states := optInStates(t, s); states[CheckGateway].Enabled || states[CheckGateway].Source != CheckOptInSourceUser {
		t.Fatalf("gateway %+v", states[CheckGateway])
	}
	// The same choice again changes nothing and writes no audit.
	before := len(checkOptInAudits(t, s))
	if _, current, err := s.SetCheckOptIn(ctx, CheckGateway, false); err != nil || current.Enabled {
		t.Fatal(current, err)
	}
	if after := len(checkOptInAudits(t, s)); after != before {
		t.Fatalf("a repeated choice wrote %d audits", after-before)
	}
	// Choosing on for a never-chosen check stores it as the user's.
	if _, current, err := s.SetCheckOptIn(ctx, CheckResolver, true); err != nil || !current.Enabled || current.Source != CheckOptInSourceUser {
		t.Fatal(current, err)
	}
	audits := checkOptInAudits(t, s)
	last := audits[len(audits)-1]
	if last["check"] != CheckResolver || last["previous_enabled"] != false || last["enabled"] != true || last["source"] != CheckOptInSourceUser {
		t.Fatalf("last audit %+v", last)
	}
	// The table refuses a flag row that is off.
	if _, err := s.conn.ExecContext(ctx, `UPDATE check_opt_ins SET source='serve-flag', enabled=0 WHERE check_name='gateway'`); err == nil {
		t.Fatal("a serve flag stored a check as off")
	}
}

func TestCheckOptInsMigrationFromSchema10(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir, testLimits())
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range append(schema11Statements(t), `DROP TABLE check_opt_ins`, `PRAGMA user_version=10`) {
		if _, err := s.conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, testLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if version, err := s.SchemaVersion(ctx); err != nil || version != schemaVersion || schemaVersion != 12 {
		t.Fatal(version, err)
	}
	for name, row := range optInStates(t, s) {
		if row.Chosen {
			t.Fatalf("%s chosen after migration", name)
		}
	}
}
