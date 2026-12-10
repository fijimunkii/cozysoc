package main

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverudp"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// Summary keys the router-names layer adds to a cycle summary. They are
// counts only: no address or name is ever recorded in a summary.
const (
	namesAsked    = "names_asked"
	namesNamed    = "names_named"
	namesNone     = "names_no_name"
	namesNoAnswer = "names_no_answer"
)

// runNames asks the approved router for the names of up to
// routerNamesPerCycle devices (ADR 0013 §2) and records the layer's outcome
// and counts in summary. Every question passes the cycle's admission and its
// ADR 0008 guard; the first fault ends the layer.
func (a *automaticChecks) runNames(ctx context.Context, auth storage.AutomaticAuthorization, b nq.GatewayPlanBinding, iface attachment.Interface, deadline time.Duration, summary map[string]string) {
	n := a.deps.Names
	if n == nil || n.Source == nil || n.Devices == nil || n.Times == nil || n.Record == nil || n.Lookup == nil || n.Usable == nil || n.Enabled == nil || n.Now == nil {
		summary[routerNamesLayer] = layerDisabled
		return
	}
	// The device-names setting pauses an approved layer without a review.
	if enabled, err := n.Enabled(ctx); err != nil {
		return
	} else if !enabled {
		summary[routerNamesLayer] = layerDisabled
		return
	}
	source, err := n.Source(ctx, b, auth.Gateway)
	if err != nil || !source.Is4() {
		return
	}
	scope, devices, err := n.Devices(ctx)
	if err != nil || scope != auth.ScopeID {
		return
	}
	times, err := n.Times(ctx, auth.ScopeID)
	if err != nil {
		return
	}
	pairs := routerNameCandidates(devices, times, iface.Prefixes, source, n.Now().UTC(), routerNamesPerCycle)
	seenAt := map[storage.RouterNamePair]time.Time{}
	for _, d := range devices {
		if a, ok := newestIPv4(d.Addresses); ok {
			seenAt[storage.RouterNamePair{DeviceID: d.ID, Address: netip.MustParseAddr(a.Address)}] = a.SeenAt
		}
	}
	guard := a.guard(auth, iface, auth.Gateway, true, deadline)
	asked, named, none, noAnswer := 0, 0, 0, 0
	completed := true
	for _, pair := range pairs {
		// An earlier question took long enough that this sighting is no
		// longer recent: it waits for a later cycle.
		if age := n.Now().UTC().Sub(seenAt[pair]); age < 0 || age > routerNameAddressFresh {
			continue
		}
		// A device deleted since the list was read is never asked about.
		if usable, err := n.Usable(ctx, auth.ScopeID, pair.DeviceID); err != nil {
			completed = false
			break
		} else if !usable {
			continue
		}
		runCtx, release, ok := a.admit(ctx, auth, deadline, resolverudp.NameOperationTimeout)
		if !ok {
			// Out of time or stopped: the rest wait for a later cycle, and
			// the layer did not finish.
			completed = false
			break
		}
		lookupCtx, cancel := context.WithTimeout(runCtx, resolverudp.NameOperationTimeout)
		deviceID := pair.DeviceID
		// The guard also confirms, before the question leaves and before its
		// answer counts, that the device has not been deleted meanwhile.
		pairGuard := func(ctx context.Context) error {
			if err := guard(ctx); err != nil {
				return err
			}
			if usable, err := n.Usable(ctx, auth.ScopeID, deviceID); err != nil || !usable {
				return errors.New("device is no longer available")
			}
			// Turning device names off stops the questions not yet sent.
			if enabled, err := n.Enabled(ctx); err != nil || !enabled || a.namesOff.Load() {
				return errors.New("device names are turned off")
			}
			if now, ok := a.deps.Elapsed(); !ok || now >= deadline {
				return errors.New("automatic cycle deadline passed")
			}
			return nil
		}
		current := func() bool {
			now, ok := a.deps.Elapsed()
			return ok && now < deadline && !a.namesOff.Load()
		}
		answer, err := n.Lookup(lookupCtx, resolverudp.NameLookup{Source: source, Interface: iface.Index, Router: auth.Gateway, Address: pair.Address, Guard: pairGuard, Current: current})
		cancel()
		release()
		if answer.Sent {
			asked++
		}
		if err != nil {
			// A question the kernel accepted still counts toward the daily
			// interval, though its answer, if any, does not. One it refused
			// did not leave and is asked again at a later cycle.
			if answer.Accepted {
				noAnswer++
				_ = n.Record(context.WithoutCancel(ctx), storage.RouterNameLookup{ScopeID: auth.ScopeID, DeviceID: pair.DeviceID, Address: pair.Address, Outcome: storage.RouterNameNoAnswer})
			}
			completed = false
			break
		}
		record := storage.RouterNameLookup{ScopeID: auth.ScopeID, DeviceID: pair.DeviceID, Address: pair.Address}
		switch answer.Outcome {
		case resolverwire.PTRName:
			record.Outcome, record.Name = storage.RouterNameFound, answer.Label
			named++
		case resolverwire.PTRNoName:
			record.Outcome = storage.RouterNameNone
			none++
		default:
			record.Outcome = storage.RouterNameNoAnswer
			noAnswer++
		}
		if err := n.Record(context.WithoutCancel(ctx), record); err != nil {
			completed = false
			break
		}
	}
	if completed {
		summary[routerNamesLayer] = layerRan
	}
	summary[namesAsked] = strconv.Itoa(asked)
	summary[namesNamed] = strconv.Itoa(named)
	summary[namesNone] = strconv.Itoa(none)
	summary[namesNoAnswer] = strconv.Itoa(noAnswer)
}

