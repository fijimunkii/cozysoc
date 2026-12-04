package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/httpsplan"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverplan"
)

// restoreState is the trust- and history-bearing state a restore must never
// change, plus the audit kinds it may add.
type restoreState struct {
	scopes, sensors, authorizations, merges, splits, claims, links, devices int
	scopeMetadata                                                           string
	auditKinds                                                              map[string]int
}

func readRestoreState(t *testing.T, s *Store) restoreState {
	t.Helper()
	ctx := context.Background()
	state := restoreState{auditKinds: map[string]int{}}
	for table, dest := range map[string]*int{
		"network_scopes": &state.scopes, "sensors": &state.sensors, "automatic_check_authorizations": &state.authorizations,
		"device_identity_merges": &state.merges, "device_identity_splits": &state.splits, "identity_claims": &state.claims,
		"device_claim_links": &state.links, "devices": &state.devices,
	} {
		// Only test-owned constant table names enter this query.
		if err := s.conn.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(dest); err != nil {
			t.Fatal(table, err)
		}
	}
	if err := s.conn.QueryRowContext(ctx, `SELECT group_concat(id || '=' || metadata || '=' || coalesce(retired_at_ns, ''), ';') FROM network_scopes ORDER BY id`).Scan(&state.scopeMetadata); err != nil {
		t.Fatal(err)
	}
	rows, err := s.conn.QueryContext(ctx, `SELECT kind, count(*) FROM audit_events GROUP BY kind`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			t.Fatal(err)
		}
		state.auditKinds[kind] = n
	}
	return state
}

// assertOnlyRestoreWrites checks that between two states only labels and
// saved checks, with their audits, changed: never an enrollment, sensor,
// authorization, identity correction, evidence or capability intent.
func assertOnlyRestoreWrites(t *testing.T, before, after restoreState, labels, resolvers, https int) {
	t.Helper()
	if before.scopes != after.scopes || before.sensors != after.sensors || before.authorizations != after.authorizations ||
		before.merges != after.merges || before.splits != after.splits || before.claims != after.claims || before.links != after.links ||
		before.devices != after.devices || before.scopeMetadata != after.scopeMetadata {
		t.Fatalf("restore changed trust or identity state:\nbefore %+v\nafter  %+v", before, after)
	}
	want := map[string]int{}
	for kind, n := range before.auditKinds {
		want[kind] = n
	}
	want["device-label"] += labels
	want[ResolverConfigurationAuditKind] += resolvers
	want[HTTPSConfigurationAuditKind] += https
	for kind, n := range want {
		if n == 0 {
			delete(want, kind)
		}
	}
	if !reflect.DeepEqual(after.auditKinds, want) {
		t.Fatalf("audit kinds after restore = %v, want %v", after.auditKinds, want)
	}
}

func deviceLabel(t *testing.T, s *Store, id string) string {
	t.Helper()
	var label string
	if err := s.conn.QueryRowContext(context.Background(), `SELECT coalesce(user_label, '') FROM devices WHERE id = ?`, id).Scan(&label); err != nil {
		t.Fatal(id, err)
	}
	return label
}

type restoreLabelSummary struct {
	Saved, Outcome, DeviceID, MatchedBy, CurrentLabel, Reason string
}

func summarizeRestoreLabels(labels []BackupRestoreLabel) []restoreLabelSummary {
	out := make([]restoreLabelSummary, 0, len(labels))
	for _, item := range labels {
		out = append(out, restoreLabelSummary{item.Saved.ID, string(item.Outcome), item.DeviceID, string(item.MatchedBy), item.CurrentLabel, item.Reason})
	}
	return out
}

