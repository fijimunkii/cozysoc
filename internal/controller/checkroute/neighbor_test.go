package checkroute

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestNeighborAcceptsOnlyTheOnLinkHostEntry(t *testing.T) {
	target := netip.MustParseAddr("192.168.1.1")
	good := observedRoute{destination: netip.PrefixFrom(target, 32), source: netip.MustParseAddr("192.168.1.218"), name: "en0", index: 11, linkIndex: 11, linkAddress: []byte{0xa4, 0x2b, 0xb0, 1, 2, 3}, llinfo: true}
	lookup := func(r observedRoute) func(context.Context, netip.Addr) (observedRoute, error) {
		return func(context.Context, netip.Addr) (observedRoute, error) { return r, nil }
	}
	mac, err := neighborReader{lookup: lookup(good)}.Neighbor(context.Background(), "en0", 11, target)
	if err != nil || mac.String() != "a4:2b:b0:01:02:03" {
		t.Fatalf("Neighbor = %v, %v", mac, err)
	}
	for name, mutate := range map[string]func(*observedRoute){
		"other interface":  func(r *observedRoute) { r.name, r.index, r.linkIndex = "en1", 12, 12 },
		"via a gateway":    func(r *observedRoute) { r.gateway = netip.MustParseAddr("192.168.1.254") },
		"subnet route":     func(r *observedRoute) { r.destination = netip.MustParsePrefix("192.168.1.0/24") },
		"not a neighbor":   func(r *observedRoute) { r.llinfo = false },
		"no address":       func(r *observedRoute) { r.linkAddress = nil },
		"short address":    func(r *observedRoute) { r.linkAddress = r.linkAddress[:4] },
		"multicast":        func(r *observedRoute) { r.linkAddress = []byte{1, 0, 0x5e, 0, 0, 1} },
		"all zero":         func(r *observedRoute) { r.linkAddress = make([]byte, 6) },
		"link index other": func(r *observedRoute) { r.linkIndex = 12 },
	} {
		r := good
		r.linkAddress = append([]byte(nil), good.linkAddress...)
		mutate(&r)
		if _, err := (neighborReader{lookup: lookup(r)}).Neighbor(context.Background(), "en0", 11, target); !errors.Is(err, ErrMismatch) {
			t.Errorf("%s: err = %v; want ErrMismatch", name, err)
		}
	}
	for _, bad := range []netip.Addr{netip.MustParseAddr("fe80::1"), netip.MustParseAddr("224.0.0.1"), netip.MustParseAddr("0.0.0.1")} {
		if _, err := (neighborReader{lookup: lookup(good)}).Neighbor(context.Background(), "en0", 11, bad); !errors.Is(err, ErrMismatch) {
			t.Errorf("%v: err = %v; want ErrMismatch", bad, err)
		}
	}
	if _, err := (neighborReader{}).Neighbor(context.Background(), "en0", 11, target); !errors.Is(err, ErrUnsupported) {
		t.Errorf("no lookup: err = %v", err)
	}
}
