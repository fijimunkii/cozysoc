package storage

import (
	"context"
	"strings"
	"testing"
)

// schema11Statements turns a current database back into schema 11: no router
// name tables, and the v8 authorization triggers without router_names.
func schema11Statements(t testing.TB) []string {
	t.Helper()
	trigger := func(name string) string {
		start := strings.Index(migrationV8, "CREATE TRIGGER "+name+" ")
		if start < 0 {
			t.Fatalf("migration v8 has no trigger %s", name)
		}
		end := strings.Index(migrationV8[start:], "\nEND;")
		if end < 0 {
			t.Fatalf("trigger %s has no end", name)
		}
		return migrationV8[start : start+end+len("\nEND;")]
	}
	return []string{
		`DROP TABLE device_announced_names`,
		`DROP TABLE router_names_setting`,
		`DROP TABLE device_router_names`,
		`DROP TABLE router_name_lookups`,
		`DROP TRIGGER automatic_check_authorization_update_guard`,
		`DROP TRIGGER automatic_check_authorization_created`,
		`ALTER TABLE automatic_check_authorizations DROP COLUMN router_names`,
		trigger("automatic_check_authorization_update_guard"),
		trigger("automatic_check_authorization_created"),
	}
}

func TestRouterNamesMigrationKeepsAnExistingAuthorization(t *testing.T) {
	ctx := context.Background()
	s, dir := settingsStore(t)
	created, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range append(schema11Statements(t), `PRAGMA user_version=11`) {
		if _, err := s.conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(statement, err)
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
	if version, err := s.SchemaVersion(ctx); err != nil || version != schemaVersion {
		t.Fatal(version, err)
	}
	active, ok, err := s.ActiveAutomaticAuthorization(ctx)
	if err != nil || !ok || active.ID != created.ID || active.RouterNames || active.Fingerprint != created.Fingerprint {
		t.Fatalf("after migration: %+v %v %v", active, ok, err)
	}
	if err := s.RevokeAutomaticAuthorization(ctx, active.ID); err != nil {
		t.Fatalf("the migrated update guard refused a revocation: %v", err)
	}
}
