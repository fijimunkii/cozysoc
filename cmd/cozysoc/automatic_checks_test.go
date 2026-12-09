package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverplan"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// --- fakes ---

type memoryAutomaticStore struct {
	mu        sync.Mutex
	auths     []storage.AutomaticAuthorization
	cycles    []storage.AutomaticCycle
	revokeErr error
	startErr  error
}

func (m *memoryAutomaticStore) CreateAutomaticAuthorization(_ context.Context, a storage.AutomaticAuthorization) (storage.AutomaticAuthorization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.auths {
		if x.RevokedAt.IsZero() {
			return storage.AutomaticAuthorization{}, storage.ErrAutomaticAuthorization
		}
	}
	a.ID, a.CreatedAt = "automatic-checks.0"+string(rune('a'+len(m.auths))), time.Now()
	m.auths = append(m.auths, a)
	return a, nil
}
func (m *memoryAutomaticStore) RevokeAutomaticAuthorization(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.revokeErr != nil {
		return m.revokeErr
	}
	for i := range m.auths {
		if m.auths[i].ID == id && m.auths[i].RevokedAt.IsZero() {
			m.auths[i].RevokedAt, m.auths[i].RevokedReason = time.Now(), storage.RevokedByUser
			return nil
		}
	}
	return storage.ErrAutomaticAuthorizationInactive
}
func (m *memoryAutomaticStore) ActiveAutomaticAuthorization(context.Context) (storage.AutomaticAuthorization, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.auths {
		if a.RevokedAt.IsZero() {
			return a, true, nil
		}
	}
	return storage.AutomaticAuthorization{}, false, nil
}
func (m *memoryAutomaticStore) AutomaticAuthorizationByID(_ context.Context, id string) (storage.AutomaticAuthorization, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.auths {
		if a.ID == id {
			return a, true, nil
		}
	}
	return storage.AutomaticAuthorization{}, false, nil
}
func (m *memoryAutomaticStore) ReplaceAutomaticAuthorization(_ context.Context, replaced string, a storage.AutomaticAuthorization) (storage.AutomaticAuthorization, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := -1
	for i, x := range m.auths {
		if x.RevokedAt.IsZero() {
			if x.ID != replaced {
				return storage.AutomaticAuthorization{}, storage.ErrAutomaticAuthorizationInactive
			}
			found = i
		}
	}
	if found < 0 {
		return storage.AutomaticAuthorization{}, storage.ErrAutomaticAuthorizationInactive
	}
	m.auths[found].RevokedAt, m.auths[found].RevokedReason = time.Now(), storage.RevokedByUser
	a.ID, a.CreatedAt = "automatic-checks.0"+string(rune('a'+len(m.auths))), time.Now()
	m.auths = append(m.auths, a)
	return a, nil
}
func (m *memoryAutomaticStore) StartAutomaticCycle(_ context.Context, c storage.AutomaticCycle) (storage.AutomaticCycle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.startErr != nil {
		return storage.AutomaticCycle{}, m.startErr
	}
	c.ID = "cycle.0" + string(rune('a'+len(m.cycles)))
	m.cycles = append(m.cycles, c)
	return c, nil
}
func (m *memoryAutomaticStore) FinishAutomaticCycle(_ context.Context, id string, summary json.RawMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.cycles {
		if m.cycles[i].ID == id {
			m.cycles[i].Summary = summary
			return nil
		}
	}
	return storage.ErrAutomaticCycle
}
func (m *memoryAutomaticStore) LatestScopeAutomaticCycle(ctx context.Context, scope string) (storage.AutomaticCycle, bool, error) {
	return m.LatestAutomaticCycle(ctx, scope, "")
}
func (m *memoryAutomaticStore) LatestAutomaticCycle(context.Context, string, string) (storage.AutomaticCycle, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.cycles) == 0 {
		return storage.AutomaticCycle{}, false, nil
	}
	return m.cycles[len(m.cycles)-1], true, nil
}

type fakeAttachment struct {
	mu  sync.Mutex
	e   attachment.Evidence
	err error
}

