package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/bonjournames"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverudp"
)

// Device name questions (ADR 0015): while Device Watch and the device-names
// setting are on, the controller asks each device it can see on the enrolled
// network, about once a day, for the name of its own address: one unicast
// multicast-DNS question to that address and port 5353.

const (
	deviceAskPoll     = time.Minute
	deviceAskInterval = 24 * time.Hour
	deviceAskPerRound = 8
)

var errDeviceAskStopped = errors.New("device names are off or the network changed")

type deviceAskDeps struct {
	Where   func(context.Context) (bonjourListening, bool)
	Devices func(context.Context) (string, []routerNameDevice, error)
	// Source is this Mac's IPv4 address on the interface, inside prefixes.
	Source func(index int, prefixes []netip.Prefix) (netip.Addr, bool)
	// Ask sends one question and returns whether it was sent and the name.
	Ask    func(ctx context.Context, source netip.Addr, index int, device netip.Addr, guard func(context.Context) error) (bool, string, error)
	Record func(context.Context, string, string, netip.Addr, string) (bool, error)
	Now    func() time.Time
}

type askedKey struct {
	scope, device string
	address       netip.Addr
}

type deviceNameQuestions struct {
	deps  deviceAskDeps
	mu    sync.Mutex
	asked map[askedKey]time.Time
}

// Run asks one round a minute until ctx ends.
func (q *deviceNameQuestions) Run(ctx context.Context) {
	ticker := time.NewTicker(deviceAskPoll)
	defer ticker.Stop()
	for {
		q.round(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// round asks up to deviceAskPerRound visible devices not asked in the last
// day, oldest sighting last.
func (q *deviceNameQuestions) round(ctx context.Context) {
	at, on := q.deps.Where(ctx)
	if !on {
		return
	}
	source, ok := q.deps.Source(at.iface, at.prefixes)
	if !ok {
		return
	}
	scope, devices, err := q.deps.Devices(ctx)
	if err != nil || scope != at.scopeID {
		return
	}
	now := q.deps.Now().UTC()
	q.mu.Lock()
	if q.asked == nil {
		q.asked = map[askedKey]time.Time{}
	}
	for k, t := range q.asked {
		if now.Sub(t) >= deviceAskInterval || now.Before(t) {
			delete(q.asked, k)
		}
	}
	type candidate struct {
		key  askedKey
		seen time.Time
	}
	var due []candidate
	for _, d := range devices {
		for _, a := range d.Addresses {
			address, err := netip.ParseAddr(a.Address)
			if err != nil || address == source || !hostInPrefixes(address, at.prefixes) {
				continue
			}
			// Only the device seen at the address most recently, and only
			// while it is visible.
			if holder, ok := addressHolder(devices, address, now); !ok || holder != d.ID {
				continue
			}
			key := askedKey{scope: at.scopeID, device: d.ID, address: address}
			if _, ok := q.asked[key]; ok {
				continue
			}
			due = append(due, candidate{key: key, seen: a.SeenAt})
		}
	}
	q.mu.Unlock()
	sort.SliceStable(due, func(i, j int) bool { return due[i].seen.After(due[j].seen) })
	if len(due) > deviceAskPerRound {
		due = due[:deviceAskPerRound]
	}
	guard := func(ctx context.Context) error {
		if where, on := q.deps.Where(ctx); !on || !where.same(at) {
			return errDeviceAskStopped
		}
		return nil
	}
	for _, c := range due {
		// Names turned off, or the network changed, ends the round.
		if ctx.Err() != nil || guard(ctx) != nil {
			return
		}
		askCtx, cancel := context.WithTimeout(ctx, resolverudp.NameOperationTimeout)
		sent, name, err := q.deps.Ask(askCtx, source, at.iface, c.key.address, guard)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if sent {
			q.mu.Lock()
			q.asked[c.key] = now
			q.mu.Unlock()
		}
		if err != nil || name == "" {
			continue
		}
		// The setting may have been turned off during the question.
		if guard(ctx) != nil {
			return
		}
		_, _ = q.deps.Record(ctx, at.scopeID, c.key.device, c.key.address, name)
	}
}

// interfaceSource returns this Mac's IPv4 address on the interface that lies
// inside prefixes.
func interfaceSource(index int, prefixes []netip.Prefix) (netip.Addr, bool) {
	iface, err := net.InterfaceByIndex(index)
	if err != nil {
		return netip.Addr{}, false
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return netip.Addr{}, false
	}
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if ip.Is4() && hostInPrefixes(ip, prefixes) {
			return ip, true
		}
	}
	return netip.Addr{}, false
}

// askDevice sends one question with sender and reads the device's answer.
func askDevice(sender *resolverudp.NameSender) func(context.Context, netip.Addr, int, netip.Addr, func(context.Context) error) (bool, string, error) {
	return func(ctx context.Context, source netip.Addr, index int, device netip.Addr, guard func(context.Context) error) (bool, string, error) {
		var id [2]byte
		if _, err := rand.Read(id[:]); err != nil {
			return false, "", err
		}
		question, err := bonjournames.NewQuestion(device, binary.BigEndian.Uint16(id[:]))
		if err != nil {
			return false, "", err
		}
		answer, err := sender.Ask(ctx, resolverudp.DeviceQuestion{Source: source, Interface: index, Endpoint: question.Endpoint(),
			Packet: question.Bytes(), Match: question.Match, Guard: guard, Current: func() bool { return ctx.Err() == nil }})
		return answer.Sent, answer.Name, err
	}
}
