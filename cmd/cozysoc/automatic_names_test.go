package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverudp"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

type fakeNames struct {
	mu        sync.Mutex
	source    netip.Addr
	sourceErr error
	scope     string
	devices   []routerNameDevice
	times     map[storage.RouterNamePair]time.Time
	answers   map[netip.Addr]resolverudp.NameAnswer
	lookupErr error
	recordErr error
	asked     []resolverudp.NameLookup
	recorded  []storage.RouterNameLookup
	now       time.Time
	deleted   map[string]bool
	// sendRefused makes a failing lookup one whose send the kernel refused.
	sendRefused bool
	// namesOff is the device-names setting turned off.
	namesOff bool
}

func (f *fakeNames) deps() *routerNameDeps {
	return &routerNameDeps{
		Source: func(context.Context, nq.GatewayPlanBinding, netip.Addr) (netip.Addr, error) {
			return f.source, f.sourceErr
		},
		Devices: func(context.Context) (string, []routerNameDevice, error) {
			return f.scope, f.devices, nil
		},
		Times: func(context.Context, string) (map[storage.RouterNamePair]time.Time, error) { return f.times, nil },
		Record: func(_ context.Context, l storage.RouterNameLookup) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.recordErr != nil {
				return f.recordErr
			}
			f.recorded = append(f.recorded, l)
			return nil
		},
		Usable:  func(_ context.Context, _ string, id string) (bool, error) { return !f.deleted[id], nil },
		Enabled: func(context.Context) (bool, error) { return !f.namesOff, nil },
		Lookup: func(ctx context.Context, l resolverudp.NameLookup) (resolverudp.NameAnswer, error) {
			f.mu.Lock()
			f.asked = append(f.asked, l)
			f.mu.Unlock()
			if _, ok := ctx.Deadline(); !ok {
				return resolverudp.NameAnswer{}, errors.New("no deadline")
			}
			if err := l.Guard(ctx); err != nil {
				return resolverudp.NameAnswer{}, err
			}
			if f.lookupErr != nil {
				return resolverudp.NameAnswer{Sent: true, Accepted: !f.sendRefused}, f.lookupErr
			}
			if a, ok := f.answers[l.Address]; ok {
				return a, nil
			}
			return resolverudp.NameAnswer{Sent: true, Outcome: resolverwire.PTRNoAnswer}, nil
		},
		Now: func() time.Time { return f.now },
	}
}

func namesFixture(t *testing.T) (*automaticFixture, *fakeNames) {
	t.Helper()
	f := newAutomaticFixture(t)
	fresh := time.Date(2026, 12, 9, 11, 59, 0, 0, time.UTC)
	n := &fakeNames{source: netip.MustParseAddr("192.168.1.218"), scope: "scope.home", now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		devices: []routerNameDevice{
			{ID: "device.tv", Addresses: []routerNameAddress{{"192.168.1.161", fresh}, {"fe80::1", fresh}}},
			{ID: "device.phone", Addresses: []routerNameAddress{{"fe80::2", fresh}, {"192.168.1.207", fresh}}},
			{ID: "device.self", Addresses: []routerNameAddress{{"192.168.1.218", fresh}}},
			{ID: "device.away", Addresses: []routerNameAddress{{"192.168.1.99", fresh.Add(-time.Hour)}}},
		},
		answers: map[netip.Addr]resolverudp.NameAnswer{
			netip.MustParseAddr("192.168.1.161"): {Sent: true, Outcome: resolverwire.PTRName, Label: "Living-Room"},
			netip.MustParseAddr("192.168.1.207"): {Sent: true, Outcome: resolverwire.PTRNoName},
		}}
	f.checks.deps.Names = n.deps()
	return f, n
}

func (f *automaticFixture) approveNames(t *testing.T, resolver string, replace bool) storage.AutomaticAuthorization {
	t.Helper()
	r, err := f.checks.Review(context.Background(), resolver, true, replace)
	if err != nil {
		t.Fatal(err)
	}
	if !r.RouterNames || r.Replaces != replace {
		t.Fatalf("review = %+v", r)
	}
	if _, err := f.checks.Confirm(context.Background(), r.Token); err != nil {
		t.Fatal(err)
	}
	a, ok, _ := f.store.ActiveAutomaticAuthorization(context.Background())
	if !ok || !a.RouterNames {
		t.Fatalf("active = %+v %v", a, ok)
	}
	return a
}

