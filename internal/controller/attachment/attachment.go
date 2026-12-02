// Package attachment decides, from passive local metadata, whether this Mac is
// still attached to the network a standing authorization names (ADR 0008).
//
// The match is best effort, not proof: it compares the router's IPv4 address
// and MAC address as macOS's network signature and the kernel's neighbor entry
// report them. It sends no packets and asks nothing to be resolved. Every value
// it reads is untrusted input and is parsed strictly.
package attachment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"net"
	"net/netip"
	"strings"

	"github.com/fijimunkii/cozysoc/internal/controller/checkroute"
)

var (
	// ErrUnsupported means this platform has no attachment evidence.
	ErrUnsupported = errors.New("network attachment evidence is unsupported on this platform")
	// ErrUnavailable means the evidence could not be read or parsed.
	ErrUnavailable = errors.New("network attachment evidence is unavailable")
	// ErrAmbiguous means more than one service, or conflicting values, claim the interface.
	ErrAmbiguous = errors.New("network attachment evidence is ambiguous")
	// ErrNotAttached means the interface has no matching current attachment.
	ErrNotAttached = errors.New("the interface is not attached to an eligible network")
	// ErrMismatch means the evidence names a different router or network.
	ErrMismatch = errors.New("the network attachment does not match")
)

// Interface is the enrolled interface and prefixes the controller resolved
// from its own stored enrollment, never from a caller.
type Interface struct {
	Name     string
	Index    int
	Prefixes []netip.Prefix
}

// Service is one IPv4 service's published state.
type Service struct {
	InterfaceName          string
	ConfirmedInterfaceName string
	Router                 netip.Addr
	Signature              string
	// Untrusted marks a service whose published state has a key that may
	// hold free text (such as a VPN's server name). Its fields are not used;
	// Raw is its whole published text, only searched for the enrolled
	// interface's name.
	Untrusted bool
	Raw       string
}

// Store reads the dynamic-store state the match uses.
type Store interface {
	// IPv4Services returns every published IPv4 service.
	IPv4Services(ctx context.Context) ([]Service, error)
	// LinkActive reports the interface's published link state.
	LinkActive(ctx context.Context, interfaceName string) (bool, error)
}

// Neighbors reads the kernel's neighbor entry for an address on an interface.
type Neighbors interface {
	Neighbor(ctx context.Context, interfaceName string, interfaceIndex int, target netip.Addr) (net.HardwareAddr, error)
}

// Evidence is a matched attachment. MAC is kept in memory only; persist the
// keyed Digest instead.
type Evidence struct {
	Router netip.Addr
	MAC    net.HardwareAddr
}

// Digest is a keyed digest of the router's address and MAC. The key is random
// per authorization, so stored digests do not reveal or link MAC addresses.
func (e Evidence) Digest(key []byte) [32]byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("cozysoc-attachment-v1\x00"))
	mac.Write([]byte(e.Router.String()))
	mac.Write([]byte{0})
	mac.Write([]byte(e.MAC.String()))
	var out [32]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// Reader matches the current attachment of one enrolled interface.
type Reader struct {
	Store     Store
	Neighbors Neighbors
}

// Read returns the current attachment when every condition in ADR 0008
// section 1 holds: exactly one IPv4 service on the interface, an active link,
// a well-formed signature whose router is a private IPv4 address in an
// enrolled prefix and equals the service's router, and a kernel neighbor
// entry for that router with the signature's MAC address.
func (r Reader) Read(ctx context.Context, iface Interface) (Evidence, error) {
	if r.Store == nil || r.Neighbors == nil {
		return Evidence{}, ErrUnsupported
	}
	if iface.Name == "" || iface.Index < 1 || len(iface.Prefixes) == 0 {
		return Evidence{}, ErrMismatch
	}
	services, err := r.Store.IPv4Services(ctx)
	if err != nil {
		return Evidence{}, err
	}
	var match *Service
	for i := range services {
		s := &services[i]
		if s.Untrusted {
			// Its text cannot be parsed safely. If it mentions the interface
			// at all, it may claim it, so the match is ambiguous.
			if strings.Contains(s.Raw, iface.Name) {
				return Evidence{}, ErrAmbiguous
			}
			continue
		}
		if s.InterfaceName != iface.Name && s.ConfirmedInterfaceName != iface.Name {
			continue
		}
		if match != nil {
			return Evidence{}, ErrAmbiguous
		}
		match = s
	}
	if match == nil {
		return Evidence{}, ErrNotAttached
	}
	if match.InterfaceName != iface.Name || match.ConfirmedInterfaceName != iface.Name {
		return Evidence{}, ErrAmbiguous
	}
	active, err := r.Store.LinkActive(ctx, iface.Name)
	if err != nil {
		return Evidence{}, err
	}
	if !active {
		return Evidence{}, ErrNotAttached
	}
	router, mac, err := ParseSignature(match.Signature)
	if err != nil {
		return Evidence{}, err
	}
	if !match.Router.IsValid() || match.Router != router {
		return Evidence{}, ErrAmbiguous
	}
	if !router.IsPrivate() || !inPrefixes(router, iface.Prefixes) {
		return Evidence{}, ErrMismatch
	}
	neighbor, err := r.Neighbors.Neighbor(ctx, iface.Name, iface.Index, router)
	if err != nil {
		if ctx.Err() != nil {
			return Evidence{}, ctx.Err()
		}
		if errors.Is(err, checkroute.ErrMismatch) || errors.Is(err, checkroute.ErrNoRoute) {
			return Evidence{}, ErrMismatch // no current neighbor entry for the router
		}
		return Evidence{}, ErrUnavailable
	}
	if neighbor.String() != mac.String() {
		return Evidence{}, ErrMismatch
	}
	// The services may have changed while the link and neighbor were read.
	// Require the same published state afterwards, so a second service that
	// appeared in between cannot go unnoticed.
	again, err := r.Store.IPv4Services(ctx)
	if err != nil {
		return Evidence{}, err
	}
	if !sameServices(services, again) {
		return Evidence{}, ErrAmbiguous
	}
	if active, err := r.Store.LinkActive(ctx, iface.Name); err != nil {
		return Evidence{}, err
	} else if !active {
		return Evidence{}, ErrNotAttached
	}
	if ctx.Err() != nil {
		return Evidence{}, ctx.Err()
	}
	return Evidence{Router: router, MAC: mac}, nil
}

