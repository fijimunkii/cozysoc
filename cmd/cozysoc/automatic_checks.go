package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverplan"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverudp"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// Automatic checks (ADR 0008): one standing, revocable authorization lets the
// controller run the gateway check, and optionally one saved resolver check,
// every 15 minutes while the Mac is attached to the approved network. Every run
// goes through the same gated coordinators, limits and audits as a one-shot
// run; the scheduler only replaces the person's per-run approval.

const (
	automaticReviewLifetime = 60 * time.Second
	automaticCycleDeadline  = 30 * time.Second
	automaticPoll           = 30 * time.Second
	automaticStopMarker     = "automatic-checks.stop"
	maxAutomaticReviews     = 4
)

var (
	errAutomaticUnavailable = errors.New("automatic checks are unavailable")
	errAutomaticReview      = errors.New("automatic-check review is unknown, used, expired or superseded")
	errAutomaticChanged     = errors.New("the network or the checks changed since the review; review again")
	errAutomaticActive      = errors.New("automatic checks are already on; turn them off first")
	errAutomaticNotActive   = errors.New("automatic checks are not on")
	errAutomaticStopped     = errors.New("automatic checks are stopped but could not be revoked; try again")
	errAutomaticUnsaved     = errors.New("automatic checks are stopped until the controller restarts, but the stop could not be saved; try again")
)

// Layer outcomes recorded in a cycle summary and shown in status.
const (
	layerRan      = "ran"
	layerSkipped  = "skipped"
	layerNotIncl  = "not-included"
	layerDisabled = "disabled"
)

// gatewayCoordinator and resolverCoordinator are the parts of the gated
// coordinators the scheduler uses.
type gatewayCoordinator interface {
	Prepare(context.Context, netip.Addr) (gatewayrun.Review, error)
	RunAutomatic(context.Context, gatewayrun.Ticket, gatewayrun.Automatic, func(context.Context) error) (gatewayrun.Result, error)
	Discard(gatewayrun.Ticket)
}
type resolverCoordinator interface {
	Prepare(context.Context, string) (resolverrun.Review, error)
	RunAutomatic(context.Context, resolverrun.Ticket, resolverrun.Automatic, func(context.Context) error) (resolverrun.Result, error)
	Discard(resolverrun.Ticket)
}

// automaticStore is the storage the scheduler uses.
type automaticStore interface {
	CreateAutomaticAuthorization(context.Context, storage.AutomaticAuthorization) (storage.AutomaticAuthorization, error)
	RevokeAutomaticAuthorization(context.Context, string) error
	ActiveAutomaticAuthorization(context.Context) (storage.AutomaticAuthorization, bool, error)
	AutomaticAuthorizationByID(context.Context, string) (storage.AutomaticAuthorization, bool, error)
	ReplaceAutomaticAuthorization(context.Context, string, storage.AutomaticAuthorization) (storage.AutomaticAuthorization, error)
	StartAutomaticCycle(context.Context, storage.AutomaticCycle) (storage.AutomaticCycle, error)
	FinishAutomaticCycle(context.Context, string, json.RawMessage) error
	LatestAutomaticCycle(context.Context, string, string) (storage.AutomaticCycle, bool, error)
	LatestScopeAutomaticCycle(context.Context, string) (storage.AutomaticCycle, bool, error)
}

// automaticDeps is everything outside the scheduler. The controller provides
// the real implementations; tests provide fakes.
type automaticDeps struct {
	Store      automaticStore
	Attachment interface {
		Read(context.Context, attachment.Interface) (attachment.Evidence, error)
	}
	Routes checkroute.RouteReader
	// Binding returns the enrolled scope's interface and prefixes, from storage.
	Binding func(context.Context) (nq.GatewayPlanBinding, error)
	// GatewayPlan and ResolverPlan build the plans a one-shot review would,
	// without reserving a coordinator ticket.
	GatewayPlan  func(context.Context, netip.Addr) (nq.GatewayCheckPlan, error)
	ResolverPlan func(context.Context, string) (resolverplan.Plan, error)
	// Gateway and Resolver return the gated coordinators; they fail when the
	// check's --experimental-* flag is off.
	Gateway  func() (gatewayCoordinator, error)
	Resolver func() (resolverCoordinator, error)
	Elapsed  func() (time.Duration, bool)
	Boot     func() (string, bool)
	StateDir string
	Random   func([]byte) error
	// Names is the router-names layer's access to the network and storage
	// (ADR 0013); nil means the layer is unavailable.
	Names *routerNameDeps
}