// restoreMatchingFixture builds every label-matching case on the enrolled
// backup fixture and returns the saved labels a backup would hold.
func restoreMatchingFixture(t *testing.T) (*Store, []BackupDevice) {
	t.Helper()
	store, at := backupFixture(t)
	ctx := context.Background()
	claim := func(device, id, mac string) {
		addBackupClaim(t, store, "scope.fixture", "sensor.fixture", device, id, domain.ClaimMAC, mac, at)
	}
	// Same ID, unlabeled: restored onto the same device.
	addBackupDevice(t, store, "device.same", "", nil, at)
	claim("device.same", "claim.same", "02:00:00:00:10:01")
	// Same ID, different label: a conflict that is left alone.
	addBackupDevice(t, store, "device.conflict", "Current name", nil, at)
	claim("device.conflict", "claim.conflict", "02:00:00:00:10:02")
	// A new ID with a saved MAC: matched by hardware address.
	addBackupDevice(t, store, "device.new-mac", "", nil, at)
	claim("device.new-mac", "claim.new-mac", "02:00:00:00:10:03")
	// Two saved MACs on two different devices: ambiguous.
	addBackupDevice(t, store, "device.split-a", "", nil, at)
	claim("device.split-a", "claim.split-a", "02:00:00:00:10:04")
	addBackupDevice(t, store, "device.split-b", "", nil, at)
	claim("device.split-b", "claim.split-b", "02:00:00:00:10:05")
	// One MAC on two devices: ambiguous.
	addBackupDevice(t, store, "device.shared-mac-a", "", nil, at)
	claim("device.shared-mac-a", "claim.shared-mac-a", "02:00:00:00:10:06")
	addBackupDevice(t, store, "device.shared-mac-b", "", nil, at)
	claim("device.shared-mac-b", "claim.shared-mac-b", "02:00:00:00:10:06")
	// Two saved labels that reach the same device: ambiguous for both.
	addBackupDevice(t, store, "device.both", "", nil, at)
	claim("device.both", "claim.both-1", "02:00:00:00:10:07")
	claim("device.both", "claim.both-2", "02:00:00:00:10:08")
	// A device that only exists in another scope: unmatched.
	addBackupDevice(t, store, "device.elsewhere", "", nil, at)
	addBackupClaim(t, store, "scope.other", "sensor.other", "device.elsewhere", "claim.elsewhere", domain.ClaimMAC, "02:00:00:00:10:09", at)
	// A retired device with the saved MAC: unmatched.
	retired := at.Add(-time.Minute)
	addBackupDevice(t, store, "device.retired", "", &retired, at)
	addBackupClaim(t, store, "scope.fixture", "sensor.fixture", "device.retired", "claim.retired", domain.ClaimMAC, "02:00:00:00:10:0a", at.Add(-2*time.Minute))
	// A merge source: its own ID is no longer a label target, so its MAC
	// leads to the corrected merge target.
	addBackupDevice(t, store, "device.merged-source", "", nil, at)
	claim("device.merged-source", "claim.merged-source", "02:00:00:00:10:0b")
	addBackupDevice(t, store, "device.merged-target", "", nil, at)
	claim("device.merged-target", "claim.merged-target", "02:00:00:00:10:0c")
	if changed, err := store.MergeDevices(ctx, "scope.fixture", "device.merged-source", "device.merged-target"); err != nil || !changed {
		t.Fatal("merge", changed, err)
	}

	saved := []BackupDevice{
		{ID: "device.same", Label: "Same device", HardwareAddresses: []string{"02:00:00:00:ff:01"}},
		{ID: "device.fixture", Label: "Fixture device", HardwareAddresses: []string{"02:00:00:00:00:01"}},
		{ID: "device.conflict", Label: "Saved name", HardwareAddresses: []string{}},
		{ID: "device.old-mac", Label: "Matched by MAC", HardwareAddresses: []string{"02:00:00:00:ff:02", "02:00:00:00:10:03"}},
		{ID: "device.old-split", Label: "Split", HardwareAddresses: []string{"02:00:00:00:10:04", "02:00:00:00:10:05"}},
		{ID: "device.old-shared", Label: "Shared MAC", HardwareAddresses: []string{"02:00:00:00:10:06"}},
		{ID: "device.old-both-1", Label: "Both one", HardwareAddresses: []string{"02:00:00:00:10:07"}},
		{ID: "device.old-both-2", Label: "Both two", HardwareAddresses: []string{"02:00:00:00:10:08"}},
		{ID: "device.elsewhere", Label: "Elsewhere", HardwareAddresses: []string{"02:00:00:00:10:09"}},
		{ID: "device.old-retired", Label: "Retired", HardwareAddresses: []string{"02:00:00:00:10:0a"}},
		{ID: "device.merged-source", Label: "Merged", HardwareAddresses: []string{"02:00:00:00:10:0b"}},
		{ID: "device.gone", Label: "Gone", HardwareAddresses: []string{"02:00:00:00:ff:03"}},
	}
	return store, saved
}