func (f *fakeAttachment) Read(context.Context, attachment.Interface) (attachment.Evidence, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.e, f.err
}
func (f *fakeAttachment) set(e attachment.Evidence, err error) {
	f.mu.Lock()
	f.e, f.err = e, err
	f.mu.Unlock()
}

type fakeRoutes struct {
	hop checkroute.Hop
	err error
}

func (f fakeRoutes) Route(context.Context, netip.Addr, int) (checkroute.Hop, checkroute.Hop, error) {
	return f.hop, f.hop, f.err
}

type fakeGatewayCoordinator struct {
	mu         sync.Mutex
	plan       nq.GatewayCheckPlan
	prepared   int
	discarded  int
	runs       []gatewayrun.Automatic
	guards     []func(context.Context) error
	block      chan struct{}
	runStarted chan struct{}
}

func (f *fakeGatewayCoordinator) Prepare(context.Context, netip.Addr) (gatewayrun.Review, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepared++
	return gatewayrun.Review{Selection: gatewayrun.Selection{Plan: f.plan}}, nil
}
func (f *fakeGatewayCoordinator) RunAutomatic(ctx context.Context, _ gatewayrun.Ticket, a gatewayrun.Automatic, guard func(context.Context) error) (gatewayrun.Result, error) {
	f.mu.Lock()
	f.runs = append(f.runs, a)
	f.guards = append(f.guards, guard)
	block, started := f.block, f.runStarted
	f.mu.Unlock()
	if started != nil {
		close(started)
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return gatewayrun.Result{Outcome: "canceled"}, ctx.Err()
		}
	}
	if err := guard(ctx); err != nil {
		return gatewayrun.Result{Outcome: "blocked"}, gatewayrun.ErrPreflight
	}
	return gatewayrun.Result{Outcome: "completed"}, nil
}
func (f *fakeGatewayCoordinator) Discard(gatewayrun.Ticket) {
	f.mu.Lock()
	f.discarded++
	f.mu.Unlock()
}

type fakeResolverCoordinator struct {
	mu   sync.Mutex
	plan resolverplan.Plan
	runs []resolverrun.Automatic
}

func (f *fakeResolverCoordinator) Prepare(context.Context, string) (resolverrun.Review, error) {
	return resolverrun.Review{Selection: resolverrun.Selection{Plan: f.plan}}, nil
}
func (f *fakeResolverCoordinator) RunAutomatic(ctx context.Context, _ resolverrun.Ticket, a resolverrun.Automatic, guard func(context.Context) error) (resolverrun.Result, error) {
	f.mu.Lock()
	f.runs = append(f.runs, a)
	f.mu.Unlock()
	if err := guard(ctx); err != nil {
		return resolverrun.Result{Outcome: "blocked"}, resolverrun.ErrPreflight
	}
	return resolverrun.Result{Outcome: "completed"}, nil
}
func (f *fakeResolverCoordinator) Discard(resolverrun.Ticket) {}

// --- fixture ---

var (
	autoRouter = netip.MustParseAddr("192.168.1.1")
	autoMAC    = net.HardwareAddr{0xa4, 0x2b, 0xb0, 1, 2, 3}
)

type automaticFixture struct {
	checks   *automaticChecks
	store    *memoryAutomaticStore
	attach   *fakeAttachment
	gateway  *fakeGatewayCoordinator
	resolver *fakeResolverCoordinator
	elapsed  *time.Duration
	boot     string
	gwOff    bool
}

func gatewayPlanFixture() nq.GatewayCheckPlan {
	return nq.GatewayCheckPlan{Binding: nq.GatewayPlanBinding{ScopeID: "scope.home", InterfaceName: "en0", InterfaceIndex: 11, Prefixes: []string{"192.168.1.0/24"}},
		Target: autoRouter, Budget: nq.GatewayProbeBudget{MaxAttempts: 3}}
}