// routerNameDeps is everything the router-names layer uses.
type routerNameDeps struct {
	// Source returns the enrolled interface's address for a route to the
	// router, from route inspection. It sends nothing.
	Source func(context.Context, nq.GatewayPlanBinding, netip.Addr) (netip.Addr, error)
	// Devices returns the device list for the scope.
	Devices func(context.Context) (scopeID string, devices []routerNameDevice, err error)
	Times   func(context.Context, string) (map[storage.RouterNamePair]time.Time, error)
	Record  func(context.Context, storage.RouterNameLookup) error
	Lookup  func(context.Context, resolverudp.NameLookup) (resolverudp.NameAnswer, error)
	// Usable reports whether a device can still be asked about: it exists, is
	// not retired and has no deletion record. It is checked before each
	// question.
	Usable func(context.Context, string, string) (bool, error)
	// Enabled reads the device-names setting; off pauses the layer.
	Enabled func(context.Context) (bool, error)
	Now     func() time.Time
}

// routerNameDevice is a listed device and its IP addresses, newest first,
// each with when it was last observed.
type routerNameDevice struct {
	ID        string
	Addresses []routerNameAddress
}

type routerNameAddress struct {
	Address string
	SeenAt  time.Time
}

// AutomaticReview is a disclosure the user approves with its token.
type AutomaticReview struct {
	Token     string
	ExpiresAt time.Time
	ScopeID   string
	Interface string
	Prefixes  []string
	Gateway   netip.Addr
	Resolver  *resolverplan.Disclosure
	// RouterNames reports that the review includes router names; Replaces
	// that confirming it replaces the active authorization.
	RouterNames bool
	Replaces    bool
}

// AutomaticStatus describes the schedule; it is not network coverage.
type AutomaticStatus struct {
	State           string // off, on, paused, stopped
	Reason          string
	AuthorizationID string
	ScopeID         string
	Gateway         string
	ResolverID      string
	RouterNames     bool
	LastCycleAt     time.Time
	LastCycle       map[string]string
}

type pendingAutomaticReview struct {
	token       [32]byte
	expires     time.Duration
	stops       uint64
	fingerprint [32]byte
	digest      [32]byte
	key         [32]byte
	scopeID     string
	gateway     netip.Addr
	resolverID  string
	names       bool
	replaces    string // the authorization a confirmation replaces, if any
}

type automaticChecks struct {
	deps automaticDeps

	mu        sync.Mutex // admission lock: commits, stops, retirements and run starts
	stops     uint64
	stopped   bool // for the rest of this controller's lifetime
	retiring  int  // retirements in progress; admission stays closed until each one's write is done
	reviews   []pendingAutomaticReview
	runCancel context.CancelFunc
	runDone   chan struct{}
	paused    string
	lastAt    time.Time
	last      map[string]string
	lastAuth  string // the authorization whose cycle lastAt and last describe
	nextDue   time.Duration
	haveDue   bool
	// namesOff is set as soon as device names are being turned off, before
	// the choice is saved, so a question about to leave sees it at once.
	namesOff atomic.Bool
	// namesMu serializes device-names setting changes with namesOff.
	namesMu sync.Mutex
}

func newAutomaticChecks(deps automaticDeps) *automaticChecks {
	if deps.Random == nil {
		deps.Random = func(b []byte) error { _, err := rand.Read(b); return err }
	}
	return &automaticChecks{deps: deps}
}

// --- Fingerprint -----------------------------------------------------------

type gatewayFingerprint struct {
	ScopeID        string
	InterfaceName  string
	InterfaceIndex int
	Prefixes       []string
	Target         string
	Budget         nq.GatewayProbeBudget
	Profile        string
}

type resolverFingerprint struct {
	Profile                 string
	Observer                nq.Observer
	Prefixes                []string
	Configuration           resolverplan.Configuration
	OutsideEnrolledPrefixes bool
	MayForwardUpstream      bool
	Budget                  resolverplan.Budget
}

func gatewayFingerprintOf(p nq.GatewayCheckPlan) gatewayFingerprint {
	return gatewayFingerprint{ScopeID: p.Binding.ScopeID, InterfaceName: p.Binding.InterfaceName, InterfaceIndex: p.Binding.InterfaceIndex,
		Prefixes: slices.Clone(p.Binding.Prefixes), Target: p.Target.String(), Budget: p.Budget, Profile: gatewayrun.Profile}
}

func resolverFingerprintOf(p resolverplan.Plan) resolverFingerprint {
	d := p.Disclosure()
	return resolverFingerprint{Profile: d.Profile, Observer: d.Binding.Observer, Prefixes: slices.Clone(d.Binding.Prefixes),
		Configuration: d.Configuration, OutsideEnrolledPrefixes: d.OutsideEnrolledPrefixes, MayForwardUpstream: d.MayForwardUpstream, Budget: d.Budget}
}

// Router names (ADR 0013): what the layer may send, as the user reviewed it.
const (
	routerNamesProfile  = "router-names-v1"
	routerNamesPerCycle = 8
	routerNamesLayer    = "names"
)

type namesFingerprint struct {
	Profile         string
	PerCycle        int
	PairInterval    time.Duration
	ExchangeTimeout time.Duration
	MaxReplyBytes   int
}

