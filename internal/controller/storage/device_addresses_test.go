package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// addressRecord is one neighbor observation of device at hardware and address.
// Its claims stay retained for 30 days unless a test shortens them.
func addressRecord(n int, device string, offset time.Duration, hardware, address string) EvidenceBatchRecord {
	kind := domain.ClaimIPv4
	for _, r := range address {
		if r == ':' {
			kind = domain.ClaimIPv6
		}
	}
	record := activityRecord(n, device, offset, address, kind)
	record.Claims[0].Claim.Value = hardware
	return record
}

func addressValues(addresses []DeviceAddress) []string {
	values := make([]string, 0, len(addresses))
	for _, address := range addresses {
		values = append(values, string(address.Kind)+" "+address.Value)
	}
	return values
}

func deviceAddresses(t *testing.T, page DeviceEvidencePage, id string) []string {
	t.Helper()
	for _, device := range page.Devices {
		if device.Device.ID == id {
			return addressValues(device.Addresses)
		}
	}
	t.Fatalf("device %s is not listed in %+v", id, page)
	return nil
}

func TestListedDeviceAddressKeepsOnlyCanonicalUnzonedAddresses(t *testing.T) {
	for _, tc := range []struct {
		kind  domain.ClaimKind
		value string
		want  string
	}{
		{domain.ClaimIPv4, "192.168.50.10", "192.168.50.10"},
		{domain.ClaimIPv6, "FE80:0::1", "fe80::1"},
		{domain.ClaimMAC, "02-00-00-00-00-AB", "02:00:00:00:00:ab"},
		{domain.ClaimIPv6, "fe80::1%en0", ""},
		{domain.ClaimIPv4, "not an address", ""},
		{domain.ClaimHostname, "lamp.local", ""},
		{domain.ClaimEndpointID, "endpoint-1", ""},
	} {
		key, ok := listedDeviceAddress(tc.kind, tc.value)
		if ok != (tc.want != "") || key.Value != tc.want {
			t.Fatalf("%s %q: got %q %v", tc.kind, tc.value, key.Value, ok)
		}
	}
}