// routerNameAddressFresh is how recently a device must have been seen at an
// address for the router's answer about it to be the device's.
// It matches the device list's "visible now".
const routerNameAddressFresh = 3 * time.Minute

// routerNameCandidates picks the pairs a cycle asks about: each device's
// newest IPv4 address, if the device was seen at that address within
// routerNameAddressFresh, it is inside the enrolled IPv4 prefixes, is not a
// prefix's network or broadcast address, and is not this Mac's own address;
// and only pairs not asked within the lookup interval. An address last seen
// earlier may since belong to another device. When two devices were seen at
// the same address, only the one seen there most recently is asked about it.
// Due pairs keep list order; lookup times are kept for only a day, so a pair
// asked more than a day ago is as due as one never asked. A pair whose last
// ask is later than now, after a clock step, is due.
func routerNameCandidates(devices []routerNameDevice, times map[storage.RouterNamePair]time.Time, prefixes []netip.Prefix, source netip.Addr, now time.Time, limit int) []storage.RouterNamePair {
	type due struct {
		pair  storage.RouterNamePair
		asked time.Time
		order int
	}
	var picked []due
	// The device seen at an address most recently holds it.
	type held struct {
		index int
		at    time.Time
	}
	holder := map[netip.Addr]held{}
	newest := make([]routerNameAddress, len(devices))
	for i, d := range devices {
		if a, ok := newestIPv4(d.Addresses); ok {
			newest[i] = a
		}
		// Every IPv4 sighting counts toward who holds an address, not only
		// each device's newest.
		for _, a := range d.Addresses {
			parsed, err := netip.ParseAddr(a.Address)
			if err != nil || !parsed.Is4() {
				continue
			}
			if h, taken := holder[parsed]; !taken || a.SeenAt.After(h.at) {
				holder[parsed] = held{index: i, at: a.SeenAt}
			}
		}
	}
	for i, d := range devices {
		if newest[i].Address == "" {
			continue
		}
		address := netip.MustParseAddr(newest[i].Address)
		age := now.Sub(newest[i].SeenAt)
		if age < 0 || age > routerNameAddressFresh || holder[address].index != i || address == source || !hostInPrefixes(address, prefixes) {
			continue
		}
		pair := storage.RouterNamePair{DeviceID: d.ID, Address: address}
		asked, known := times[pair]
		if known && !asked.After(now) && now.Sub(asked) < storage.RouterNameLookupInterval {
			continue
		}
		// Every due pair is ordered by list position: a future time says
		// nothing about when it was asked, and one more than a day old is
		// as due as a pair never asked.
		asked = time.Time{}
		picked = append(picked, due{pair: pair, asked: asked, order: i})
	}
	sort.SliceStable(picked, func(i, j int) bool {
		if !picked[i].asked.Equal(picked[j].asked) {
			return picked[i].asked.Before(picked[j].asked)
		}
		return picked[i].order < picked[j].order
	})
	out := make([]storage.RouterNamePair, 0, min(limit, len(picked)))
	for _, p := range picked {
		if len(out) == limit {
			break
		}
		out = append(out, p.pair)
	}
	return out
}