func TestAutomaticCycleAsksTheRouterForNamesAfterTheGatewayCheck(t *testing.T) {
	f, n := namesFixture(t)
	f.approveNames(t, "", false)
	f.runDue()
	if len(f.store.cycles) != 1 {
		t.Fatalf("cycles %d", len(f.store.cycles))
	}
	var summary map[string]string
	if err := json.Unmarshal(f.store.cycles[0].Summary, &summary); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"gateway": "ran", "resolver": "not-included", "names": "ran", "names_asked": "2", "names_named": "1", "names_no_name": "1", "names_no_answer": "0"}
	if !reflect.DeepEqual(summary, want) {
		t.Fatalf("summary = %v", summary)
	}
	if len(n.asked) != 2 || n.asked[0].Address != netip.MustParseAddr("192.168.1.161") || n.asked[1].Address != netip.MustParseAddr("192.168.1.207") {
		t.Fatalf("asked %+v", n.asked)
	}
	for _, l := range n.asked {
		if l.Router != autoRouter || l.Source != n.source || l.Interface != 11 || l.Guard == nil {
			t.Fatalf("lookup %+v", l)
		}
	}
	if len(n.recorded) != 2 || n.recorded[0] != (storage.RouterNameLookup{ScopeID: "scope.home", DeviceID: "device.tv", Address: netip.MustParseAddr("192.168.1.161"), Outcome: storage.RouterNameFound, Name: "Living-Room"}) ||
		n.recorded[1].Outcome != storage.RouterNameNone || n.recorded[1].Name != "" {
		t.Fatalf("recorded %+v", n.recorded)
	}
	if s := f.checks.Status(context.Background()); !s.RouterNames || s.LastCycle["names"] != layerRan {
		t.Fatalf("status = %+v", s)
	}
	if out := projectAutomaticStatus(f.checks.Status(context.Background())); !out.RouterNames {
		t.Fatalf("projected = %+v", out)
	}
}

func TestAutomaticNamesWaitForTheGatewayAndStopAtTheFirstFault(t *testing.T) {
	f, n := namesFixture(t)
	f.approveNames(t, "", false)
	f.gwOff = true
	f.runDue()
	if got := string(f.store.cycles[0].Summary); got != `{"gateway":"disabled","names":"skipped","resolver":"not-included"}` || len(n.asked) != 0 {
		t.Fatalf("summary %s, asked %d", got, len(n.asked))
	}
	f.gwOff = false
	n.lookupErr = resolverudp.ErrBinding
	f.runDue()
	var summary map[string]string
	_ = json.Unmarshal(f.store.cycles[1].Summary, &summary)
	// The question that left is recorded as unanswered, so it is not asked
	// again within the day.
	if summary["names"] != layerSkipped || summary["names_asked"] != "1" || summary["names_no_answer"] != "1" || len(n.asked) != 1 ||
		len(n.recorded) != 1 || n.recorded[0].Outcome != storage.RouterNameNoAnswer {
		t.Fatalf("summary %v, asked %d, recorded %d", summary, len(n.asked), len(n.recorded))
	}
	// A send the kernel refused is not recorded: the device is asked again.
	n.sendRefused, n.recorded = true, nil
	n.times = map[storage.RouterNamePair]time.Time{}
	f.runDue()
	if len(n.recorded) != 0 {
		t.Fatalf("a refused send was recorded: %+v", n.recorded)
	}
	n.lookupErr, n.sendRefused = nil, false
	n.sourceErr = errors.New("route changed")
	f.runDue()
	if got := string(f.store.cycles[3].Summary); got != `{"gateway":"ran","names":"skipped","resolver":"not-included"}` {
		t.Fatalf("summary without a source = %s", got)
	}
}