func TestDeviceAddressListIsNewestFirstBoundedPerClassAndStable(t *testing.T) {
	base := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	times := deviceAddressTimes{}
	for i := 1; i <= 6; i++ {
		times.note(deviceAddressKey{domain.ClaimIPv4, fmt.Sprintf("192.0.2.%d", i)}, base.Add(time.Duration(i)*time.Minute).UnixNano())
		times.note(deviceAddressKey{domain.ClaimMAC, fmt.Sprintf("02:00:00:00:00:%02x", i)}, base.Add(time.Duration(i)*time.Minute).UnixNano())
	}
	// Seen in the same sample as the newest IPv4 address: IPv4 sorts first.
	times.note(deviceAddressKey{domain.ClaimIPv6, "fe80::6"}, base.Add(6*time.Minute).UnixNano())
	// An older observation never replaces a newer one of the same address.
	times.note(deviceAddressKey{domain.ClaimIPv4, "192.0.2.6"}, base.UnixNano())
	got := addressValues(times.list())
	want := []string{
		"ipv4 192.0.2.6", "ipv6 fe80::6", "mac 02:00:00:00:00:06",
		"ipv4 192.0.2.5", "mac 02:00:00:00:00:05",
		"ipv4 192.0.2.4", "mac 02:00:00:00:00:04",
		"mac 02:00:00:00:00:03",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if list := (deviceAddressTimes{}).list(); list != nil {
		t.Fatal("no addresses must stay absent", list)
	}
	// Merging two bounded lists equals bounding their union.
	older, newer := deviceAddressTimes{}, deviceAddressTimes{}
	for key, at := range times {
		if at <= base.Add(3*time.Minute).UnixNano() {
			older.note(key, at)
		} else {
			newer.note(key, at)
		}
	}
	if merged := addressValues(mergeDeviceAddresses(older.list(), newer.list())); !reflect.DeepEqual(merged, want) {
		t.Fatalf("merged %v want %v", merged, want)
	}
	if mergeDeviceAddresses(nil, nil) != nil {
		t.Fatal("merging nothing must stay absent")
	}
}

func TestDeviceAddressesSettledOnlyWhenUnreadGroupsCannotChangeTheNewest(t *testing.T) {
	ip := func(n int) deviceAddressKey { return deviceAddressKey{domain.ClaimIPv4, fmt.Sprintf("192.0.2.%d", n)} }
	mac := deviceAddressKey{domain.ClaimMAC, "02:00:00:00:00:01"}
	group := func(bound int64, keys ...deviceAddressKey) *deviceAddressGroup {
		return &deviceAddressGroup{bound: bound, keys: keys}
	}
	if !deviceAddressesSettled(deviceAddressTimes{}, nil) {
		t.Fatal("nothing unread is settled")
	}
	// The hardware address is confirmed as recently as any unread group could
	// hold it, but an unread IP address is still unknown.
	times := deviceAddressTimes{mac: 100, ip(1): 100}
	if deviceAddressesSettled(times, []*deviceAddressGroup{group(90, mac, ip(2))}) {
		t.Fatal("an unconfirmed address was treated as settled")
	}
	times[ip(2)] = 90
	if !deviceAddressesSettled(times, []*deviceAddressGroup{group(90, mac, ip(2))}) {
		t.Fatal("every routed address is confirmed up to the group's bound")
	}
	// Four addresses newer than every unread group end the search for that
	// class, however many older addresses remain.
	times = deviceAddressTimes{mac: 100, ip(1): 100, ip(2): 99, ip(3): 98, ip(4): 97}
	if !deviceAddressesSettled(times, []*deviceAddressGroup{group(96, mac, ip(5)), group(95, mac, ip(6))}) {
		t.Fatal("four newer addresses and a confirmed hardware address are settled")
	}
	// An unread address at the same instant as the fourth is settled only if
	// it would sort after it.
	if deviceAddressesSettled(times, []*deviceAddressGroup{group(97, mac, ip(0))}) {
		t.Fatal("an address that could sort ahead of the fourth was ignored")
	}
	if !deviceAddressesSettled(times, []*deviceAddressGroup{group(97, mac, ip(5))}) {
		t.Fatal("an address that can only sort after the fourth kept the search open")
	}
	// A listed address that an unread group could show to be newer is not
	// settled while that would reorder the list.
	if deviceAddressesSettled(deviceAddressTimes{mac: 100, ip(1): 100, ip(2): 50}, []*deviceAddressGroup{group(99, mac, ip(2))}) {
		t.Fatal("an address that could be newer was treated as settled")
	}
}

func TestDeviceListAddressesOfOneSampleSettleWithoutReadingEveryGroup(t *testing.T) {
	_, db := detailBatchFixture(t)
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	// One hardware address answering for many IP addresses in a single
	// sample: every group shares one instant.
	const addresses = 24
	for n := addresses; n >= 1; n-- {
		record := addressRecord(n, "device.fixture", time.Minute, "02:00:00:00:00:01", fmt.Sprintf("192.168.50.%d", 100+n))
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(2 * time.Minute)
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	snapshot, err := NewMixedIdentitySnapshot(tx, now)
	if err != nil {
		t.Fatal(err)
	}
	q, err := normalizeDeviceEvidenceQuery(DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now}, now)
	if err != nil {
		t.Fatal(err)
	}
	read := newDeviceListRead()
	page, err := snapshot.listCorrectedDeviceEvidence(context.Background(), q, read)
	if err != nil {
		t.Fatal(err)
	}
	if err := snapshot.addListedDeviceAddresses(context.Background(), q, page.Devices, read); err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.fixture"), []string{
		"ipv4 192.168.50.101", "ipv4 192.168.50.102", "ipv4 192.168.50.103", "ipv4 192.168.50.104", "mac 02:00:00:00:00:01",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if used := deviceAddressBatchBudget - read.budget; used > MaxDeviceListAddresses {
		t.Fatalf("read %d extra batches to list %d addresses of one sample", used, MaxDeviceListAddresses)
	}
}

func TestDeviceListAddressesMatchLegacyAcrossGroupsExpiryAndReadTime(t *testing.T) {
	legacy, _ := batchSQLFixture(t)
	mixed, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	for _, s := range []*Store{legacy, mixed} {
		for _, id := range []string{"device.a", "device.b", "device.c"} {
			if err := s.CreateDevice(ctx, domain.Device{ID: id, CreatedAt: base}); err != nil {
				t.Fatal(err)
			}
		}
	}
	const macA, macA2, macB, macC = "02:00:00:00:00:0a", "02:00:00:00:00:1a", "02:00:00:00:00:0b", "02:00:00:00:00:0c"
	var records []EvidenceBatchRecord
	n := 0
	add := func(device string, offset time.Duration, hardware, address string) *EvidenceBatchRecord {
		n++
		records = append(records, addressRecord(n, device, offset, hardware, address))
		return &records[len(records)-1]
	}
	// device.a: six IPv4 addresses over time, one seen twice, an IPv6 address
	// in the same sample as the newest, and an earlier second hardware address.
	for i := 1; i <= 6; i++ {
		add("device.a", time.Duration(i)*time.Minute, macA, fmt.Sprintf("192.168.50.%d", i))
	}
	add("device.a", 6*time.Minute, macA, "fe80::a")
	add("device.a", 30*time.Second, macA2, "192.168.50.1")
	add("device.a", 90*time.Second, macA, "192.168.50.1")
	// device.b: its newest address has expired; an older one is retained.
	add("device.b", time.Minute, macB, "192.168.50.20")
	expired := add("device.b", 2*time.Minute, macB, "192.168.50.21")
	expired.Claims[1].ExpiresAt = base.Add(3 * time.Minute)
	// device.c: one address observed after some of the read times below.
	add("device.c", time.Minute, macC, "192.168.50.30")
	add("device.c", 8*time.Minute, macC, "192.168.50.31")
	for i, record := range records {
		storeLegacyDetailRecord(t, legacy, record)
		if i%3 == 0 {
			storeLegacyDetailRecord(t, mixed, record)
		} else if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	for _, elapsed := range []time.Duration{10 * time.Minute, 4 * time.Hour} {
		for _, asOf := range []time.Duration{45 * time.Second, 3 * time.Minute, 6 * time.Minute, 10 * time.Minute} {
			for _, limit := range []int{1, 2, 200} {
				t.Run(fmt.Sprintf("now=%s/asof=%s/limit=%d", elapsed, asOf, limit), func(t *testing.T) {
					now := base.Add(elapsed)
					legacy.now = func() time.Time { return now }
					q := DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: base.Add(asOf), Limit: limit}
					want, werr := legacy.ListDeviceEvidence(ctx, q)
					got, gerr := readMixedDevices(t, db, now, q)
					if werr != nil || gerr != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("mixed=%+v (%v) legacy=%+v (%v)", got, gerr, want, werr)
					}
				})
			}
		}
	}
	now := base.Add(10 * time.Minute)
	page, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.a"), []string{
		"ipv4 192.168.50.6", "ipv6 fe80::a", "mac " + macA, "ipv4 192.168.50.5", "ipv4 192.168.50.4", "mac " + macA2,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.a got %v want %v", got, want)
	}
	if got, want := deviceAddresses(t, page, "device.b"), []string{"mac " + macB, "ipv4 192.168.50.20"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("an expired claim's address was listed or a retained one lost: got %v want %v", got, want)
	}
	if got, want := deviceAddresses(t, page, "device.c"), []string{"ipv4 192.168.50.31", "mac " + macC, "ipv4 192.168.50.30"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.c got %v want %v", got, want)
	}
	// Before the newer observation, only the earlier address is evidence.
	earlier, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: base.Add(3 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, earlier, "device.c"), []string{"ipv4 192.168.50.30", "mac " + macC}; !reflect.DeepEqual(got, want) {
		t.Fatalf("an address observed after the read time was listed: got %v want %v", got, want)
	}
	// Every listed address is one the device's evidence detail also shows.
	for _, device := range page.Devices {
		detail, err := readMixedDetail(t, db, now, DeviceEvidenceDetailQuery{ScopeID: "scope.fixture", DeviceID: device.Device.ID, AsOf: now})
		if err != nil || detail.Truncated {
			t.Fatal(detail, err)
		}
		shown := map[string]time.Time{}
		for _, item := range detail.Evidence {
			key := string(item.Kind) + " " + item.Value
			if item.ObservedAt.After(shown[key]) {
				shown[key] = item.ObservedAt
			}
		}
		for _, address := range device.Addresses {
			if at, ok := shown[string(address.Kind)+" "+address.Value]; !ok || !at.Equal(address.ObservedAt) {
				t.Fatalf("%s lists %+v, which its detail does not show at that time (%v)", device.Device.ID, address, at)
			}
		}
		if device.Addresses[0].ObservedAt != device.LastSeen {
			t.Fatalf("%s: newest address %v is not the last-seen evidence %v", device.Device.ID, device.Addresses[0].ObservedAt, device.LastSeen)
		}
	}
	// Once every claim has expired the device and its addresses are gone.
	gone, err := readMixedDevices(t, db, base.Add(31*24*time.Hour), DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil || len(gone.Devices) != 0 {
		t.Fatal("expired evidence was listed", gone, err)
	}
}