func routerNamesFingerprint(included bool) *namesFingerprint {
	if !included {
		return nil
	}
	return &namesFingerprint{Profile: routerNamesProfile, PerCycle: routerNamesPerCycle, PairInterval: storage.RouterNameLookupInterval,
		ExchangeTimeout: resolverudp.NameExchangeTimeout, MaxReplyBytes: resolverwire.MaxReplyBytes}
}

// fingerprint digests every stable field the user reviewed (ADR 0008 §2).
// Sources and timestamps are excluded; they may change between cycles. The
// router-names part is omitted when not included, so an authorization
// approved without it keeps the fingerprint it was approved with.
func fingerprint(g gatewayFingerprint, r *resolverFingerprint, n *namesFingerprint) ([32]byte, error) {
	raw, err := json.Marshal(struct {
		Version  int
		Gateway  gatewayFingerprint
		Resolver *resolverFingerprint
		Interval time.Duration
		Names    *namesFingerprint `json:",omitempty"`
	}{1, g, r, storage.AutomaticCheckInterval, n})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func (a *automaticChecks) gatewayPart(g gatewayFingerprint, auth storage.AutomaticAuthorization) bool {
	return g.ScopeID == auth.ScopeID && g.Target == auth.Gateway.String()
}

// --- Attachment and guard --------------------------------------------------

func interfaceOf(b nq.GatewayPlanBinding) (attachment.Interface, error) {
	iface := attachment.Interface{Name: b.InterfaceName, Index: b.InterfaceIndex}
	for _, s := range b.Prefixes {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return attachment.Interface{}, errAutomaticUnavailable
		}
		if p.Addr().Is4() {
			iface.Prefixes = append(iface.Prefixes, p)
		}
	}
	if len(iface.Prefixes) == 0 {
		return attachment.Interface{}, errAutomaticUnavailable
	}
	return iface, nil
}

// current establishes the attachment and returns the enrolled interface and
// evidence, or the reason it cannot.
func (a *automaticChecks) current(ctx context.Context) (nq.GatewayPlanBinding, attachment.Interface, attachment.Evidence, error) {
	b, err := a.deps.Binding(ctx)
	if err != nil {
		return nq.GatewayPlanBinding{}, attachment.Interface{}, attachment.Evidence{}, err
	}
	iface, err := interfaceOf(b)
	if err != nil {
		return nq.GatewayPlanBinding{}, attachment.Interface{}, attachment.Evidence{}, err
	}
	e, err := a.deps.Attachment.Read(ctx, iface)
	if err != nil {
		return nq.GatewayPlanBinding{}, attachment.Interface{}, attachment.Evidence{}, err
	}
	return b, iface, e, nil
}

// guard is checked before every send and before a result counts (ADR 0008 §1):
// the cycle deadline on the suspend-aware clock, the attachment digest, and the
// route requirement for dest on both the unscoped and the interface-scoped
// route.
func (a *automaticChecks) guard(auth storage.AutomaticAuthorization, iface attachment.Interface, dest netip.Addr, gatewayLayer bool, deadline time.Duration) func(context.Context) error {
	return func(ctx context.Context) error {
		if now, ok := a.deps.Elapsed(); !ok || now >= deadline {
			return errors.New("automatic cycle deadline passed")
		}
		e, err := a.deps.Attachment.Read(ctx, iface)
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare(digest(e, auth), auth.AttachmentDigest[:]) != 1 {
			return attachment.ErrMismatch
		}
		unscoped, scoped, err := a.deps.Routes.Route(ctx, dest, iface.Index)
		if err != nil {
			return err
		}
		// The reads above can span a sleep; the deadline holds after them too.
		if now, ok := a.deps.Elapsed(); !ok || now >= deadline {
			return errors.New("automatic cycle deadline passed")
		}
		for _, hop := range []checkroute.Hop{unscoped, scoped} {
			if hop.InterfaceName != iface.Name || hop.InterfaceIndex != iface.Index {
				return checkroute.ErrMismatch
			}
			onLink := !hop.Gateway.IsValid()
			viaRouter := hop.Gateway == e.Router
			switch {
			case gatewayLayer && !onLink:
				return checkroute.ErrMismatch
			case !gatewayLayer && insidePrefixes(dest, iface.Prefixes) && !onLink && !viaRouter:
				return checkroute.ErrMismatch
			case !gatewayLayer && !insidePrefixes(dest, iface.Prefixes) && !viaRouter:
				return checkroute.ErrMismatch
			}
		}
		return nil
	}
}

func digest(e attachment.Evidence, auth storage.AutomaticAuthorization) []byte {
	d := e.Digest(auth.AttachmentKey[:])
	return d[:]
}