var wantRestoreLabels = []restoreLabelSummary{
	{"device.same", "restore", "device.same", "device-id", "", ""},
	{"device.fixture", "unchanged", "device.fixture", "device-id", "", ""},
	{"device.conflict", "conflict", "device.conflict", "device-id", "Current name", ""},
	{"device.old-mac", "restore", "device.new-mac", "hardware-address", "", ""},
	{"device.old-split", "ambiguous", "", "", "", RestoreReasonSeveralDevices},
	{"device.old-shared", "ambiguous", "", "", "", RestoreReasonSeveralDevices},
	{"device.old-both-1", "ambiguous", "", "", "", RestoreReasonSharedDevice},
	{"device.old-both-2", "ambiguous", "", "", "", RestoreReasonSharedDevice},
	{"device.elsewhere", "unmatched", "", "", "", RestoreReasonNoMatch},
	{"device.old-retired", "unmatched", "", "", "", RestoreReasonNoMatch},
	{"device.merged-source", "restore", "device.merged-target", "hardware-address", "", ""},
	{"device.gone", "unmatched", "", "", "", RestoreReasonNoMatch},
}

func TestBackupRestoreMatchesLabelsAndPreviewAgreesWithApply(t *testing.T) {
	store, saved := restoreMatchingFixture(t)
	ctx := context.Background()
	before := readRestoreState(t, store)

	preview, err := store.PlanBackupRestore(ctx, BackupRestoreInput{Devices: saved})
	if err != nil {
		t.Fatal(err)
	}
	if got := summarizeRestoreLabels(preview.Labels); !reflect.DeepEqual(got, wantRestoreLabels) {
		t.Fatalf("preview labels:\n got %+v\nwant %+v", got, wantRestoreLabels)
	}
	if preview.Applied || preview.Scope == nil || preview.Scope.ID != "scope.fixture" {
		t.Fatalf("preview = applied %v scope %+v", preview.Applied, preview.Scope)
	}
	if after := readRestoreState(t, store); !reflect.DeepEqual(after, before) {
		t.Fatal("preview wrote something")
	}

	applied, err := store.ApplyBackupRestore(ctx, BackupRestoreInput{Devices: saved})
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Applied || !reflect.DeepEqual(summarizeRestoreLabels(applied.Labels), summarizeRestoreLabels(preview.Labels)) {
		t.Fatalf("apply disagreed with its preview:\n%+v", summarizeRestoreLabels(applied.Labels))
	}
	for id, want := range map[string]string{
		"device.same": "Same device", "device.fixture": "Fixture device", "device.conflict": "Current name", "device.new-mac": "Matched by MAC",
		"device.split-a": "", "device.split-b": "", "device.shared-mac-a": "", "device.shared-mac-b": "", "device.both": "",
		"device.elsewhere": "", "device.retired": "", "device.merged-source": "", "device.merged-target": "Merged",
	} {
		if got := deviceLabel(t, store, id); got != want {
			t.Errorf("label of %s = %q, want %q", id, got, want)
		}
	}
	assertOnlyRestoreWrites(t, before, readRestoreState(t, store), 3, 0, 0)

	// Every restored label is audited exactly like a user edit.
	rows, err := store.conn.QueryContext(ctx, `SELECT actor, schema_version, retention_class, payload FROM audit_events WHERE kind = 'device-label' ORDER BY json_extract(payload, '$.device_id')`)
	if err != nil {
		t.Fatal(err)
	}
	var audited []string
	for rows.Next() {
		var actor, retention, payload string
		var version int
		if err := rows.Scan(&actor, &version, &retention, &payload); err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
			t.Fatal(err)
		}
		if actor != "local-os-user" || version != 2 || retention != string(domain.RetentionAudit) || decoded["state"] != "applied" ||
			decoded["scope_id"] != "scope.fixture" || decoded["previous_label_set"] != false || decoded["label_set"] != true || strings.Contains(payload, "Merged") {
			t.Fatalf("label audit = %s %d %s %s", actor, version, retention, payload)
		}
		audited = append(audited, decoded["device_id"].(string))
	}
	rows.Close()
	if !reflect.DeepEqual(audited, []string{"device.merged-target", "device.new-mac", "device.same"}) {
		t.Fatalf("audited devices = %v", audited)
	}

	// A second restore of the same file changes nothing.
	again, err := store.ApplyBackupRestore(ctx, BackupRestoreInput{Devices: saved})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range again.Labels {
		if item.Outcome == RestoreOutcomeRestore {
			t.Fatalf("second restore would write %+v", item)
		}
	}
	assertOnlyRestoreWrites(t, before, readRestoreState(t, store), 3, 0, 0)
}