func TestDeviceListAddressesFollowMergesAndSplits(t *testing.T) {
	s, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	for _, id := range []string{"device.keep", "device.dup", "device.mixed"} {
		if err := s.CreateDevice(ctx, domain.Device{ID: id, CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	const macKeep, macDup, macMixed, macOther = "02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:03", "02:00:00:00:00:04"
	keep := addressRecord(1, "device.keep", 0, macKeep, "192.168.50.10")
	dupLegacy := addressRecord(2, "device.dup", time.Minute, macDup, "192.168.50.20")
	dupBatch := addressRecord(3, "device.dup", 2*time.Minute, macDup, "fe80::20")
	own := addressRecord(4, "device.mixed", time.Minute, macMixed, "192.168.50.30")
	foreign := addressRecord(5, "device.mixed", 3*time.Minute, macOther, "192.168.50.40")
	storeLegacyDetailRecord(t, s, dupLegacy)
	for _, record := range []EvidenceBatchRecord{keep, dupBatch, own, foreign} {
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(5 * time.Minute)
	s.now = func() time.Time { return now }
	query := DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now}

	if changed, err := s.MergeDevices(ctx, "scope.fixture", "device.dup", "device.keep"); err != nil || !changed {
		t.Fatal("merge", changed, err)
	}
	page, err := readMixedDevices(t, db, now, query)
	if err != nil || len(page.Devices) != 2 {
		t.Fatal("merged list", page, err)
	}
	if got, want := deviceAddresses(t, page, "device.keep"), []string{
		"ipv6 fe80::20", "mac " + macDup, "ipv4 192.168.50.20", "ipv4 192.168.50.10", "mac " + macKeep,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a merge target must list its sources' addresses: got %v want %v", got, want)
	}
	// The merged row is the same wherever the page boundary falls.
	first, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now, Limit: 1})
	if err != nil || len(first.Devices) != 1 || !reflect.DeepEqual(first.Devices[0], page.Devices[0]) {
		t.Fatal("paged merged list", first, err)
	}
	if changed, err := s.UnmergeDevices(ctx, "scope.fixture", "device.dup"); err != nil || !changed {
		t.Fatal("unmerge", changed, err)
	}
	page, err = readMixedDevices(t, db, now, query)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.keep"), []string{"ipv4 192.168.50.10", "mac " + macKeep}; !reflect.DeepEqual(got, want) {
		t.Fatalf("undoing a merge must restore the target's own addresses: got %v want %v", got, want)
	}
	if got, want := deviceAddresses(t, page, "device.dup"), []string{"ipv6 fe80::20", "mac " + macDup, "ipv4 192.168.50.20"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.dup got %v want %v", got, want)
	}

	target, changed, err := s.SplitDeviceObservation(ctx, "scope.fixture", "device.mixed", foreign.Observation.ID, "")
	if err != nil || !changed || target == "" {
		t.Fatal("split", target, changed, err)
	}
	page, err = readMixedDevices(t, db, now, query)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.mixed"), []string{"ipv4 192.168.50.30", "mac " + macMixed}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a split source must stop listing the moved observation's addresses: got %v want %v", got, want)
	}
	if got, want := deviceAddresses(t, page, target), []string{"ipv4 192.168.50.40", "mac " + macOther}; !reflect.DeepEqual(got, want) {
		t.Fatalf("a split target must list the moved observation's addresses: got %v want %v", got, want)
	}
	if changed, err := s.UndoDeviceSplitObservation(ctx, "scope.fixture", foreign.Observation.ID); err != nil || !changed {
		t.Fatal("undo split", changed, err)
	}
	page, err = readMixedDevices(t, db, now, query)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.mixed"), []string{
		"ipv4 192.168.50.40", "mac " + macOther, "ipv4 192.168.50.30", "mac " + macMixed,
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("undoing a split must restore the source's addresses: got %v want %v", got, want)
	}
}