func insidePrefixes(a netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// --- Review and confirm ----------------------------------------------------

// Review prepares a disclosure for approval. It sends nothing and reserves no
// coordinator ticket.
// With replace, the review may be confirmed while checks are on, and
// confirming it replaces the active authorization (ADR 0013 §1).
func (a *automaticChecks) Review(ctx context.Context, resolverID string, names, replace bool) (AutomaticReview, error) {
	if a == nil || a.deps.Store == nil {
		return AutomaticReview{}, errAutomaticUnavailable
	}
	if names && a.deps.Names == nil {
		return AutomaticReview{}, errAutomaticUnavailable
	}
	replaces := ""
	if active, ok, err := a.deps.Store.ActiveAutomaticAuthorization(ctx); err != nil {
		return AutomaticReview{}, err
	} else if ok && !replace {
		return AutomaticReview{}, errAutomaticActive
	} else if ok {
		// A replacement keeps the DNS check of the authorization it replaces,
		// read here with it; the caller names none.
		if resolverID != "" {
			return AutomaticReview{}, errAutomaticUnavailable
		}
		replaces, resolverID = active.ID, active.ResolverSelectionID
	} else if replace {
		return AutomaticReview{}, errAutomaticNotActive
	}
	b, _, e, err := a.current(ctx)
	if err != nil {
		return AutomaticReview{}, err
	}
	gplan, err := a.deps.GatewayPlan(ctx, e.Router)
	if err != nil {
		return AutomaticReview{}, err
	}
	g := gatewayFingerprintOf(gplan)
	var rf *resolverFingerprint
	var rd *resolverplan.Disclosure
	if resolverID != "" {
		rplan, err := a.deps.ResolverPlan(ctx, resolverID)
		if err != nil {
			return AutomaticReview{}, err
		}
		d := rplan.Disclosure()
		if !d.Configuration.Endpoint.Addr().Is4() {
			return AutomaticReview{}, fmt.Errorf("automatic checks need an IPv4 resolver selection")
		}
		f := resolverFingerprintOf(rplan)
		rf, rd = &f, &d
	}
	fp, err := fingerprint(g, rf, routerNamesFingerprint(names))
	if err != nil {
		return AutomaticReview{}, err
	}
	var key, token [32]byte
	if a.deps.Random(key[:]) != nil || a.deps.Random(token[:]) != nil {
		return AutomaticReview{}, errAutomaticUnavailable
	}
	now, ok := a.deps.Elapsed()
	if !ok {
		return AutomaticReview{}, errAutomaticUnavailable
	}
	p := pendingAutomaticReview{token: token, expires: now + automaticReviewLifetime, fingerprint: fp, key: key,
		scopeID: b.ScopeID, gateway: e.Router, resolverID: resolverID, names: names, replaces: replaces}
	p.digest = e.Digest(key[:])
	a.mu.Lock()
	p.stops = a.stops
	a.reviews = append(a.reviews, p)
	if len(a.reviews) > maxAutomaticReviews {
		a.reviews = a.reviews[len(a.reviews)-maxAutomaticReviews:]
	}
	a.mu.Unlock()
	return AutomaticReview{Token: hex.EncodeToString(token[:]), ExpiresAt: time.Now().Add(automaticReviewLifetime).UTC(),
		ScopeID: b.ScopeID, Interface: b.InterfaceName, Prefixes: slices.Clone(b.Prefixes), Gateway: e.Router, Resolver: rd,
		RouterNames: names, Replaces: replaces != ""}, nil
}

// Confirm commits the reviewed authorization if nothing reviewed has changed.
// The token is consumed whatever the outcome.
func (a *automaticChecks) Confirm(ctx context.Context, token string) (AutomaticStatus, error) {
	if a == nil || a.deps.Store == nil {
		return AutomaticStatus{}, errAutomaticUnavailable
	}
	var raw [32]byte
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != len(raw) {
		return AutomaticStatus{}, errAutomaticReview
	}
	copy(raw[:], decoded)
	a.mu.Lock()
	defer a.mu.Unlock()
	var p pendingAutomaticReview
	found := false
	for i, r := range a.reviews {
		if subtle.ConstantTimeCompare(r.token[:], raw[:]) == 1 {
			p, found = r, true
			a.reviews = append(a.reviews[:i], a.reviews[i+1:]...)
			break
		}
	}
	now, ok := a.deps.Elapsed()
	if !found || !ok || now >= p.expires || p.stops != a.stops || a.retiring > 0 {
		return AutomaticStatus{}, errAutomaticReview
	}
	b, _, e, err := a.current(ctx)
	if err != nil {
		return AutomaticStatus{}, errAutomaticChanged
	}
	if e.Digest(p.key[:]) != p.digest || b.ScopeID != p.scopeID || e.Router != p.gateway {
		return AutomaticStatus{}, errAutomaticChanged
	}
	gplan, err := a.deps.GatewayPlan(ctx, e.Router)
	if err != nil {
		return AutomaticStatus{}, errAutomaticChanged
	}
	var rf *resolverFingerprint
	if p.resolverID != "" {
		rplan, err := a.deps.ResolverPlan(ctx, p.resolverID)
		if err != nil {
			return AutomaticStatus{}, errAutomaticChanged
		}
		f := resolverFingerprintOf(rplan)
		rf = &f
	}
	fp, err := fingerprint(gatewayFingerprintOf(gplan), rf, routerNamesFingerprint(p.names))
	if err != nil || fp != p.fingerprint {
		return AutomaticStatus{}, errAutomaticChanged
	}
	next := storage.AutomaticAuthorization{
		ScopeID: p.scopeID, ResolverSelectionID: p.resolverID, Gateway: p.gateway, AttachmentKey: p.key,
		AttachmentDigest: p.digest, Fingerprint: p.fingerprint, Interval: storage.AutomaticCheckInterval, RouterNames: p.names}
	var auth storage.AutomaticAuthorization
	if p.replaces == "" {
		// The insert also checks, in the same statement, that no
		// authorization is active and that the scope and selection are
		// still active.
		auth, err = a.deps.Store.CreateAutomaticAuthorization(ctx, next)
		if err != nil {
			return AutomaticStatus{}, err
		}
	} else {
		if auth, err = a.replaceLocked(ctx, p.replaces, next); err != nil {
			return AutomaticStatus{}, err
		}
		// A replacement keeps the schedule: its first cycle is due when the
		// replaced one's next was, 15 minutes after the last (ADR 0008 §4).
		a.stopped, a.paused = false, ""
		return a.statusLocked(auth, true), nil
	}
	a.stopped, a.paused, a.haveDue = false, "", false
	return a.statusLocked(auth, true), nil
}

// replaceLocked stops the replaced authorization's runs, then revokes it and
// commits next in one transaction (ADR 0013 §1). It is called with a.mu held
// and returns with it held; admission stays closed while it waits for a run
// to drain.
func (a *automaticChecks) replaceLocked(ctx context.Context, replaced string, next storage.AutomaticAuthorization) (storage.AutomaticAuthorization, error) {
	active, ok, err := a.deps.Store.ActiveAutomaticAuthorization(ctx)
	if err != nil {
		return storage.AutomaticAuthorization{}, err
	}
	// A turn-off that has not finished saving its revocation stays in force
	// until it is retried; a replacement never restarts checks over it.
	if !ok || active.ID != replaced || a.stopped || a.markedStopped(ctx, active) {
		return storage.AutomaticAuthorization{}, errAutomaticChanged
	}
	done := a.stopLocked()
	if done != nil {
		stops := a.stops
		a.retiring++
		a.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		a.mu.Lock()
		a.retiring--
		// A turn-off or retirement that began while the run drained wins:
		// it invalidated this review, so nothing is committed.
		if ctx.Err() != nil || a.stops != stops || a.stopped || a.retiring > 0 {
			return storage.AutomaticAuthorization{}, errAutomaticChanged
		}
	}
	auth, err := a.deps.Store.ReplaceAutomaticAuthorization(ctx, replaced, next)
	if errors.Is(err, storage.ErrAutomaticAuthorizationInactive) {
		return storage.AutomaticAuthorization{}, errAutomaticChanged
	}
	return auth, err
}

// --- Stop and revoke -------------------------------------------------------

// stopLocked stops admission, invalidates reviews and cancels the automatic
// run in progress. It returns a channel closed when that run has drained.
func (a *automaticChecks) stopLocked() chan struct{} {
	a.stops++
	a.reviews = nil
	if a.runCancel != nil {
		a.runCancel()
	}
	return a.runDone
}

// Revoke turns automatic checks off: stop first, then persist (ADR 0008 §3).
func (a *automaticChecks) Revoke(ctx context.Context) error {
	if a == nil || a.deps.Store == nil {
		return errAutomaticUnavailable
	}
	a.mu.Lock()
	auth, ok, err := a.deps.Store.ActiveAutomaticAuthorization(ctx)
	if err != nil || !ok {
		a.mu.Unlock()
		if err != nil {
			return err
		}
		return errAutomaticNotActive
	}
	done := a.stopLocked()
	a.stopped = true
	markerErr := a.writeMarker(auth.ID)
	a.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			// Stopped, and the marker (if saved) keeps it so; only the
			// revocation is left for another attempt.
			if markerErr != nil {
				return errAutomaticUnsaved
			}
			return errAutomaticStopped
		}
	}
	if markerErr != nil {
		return errAutomaticUnsaved
	}
	if err := a.deps.Store.RevokeAutomaticAuthorization(ctx, auth.ID); err != nil && !errors.Is(err, storage.ErrAutomaticAuthorizationInactive) {
		return errAutomaticStopped
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopped = false
	// Remove the marker only if it still names this authorization, so a
	// later stop's marker is never lost.
	if raw, err := os.ReadFile(a.markerPath()); err == nil && strings.TrimSpace(string(raw)) == auth.ID {
		_ = os.Remove(a.markerPath())
	}
	return nil
}