// newestIPv4 returns the first IPv4 address of a newest-first list, in
// canonical form.
func newestIPv4(addresses []routerNameAddress) (routerNameAddress, bool) {
	for _, a := range addresses {
		parsed, err := netip.ParseAddr(a.Address)
		if err == nil && parsed.Is4() {
			return routerNameAddress{Address: parsed.String(), SeenAt: a.SeenAt}, true
		}
	}
	return routerNameAddress{}, false
}

// hostInPrefixes reports whether a is a host address of one of the IPv4
// prefixes: inside it, and neither its network nor its broadcast address.
func hostInPrefixes(a netip.Addr, prefixes []netip.Prefix) bool {
	if !a.Is4() || a.IsUnspecified() || a.IsMulticast() || a.IsLoopback() {
		return false
	}
	for _, p := range prefixes {
		if !p.Addr().Is4() || !p.Contains(a) {
			continue
		}
		if p.Bits() >= 31 {
			return true
		}
		network := p.Masked().Addr()
		raw := network.As4()
		host := uint32(1)<<(32-p.Bits()) - 1
		v := uint32(raw[0])<<24 | uint32(raw[1])<<16 | uint32(raw[2])<<8 | uint32(raw[3])
		v |= host
		broadcast := netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
		return a != network && a != broadcast
	}
	return false
}

// routerNameStore is the storage the router-names layer uses.
type routerNameStore interface {
	RouterNamesEnabled(context.Context) (bool, error)
	RouterNameDeviceUsable(context.Context, string, string) (bool, error)
	RouterNameLookupTimes(context.Context, string) (map[storage.RouterNamePair]time.Time, error)
	RecordRouterNameLookup(context.Context, storage.RouterNameLookup) error
}

// routerNameDeps wires the router-names layer to the controller: route
// inspection for the source address, the device list, storage and the
// bounded sender. It returns nil when the store cannot keep names.
func (h *controllerAPIHandler) routerNameDeps(store automaticStore) *routerNameDeps {
	names, ok := store.(routerNameStore)
	if !ok {
		return nil
	}
	inspector := checkroute.NewInspector()
	sender := resolverudp.NewNameSender()
	return &routerNameDeps{
		Source: func(ctx context.Context, b nq.GatewayPlanBinding, router netip.Addr) (netip.Addr, error) {
			var prefixes []string
			for _, raw := range b.Prefixes {
				p, err := netip.ParsePrefix(raw)
				if err != nil {
					return netip.Addr{}, errAutomaticUnavailable
				}
				// As for the DNS check, link-local neighbor prefixes are
				// not part of the routable set route inspection compares.
				if p.Addr().IsLinkLocalUnicast() {
					continue
				}
				prefixes = append(prefixes, raw)
			}
			slices.Sort(prefixes)
			e, err := inspector.Inspect(ctx, checkroute.Enrollment{Observer: nq.Observer{ScopeID: b.ScopeID, SensorID: "controller-selected-router-names",
				InterfaceName: b.InterfaceName, InterfaceIndex: b.InterfaceIndex}, Prefixes: prefixes}, router)
			if err != nil {
				return netip.Addr{}, err
			}
			return e.Source, nil
		},
		Devices: h.routerNameDevices,
		Times:   names.RouterNameLookupTimes,
		Record:  names.RecordRouterNameLookup,
		Lookup:  sender.Lookup,
		Usable:  names.RouterNameDeviceUsable,
		Enabled: names.RouterNamesEnabled,
		Now:     time.Now,
	}
}

// routerNameDevices reads the device list with when each IPv4 address was
// last seen, for attributing a name to the device holding an address.
func (h *controllerAPIHandler) routerNameDevices(ctx context.Context) (string, []routerNameDevice, error) {
	scopeID, configured, err := h.deviceWatch.Current()
	if err != nil || !configured {
		return "", nil, errAutomaticUnavailable
	}
	presence, err := devicewatch.ListPresence(ctx, h.store, scopeID, h.now().UTC(), "", storage.MaxQueryLimit)
	if err != nil {
		return "", nil, err
	}
	out := make([]routerNameDevice, 0, len(presence.Devices))
	for _, d := range presence.Devices {
		if len(d.IPAddressSeenAt) != len(d.IPAddresses) {
			return "", nil, errAutomaticUnavailable
		}
		device := routerNameDevice{ID: d.ID}
		for i, a := range d.IPAddresses {
			device.Addresses = append(device.Addresses, routerNameAddress{Address: a, SeenAt: d.IPAddressSeenAt[i]})
		}
		out = append(out, device)
	}
	return presence.ScopeID, out, nil
}