func TestDeviceListAddressesRejectCorruptOlderGroupAndOmitRetiredDevices(t *testing.T) {
	s, db := detailBatchFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	older := addressRecord(1, "device.fixture", 0, "02:00:00:00:00:01", "192.168.50.10")
	newer := addressRecord(2, "device.fixture", time.Minute, "02:00:00:00:00:01", "192.168.50.11")
	for _, record := range []EvidenceBatchRecord{older, newer} {
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(2 * time.Minute)
	query := DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now}
	page, err := readMixedDevices(t, db, now, query)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.fixture"), []string{"ipv4 192.168.50.11", "mac 02:00:00:00:00:01", "ipv4 192.168.50.10"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	// A route is only where to look. An older group whose batch no longer
	// verifies yields no address and no partial page.
	if _, err := db.ExecContext(ctx, `UPDATE evidence_batches SET last_claim_ns=last_claim_ns-1 WHERE id=(SELECT MIN(id) FROM evidence_batches)`); err != nil {
		t.Fatal(err)
	}
	if got, err := readMixedDevices(t, db, now, query); !errors.Is(err, ErrEvidenceBatchData) || !reflect.DeepEqual(got, DeviceEvidencePage{}) {
		t.Fatal("an unverified batch supplied a list address", got, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE evidence_batches SET last_claim_ns=last_claim_ns+1 WHERE id=(SELECT MIN(id) FROM evidence_batches)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE devices SET retired_at_ns=?`, now.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if got, err := readMixedDevices(t, db, now, query); err != nil || len(got.Devices) != 0 {
		t.Fatal("a retired device was listed", got, err)
	}
}

func TestDeviceListAddressBudgetKeepsEveryRowAndItsNewestAddress(t *testing.T) {
	s, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	// Each device has three address groups, so confirming all of them needs
	// two batches beyond the one its row already decodes.
	const devices = deviceAddressBatchBudget/2 + 8
	n := 0
	for d := 0; d < devices; d++ {
		id := fmt.Sprintf("device.%04d", d)
		if err := s.CreateDevice(ctx, domain.Device{ID: id, CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
		hardware := fmt.Sprintf("02:00:00:00:%02x:%02x", d>>8, d&255)
		for g := 0; g < 3; g++ {
			n++
			record := addressRecord(n, id, time.Duration(g)*time.Minute, hardware, fmt.Sprintf("10.%d.%d.%d", g, d>>8, d&255))
			if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
				t.Fatal(ok, err)
			}
		}
	}
	now := base.Add(5 * time.Minute)
	page, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now, Limit: 200})
	if err != nil || len(page.Devices) != devices {
		t.Fatal("the address budget failed or shortened the list", len(page.Devices), err)
	}
	full, partial := 0, 0
	for d, device := range page.Devices {
		newest := fmt.Sprintf("10.2.%d.%d", d>>8, d&255)
		if len(device.Addresses) < 2 || device.Addresses[0].Value != newest || !device.Addresses[0].ObservedAt.Equal(device.LastSeen) {
			t.Fatalf("%s lost its newest address: %+v", device.Device.ID, device.Addresses)
		}
		switch len(device.Addresses) {
		case 4:
			full++
		default:
			partial++
		}
	}
	if full != deviceAddressBatchBudget/2 || partial != 8 {
		t.Fatalf("budget covered %d rows and left %d partial", full, partial)
	}
}

func TestLegacyStoreDeviceListCarriesAddresses(t *testing.T) {
	s, _ := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	if err := s.CreateDevice(ctx, domain.Device{ID: "device.fixture", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		storeLegacyDetailRecord(t, s, addressRecord(i, "device.fixture", time.Duration(i)*time.Minute, "02:00:00:00:00:01", fmt.Sprintf("192.168.50.%d", i)))
	}
	now := base.Add(10 * time.Minute)
	s.now = func() time.Time { return now }
	page, err := s.ListDeviceEvidence(ctx, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := deviceAddresses(t, page, "device.fixture"), []string{
		"ipv4 192.168.50.6", "mac 02:00:00:00:00:01", "ipv4 192.168.50.5", "ipv4 192.168.50.4", "ipv4 192.168.50.3",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestZonedAddressNeverTakesAListedAddressPlace(t *testing.T) {
	legacy, _ := batchSQLFixture(t)
	mixed, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	for _, s := range []*Store{legacy, mixed} {
		if err := s.CreateDevice(ctx, domain.Device{ID: "device.fixture", CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	const hardware = "02:00:00:00:00:01"
	var records []EvidenceBatchRecord
	for i := 1; i <= 4; i++ {
		records = append(records, addressRecord(i, "device.fixture", time.Duration(i)*time.Minute, hardware, fmt.Sprintf("192.168.50.%d", i)))
	}
	// Newer than all four, but a zone names an interface of the observing
	// host: the value stays in the evidence detail and off the row.
	records = append(records, addressRecord(5, "device.fixture", 5*time.Minute, hardware, "fe80::1%en0"))
	for _, record := range records {
		storeLegacyDetailRecord(t, legacy, record)
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(10 * time.Minute)
	legacy.now = func() time.Time { return now }
	q := DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now}
	want, werr := legacy.ListDeviceEvidence(ctx, q)
	got, gerr := readMixedDevices(t, db, now, q)
	if werr != nil || gerr != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("mixed=%+v (%v) legacy=%+v (%v)", got, gerr, want, werr)
	}
	if addresses, expected := deviceAddresses(t, got, "device.fixture"), []string{
		"mac " + hardware, "ipv4 192.168.50.4", "ipv4 192.168.50.3", "ipv4 192.168.50.2", "ipv4 192.168.50.1",
	}; !reflect.DeepEqual(addresses, expected) {
		t.Fatalf("got %v want %v", addresses, expected)
	}
}

func TestDeviceListAddressesReadOnlyTheListedDevicesEvidence(t *testing.T) {
	s, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	seedScopeAndSensor(t, s, "scope.other", "sensor.other", base)
	for _, id := range []string{"device.a", "device.m", "device.n", "device.z"} {
		if err := s.CreateDevice(ctx, domain.Device{ID: id, CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	// Between the two listed devices: one whose deletion was accepted and one
	// that belongs to another network. Each holds a batch that no longer
	// verifies, so a read that looked at it would fail.
	elsewhere := addressRecord(3, "device.n", 0, "02:00:00:00:00:03", "192.168.50.3")
	elsewhere.Observation.ScopeID, elsewhere.Observation.SensorID = "scope.other", "sensor.other"
	for j := range elsewhere.Claims {
		elsewhere.Claims[j].Claim.ScopeID, elsewhere.Claims[j].Claim.SourceSensorID = "scope.other", "sensor.other"
	}
	for _, record := range []EvidenceBatchRecord{
		addressRecord(1, "device.a", 0, "02:00:00:00:00:01", "192.168.50.1"),
		addressRecord(2, "device.m", 0, "02:00:00:00:00:02", "192.168.50.2"),
		elsewhere,
		addressRecord(4, "device.z", 0, "02:00:00:00:00:04", "192.168.50.4"),
	} {
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(time.Minute)
	if _, err := db.ExecContext(ctx, `UPDATE devices SET retired_at_ns=? WHERE id='device.m'`, now.UnixNano()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE evidence_batches SET last_claim_ns=last_claim_ns+1 WHERE identity_group IN (SELECT group_id FROM evidence_batch_identity_routes WHERE device_id IN ('device.m','device.n'))`); err != nil {
		t.Fatal(err)
	}
	page, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil || len(page.Devices) != 2 {
		t.Fatal("the address read looked at evidence of a device that is not listed", page, err)
	}
	if got, want := deviceAddresses(t, page, "device.a"), []string{"ipv4 192.168.50.1", "mac 02:00:00:00:00:01"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.a got %v want %v", got, want)
	}
	if got, want := deviceAddresses(t, page, "device.z"), []string{"ipv4 192.168.50.4", "mac 02:00:00:00:00:04"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.z got %v want %v", got, want)
	}
	// The route read is asked for exact devices: it returns nothing for a
	// device between them, and nothing for a retired device even when asked.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	query := DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now}
	for ids, want := range map[string]int{`["device.a","device.z"]`: 2, `["device.a","device.m","device.n","device.z"]`: 2, `["device.m"]`: 0, `[]`: 0} {
		groups, _, complete, err := loadBatchDeviceAddressGroups(ctx, tx, now, query, ids)
		if err != nil || !complete || len(groups) != want || groups["device.m"] != nil || groups["device.n"] != nil {
			t.Fatalf("route read for %s: %v complete=%v err=%v", ids, groups, complete, err)
		}
	}
}

func TestSplitDeviceAddressReadNeverChangesOrFailsItsRow(t *testing.T) {
	s, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	// Created after its oldest retained evidence was observed.
	if err := s.CreateDevice(ctx, domain.Device{ID: "device.source", CreatedAt: base.Add(3 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	const hardware = "02:00:00:00:00:01"
	moved := addressRecord(1, "device.source", time.Minute, "02:00:00:00:00:02", "192.168.50.40")
	for _, record := range []EvidenceBatchRecord{
		moved,
		addressRecord(2, "device.source", 4*time.Minute, hardware, "192.168.50.50"),
		addressRecord(3, "device.source", 5*time.Minute, hardware, "192.168.50.51"),
	} {
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(6 * time.Minute)
	s.now = func() time.Time { return now }
	target, changed, err := s.SplitDeviceObservation(ctx, "scope.fixture", "device.source", moved.Observation.ID, "")
	if err != nil || !changed || target == "" {
		t.Fatal("split", target, changed, err)
	}
	// Evidence between the moved observation and the newest, in more batches
	// of one instant than a detail read may decode: the row can be formed from
	// the newest evidence, but a full detail page cannot.
	const tied = splitProjectionBatchBudget + 8
	for i := 0; i < tied; i++ {
		if ok, err := batchSQLAppend(t, db, addressRecord(10+i, "device.source", 2*time.Minute, hardware, fmt.Sprintf("10.9.%d.%d", i>>8, i&255))); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	if _, err := readMixedDetail(t, db, now, DeviceEvidenceDetailQuery{ScopeID: "scope.fixture", DeviceID: "device.source", AsOf: now}); !errors.Is(err, ErrEvidenceBatchQueryLimit) {
		t.Fatal("the fixture no longer exhausts a full detail read", err)
	}
	row, err := readMixedDetail(t, db, now, DeviceEvidenceDetailQuery{ScopeID: "scope.fixture", DeviceID: "device.source", AsOf: now, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	page, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now})
	if err != nil || len(page.Devices) != 2 {
		t.Fatal("reading a split device's addresses failed or shortened the list", page, err)
	}
	for _, device := range page.Devices {
		if device.Device.ID != "device.source" {
			continue
		}
		if !device.FirstSeen.Equal(row.Summary.FirstSeen) || !device.LastSeen.Equal(row.Summary.LastSeen) || !device.LastSeen.Equal(base.Add(5*time.Minute)) {
			t.Fatalf("the address read changed the row: %+v, formed from %+v", device, row.Summary)
		}
	}
	// The row keeps the addresses of the newest evidence it was formed from.
	if got := deviceAddresses(t, page, "device.source"); len(got) != 1 || (got[0] != "ipv4 192.168.50.51" && got[0] != "mac "+hardware) {
		t.Fatalf("device.source got %v", got)
	}
	if got, want := deviceAddresses(t, page, target), []string{"ipv4 192.168.50.40", "mac 02:00:00:00:00:02"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("split target got %v want %v", got, want)
	}
}

func TestDeviceListAddressesNeverReadADeviceThatIsNotReturned(t *testing.T) {
	s, db := batchSQLFixture(t)
	ctx := context.Background()
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	for _, id := range []string{"device.a", "device.b", "device.y", "device.z"} {
		if err := s.CreateDevice(ctx, domain.Device{ID: id, CreatedAt: base}); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range []EvidenceBatchRecord{
		addressRecord(1, "device.a", time.Minute, "02:00:00:00:00:01", "192.168.50.1"),
		addressRecord(2, "device.b", 0, "02:00:00:00:00:02", "192.168.50.2"),
		addressRecord(3, "device.b", time.Minute, "02:00:00:00:00:02", "192.168.50.3"),
		addressRecord(4, "device.y", time.Minute, "02:00:00:00:00:04", "192.168.50.4"),
		addressRecord(5, "device.z", time.Minute, "02:00:00:00:00:05", "192.168.50.5"),
	} {
		if ok, err := batchSQLAppend(t, db, record); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	now := base.Add(2 * time.Minute)
	s.now = func() time.Time { return now }
	// A merge elsewhere makes the list scan more rows than it returns.
	if changed, err := s.MergeDevices(ctx, "scope.fixture", "device.y", "device.z"); err != nil || !changed {
		t.Fatal("merge", changed, err)
	}
	// device.b's older address group no longer verifies. Its row is formed
	// from its newest batch, so only an address read would notice.
	if _, err := db.ExecContext(ctx, `UPDATE evidence_batches SET last_claim_ns=last_claim_ns-1 WHERE id=(SELECT MIN(b.id) FROM evidence_batches b JOIN evidence_batch_identity_routes r ON r.group_id=b.identity_group WHERE r.device_id='device.b')`); err != nil {
		t.Fatal(err)
	}
	first, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now, Limit: 1})
	if err != nil || len(first.Devices) != 1 || first.Devices[0].Device.ID != "device.a" || first.NextID != "device.a" {
		t.Fatal("a device that is not on the page failed or changed the page", first, err)
	}
	if got, want := deviceAddresses(t, first, "device.a"), []string{"ipv4 192.168.50.1", "mac 02:00:00:00:00:01"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.a got %v want %v", got, want)
	}
	// The page that returns device.b reads its addresses and fails closed,
	// as that device's evidence detail does.
	if got, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now, AfterID: "device.a", Limit: 1}); !errors.Is(err, ErrEvidenceBatchData) || !reflect.DeepEqual(got, DeviceEvidencePage{}) {
		t.Fatal("an unverified batch supplied a list address", got, err)
	}
	if _, err := readMixedDetail(t, db, now, DeviceEvidenceDetailQuery{ScopeID: "scope.fixture", DeviceID: "device.b", AsOf: now}); !errors.Is(err, ErrEvidenceBatchData) {
		t.Fatal("the detail read accepted the unverified batch", err)
	}
	// The merge target past it lists its own and its source's addresses.
	last, err := readMixedDevices(t, db, now, DeviceEvidenceQuery{ScopeID: "scope.fixture", AsOf: now, AfterID: "device.b", Limit: 1})
	if err != nil || len(last.Devices) != 1 {
		t.Fatal(last, err)
	}
	if got, want := deviceAddresses(t, last, "device.z"), []string{"ipv4 192.168.50.4", "ipv4 192.168.50.5", "mac 02:00:00:00:00:04", "mac 02:00:00:00:00:05"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("device.z got %v want %v", got, want)
	}
}
