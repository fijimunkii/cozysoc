package main

import (
	"context"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/bonjournames"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverudp"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// Announced names (ADR 0014): while Device Watch and the device-names setting
// are on, the controller listens passively on the enrolled interface for the
// names devices announce for themselves over multicast DNS. It sends nothing.

const (
	bonjourPoll       = 30 * time.Second
	bonjourDeviceTTL  = time.Minute
	bonjourMemoryTime = storage.AnnouncedNameRefresh
	bonjourRateLimit  = time.Minute
)

// bonjourListening is where the listener runs: one interface, its IPv4
// prefixes and its scope.
type bonjourListening struct {
	scopeID   string
	iface     int
	ifaceName string
	prefixes  []netip.Prefix
}

func (b bonjourListening) same(o bonjourListening) bool {
	if b.scopeID != o.scopeID || b.iface != o.iface || b.ifaceName != o.ifaceName || len(b.prefixes) != len(o.prefixes) {
		return false
	}
	for i := range b.prefixes {
		if b.prefixes[i] != o.prefixes[i] {
			return false
		}
	}
	return true
}

type bonjourNameDeps struct {
	// Where reports where to listen, or false when names should not be heard
	// now (Device Watch off, the setting off, or no single enrolled network).
	Where   func(context.Context) (bonjourListening, bool)
	Devices func(context.Context) (string, []routerNameDevice, error)
	Record  func(context.Context, string, string, netip.Addr, string) (bool, error)
	Listen  func(context.Context, int, func(bonjournames.Datagram)) error
	Now     func() time.Time
}

type bonjourNames struct {
	deps bonjourNameDeps

	mu        sync.Mutex
	devices   []routerNameDevice
	devicesAt time.Time
	devScope  string
	recent    map[heardKey]heardName
}

type heardKey struct {
	scope   string
	address netip.Addr
}

type heardName struct {
	name string
	at   time.Time
}

// Run keeps the listener running where it should be until ctx ends.
func (b *bonjourNames) Run(ctx context.Context) {
	var (
		current bonjourListening
		running bool
		stop    context.CancelFunc
		done    chan struct{}
	)
	halt := func() {
		if running {
			stop()
			<-done
			running, done = false, nil
		}
	}
	defer halt()
	ticker := time.NewTicker(bonjourPoll)
	defer ticker.Stop()
	for {
		where, ok := b.deps.Where(ctx)
		switch {
		case !ok:
			halt()
		case !running || !where.same(current):
			halt()
			listenCtx, cancel := context.WithCancel(ctx)
			current, running, stop, done = where, true, cancel, make(chan struct{})
			go func(at bonjourListening, finished chan struct{}) {
				defer close(finished)
				_ = b.deps.Listen(listenCtx, at.iface, func(d bonjournames.Datagram) { b.heard(listenCtx, at, d) })
			}(where, done)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-done:
			// The listener ended on its own, as on an error. Its context is
			// released, and it is started again only at the next poll, never
			// in a tight loop.
			stop()
			running, done = false, nil
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}

// heard keeps the name a datagram announces for its own sender, for the device
// seen most recently at that address within the visible window.
func (b *bonjourNames) heard(ctx context.Context, at bonjourListening, d bonjournames.Datagram) {
	if d.InterfaceIndex != at.iface || !hostInPrefixes(d.Source, at.prefixes) {
		return
	}
	names := bonjournames.OwnNames(d.Data, d.Source)
	if len(names) == 0 {
		return
	}
	name, now := names[0], b.deps.Now().UTC()
	key := heardKey{scope: at.scopeID, address: d.Source}
	b.mu.Lock()
	// One write per address a minute at most, whatever it announces, and the
	// same name only every bonjourMemoryTime.
	if last, ok := b.recent[key]; ok && !now.Before(last.at) && (now.Sub(last.at) < bonjourRateLimit || last.name == name && now.Sub(last.at) < bonjourMemoryTime) {
		b.mu.Unlock()
		return
	}
	devices, scope := b.devices, b.devScope
	stale := now.Sub(b.devicesAt) >= bonjourDeviceTTL || now.Before(b.devicesAt) || scope != at.scopeID
	b.mu.Unlock()
	if stale {
		s, list, err := b.deps.Devices(ctx)
		if err != nil {
			return
		}
		b.mu.Lock()
		b.devices, b.devicesAt, b.devScope = list, now, s
		b.mu.Unlock()
		devices, scope = list, s
	}
	if scope != at.scopeID {
		return
	}
	device, ok := addressHolder(devices, d.Source, now)
	if !ok {
		return
	}
	// Device Watch or the setting may have been turned off since the last
	// poll: nothing is kept once either is off.
	if where, on := b.deps.Where(ctx); !on || !where.same(at) {
		return
	}
	if _, err := b.deps.Record(ctx, at.scopeID, device, d.Source, name); err != nil {
		return
	}
	b.mu.Lock()
	if b.recent == nil {
		b.recent = map[heardKey]heardName{}
	}
	b.recent[key] = heardName{name: name, at: now}
	b.mu.Unlock()
}

// addressHolder returns the device seen at address most recently, if that
// sighting is within the device list's visible window. An address seen
// earlier may since belong to another device.
func addressHolder(devices []routerNameDevice, address netip.Addr, now time.Time) (string, bool) {
	best, bestAt := "", time.Time{}
	for _, d := range devices {
		for _, a := range d.Addresses {
			parsed, err := netip.ParseAddr(a.Address)
			if err != nil || parsed != address {
				continue
			}
			if best == "" || a.SeenAt.After(bestAt) {
				best, bestAt = d.ID, a.SeenAt
			}
		}
	}
	age := now.Sub(bestAt)
	return best, best != "" && age >= 0 && age <= routerNameAddressFresh
}

// startBonjourNames starts the passive listener's supervisor on macOS. The
// returned function stops it and waits for it.
func (h *controllerAPIHandler) startBonjourNames(ctx context.Context) func() {
	names, ok := h.store.(interface {
		routerNamesSettingStore
		RecordAnnouncedName(context.Context, string, string, netip.Addr, string) (bool, error)
	})
	if runtime.GOOS != "darwin" || !ok {
		return func() {}
	}
	where := func(ctx context.Context) (bonjourListening, bool) {
		if _, on, err := h.deviceWatch.Current(); err != nil || !on {
			return bonjourListening{}, false
		}
		if enabled, err := names.RouterNamesEnabled(ctx); err != nil || !enabled {
			return bonjourListening{}, false
		}
		binding, _, err := h.enrolledGatewayBinding(ctx)
		if err != nil {
			return bonjourListening{}, false
		}
		where := bonjourListening{scopeID: binding.ScopeID, iface: binding.InterfaceIndex, ifaceName: binding.InterfaceName}
		for _, raw := range binding.Prefixes {
			if p, err := netip.ParsePrefix(raw); err == nil && p.Addr().Is4() && !p.Addr().IsLinkLocalUnicast() {
				where.prefixes = append(where.prefixes, p)
			}
		}
		return where, len(where.prefixes) > 0
	}
	b := &bonjourNames{deps: bonjourNameDeps{
		Where:   where,
		Devices: h.routerNameDevices,
		Record:  names.RecordAnnouncedName,
		Listen: func(ctx context.Context, index int, receive func(bonjournames.Datagram)) error {
			iface, err := net.InterfaceByIndex(index)
			if err != nil {
				return err
			}
			return bonjournames.Listen(ctx, iface, receive)
		},
		Now: time.Now,
	}}
	questions := &deviceNameQuestions{deps: deviceAskDeps{
		Where: where, Devices: h.routerNameDevices, Source: interfaceSource,
		Ask: askDevice(resolverudp.NewNameSender()), Record: names.RecordAnnouncedName, Now: time.Now,
	}}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); b.Run(ctx) }()
	go func() { defer wg.Done(); questions.Run(ctx) }()
	return func() { cancel(); wg.Wait() }
}