func TestAutomaticNamesGuardFailsOffTheApprovedNetwork(t *testing.T) {
	f, n := namesFixture(t)
	f.approveNames(t, "", false)
	// After the gateway check, the route to the router moves to a VPN.
	source := f.checks.deps.Names.Source
	f.checks.deps.Names.Source = func(ctx context.Context, b nq.GatewayPlanBinding, r netip.Addr) (netip.Addr, error) {
		f.checks.deps.Routes = fakeRoutes{hop: checkroute.Hop{InterfaceName: "utun10", InterfaceIndex: 30}}
		return source(ctx, b, r)
	}
	f.runDue()
	var summary map[string]string
	_ = json.Unmarshal(f.store.cycles[0].Summary, &summary)
	if summary["gateway"] != layerRan || summary["names"] != layerSkipped || len(n.asked) != 1 || len(n.recorded) != 0 {
		t.Fatalf("summary %v, asked %d, recorded %d", summary, len(n.asked), len(n.recorded))
	}
}

func TestRouterNameCandidates(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	prefixes := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
	source := netip.MustParseAddr("192.168.1.218")
	seen := now.Add(-time.Minute)
	at := func(t time.Time, addresses ...string) []routerNameAddress {
		var out []routerNameAddress
		for _, a := range addresses {
			out = append(out, routerNameAddress{Address: a, SeenAt: t})
		}
		return out
	}
	v := func(id string, addresses ...string) routerNameDevice {
		return routerNameDevice{ID: id, Addresses: at(seen, addresses...)}
	}
	devices := []routerNameDevice{
		v("a", "192.168.1.10"),
		v("b", "192.168.1.11"),
		v("c", "192.168.1.12"),
		v("d", "192.168.2.13"),               // outside the prefixes
		v("e", "192.168.1.255"),              // broadcast
		v("f", "192.168.1.0"),                // network
		v("g", "192.168.1.218"),              // this Mac
		v("h", "fe80::1"),                    // no IPv4
		v("i", "192.168.2.9", "192.168.1.9"), // newest IPv4 is outside: not asked about an older one
		{ID: "j", Addresses: at(seen.Add(-5*time.Minute), "192.168.1.10")}, // same address as a, seen there earlier
		v("k", "192.168.1.14"),
		{ID: "l", Addresses: at(seen.Add(-time.Hour), "192.168.1.15")}, // address not seen recently
		{ID: "m", Addresses: at(seen.Add(-5*time.Minute), "192.168.1.16")},
		// Seen just now, but over IPv6: its IPv4 address is stale.
		{ID: "o", Addresses: append(at(now, "fe80::9"), at(now.Add(-time.Hour), "192.168.1.15")...)},
		v("n", "192.168.1.16"), // seen more recently than m at the same address
		// q was seen at .17 and later at .18; p was seen at .17 before q, so q
		// holds .17 and p is not asked about it.
		{ID: "p", Addresses: at(seen.Add(-2*time.Minute), "192.168.1.17")},
		{ID: "q", Addresses: append(at(seen, "192.168.1.18"), at(seen.Add(-time.Minute), "192.168.1.17")...)},
		// r's address is four minutes old: no longer visible now.
		{ID: "r", Addresses: at(now.Add(-4*time.Minute), "192.168.1.19")},
	}
	pair := func(id, a string) storage.RouterNamePair {
		return storage.RouterNamePair{DeviceID: id, Address: netip.MustParseAddr(a)}
	}
	times := map[storage.RouterNamePair]time.Time{
		pair("a", "192.168.1.10"): now.Add(-time.Hour),      // asked recently: not due
		pair("b", "192.168.1.11"): now.Add(-23 * time.Hour), // not due yet
		pair("c", "192.168.1.12"): now.Add(time.Hour),       // in the future: due, as if never asked
		pair("k", "192.168.1.14"): now.Add(-25 * time.Hour), // due, oldest
	}
	got := routerNameCandidates(devices, times, prefixes, source, now, 8)
	want := []storage.RouterNamePair{pair("c", "192.168.1.12"), pair("k", "192.168.1.14"), pair("n", "192.168.1.16"), pair("q", "192.168.1.18")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	delete(times, pair("a", "192.168.1.10"))
	if got := routerNameCandidates(devices, times, prefixes, source, now, 1); len(got) != 1 || got[0] != pair("a", "192.168.1.10") {
		t.Fatalf("limit 1: %v", got)
	}
	if !hostInPrefixes(netip.MustParseAddr("10.0.0.1"), []netip.Prefix{netip.MustParsePrefix("10.0.0.0/31")}) ||
		hostInPrefixes(netip.MustParseAddr("10.0.0.3"), []netip.Prefix{netip.MustParsePrefix("10.0.0.0/30")}) {
		t.Fatal("prefix host bounds")
	}
}

// The fingerprint of an authorization approved without router names must
// not change, or every installed approval would pause after the update.
func TestFingerprintWithoutRouterNamesIsUnchanged(t *testing.T) {
	g := gatewayFingerprintOf(gatewayPlanFixture())
	got, err := fingerprint(g, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(struct {
		Version  int
		Gateway  gatewayFingerprint
		Resolver *resolverFingerprint
		Interval time.Duration
	}{1, g, nil, storage.AutomaticCheckInterval})
	if got != sha256.Sum256(raw) {
		t.Fatal("the fingerprint of a gateway-only authorization changed")
	}
	with, _ := fingerprint(g, nil, routerNamesFingerprint(true))
	if with == got {
		t.Fatal("router names do not change the fingerprint")
	}
}

func TestReviewReplacesTheActiveAuthorizationAndKeepsItsChecks(t *testing.T) {
	f, n := namesFixture(t)
	first := f.approve(t, "selection.dns")
	if _, err := f.checks.Review(context.Background(), "selection.dns", true, false); !errors.Is(err, errAutomaticActive) {
		t.Fatalf("a review without replace while on: %v", err)
	}
	if _, err := f.checks.Review(context.Background(), "selection.dns", true, true); !errors.Is(err, errAutomaticUnavailable) {
		t.Fatalf("a replacement that names its own DNS check: %v", err)
	}
	second := f.approveNames(t, "", true)
	if second.ID == first.ID || second.ResolverSelectionID != "selection.dns" {
		t.Fatalf("second = %+v", second)
	}
	old, _, _ := f.store.AutomaticAuthorizationByID(context.Background(), first.ID)
	if old.RevokedAt.IsZero() {
		t.Fatal("the replaced authorization is still active")
	}
	f.runDue()
	var summary map[string]string
	_ = json.Unmarshal(f.store.cycles[len(f.store.cycles)-1].Summary, &summary)
	if summary["resolver"] != layerRan || summary["names"] != layerRan || len(n.asked) == 0 {
		t.Fatalf("summary after replacing = %v", summary)
	}
	// A replacing review of an authorization that has since changed fails.
	r, err := f.checks.Review(context.Background(), "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.RevokeAutomaticAuthorization(context.Background(), second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateAutomaticAuthorization(context.Background(), storage.AutomaticAuthorization{ScopeID: "scope.home", Gateway: autoRouter}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.checks.Confirm(context.Background(), r.Token); !errors.Is(err, errAutomaticChanged) {
		t.Fatalf("confirming a replacement of a changed authorization: %v", err)
	}
	if _, err := f.checks.Review(context.Background(), "", true, true); err != nil {
		t.Fatalf("replace review while on: %v", err)
	}
}

func TestReviewWithReplaceNeedsAnActiveAuthorization(t *testing.T) {
	f, _ := namesFixture(t)
	if _, err := f.checks.Review(context.Background(), "", true, true); !errors.Is(err, errAutomaticNotActive) {
		t.Fatalf("replace with nothing on: %v", err)
	}
	f.checks.deps.Names = nil
	if _, err := f.checks.Review(context.Background(), "", true, false); !errors.Is(err, errAutomaticUnavailable) {
		t.Fatalf("names without a names layer: %v", err)
	}
}

func TestAutomaticDisclosureNamesTheRouterQuestions(t *testing.T) {
	lines := automaticDisclosure(api.AutomaticReview{IntervalSeconds: 900, Gateway: "192.168.1.1", InterfaceName: "en0", Prefixes: []string{"192.168.1.0/24"}, RouterNames: true, Replaces: true})
	joined := ""
	for _, l := range lines {
		joined += l + "\n"
	}
	for _, want := range []string{"up to 8 DNS questions to the router 192.168.1.1", "forward a question it cannot answer", "replaces the automatic checks that are on now"} {
		if !contains(joined, want) {
			t.Fatalf("disclosure lacks %q:\n%s", want, joined)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// onCancel is a gateway coordinator that blocks until its run is canceled,
// then calls hook before it returns.
type onCancel struct {
	*fakeGatewayCoordinator
	started chan struct{}
	hook    func()
}

func (o onCancel) RunAutomatic(ctx context.Context, _ gatewayrun.Ticket, _ gatewayrun.Automatic, _ func(context.Context) error) (gatewayrun.Result, error) {
	close(o.started)
	<-ctx.Done()
	o.hook()
	return gatewayrun.Result{Outcome: "canceled"}, ctx.Err()
}

func TestTurningOffWhileAReplacementWaitsWins(t *testing.T) {
	ctx := context.Background()
	f, _ := namesFixture(t)
	f.approve(t, "")
	started := make(chan struct{})
	revoked := make(chan error, 1)
	f.checks.deps.Gateway = func() (gatewayCoordinator, error) {
		return onCancel{fakeGatewayCoordinator: f.gateway, started: started, hook: func() {
			go func() { revoked <- f.checks.Revoke(context.Background()) }()
			time.Sleep(50 * time.Millisecond) // lets the turn-off stop admission first
		}}, nil
	}
	f.checks.tick(ctx)
	*f.elapsed += storage.AutomaticCheckInterval + time.Minute
	r, err := f.checks.Review(ctx, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	cycleDone := make(chan struct{})
	go func() { f.checks.tick(ctx); close(cycleDone) }()
	<-started
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticChanged) {
		t.Fatalf("a replacement overtook a turn-off: %v", err)
	}
	<-cycleDone
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	if a, ok, _ := f.store.ActiveAutomaticAuthorization(ctx); ok {
		t.Fatalf("an authorization is active after turning off: %+v", a)
	}
}

func TestAutomaticNamesSkipDeletedDevicesAndReportACutShortLayer(t *testing.T) {
	f, n := namesFixture(t)
	f.approveNames(t, "", false)
	n.deleted = map[string]bool{"device.tv": true}
	f.runDue()
	if len(n.asked) != 1 || n.asked[0].Address != netip.MustParseAddr("192.168.1.207") {
		t.Fatalf("asked %+v", n.asked)
	}
	// No time left for a question: the layer did not finish, whatever was due.
	n.asked, n.recorded, n.deleted = nil, nil, nil
	n.times = map[storage.RouterNamePair]time.Time{}
	f.checks.deps.Names.Source = func(context.Context, nq.GatewayPlanBinding, netip.Addr) (netip.Addr, error) {
		*f.elapsed += automaticCycleDeadline
		return n.source, nil
	}
	f.runDue()
	var summary map[string]string
	_ = json.Unmarshal(f.store.cycles[len(f.store.cycles)-1].Summary, &summary)
	if summary["names"] != layerSkipped || summary["names_asked"] != "0" || len(n.asked) != 0 {
		t.Fatalf("summary %v, asked %d", summary, len(n.asked))
	}
}

// sleepyAttachment advances the suspend-aware clock while it reads, as a
// sleep during the read would.
type sleepyAttachment struct {
	*fakeAttachment
	elapsed *time.Duration
	by      time.Duration
}

func (s sleepyAttachment) Read(ctx context.Context, i attachment.Interface) (attachment.Evidence, error) {
	*s.elapsed += s.by
	return s.fakeAttachment.Read(ctx, i)
}

func TestGuardRechecksTheDeadlineAfterItsReads(t *testing.T) {
	f := newAutomaticFixture(t)
	a := f.approve(t, "")
	iface, _ := interfaceOf(gatewayPlanFixture().Binding)
	deadline := *f.elapsed + time.Second
	f.checks.deps.Attachment = sleepyAttachment{fakeAttachment: f.attach, elapsed: f.elapsed, by: 2 * time.Second}
	if err := f.checks.guard(a, iface, autoRouter, true, deadline)(context.Background()); err == nil {
		t.Fatal("the guard passed after a sleep carried it past the deadline")
	}
}

func TestReplacementNeverRestartsChecksOverAnUnfinishedTurnOff(t *testing.T) {
	ctx := context.Background()
	f, _ := namesFixture(t)
	f.approve(t, "")
	r, err := f.checks.Review(ctx, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	f.store.revokeErr = errors.New("database is locked")
	if err := f.checks.Revoke(ctx); !errors.Is(err, errAutomaticStopped) {
		t.Fatalf("revoke: %v", err)
	}
	f.store.revokeErr = nil
	// The stop also invalidated the review; a fresh one must not succeed either.
	if _, err := f.checks.Confirm(ctx, r.Token); err == nil {
		t.Fatal("a replacement restarted checks over an unfinished turn-off")
	}
	r, err = f.checks.Review(ctx, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticChanged) {
		t.Fatalf("a fresh replacement restarted checks over an unfinished turn-off: %v", err)
	}
	if s := f.checks.Status(ctx); s.State != "stopped" {
		t.Fatalf("status = %+v", s)
	}
}

func TestReplacementKeepsTheCycleSchedule(t *testing.T) {
	ctx := context.Background()
	f, _ := namesFixture(t)
	f.approve(t, "")
	f.runDue()
	cycles := len(f.store.cycles)
	f.checks.mu.Lock()
	due := f.checks.nextDue
	f.checks.mu.Unlock()
	*f.elapsed += time.Minute
	f.approveNames(t, "", true)
	*f.elapsed += 2 * time.Minute
	f.checks.tick(ctx)
	if len(f.store.cycles) != cycles {
		t.Fatal("replacing the approval ran a cycle before the schedule's next one")
	}
	f.checks.mu.Lock()
	kept := f.checks.nextDue
	f.checks.mu.Unlock()
	if kept != due {
		t.Fatalf("next cycle moved from %v to %v", due, kept)
	}
}

func TestReplacementHonorsASavedStopMarker(t *testing.T) {
	ctx := context.Background()
	f, _ := namesFixture(t)
	a := f.approve(t, "")
	if err := f.checks.writeMarker(a.ID); err != nil {
		t.Fatal(err)
	}
	// As after a restart: nothing in memory says checks are stopped.
	r, err := f.checks.Review(ctx, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticChanged) {
		t.Fatalf("a replacement bypassed a saved stop: %v", err)
	}
}

func TestReplacementSpacingSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	f, _ := namesFixture(t)
	f.approve(t, "")
	f.runDue()
	cycles := len(f.store.cycles)
	f.approveNames(t, "", true)
	// A restart in the same boot: a new scheduler on the same storage.
	restarted := newAutomaticChecks(f.checks.deps)
	f.checks = restarted
	*f.elapsed += 2 * time.Minute
	restarted.tick(ctx)
	*f.elapsed += 2 * time.Minute
	restarted.tick(ctx)
	if len(f.store.cycles) != cycles {
		t.Fatal("after a restart, the replacement ran a cycle within the replaced one's interval")
	}
}

func TestTheDeviceNamesSettingPausesAnApprovedLayer(t *testing.T) {
	f, n := namesFixture(t)
	f.approveNames(t, "", false)
	n.namesOff = true
	f.runDue()
	if got := string(f.store.cycles[0].Summary); got != `{"gateway":"ran","names":"disabled","resolver":"not-included"}` || len(n.asked) != 0 {
		t.Fatalf("summary %s, asked %d", got, len(n.asked))
	}
	n.namesOff = false
	f.runDue()
	if len(n.asked) == 0 {
		t.Fatal("turning the setting back on did not resume lookups")
	}
}

func TestTurningNamesOffStopsTheRestOfABatch(t *testing.T) {
	f, n := namesFixture(t)
	f.approveNames(t, "", false)
	lookup := f.checks.deps.Names.Lookup
	f.checks.deps.Names.Lookup = func(ctx context.Context, l resolverudp.NameLookup) (resolverudp.NameAnswer, error) {
		answer, err := lookup(ctx, l)
		n.namesOff = true // turned off while the first question was out
		return answer, err
	}
	f.runDue()
	// The second lookup's guard refuses it before anything is sent.
	var summary map[string]string
	_ = json.Unmarshal(f.store.cycles[0].Summary, &summary)
	if summary["names_asked"] != "1" || len(n.recorded) != 1 || summary["names"] != layerSkipped {
		t.Fatalf("summary %v, recorded %d", summary, len(n.recorded))
	}
}