func TestBackupRestoreSavedChecksDedupeAndLimit(t *testing.T) {
	store, _ := backupFixture(t)
	ctx := context.Background()
	existing := resolverSettings()
	if _, err := store.CreateResolverConfiguration(ctx, "scope.fixture", existing); err != nil {
		t.Fatal(err)
	}
	// The same settings in another scope do not count as saved here.
	other := resolverSettings()
	other.Name = "other.example."
	if _, err := store.CreateResolverConfiguration(ctx, "scope.other", other); err != nil {
		t.Fatal(err)
	}
	newDNS := resolverSettings()
	newDNS.Name = "new.example."
	newDNS.Selection.QueryType = "AAAA"
	https := httpsSettings()
	input := BackupRestoreInput{
		// The stored name is lowercase; the comparison is too.
		Resolvers: []resolverplan.Configuration{existing, newDNS, newDNS, other},
		HTTPS:     []httpsplan.Configuration{https, https},
	}
	before := readRestoreState(t, store)
	preview, err := store.PlanBackupRestore(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := func(plan BackupRestorePlan) []string {
		var out []string
		for _, item := range plan.Resolvers {
			out = append(out, "dns:"+string(item.Outcome)+":"+item.Reason)
		}
		for _, item := range plan.HTTPS {
			out = append(out, "https:"+string(item.Outcome)+":"+item.Reason)
		}
		return out
	}
	want := []string{"dns:exists:", "dns:restore:", "dns:duplicate:", "dns:restore:", "https:restore:", "https:duplicate:"}
	if got := outcomes(preview); !reflect.DeepEqual(got, want) {
		t.Fatalf("preview outcomes = %v", got)
	}
	applied, err := store.ApplyBackupRestore(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(applied); !reflect.DeepEqual(got, want) {
		t.Fatalf("apply outcomes = %v", got)
	}
	if applied.Resolvers[1].SelectionID == "" || applied.Resolvers[3].SelectionID == "" || applied.HTTPS[0].SelectionID == "" || applied.Resolvers[0].SelectionID != "" {
		t.Fatal("created selections are not reported", applied.Resolvers, applied.HTTPS)
	}
	assertOnlyRestoreWrites(t, before, readRestoreState(t, store), 0, 2, 1)
	resolvers, err := store.ListActiveResolverConfigurations(ctx, "scope.fixture")
	if err != nil || len(resolvers) != 3 {
		t.Fatal("active resolvers", len(resolvers), err)
	}
	created, err := store.ActiveResolverConfiguration(ctx, applied.Resolvers[1].SelectionID)
	if err != nil || created.ScopeID != "scope.fixture" || created.Disclosure().Name != "new.example." {
		t.Fatal("restored resolver", err)
	}
	// Restoring again finds everything saved.
	again, err := store.PlanBackupRestore(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(again); !reflect.DeepEqual(got, []string{"dns:exists:", "dns:exists:", "dns:exists:", "dns:exists:", "https:exists:", "https:exists:"}) {
		t.Fatalf("second preview = %v", got)
	}

	// The global active-selection limit (four active now, one in another
	// scope) is planned rather than hit mid-apply: with fifteen active, one
	// more fits and the next is skipped.
	for i := 0; i < 11; i++ {
		filler := resolverSettings()
		filler.Name = fmt.Sprintf("filler-%d.example.", i)
		if _, err := store.CreateResolverConfiguration(ctx, "scope.fixture", filler); err != nil {
			t.Fatal(err)
		}
	}
	fits, skipped := resolverSettings(), resolverSettings()
	fits.Name, skipped.Name = "fits.example.", "skipped.example."
	limitInput := BackupRestoreInput{Resolvers: []resolverplan.Configuration{fits, skipped}}
	limited, err := store.PlanBackupRestore(ctx, limitInput)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcomes(limited); !reflect.DeepEqual(got, []string{"dns:restore:", "dns:skipped:" + RestoreReasonSettingsLimit}) {
		t.Fatalf("limit outcomes = %v", got)
	}
	if applied, err := store.ApplyBackupRestore(ctx, limitInput); err != nil || !reflect.DeepEqual(outcomes(applied), outcomes(limited)) {
		t.Fatal("apply at the limit", err)
	}
	if n := settingsCount(t, store, "resolver_configurations"); n != 16 {
		t.Fatal("resolver count at the limit", n)
	}
}

func TestBackupRestoreWithoutEnrollmentSkipsEverything(t *testing.T) {
	store, saved := restoreMatchingFixture(t)
	ctx := context.Background()
	if _, err := store.conn.ExecContext(ctx, `UPDATE network_scopes SET metadata = '{"fixture":true}' WHERE id = 'scope.fixture'`); err != nil {
		t.Fatal(err)
	}
	input := BackupRestoreInput{Devices: saved, Resolvers: []resolverplan.Configuration{resolverSettings()}, HTTPS: []httpsplan.Configuration{httpsSettings()}}
	before := readRestoreState(t, store)
	for _, apply := range []bool{false, true} {
		var plan BackupRestorePlan
		var err error
		if apply {
			plan, err = store.ApplyBackupRestore(ctx, input)
		} else {
			plan, err = store.PlanBackupRestore(ctx, input)
		}
		if err != nil {
			t.Fatal(err)
		}
		if plan.Scope != nil || len(plan.Labels) != len(saved) || len(plan.Resolvers) != 1 || len(plan.HTTPS) != 1 {
			t.Fatalf("unenrolled plan = %+v", plan)
		}
		for _, item := range plan.Labels {
			if item.Outcome != RestoreOutcomeUnmatched || item.Reason != RestoreReasonNoEnrollment || item.DeviceID != "" {
				t.Fatalf("unenrolled label = %+v", item)
			}
		}
		if plan.Resolvers[0].Outcome != RestoreOutcomeSkipped || plan.Resolvers[0].Reason != RestoreReasonNoEnrollment ||
			plan.HTTPS[0].Outcome != RestoreOutcomeSkipped || plan.HTTPS[0].Reason != RestoreReasonNoEnrollment {
			t.Fatalf("unenrolled checks = %+v %+v", plan.Resolvers, plan.HTTPS)
		}
	}
	assertOnlyRestoreWrites(t, before, readRestoreState(t, store), 0, 0, 0)
}

func TestBackupRestoreApplyIsAllOrNothing(t *testing.T) {
	store, saved := restoreMatchingFixture(t)
	ctx := context.Background()
	input := BackupRestoreInput{Devices: saved, Resolvers: []resolverplan.Configuration{resolverSettings()}, HTTPS: []httpsplan.Configuration{httpsSettings()}}
	// The HTTPS check is written last, after the labels and the DNS check.
	// The restore writes on its own connection, so the trigger is in the
	// database schema rather than connection-local.
	if _, err := store.conn.ExecContext(ctx, `CREATE TRIGGER restore_injected_failure BEFORE INSERT ON https_configurations
		BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
		t.Fatal(err)
	}
	before := readRestoreState(t, store)
	if _, err := store.ApplyBackupRestore(ctx, input); err == nil || !strings.Contains(err.Error(), "restore saved HTTPS check") {
		t.Fatal("apply did not fail at its last write", err)
	}
	if after := readRestoreState(t, store); !reflect.DeepEqual(after, before) {
		t.Fatalf("a failed apply left partial writes:\nbefore %+v\nafter  %+v", before, after)
	}
	for _, id := range []string{"device.same", "device.new-mac", "device.merged-target"} {
		if label := deviceLabel(t, store, id); label != "" {
			t.Fatalf("rolled-back label kept on %s: %q", id, label)
		}
	}
	if n := settingsCount(t, store, "resolver_configurations"); n != 0 {
		t.Fatal("rolled-back DNS check kept", n)
	}

	if _, err := store.conn.ExecContext(ctx, `DROP TRIGGER restore_injected_failure`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyBackupRestore(ctx, input); err != nil {
		t.Fatal(err)
	}
	assertOnlyRestoreWrites(t, before, readRestoreState(t, store), 3, 1, 1)
}

func TestBackupRestoreRefusesLowFreeSpaceBeforeWriting(t *testing.T) {
	store, saved := restoreMatchingFixture(t)
	ctx := context.Background()
	original := restoreStorageHealth
	t.Cleanup(func() { restoreStorageHealth = original })
	before := readRestoreState(t, store)
	for name, health := range map[string]Health{
		"filesystem pressure": {QuotaState: HealthCurrent, FilesystemSupported: true, FilesystemState: FilesystemCapacityPressure},
		"filesystem full":     {QuotaState: HealthCurrent, FilesystemSupported: true, FilesystemState: FilesystemCapacityFull},
		"capacity unreadable": {QuotaState: HealthCurrent, FilesystemSupported: true, FilesystemState: FilesystemCapacityUnavailable},
		"database at quota":   {QuotaState: HealthAtQuota, FilesystemSupported: true, FilesystemState: FilesystemCapacityCurrent},
	} {
		restoreStorageHealth = func(context.Context, *Store) (Health, error) { return health, nil }
		if _, err := store.ApplyBackupRestore(ctx, BackupRestoreInput{Devices: saved}); !errors.Is(err, ErrBackupRestoreLowSpace) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	restoreStorageHealth = func(context.Context, *Store) (Health, error) { return Health{}, errors.New("statfs failed") }
	if _, err := store.ApplyBackupRestore(ctx, BackupRestoreInput{Devices: saved}); !errors.Is(err, ErrBackupRestoreLowSpace) {
		t.Fatal("unreadable health accepted", err)
	}
	if after := readRestoreState(t, store); !reflect.DeepEqual(after, before) {
		t.Fatal("refused apply wrote something")
	}
	// Preview needs no free space and still works.
	if _, err := store.PlanBackupRestore(ctx, BackupRestoreInput{Devices: saved}); err != nil {
		t.Fatal(err)
	}
	// A platform without capacity introspection, and quota pressure short of
	// the quota, are not refused.
	for _, health := range []Health{
		{QuotaState: HealthCurrent, FilesystemSupported: false, FilesystemState: FilesystemCapacityUnavailable},
		{QuotaState: HealthPressure, FilesystemSupported: true, FilesystemState: FilesystemCapacityCurrent},
	} {
		if !restoreSpaceAvailable(health) {
			t.Fatalf("refused %+v", health)
		}
	}
	// The real health check passes on the test volume.
	restoreStorageHealth = original
	if _, err := store.ApplyBackupRestore(ctx, BackupRestoreInput{Devices: saved}); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRestoreRefusesInvalidInput(t *testing.T) {
	store, _ := backupFixture(t)
	ctx := context.Background()
	withReference := resolverSettings()
	withReference.Selection.ID = "selection.copied"
	httpsReference := httpsSettings()
	httpsReference.Selection.RequestID = "https-request.copied"
	badResolver := resolverSettings()
	badResolver.Selection.QueryType = "ANY"
	tooMany := make([]resolverplan.Configuration, maxRestoreChecks+1)
	for i := range tooMany {
		tooMany[i] = resolverSettings()
	}
	for name, input := range map[string]BackupRestoreInput{
		"invalid device ID":   {Devices: []BackupDevice{{ID: "Device", Label: "x", HardwareAddresses: []string{}}}},
		"empty label":         {Devices: []BackupDevice{{ID: "device.a", Label: "", HardwareAddresses: []string{}}}},
		"control label":       {Devices: []BackupDevice{{ID: "device.a", Label: "a\x1bb", HardwareAddresses: []string{}}}},
		"repeated device":     {Devices: []BackupDevice{{ID: "device.a", Label: "a"}, {ID: "device.a", Label: "b"}}},
		"uppercase MAC":       {Devices: []BackupDevice{{ID: "device.a", Label: "a", HardwareAddresses: []string{"02:00:00:00:00:AA"}}}},
		"repeated MAC":        {Devices: []BackupDevice{{ID: "device.a", Label: "a", HardwareAddresses: []string{"02:00:00:00:00:aa", "02:00:00:00:00:aa"}}}},
		"copied DNS ref":      {Resolvers: []resolverplan.Configuration{withReference}},
		"copied HTTPS ref":    {HTTPS: []httpsplan.Configuration{httpsReference}},
		"invalid DNS check":   {Resolvers: []resolverplan.Configuration{badResolver}},
		"too many DNS checks": {Resolvers: tooMany},
	} {
		if _, err := store.PlanBackupRestore(ctx, input); !errors.Is(err, ErrBackupRestoreInput) {
			t.Errorf("%s: preview err = %v", name, err)
		}
		if _, err := store.ApplyBackupRestore(ctx, input); !errors.Is(err, ErrBackupRestoreInput) {
			t.Errorf("%s: apply err = %v", name, err)
		}
	}
}

// A scope the save path cannot use for checks still takes labels, but its
// saved checks are skipped in the plan, so nothing can fail after the commit.
func TestBackupRestoreSkipsChecksForAnUnusableEnrollment(t *testing.T) {
	store, saved := restoreMatchingFixture(t)
	ctx := context.Background()
	input := BackupRestoreInput{Devices: saved, Resolvers: []resolverplan.Configuration{resolverSettings()}, HTTPS: []httpsplan.Configuration{httpsSettings()},
		UsableForChecks: func(domain.NetworkScope) bool { return false }}
	before := readRestoreState(t, store)
	plan, err := store.ApplyBackupRestore(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Scope == nil || plan.Resolvers[0].Outcome != RestoreOutcomeSkipped || plan.Resolvers[0].Reason != RestoreReasonInvalidEnrollment ||
		plan.HTTPS[0].Outcome != RestoreOutcomeSkipped || plan.HTTPS[0].Reason != RestoreReasonInvalidEnrollment {
		t.Fatalf("plan = %+v %+v", plan.Resolvers, plan.HTTPS)
	}
	restored := 0
	for _, item := range plan.Labels {
		if item.Outcome == RestoreOutcomeRestore {
			restored++
		}
	}
	if restored == 0 {
		t.Fatal("labels were not restored")
	}
	assertOnlyRestoreWrites(t, before, readRestoreState(t, store), restored, 0, 0)
}
