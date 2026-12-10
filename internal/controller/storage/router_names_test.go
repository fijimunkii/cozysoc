package storage

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

func routerNameOf(t *testing.T, s *Store, now time.Time, id string) *RouterName {
	t.Helper()
	view, err := NewCanonicalEvidenceView(s)
	if err != nil {
		t.Fatal(err)
	}
	page, err := view.ListDeviceEvidence(context.Background(), DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range page.Devices {
		if d.Device.ID == id {
			return d.RouterName
		}
	}
	t.Fatalf("device %s is not listed", id)
	return nil
}

func routerNameFixture(t *testing.T) (*Store, func(time.Time), time.Time) {
	t.Helper()
	s, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	for _, id := range []string{"device.tv", "device.dup", "device.mixed"} {
		if err := s.CreateDevice(ctx, domain.Device{ID: id, CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range []EvidenceBatchRecord{
		addressRecord(1, "device.tv", 0, "02:00:00:00:00:01", "192.168.50.10"),
		addressRecord(2, "device.dup", time.Minute, "02:00:00:00:00:02", "192.168.50.20"),
		addressRecord(3, "device.mixed", time.Minute, "02:00:00:00:00:03", "192.168.50.30"),
		addressRecord(4, "device.mixed", 3*time.Minute, "02:00:00:00:00:04", "192.168.50.40"),
	} {
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	at := func(now time.Time) { s.now = func() time.Time { return now } }
	at(base.Add(5 * time.Minute))
	return s, at, base.Add(5 * time.Minute)
}

func lookup(device, address string, outcome RouterNameOutcome, name string) RouterNameLookup {
	return RouterNameLookup{ScopeID: "scope.fixture", DeviceID: device, Address: netip.MustParseAddr(address), Outcome: outcome, Name: name}
}

func TestRouterNamesAreListedAtAnAddressTheDeviceStillCarries(t *testing.T) {
	s, at, now := routerNameFixture(t)
	ctx := context.Background()
	if got := routerNameOf(t, s, now, "device.tv"); got != nil {
		t.Fatalf("named before any lookup: %+v", got)
	}
	if err := s.RecordRouterNameLookup(ctx, lookup("device.tv", "192.168.50.10", RouterNameFound, "Living-Room")); err != nil {
		t.Fatal(err)
	}
	got := routerNameOf(t, s, now, "device.tv")
	if got == nil || got.Name != "Living-Room" || got.Address != "192.168.50.10" || !got.ObservedAt.Equal(now) {
		t.Fatalf("got %+v", got)
	}
	// No name later keeps the earlier name; a new name replaces it.
	at(now.Add(time.Hour))
	if err := s.RecordRouterNameLookup(ctx, lookup("device.tv", "192.168.50.10", RouterNameNone, "")); err != nil {
		t.Fatal(err)
	}
	if got := routerNameOf(t, s, now.Add(time.Hour), "device.tv"); got == nil || got.Name != "Living-Room" {
		t.Fatalf("a no-name answer removed the name: %+v", got)
	}
	at(now.Add(2 * time.Hour))
	if err := s.RecordRouterNameLookup(ctx, lookup("device.tv", "192.168.50.10", RouterNameFound, "Den-TV")); err != nil {
		t.Fatal(err)
	}
	if got := routerNameOf(t, s, now.Add(2*time.Hour), "device.tv"); got == nil || got.Name != "Den-TV" {
		t.Fatalf("got %+v", got)
	}
	// A name at an address the device does not list is not shown.
	if err := s.RecordRouterNameLookup(ctx, lookup("device.dup", "192.168.50.99", RouterNameFound, "Stale")); err != nil {
		t.Fatal(err)
	}
	if got := routerNameOf(t, s, now.Add(2*time.Hour), "device.dup"); got != nil {
		t.Fatalf("listed a name for an address the device does not carry: %+v", got)
	}
}

func TestRouterNamesFollowMergesAndSplits(t *testing.T) {
	s, _, now := routerNameFixture(t)
	ctx := context.Background()
	for _, l := range []RouterNameLookup{
		lookup("device.dup", "192.168.50.20", RouterNameFound, "Kitchen-Speaker"),
		lookup("device.mixed", "192.168.50.40", RouterNameFound, "Moved-Phone"),
	} {
		if err := s.RecordRouterNameLookup(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := s.MergeDevices(ctx, "scope.fixture", "device.dup", "device.tv"); err != nil || !changed {
		t.Fatal("merge", changed, err)
	}
	if got := routerNameOf(t, s, now, "device.tv"); got == nil || got.Name != "Kitchen-Speaker" {
		t.Fatalf("a merge target must show its source's name: %+v", got)
	}
	view, _ := NewCanonicalEvidenceView(s)
	page, err := view.ListDeviceEvidence(ctx, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil {
		t.Fatal(err)
	}
	var observation string
	for _, d := range page.Devices {
		if d.Device.ID == "device.dup" {
			t.Fatal("a merged source is still listed")
		}
	}
	detail, err := view.GetDeviceEvidenceDetail(ctx, DeviceEvidenceDetailQuery{ScopeID: "scope.fixture", DeviceID: "device.mixed", AsOf: now, Limit: MaxDeviceDetailEvidence})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range detail.Evidence {
		if e.Value == "192.168.50.40" && e.Observation != nil {
			observation = e.Observation.ID
		}
	}
	if observation == "" {
		t.Fatal("no observation for the moved address")
	}
	target, changed, err := s.SplitDeviceObservation(ctx, "scope.fixture", "device.mixed", observation, "")
	if err != nil || !changed {
		t.Fatal("split", changed, err)
	}
	if got := routerNameOf(t, s, now, "device.mixed"); got != nil {
		t.Fatalf("a split source still shows the name of the address it gave up: %+v", got)
	}
	if got := routerNameOf(t, s, now, target); got != nil {
		t.Fatalf("a split target shows a name it was never asked about: %+v", got)
	}
}

func TestRouterNameLookupsRefuseUnusableDevicesAndBadInput(t *testing.T) {
	s, _, _ := routerNameFixture(t)
	ctx := context.Background()
	for _, bad := range []RouterNameLookup{
		lookup("device.missing", "192.168.50.10", RouterNameNone, ""),
		lookup("device.tv", "192.168.50.10", RouterNameFound, "has space"),
		lookup("device.tv", "192.168.50.10", RouterNameFound, ""),
		lookup("device.tv", "192.168.50.10", RouterNameNone, "Name"),
		lookup("device.tv", "192.168.50.10", "maybe", ""),
		{ScopeID: "scope.fixture", DeviceID: "device.tv", Address: netip.MustParseAddr("fd00::1"), Outcome: RouterNameNone},
		{ScopeID: "scope.other", DeviceID: "device.tv", Address: netip.MustParseAddr("192.168.50.10"), Outcome: RouterNameNone},
	} {
		if err := s.RecordRouterNameLookup(ctx, bad); !errors.Is(err, ErrRouterNameLookup) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE devices SET retired_at_ns = created_at_ns WHERE id = 'device.dup'`); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRouterNameLookup(ctx, lookup("device.dup", "192.168.50.20", RouterNameFound, "Gone")); !errors.Is(err, ErrRouterNameLookup) {
		t.Fatalf("retired device: %v", err)
	}
	// The table itself refuses a name outside the kept characters.
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_router_names (device_id, scope_id, address, name, observed_at_ns)
 VALUES ('device.tv', 'scope.fixture', '192.168.50.10', '<b>', 1)`); err == nil {
		t.Fatal("stored a name with markup")
	}
}

func TestRouterNameLookupTimesPruningAndDeletion(t *testing.T) {
	s, at, now := routerNameFixture(t)
	ctx := context.Background()
	if err := s.RecordRouterNameLookup(ctx, lookup("device.tv", "192.168.50.10", RouterNameFound, "TV")); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRouterNameLookup(ctx, lookup("device.dup", "192.168.50.20", RouterNameNoAnswer, "")); err != nil {
		t.Fatal(err)
	}
	times, err := s.RouterNameLookupTimes(ctx, "scope.fixture")
	if err != nil || len(times) != 2 || !times[RouterNamePair{"device.tv", netip.MustParseAddr("192.168.50.10")}].Equal(now) {
		t.Fatalf("got %v %v", times, err)
	}
	// A day later neither pair is paced, and the sweep removes the pacing
	// rows but keeps the name until the standard retention passes.
	later := now.Add(RouterNameLookupInterval + time.Minute)
	at(later)
	if times, err := s.RouterNameLookupTimes(ctx, "scope.fixture"); err != nil || len(times) != 0 {
		t.Fatalf("got %v %v", times, err)
	}
	if _, err := s.pruneEvidenceBatchExpired(ctx, later, 100, 10); err != nil {
		t.Fatal(err)
	}
	var lookups, names int
	_ = s.conn.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM router_name_lookups), (SELECT count(*) FROM device_router_names)`).Scan(&lookups, &names)
	if lookups != 0 || names != 1 {
		t.Fatalf("after a day: %d lookups, %d names", lookups, names)
	}
	standard, _ := s.limits.policy.duration(domain.RetentionStandard)
	expired := now.Add(standard + time.Minute)
	if _, err := s.pruneEvidenceBatchExpired(ctx, expired, 100, 10); err != nil {
		t.Fatal(err)
	}
	_ = s.conn.QueryRowContext(ctx, `SELECT count(*) FROM device_router_names`).Scan(&names)
	if names != 0 {
		t.Fatalf("a name outlived the standard retention")
	}
	// Removing the device row, as a completed deletion does, removes what
	// is kept about it.
	at(now)
	if err := s.CreateDevice(ctx, domain.Device{ID: "device.bare", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRouterNameLookup(ctx, lookup("device.bare", "192.168.50.50", RouterNameFound, "Bare")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `DELETE FROM devices WHERE id = 'device.bare'`); err != nil {
		t.Fatal(err)
	}
	_ = s.conn.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM router_name_lookups WHERE device_id = 'device.bare'), (SELECT count(*) FROM device_router_names WHERE device_id = 'device.bare')`).Scan(&lookups, &names)
	if lookups != 0 || names != 0 {
		t.Fatalf("a deleted device kept %d lookups and %d names", lookups, names)
	}
	// A device with a deletion record is never named again.
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_deletions (device_id, scope_id, requested_at_ns, hardware_addresses, state, next_attempt_at_ns, audit_expires_at_ns)
 VALUES ('device.dup', 'scope.fixture', 1, '[]', 'pending', 1, 2)`); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRouterNameLookup(ctx, lookup("device.dup", "192.168.50.20", RouterNameFound, "Gone")); !errors.Is(err, ErrRouterNameLookup) {
		t.Fatalf("device being deleted: %v", err)
	}
}

func TestReplaceAutomaticAuthorizationIsAtomic(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	first, err := s.CreateAutomaticAuthorization(ctx, automaticAuthorization(""))
	if err != nil || first.RouterNames {
		t.Fatal(first, err)
	}
	next := automaticAuthorization("")
	next.RouterNames = true
	next.Fingerprint = [32]byte{9}
	if _, err := s.ReplaceAutomaticAuthorization(ctx, "automatic-checks.other", next); !errors.Is(err, ErrAutomaticAuthorizationInactive) {
		t.Fatalf("replaced an authorization that is not active: %v", err)
	}
	if active, ok, err := s.ActiveAutomaticAuthorization(ctx); err != nil || !ok || active.ID != first.ID {
		t.Fatal("a failed replacement changed the active authorization", active, ok, err)
	}
	second, err := s.ReplaceAutomaticAuthorization(ctx, first.ID, next)
	if err != nil || !second.RouterNames {
		t.Fatal(second, err)
	}
	active, ok, err := s.ActiveAutomaticAuthorization(ctx)
	if err != nil || !ok || active.ID != second.ID || !active.RouterNames {
		t.Fatal(active, ok, err)
	}
	old, ok, err := s.AutomaticAuthorizationByID(ctx, first.ID)
	if err != nil || !ok || old.RevokedReason != RevokedByUser {
		t.Fatal(old, ok, err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE automatic_check_authorizations SET router_names = 0, revoked_at_ns = created_at_ns + 1,
 revoked_reason = 'user', audit_expires_at_ns = created_at_ns + 1 + (audit_expires_at_ns - created_at_ns) WHERE id = ?`, second.ID); err == nil {
		t.Fatal("changed router_names while revoking")
	}
	var included bool
	if err := s.conn.QueryRowContext(ctx, `SELECT json_extract(payload, '$.router_names') FROM audit_events WHERE id = ?`,
		"audit.automatic-check-authorization."+second.ID+".created").Scan(&included); err != nil || !included {
		t.Fatalf("creation audit: %v %v", included, err)
	}
}

func TestRouterNamesKeepTheExpiryTheyWereWrittenWith(t *testing.T) {
	s, at, now := routerNameFixture(t)
	ctx := context.Background()
	week := 7 * 24 * time.Hour
	s.limits.policy.standard.Store(int64(week))
	if err := s.RecordRouterNameLookup(ctx, lookup("device.tv", "192.168.50.10", RouterNameFound, "TV")); err != nil {
		t.Fatal(err)
	}
	// Raising the retention later does not extend a name already written.
	s.limits.policy.standard.Store(int64(30 * 24 * time.Hour))
	later := now.Add(week + time.Hour)
	at(later)
	tx, err := s.gatewayHistoryDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	devices := []DeviceEvidenceSummary{{Device: domain.Device{ID: "device.tv"}, Addresses: []DeviceAddress{{Kind: domain.ClaimIPv4, Value: "192.168.50.10"}}}}
	if err := attachRouterNames(ctx, tx, "scope.fixture", later.Add(-30*24*time.Hour), later, devices); err != nil {
		t.Fatal(err)
	}
	if devices[0].RouterName != nil {
		t.Fatalf("a raised retention extended a name: %+v", devices[0].RouterName)
	}
	// Lowering it applies at once.
	devices[0].RouterName = nil
	if err := attachRouterNames(ctx, tx, "scope.fixture", now.Add(time.Minute), now.Add(2*time.Minute), devices); err != nil {
		t.Fatal(err)
	}
	if devices[0].RouterName != nil {
		t.Fatal("a name older than the current retention was read")
	}
}

func TestRetentionShorteningClampsRouterNamesForGood(t *testing.T) {
	s, at, now := routerNameFixture(t)
	ctx := context.Background()
	month, week := 30*24*time.Hour, 7*24*time.Hour
	if err := s.RecordRouterNameLookup(ctx, lookup("device.tv", "192.168.50.10", RouterNameFound, "TV")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, week); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, month); err != nil {
		t.Fatal(err)
	}
	var expires, observed int64
	if err := s.conn.QueryRowContext(ctx, `SELECT expires_at_ns, observed_at_ns FROM device_router_names`).Scan(&expires, &observed); err != nil {
		t.Fatal(err)
	}
	if expires != observed+int64(week) {
		t.Fatalf("expiry %v after the observation, want one week", time.Duration(expires-observed))
	}
	at(now.Add(week + time.Hour))
	if got := routerNameOf(t, s, now.Add(week+time.Hour), "device.tv"); got != nil {
		t.Fatalf("a clamped name came back after the retention was raised: %+v", got)
	}
}

func TestDeviceNamesSettingIsOnUntilTurnedOff(t *testing.T) {
	s, _ := settingsStore(t)
	ctx := context.Background()
	if on, err := s.RouterNamesEnabled(ctx); err != nil || !on {
		t.Fatalf("default: %v %v", on, err)
	}
	for _, want := range []bool{false, false, true} {
		if err := s.SetRouterNamesEnabled(ctx, want); err != nil {
			t.Fatal(err)
		}
		if on, err := s.RouterNamesEnabled(ctx); err != nil || on != want {
			t.Fatalf("after setting %v: %v %v", want, on, err)
		}
	}
	var audits int
	if err := s.conn.QueryRowContext(ctx, `SELECT count(*) FROM audit_events WHERE kind = ?`, RouterNamesSettingAuditKind).Scan(&audits); err != nil || audits != 2 {
		t.Fatalf("audits %d %v (a repeated choice writes none)", audits, err)
	}
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO router_names_setting (id, enabled) VALUES (2, 1)`); err == nil {
		t.Fatal("a second setting row was accepted")
	}
}

func announcedNameOf(t *testing.T, s *Store, now time.Time, id string) *RouterName {
	t.Helper()
	view, err := NewCanonicalEvidenceView(s)
	if err != nil {
		t.Fatal(err)
	}
	page, err := view.ListDeviceEvidence(context.Background(), DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range page.Devices {
		if d.Device.ID == id {
			return d.AnnouncedName
		}
	}
	t.Fatalf("device %s is not listed", id)
	return nil
}

func TestAnnouncedNamesAreKeptListedPacedAndRefused(t *testing.T) {
	s, at, now := routerNameFixture(t)
	ctx := context.Background()
	addr := netip.MustParseAddr("192.168.50.10")
	if wrote, err := s.RecordAnnouncedName(ctx, "scope.fixture", "device.tv", addr, "Meross Smart Plug"); err != nil || !wrote {
		t.Fatal(wrote, err)
	}
	if got := announcedNameOf(t, s, now, "device.tv"); got == nil || got.Name != "Meross Smart Plug" || got.Address != "192.168.50.10" {
		t.Fatalf("got %+v", got)
	}
	// The same name again within the refresh interval writes nothing.
	at(now.Add(time.Minute))
	if wrote, err := s.RecordAnnouncedName(ctx, "scope.fixture", "device.tv", addr, "Meross Smart Plug"); err != nil || wrote {
		t.Fatalf("repeat wrote %v %v", wrote, err)
	}
	// A new name is written at once.
	if wrote, err := s.RecordAnnouncedName(ctx, "scope.fixture", "device.tv", addr, "Lamp"); err != nil || !wrote {
		t.Fatal(wrote, err)
	}
	for _, bad := range []string{"", "tab\tname", "a\x00b", strings.Repeat("x", 64)} {
		if _, err := s.RecordAnnouncedName(ctx, "scope.fixture", "device.tv", addr, bad); !errors.Is(err, ErrAnnouncedName) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := s.RecordAnnouncedName(ctx, "scope.fixture", "device.missing", addr, "Lamp"); !errors.Is(err, ErrAnnouncedName) {
		t.Fatalf("unknown device: %v", err)
	}
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO device_announced_names (device_id, scope_id, address, name, observed_at_ns, expires_at_ns)
 VALUES ('device.dup', 'scope.fixture', '192.168.50.20', ?, 1, 2)`, strings.Repeat("é", 32)); err == nil {
		t.Fatal("stored a name over 63 bytes")
	}
	// A shortened retention clamps announced names too.
	if _, err := s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	var expires, observed int64
	if err := s.conn.QueryRowContext(ctx, `SELECT expires_at_ns, observed_at_ns FROM device_announced_names WHERE device_id = 'device.tv'`).Scan(&expires, &observed); err != nil {
		t.Fatal(err)
	}
	if time.Duration(expires-observed) != 7*24*time.Hour {
		t.Fatalf("expiry %v", time.Duration(expires-observed))
	}
}