// BeforeRetirement stops automatic checks before a scope or resolver
// selection is retired; the database trigger then revokes the authorization
// in the retiring statement. It closes admission, cancels and waits for any
// automatic run to drain, and keeps admission closed until the caller calls
// the returned release after its retiring write, whether or not it succeeded.
// release is never nil and is safe to call once.
func (a *automaticChecks) BeforeRetirement(ctx context.Context) (release func(), err error) {
	if a == nil {
		return func() {}, nil
	}
	a.mu.Lock()
	a.retiring++
	done := a.stopLocked()
	a.mu.Unlock()
	var once sync.Once
	release = func() {
		once.Do(func() {
			a.mu.Lock()
			a.retiring--
			a.mu.Unlock()
		})
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			release()
			return func() {}, ctx.Err()
		}
	}
	return release, nil
}

func (a *automaticChecks) markerPath() string {
	return filepath.Join(a.deps.StateDir, automaticStopMarker)
}

func (a *automaticChecks) writeMarker(id string) error {
	if a.deps.StateDir == "" {
		return errAutomaticUnavailable
	}
	f, err := os.OpenFile(a.markerPath(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(id + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// markedStopped reports whether a durable stop marker names auth, removing a
// marker whose authorization is already revoked or gone.
func (a *automaticChecks) markedStopped(ctx context.Context, auth storage.AutomaticAuthorization) bool {
	raw, err := os.ReadFile(a.markerPath())
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil || len(raw) > 256 {
		return true // unreadable marker: stay stopped
	}
	id := strings.TrimSpace(string(raw))
	if id == auth.ID {
		return true
	}
	if marked, ok, err := a.deps.Store.AutomaticAuthorizationByID(ctx, id); err == nil && (!ok || !marked.RevokedAt.IsZero()) {
		_ = os.Remove(a.markerPath())
	}
	return false
}

// --- Status ----------------------------------------------------------------

func (a *automaticChecks) Status(ctx context.Context) AutomaticStatus {
	if a == nil || a.deps.Store == nil {
		return AutomaticStatus{State: "off", Reason: "unavailable"}
	}
	auth, ok, err := a.deps.Store.ActiveAutomaticAuthorization(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		return AutomaticStatus{State: "paused", Reason: "storage-unavailable"}
	}
	return a.statusLocked(auth, ok)
}

func (a *automaticChecks) statusLocked(auth storage.AutomaticAuthorization, ok bool) AutomaticStatus {
	if !ok {
		return AutomaticStatus{State: "off"}
	}
	s := AutomaticStatus{State: "on", AuthorizationID: auth.ID, ScopeID: auth.ScopeID, Gateway: auth.Gateway.String(),
		ResolverID: auth.ResolverSelectionID, RouterNames: auth.RouterNames}
	// A cycle of an earlier authorization says nothing about this one.
	if a.lastAuth == auth.ID {
		s.LastCycleAt, s.LastCycle = a.lastAt, maps(a.last)
	}
	switch {
	case a.stopped:
		s.State, s.Reason = "stopped", "turning off did not finish; turn off again"
	case a.paused != "":
		s.State, s.Reason = "paused", a.paused
	}
	return s
}

func maps(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// --- The schedule ----------------------------------------------------------

// Run drives cycles until ctx ends. It polls the suspend-aware clock, so a
// cycle due during sleep runs once after wake and missed cycles are not
// caught up.
func (a *automaticChecks) Run(ctx context.Context) {
	ticker := time.NewTicker(automaticPoll)
	defer ticker.Stop()
	for {
		a.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// tick runs one cycle if one is due.
func (a *automaticChecks) tick(ctx context.Context) {
	now, ok := a.deps.Elapsed()
	if !ok {
		a.setPaused("clock-unavailable")
		return
	}
	auth, active, err := a.deps.Store.ActiveAutomaticAuthorization(ctx)
	if err != nil {
		a.setPaused("storage-unavailable")
		return
	}
	if !active {
		a.mu.Lock()
		a.haveDue, a.paused = false, ""
		a.mu.Unlock()
		return
	}
	a.mu.Lock()
	if a.stopped || a.retiring > 0 {
		a.mu.Unlock()
		return
	}
	if !a.haveDue {
		a.nextDue = a.firstDue(ctx, auth, now)
		a.haveDue = true
	}
	due := a.nextDue
	a.mu.Unlock()
	if now < due {
		return
	}
	if a.markedStopped(ctx, auth) {
		a.mu.Lock()
		a.stopped = true
		a.mu.Unlock()
		return
	}
	a.cycle(ctx, auth, now)
}

// firstDue spaces the first cycle after startup from the previous one in this
// boot; otherwise it waits a full interval (ADR 0008 §4). The coordinators also
// keep their own startup quiet minute.
func (a *automaticChecks) firstDue(ctx context.Context, auth storage.AutomaticAuthorization, now time.Duration) time.Duration {
	quiet := now + gatewayrun.RunInterval
	// Any authorization's last cycle on the scope counts, so a replacement's
	// first cycle after a restart keeps the replaced one's spacing.
	last, ok, err := a.deps.Store.LatestScopeAutomaticCycle(ctx, auth.ScopeID)
	if err != nil {
		return now + storage.AutomaticCheckInterval
	}
	if !ok {
		return quiet
	}
	boot, bootOK := a.deps.Boot()
	if bootOK && last.BootSession == boot && last.Uptime <= now {
		return max(quiet, last.Uptime+storage.AutomaticCheckInterval)
	}
	return now + storage.AutomaticCheckInterval
}

func (a *automaticChecks) setPaused(reason string) {
	a.mu.Lock()
	a.paused = reason
	a.mu.Unlock()
}

// cycle runs gateway, then resolver, under one 30-second deadline.
func (a *automaticChecks) cycle(ctx context.Context, auth storage.AutomaticAuthorization, start time.Duration) {
	deadline := start + automaticCycleDeadline
	a.mu.Lock()
	a.nextDue = start + storage.AutomaticCheckInterval
	a.mu.Unlock()

	b, iface, e, err := a.current(ctx)
	if err != nil || b.ScopeID != auth.ScopeID || subtle.ConstantTimeCompare(digest(e, auth), auth.AttachmentDigest[:]) != 1 || e.Router != auth.Gateway {
		a.setPaused("not-attached")
		return
	}
	boot, ok := a.deps.Boot()
	if !ok {
		a.setPaused("clock-unavailable")
		return
	}
	// The start record commits before the first send; without it, no cycle.
	record, err := a.deps.Store.StartAutomaticCycle(ctx, storage.AutomaticCycle{AuthorizationID: auth.ID, ScopeID: auth.ScopeID, BootSession: boot, Uptime: start})
	if err != nil {
		a.setPaused("storage-unavailable")
		return
	}
	// A summary names the router-names layer only when the authorization
	// includes it, so a summary without router names keeps its shape.
	summary := map[string]string{"gateway": layerSkipped, "resolver": layerNotIncl}
	cycleCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	summary["gateway"] = a.runGateway(cycleCtx, auth, iface, record.ID, deadline)
	if summary["gateway"] == layerRan && auth.ResolverSelectionID != "" {
		summary["resolver"] = a.runResolver(cycleCtx, auth, iface, record.ID, deadline)
	} else if auth.ResolverSelectionID != "" {
		summary["resolver"] = layerSkipped
	}
	// Router names follow the gateway check and the DNS check, if included
	// (ADR 0013 §2): a cycle whose earlier layers did not run asks nothing.
	if auth.RouterNames {
		summary[routerNamesLayer] = layerSkipped
		if summary["gateway"] == layerRan {
			a.runNames(cycleCtx, auth, b, iface, deadline, summary)
		}
	}
	raw, _ := json.Marshal(summary)
	_ = a.deps.Store.FinishAutomaticCycle(context.WithoutCancel(ctx), record.ID, raw)
	wall := time.Now().UTC()
	a.mu.Lock()
	a.paused, a.lastAt, a.last, a.lastAuth = "", wall, summary, auth.ID
	a.mu.Unlock()
}

// admit re-reads the active authorization under the admission lock and
// registers the run's cancel function, so a stop can cancel it.
func (a *automaticChecks) admit(ctx context.Context, auth storage.AutomaticAuthorization, deadline time.Duration, need time.Duration) (context.Context, func(), bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now, ok := a.deps.Elapsed()
	if a.stopped || a.retiring > 0 || !ok || now+need > deadline {
		return nil, nil, false
	}
	current, active, err := a.deps.Store.ActiveAutomaticAuthorization(ctx)
	if err != nil || !active || current.ID != auth.ID {
		return nil, nil, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	a.runCancel, a.runDone = cancel, done
	release := func() {
		cancel()
		a.mu.Lock()
		a.runCancel, a.runDone = nil, nil
		a.mu.Unlock()
		close(done)
	}
	return runCtx, release, true
}

func (a *automaticChecks) runGateway(ctx context.Context, auth storage.AutomaticAuthorization, iface attachment.Interface, cycleID string, deadline time.Duration) string {
	ctl, err := a.deps.Gateway()
	if err != nil {
		return layerDisabled
	}
	review, err := ctl.Prepare(ctx, auth.Gateway)
	if err != nil {
		return layerSkipped
	}
	keep := false
	defer func() {
		if !keep {
			ctl.Discard(review.Ticket)
		}
	}()
	if !a.gatewayPart(gatewayFingerprintOf(review.Selection.Plan), auth) || !a.matchesFingerprint(ctx, auth, gatewayFingerprintOf(review.Selection.Plan)) {
		return layerSkipped
	}
	runCtx, release, ok := a.admit(ctx, auth, deadline, gatewayrun.OperationTimeout)
	if !ok {
		return layerSkipped
	}
	defer release()
	keep = true // RunAutomatic consumes the ticket on every path.
	result, err := ctl.RunAutomatic(runCtx, review.Ticket, gatewayrun.Automatic{AuthorizationID: auth.ID, CycleID: cycleID},
		a.guard(auth, iface, auth.Gateway, true, deadline))
	if err != nil || result.Outcome != "completed" {
		return layerSkipped
	}
	return layerRan
}

func (a *automaticChecks) runResolver(ctx context.Context, auth storage.AutomaticAuthorization, iface attachment.Interface, cycleID string, deadline time.Duration) string {
	ctl, err := a.deps.Resolver()
	if err != nil {
		return layerDisabled
	}
	review, err := ctl.Prepare(ctx, auth.ResolverSelectionID)
	if err != nil {
		return layerSkipped
	}
	keep := false
	defer func() {
		if !keep {
			ctl.Discard(review.Ticket)
		}
	}()
	rf := resolverFingerprintOf(review.Selection.Plan)
	if !a.matchesResolverFingerprint(ctx, auth, rf) {
		return layerSkipped
	}
	runCtx, release, ok := a.admit(ctx, auth, deadline, resolverrun.OperationTimeout)
	if !ok {
		return layerSkipped
	}
	defer release()
	keep = true
	dest := rf.Configuration.Endpoint.Addr()
	result, err := ctl.RunAutomatic(runCtx, review.Ticket, resolverrun.Automatic{AuthorizationID: auth.ID, CycleID: cycleID},
		a.guard(auth, iface, dest, false, deadline))
	if err != nil || result.Outcome != "completed" {
		return layerSkipped
	}
	return layerRan
}

// matchesFingerprint recomputes the authorization's fingerprint from this
// cycle's fresh gateway plan and the current resolver plan.
func (a *automaticChecks) matchesFingerprint(ctx context.Context, auth storage.AutomaticAuthorization, g gatewayFingerprint) bool {
	var rf *resolverFingerprint
	if auth.ResolverSelectionID != "" {
		plan, err := a.deps.ResolverPlan(ctx, auth.ResolverSelectionID)
		if err != nil {
			return false
		}
		f := resolverFingerprintOf(plan)
		rf = &f
	}
	fp, err := fingerprint(g, rf, routerNamesFingerprint(auth.RouterNames))
	return err == nil && fp == auth.Fingerprint
}

func (a *automaticChecks) matchesResolverFingerprint(ctx context.Context, auth storage.AutomaticAuthorization, r resolverFingerprint) bool {
	plan, err := a.deps.GatewayPlan(ctx, auth.Gateway)
	if err != nil {
		return false
	}
	fp, err := fingerprint(gatewayFingerprintOf(plan), &r, routerNamesFingerprint(auth.RouterNames))
	return err == nil && fp == auth.Fingerprint
}

// startAutomaticChecks starts the scheduler on macOS, the only platform with
// the attachment evidence it needs. The returned function stops it and waits
// for any automatic run to finish.
func (h *controllerAPIHandler) startAutomaticChecks(ctx context.Context, stateDir string) func() {
	store, ok := h.store.(automaticStore)
	if runtime.GOOS != "darwin" || !ok {
		return func() {}
	}
	h.automatic = newAutomaticChecks(automaticDeps{
		Store:      store,
		Attachment: attachment.NewSystemReader(),
		Routes:     checkroute.NewRouteReader(),
		Binding: func(ctx context.Context) (nq.GatewayPlanBinding, error) {
			b, _, err := h.enrolledGatewayBinding(ctx)
			return b, err
		},
		GatewayPlan: func(ctx context.Context, target netip.Addr) (nq.GatewayCheckPlan, error) {
			plan, _, err := h.collectGatewayCheckPlan(ctx, api.GatewayPlanParams{Target: target.String()})
			return plan, err
		},
		ResolverPlan: func(ctx context.Context, id string) (resolverplan.Plan, error) {
			selection, _, err := h.collectResolverPlan(ctx, id)
			return selection.Plan, err
		},
		Gateway: func() (gatewayCoordinator, error) {
			c, err := h.GatewayCheckControl()
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		Resolver: func() (resolverCoordinator, error) {
			c, err := h.ResolverCheckControl()
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		Elapsed:  core.HostElapsed,
		Boot:     bootSession,
		StateDir: stateDir,
		Names:    h.routerNameDeps(store),
	})
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.automatic.Run(ctx)
	}()
	return func() {
		cancel()
		// Cancel and drain a run in progress; admission stays closed for
		// the rest of this controller's lifetime, so it is never released.
		_, _ = h.automatic.BeforeRetirement(context.Background())
		<-done
	}
}