func resolverPlanFixture(t *testing.T) resolverplan.Plan {
	t.Helper()
	p, err := resolverplan.New(resolverplan.Binding{Observer: nq.Observer{ScopeID: "scope.home", SensorID: "local", InterfaceName: "en0", InterfaceIndex: 11}, Prefixes: []string{"192.168.1.0/24"}, Source: netip.MustParseAddr("192.168.1.218")},
		resolverplan.Configuration{Selection: nq.ResolverSelection{ID: "selection.dns", ResolverID: "resolver.1", QueryID: "query.1", Family: nq.FamilyIPv4, Transport: nq.DNSUDP, QueryType: nq.DNSQueryA, Expect: nq.DNSExpectAnswer},
			Endpoint: netip.MustParseAddrPort("192.168.1.1:53"), Name: "example.com.", DestinationScope: resolverplan.EnrolledPrefix}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newAutomaticFixture(t *testing.T) *automaticFixture {
	t.Helper()
	elapsed := time.Hour
	f := &automaticFixture{store: &memoryAutomaticStore{}, attach: &fakeAttachment{e: attachment.Evidence{Router: autoRouter, MAC: autoMAC}},
		gateway: &fakeGatewayCoordinator{plan: gatewayPlanFixture()}, resolver: &fakeResolverCoordinator{plan: resolverPlanFixture(t)}, elapsed: &elapsed, boot: "boot-1"}
	deps := automaticDeps{
		Store:      f.store,
		Attachment: f.attach,
		Routes:     fakeRoutes{hop: checkroute.Hop{InterfaceName: "en0", InterfaceIndex: 11}},
		Binding: func(context.Context) (nq.GatewayPlanBinding, error) {
			return gatewayPlanFixture().Binding, nil
		},
		GatewayPlan:  func(context.Context, netip.Addr) (nq.GatewayCheckPlan, error) { return f.gateway.plan, nil },
		ResolverPlan: func(context.Context, string) (resolverplan.Plan, error) { return f.resolver.plan, nil },
		Gateway: func() (gatewayCoordinator, error) {
			if f.gwOff {
				return nil, gatewayrun.ErrUnavailable
			}
			return f.gateway, nil
		},
		Resolver: func() (resolverCoordinator, error) { return f.resolver, nil },
		Elapsed:  func() (time.Duration, bool) { return *f.elapsed, true },
		Boot:     func() (string, bool) { return f.boot, true },
		StateDir: t.TempDir(),
	}
	f.checks = newAutomaticChecks(deps)
	return f
}

func (f *automaticFixture) approve(t *testing.T, resolver string) storage.AutomaticAuthorization {
	t.Helper()
	r, err := f.checks.Review(context.Background(), resolver, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Gateway != autoRouter || r.Interface != "en0" {
		t.Fatalf("review = %+v", r)
	}
	if _, err := f.checks.Confirm(context.Background(), r.Token); err != nil {
		t.Fatal(err)
	}
	a, ok, _ := f.store.ActiveAutomaticAuthorization(context.Background())
	if !ok {
		t.Fatal("no active authorization after confirm")
	}
	return a
}

// runDue advances past the next due time and ticks once.
func (f *automaticFixture) runDue() {
	f.checks.mu.Lock()
	scheduled := f.checks.haveDue
	f.checks.mu.Unlock()
	if !scheduled {
		f.checks.tick(context.Background()) // schedules the first cycle
	}
	*f.elapsed += storage.AutomaticCheckInterval + time.Minute
	f.checks.tick(context.Background())
}

// --- tests ---

func TestAutomaticApprovalBindsTheReviewedNetworkAndChecks(t *testing.T) {
	f := newAutomaticFixture(t)
	a := f.approve(t, "selection.dns")
	if a.Gateway != autoRouter || a.ResolverSelectionID != "selection.dns" || a.ScopeID != "scope.home" {
		t.Fatalf("authorization = %+v", a)
	}
	if want := (attachment.Evidence{Router: autoRouter, MAC: autoMAC}).Digest(a.AttachmentKey[:]); a.AttachmentDigest != want {
		t.Fatal("stored digest is not the reviewed attachment's")
	}
	if _, err := f.checks.Review(context.Background(), "", false, false); !errors.Is(err, errAutomaticActive) {
		t.Fatalf("second review while on: err = %v", err)
	}
}

func TestAutomaticReviewTokensAreSingleUseAndInvalidatedByStops(t *testing.T) {
	ctx := context.Background()
	f := newAutomaticFixture(t)
	r, err := f.checks.Review(ctx, "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	// Change the first character so the token differs from the real one
	// whatever it starts with.
	other := "0"
	if r.Token[0] == '0' {
		other = "1"
	}
	if _, err := f.checks.Confirm(ctx, other+r.Token[1:]); !errors.Is(err, errAutomaticReview) {
		t.Fatalf("unknown token: err = %v", err)
	}
	// A stop or retirement after the review rejects it, even if the token is
	// presented afterwards.
	release, err := f.checks.BeforeRetirement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticReview) {
		t.Fatalf("review from before a stop: err = %v", err)
	}
	// While the retirement is in progress, even a fresh review cannot be confirmed.
	r, _ = f.checks.Review(ctx, "", false, false)
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticReview) {
		t.Fatalf("review during a retirement: err = %v", err)
	}
	release()
	r, _ = f.checks.Review(ctx, "", false, false)
	*f.elapsed += automaticReviewLifetime
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticReview) {
		t.Fatalf("expired review: err = %v", err)
	}
	r, _ = f.checks.Review(ctx, "", false, false)
	if _, err := f.checks.Confirm(ctx, r.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticReview) {
		t.Fatalf("reused token: err = %v", err)
	}
}

func TestAutomaticConfirmRejectsChangesSinceTheReview(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(*automaticFixture){
		"router MAC": func(f *automaticFixture) {
			f.attach.set(attachment.Evidence{Router: autoRouter, MAC: net.HardwareAddr{0xa4, 0x2b, 0xb0, 1, 2, 4}}, nil)
		},
		"not attached": func(f *automaticFixture) { f.attach.set(attachment.Evidence{}, attachment.ErrNotAttached) },
		"gateway budget": func(f *automaticFixture) {
			f.gateway.plan.Budget.MaxAttempts = 2
		},
	} {
		f := newAutomaticFixture(t)
		r, err := f.checks.Review(ctx, "selection.dns", false, false)
		if err != nil {
			t.Fatal(err)
		}
		change(f)
		if _, err := f.checks.Confirm(ctx, r.Token); !errors.Is(err, errAutomaticChanged) {
			t.Errorf("%s: err = %v", name, err)
		}
		if _, ok, _ := f.store.ActiveAutomaticAuthorization(ctx); ok {
			t.Errorf("%s: an authorization was created", name)
		}
	}
}

func TestAutomaticCycleRunsBothLayersWithProvenanceAndGuards(t *testing.T) {
	f := newAutomaticFixture(t)
	a := f.approve(t, "selection.dns")
	f.checks.tick(context.Background()) // first cycle waits the startup quiet minute
	if len(f.store.cycles) != 0 {
		t.Fatal("cycle ran before it was due")
	}
	f.runDue()
	if len(f.store.cycles) != 1 || len(f.gateway.runs) != 1 || len(f.resolver.runs) != 1 {
		t.Fatalf("cycles %d, gateway runs %d, resolver runs %d", len(f.store.cycles), len(f.gateway.runs), len(f.resolver.runs))
	}
	cycle := f.store.cycles[0]
	if f.gateway.runs[0] != (gatewayrun.Automatic{AuthorizationID: a.ID, CycleID: cycle.ID}) || f.resolver.runs[0].CycleID != cycle.ID {
		t.Fatalf("provenance = %+v / %+v", f.gateway.runs[0], f.resolver.runs[0])
	}
	if cycle.BootSession != "boot-1" || cycle.Uptime <= 0 || string(cycle.Summary) != `{"gateway":"ran","resolver":"ran"}` {
		t.Fatalf("cycle = %+v (%s)", cycle, cycle.Summary)
	}
	f.checks.tick(context.Background())
	if len(f.store.cycles) != 1 {
		t.Fatal("a second cycle ran within the interval")
	}
	if s := f.checks.Status(context.Background()); s.State != "on" || s.LastCycle["gateway"] != layerRan {
		t.Fatalf("status = %+v", s)
	}
}

func TestAutomaticCycleSendsNothingOffTheApprovedNetwork(t *testing.T) {
	f := newAutomaticFixture(t)
	f.approve(t, "")
	f.attach.set(attachment.Evidence{Router: autoRouter, MAC: net.HardwareAddr{0xa4, 0x2b, 0xb0, 9, 9, 9}}, nil)
	f.runDue()
	if len(f.store.cycles) != 0 || f.gateway.prepared != 0 {
		t.Fatalf("cycle on another network: cycles %d, prepares %d", len(f.store.cycles), f.gateway.prepared)
	}
	if s := f.checks.Status(context.Background()); s.State != "paused" || s.Reason != "not-attached" {
		t.Fatalf("status = %+v", s)
	}
}

func TestAutomaticCycleSkipsDisabledAndChangedLayers(t *testing.T) {
	f := newAutomaticFixture(t)
	f.approve(t, "selection.dns")
	f.gwOff = true
	f.runDue()
	if got := string(f.store.cycles[0].Summary); got != `{"gateway":"disabled","resolver":"skipped"}` {
		t.Fatalf("summary with gateway flag off = %s", got)
	}
	f.gwOff = false
	f.gateway.plan.Budget.MaxAttempts = 2 // e.g. a newer build changed a default
	f.runDue()
	if f.gateway.discarded != 1 || len(f.gateway.runs) != 0 {
		t.Fatalf("changed plan: discarded %d, runs %d", f.gateway.discarded, len(f.gateway.runs))
	}
	if got := string(f.store.cycles[1].Summary); got != `{"gateway":"skipped","resolver":"skipped"}` {
		t.Fatalf("summary with a changed plan = %s", got)
	}
}

func TestAutomaticCycleNeedsItsStartRecord(t *testing.T) {
	f := newAutomaticFixture(t)
	f.approve(t, "")
	f.store.startErr = errors.New("disk full")
	f.runDue()
	if f.gateway.prepared != 0 {
		t.Fatal("a cycle without a start record prepared a run")
	}
}

func TestAutomaticGuardEnforcesDeadlineAttachmentAndRoutes(t *testing.T) {
	f := newAutomaticFixture(t)
	a := f.approve(t, "selection.dns")
	iface, _ := interfaceOf(gatewayPlanFixture().Binding)
	ctx := context.Background()
	deadline := *f.elapsed + automaticCycleDeadline
	if err := f.checks.guard(a, iface, autoRouter, true, deadline)(ctx); err != nil {
		t.Fatalf("on-link gateway: %v", err)
	}
	if err := f.checks.guard(a, iface, autoRouter, true, *f.elapsed)(ctx); err == nil {
		t.Fatal("guard passed after the cycle deadline")
	}
	f.checks.deps.Routes = fakeRoutes{hop: checkroute.Hop{InterfaceName: "en0", InterfaceIndex: 11, Gateway: autoRouter}}
	if err := f.checks.guard(a, iface, autoRouter, true, deadline)(ctx); err == nil {
		t.Fatal("gateway layer passed through a gateway")
	}
	public := netip.MustParseAddr("9.9.9.9")
	if err := f.checks.guard(a, iface, public, false, deadline)(ctx); err != nil {
		t.Fatalf("off-prefix resolver via the approved router: %v", err)
	}
	f.checks.deps.Routes = fakeRoutes{hop: checkroute.Hop{InterfaceName: "en0", InterfaceIndex: 11, Gateway: netip.MustParseAddr("192.168.1.254")}}
	if err := f.checks.guard(a, iface, public, false, deadline)(ctx); err == nil {
		t.Fatal("off-prefix resolver via another router passed")
	}
	f.checks.deps.Routes = fakeRoutes{hop: checkroute.Hop{InterfaceName: "utun9", InterfaceIndex: 28}}
	if err := f.checks.guard(a, iface, public, false, deadline)(ctx); err == nil {
		t.Fatal("route through a VPN passed")
	}
	f.checks.deps.Routes = fakeRoutes{hop: checkroute.Hop{InterfaceName: "en0", InterfaceIndex: 11}}
	f.attach.set(attachment.Evidence{Router: autoRouter, MAC: net.HardwareAddr{0xa4, 0x2b, 0xb0, 9, 9, 9}}, nil)
	if err := f.checks.guard(a, iface, autoRouter, true, deadline)(ctx); err == nil {
		t.Fatal("guard passed on another router")
	}
}

func TestAutomaticRevocationStopsBeforePersistingAndCancelsTheRun(t *testing.T) {
	ctx := context.Background()
	f := newAutomaticFixture(t)
	a := f.approve(t, "")
	f.gateway.block, f.gateway.runStarted = make(chan struct{}), make(chan struct{})
	f.checks.tick(ctx) // schedules the first cycle
	*f.elapsed += storage.AutomaticCheckInterval + time.Minute
	cycleDone := make(chan struct{})
	go func() { f.checks.tick(ctx); close(cycleDone) }()
	<-f.gateway.runStarted
	if err := f.checks.Revoke(ctx); err != nil {
		t.Fatal(err)
	}
	<-cycleDone
	if got := string(f.store.cycles[0].Summary); got != `{"gateway":"skipped","resolver":"not-included"}` {
		t.Fatalf("canceled cycle summary = %s", got)
	}
	if revoked, _, _ := f.store.AutomaticAuthorizationByID(ctx, a.ID); revoked.RevokedAt.IsZero() {
		t.Fatal("authorization not revoked")
	}
	if _, err := os.Stat(filepath.Join(f.checks.deps.StateDir, automaticStopMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stop marker left after a confirmed revocation")
	}
	if s := f.checks.Status(ctx); s.State != "off" {
		t.Fatalf("status = %+v", s)
	}
}

func TestAutomaticFailedRevocationStaysStopped(t *testing.T) {
	ctx := context.Background()
	f := newAutomaticFixture(t)
	a := f.approve(t, "")
	f.store.revokeErr = errors.New("database is locked")
	if err := f.checks.Revoke(ctx); !errors.Is(err, errAutomaticStopped) {
		t.Fatalf("err = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(f.checks.deps.StateDir, automaticStopMarker))
	if err != nil || string(raw) != a.ID+"\n" {
		t.Fatalf("marker = %q, %v", raw, err)
	}
	if s := f.checks.Status(ctx); s.State != "stopped" {
		t.Fatalf("status = %+v", s)
	}
	f.runDue()
	if len(f.store.cycles) != 0 {
		t.Fatal("a cycle ran after a failed revocation")
	}
	// A restarted controller honors the marker.
	restarted := newAutomaticFixture(t)
	restarted.store, restarted.checks.deps.Store = f.store, f.store
	restarted.checks.deps.StateDir = f.checks.deps.StateDir
	restarted.runDue()
	restarted.runDue()
	if len(f.store.cycles) != 0 {
		t.Fatal("a restarted controller ignored the stop marker")
	}
}

func TestAutomaticStaleMarkerIsRemovedForALaterAuthorization(t *testing.T) {
	ctx := context.Background()
	f := newAutomaticFixture(t)
	first := f.approve(t, "")
	if err := f.checks.writeMarker(first.ID); err != nil {
		t.Fatal(err)
	}
	_ = f.store.RevokeAutomaticAuthorization(ctx, first.ID) // crash after commit, before removing the marker
	f.checks.stopped = false
	f.approve(t, "")
	f.runDue()
	f.runDue()
	if len(f.store.cycles) == 0 {
		t.Fatal("a stale marker blocked a later authorization")
	}
	if _, err := os.Stat(filepath.Join(f.checks.deps.StateDir, automaticStopMarker)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale marker not removed")
	}
}

func TestAutomaticSpacingAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	f := newAutomaticFixture(t)
	a := f.approve(t, "")
	now := *f.elapsed
	f.store.cycles = []storage.AutomaticCycle{{ID: "cycle.old", AuthorizationID: a.ID, ScopeID: a.ScopeID, BootSession: "boot-1", Uptime: now - 5*time.Minute}}
	if due := f.checks.firstDue(ctx, a, now); due != now-5*time.Minute+storage.AutomaticCheckInterval {
		t.Fatalf("same boot: due %v; want 10 minutes from now", due-now)
	}
	f.boot = "boot-2"
	if due := f.checks.firstDue(ctx, a, now); due != now+storage.AutomaticCheckInterval {
		t.Fatalf("new boot: due %v; want a full interval", due-now)
	}
}

// retiringResolver runs hook as the resolver layer is prepared, between the
// gateway and resolver layers of one cycle.
type retiringResolver struct {
	*fakeResolverCoordinator
	hook func()
}

func (r retiringResolver) Prepare(ctx context.Context, id string) (resolverrun.Review, error) {
	r.hook()
	return r.fakeResolverCoordinator.Prepare(ctx, id)
}

func TestRetirementKeepsAdmissionClosedUntilItsWriteIsDone(t *testing.T) {
	f := newAutomaticFixture(t)
	f.approve(t, "selection.dns")
	var release func()
	f.checks.deps.Resolver = func() (resolverCoordinator, error) {
		return retiringResolver{f.resolver, func() {
			if release != nil {
				return
			}
			var err error
			if release, err = f.checks.BeforeRetirement(context.Background()); err != nil {
				t.Fatal(err)
			}
		}}, nil
	}
	f.runDue()
	if len(f.gateway.runs) != 1 || len(f.resolver.runs) != 0 {
		t.Fatalf("retirement between layers: %d gateway, %d resolver runs; want 1, 0", len(f.gateway.runs), len(f.resolver.runs))
	}
	// Before the retiring write is done, no new cycle starts either.
	f.runDue()
	if len(f.gateway.runs) != 1 {
		t.Fatalf("cycle started during a retirement: %d gateway runs", len(f.gateway.runs))
	}
	// A retirement that did not happen (its write failed) reopens admission.
	release()
	release()
	f.runDue()
	if len(f.gateway.runs) != 2 || len(f.resolver.runs) != 1 {
		t.Fatalf("after release: %d gateway, %d resolver runs; want 2, 1", len(f.gateway.runs), len(f.resolver.runs))
	}
}

func TestRevokeKeepsALaterStopMarker(t *testing.T) {
	ctx := context.Background()
	f := newAutomaticFixture(t)
	f.approve(t, "")
	marker := filepath.Join(f.checks.deps.StateDir, automaticStopMarker)
	if err := f.checks.writeMarker("automatic-checks.later"); err != nil {
		t.Fatal(err)
	}
	// Simulate another stop's marker replacing this one before Revoke cleans up.
	f.checks.deps.Store = markerSwapStore{automaticStore: f.checks.deps.Store, swap: func() {
		_ = os.WriteFile(marker, []byte("automatic-checks.later\n"), 0o600)
	}}
	if err := f.checks.Revoke(ctx); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(raw)) != "automatic-checks.later" {
		t.Fatalf("later marker = %q, %v; want kept", raw, err)
	}
}

type markerSwapStore struct {
	automaticStore
	swap func()
}

func (s markerSwapStore) RevokeAutomaticAuthorization(ctx context.Context, id string) error {
	err := s.automaticStore.RevokeAutomaticAuthorization(ctx, id)
	s.swap()
	return err
}

func TestUnsavedStopIsReportedPublicly(t *testing.T) {
	if err := publicAutomaticError(errAutomaticUnsaved); err == nil || !strings.Contains(err.Error(), "until the controller restarts") {
		t.Fatalf("public error = %v", err)
	}
}