// inPrefixes requires a host address of an enrolled IPv4 prefix. Every
// enrolled prefix that contains it can veto it: the address may not be the
// network or broadcast address of any of them.
func inPrefixes(a netip.Addr, prefixes []netip.Prefix) bool {
	inside := false
	for _, p := range prefixes {
		if !p.IsValid() || !p.Addr().Is4() || p.Masked() != p || !p.Contains(a) {
			continue
		}
		if p.Bits() > 30 || a == p.Addr() || a == lastAddress(p) {
			return false
		}
		inside = true
	}
	return inside
}

func lastAddress(p netip.Prefix) netip.Addr {
	last := p.Addr().As4()
	hostBits := 32 - p.Bits()
	for i := 3; i >= 0 && hostBits > 0; i-- {
		n := min(hostBits, 8)
		last[i] |= byte(1<<n - 1)
		hostBits -= n
	}
	return netip.AddrFrom4(last)
}

func sameServices(a, b []Service) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ParseSignature accepts exactly
// "IPv4.Router=<IPv4>;IPv4.RouterHardwareAddress=<MAC>", in either order, each
// key once, with a canonical IPv4 address and a unicast six-byte MAC address.
// Anything else is rejected rather than partly understood.
func ParseSignature(signature string) (netip.Addr, net.HardwareAddr, error) {
	if signature == "" || len(signature) > 256 {
		return netip.Addr{}, nil, ErrUnavailable
	}
	parts := strings.Split(signature, ";")
	if len(parts) != 2 {
		return netip.Addr{}, nil, ErrUnavailable
	}
	var router netip.Addr
	var mac net.HardwareAddr
	for _, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok || value == "" {
			return netip.Addr{}, nil, ErrUnavailable
		}
		switch key {
		case "IPv4.Router":
			if router.IsValid() {
				return netip.Addr{}, nil, ErrUnavailable
			}
			a, err := netip.ParseAddr(value)
			if err != nil || !a.Is4() || a.String() != value {
				return netip.Addr{}, nil, ErrUnavailable
			}
			router = a
		case "IPv4.RouterHardwareAddress":
			if mac != nil {
				return netip.Addr{}, nil, ErrUnavailable
			}
			m, err := parseMAC(value)
			if err != nil {
				return netip.Addr{}, nil, err
			}
			mac = m
		default:
			return netip.Addr{}, nil, ErrUnavailable
		}
	}
	if !router.IsValid() || mac == nil {
		return netip.Addr{}, nil, ErrUnavailable
	}
	return router, mac, nil
}

// parseMAC accepts six colon-separated hex octets. macOS prints octets without
// leading zeros (for example "0:1b:2c:..."), so one or two digits are allowed.
func parseMAC(value string) (net.HardwareAddr, error) {
	octets := strings.Split(value, ":")
	if len(octets) != 6 {
		return nil, ErrUnavailable
	}
	mac := make(net.HardwareAddr, 6)
	zero := true
	for i, o := range octets {
		if len(o) < 1 || len(o) > 2 {
			return nil, ErrUnavailable
		}
		var b byte
		for _, c := range o {
			var d byte
			switch {
			case c >= '0' && c <= '9':
				d = byte(c - '0')
			case c >= 'a' && c <= 'f':
				d = byte(c-'a') + 10
			case c >= 'A' && c <= 'F':
				d = byte(c-'A') + 10
			default:
				return nil, ErrUnavailable
			}
			b = b<<4 | d
		}
		mac[i] = b
		zero = zero && b == 0
	}
	if zero || mac[0]&1 != 0 {
		return nil, ErrUnavailable
	}
	return mac, nil
}
