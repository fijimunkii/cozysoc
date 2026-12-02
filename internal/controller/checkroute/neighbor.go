package checkroute

import (
	"context"
	"net"
	"net/netip"

	"github.com/fijimunkii/cozysoc/internal/controller/checkbinding"
)

// NeighborReader reads the kernel's link-layer (neighbor) entry for one IPv4
// address on one interface. It sends no packets and never asks the kernel to
// resolve an address it does not already know.
type NeighborReader interface {
	Neighbor(ctx context.Context, interfaceName string, interfaceIndex int, target netip.Addr) (net.HardwareAddr, error)
}

type neighborReader struct {
	lookup func(context.Context, netip.Addr) (observedRoute, error)
}

func (n neighborReader) Neighbor(ctx context.Context, interfaceName string, interfaceIndex int, target netip.Addr) (net.HardwareAddr, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if n.lookup == nil {
		return nil, ErrUnsupported
	}
	if !target.Is4() || !checkbinding.EligibleHost(target) || interfaceName == "" || interfaceIndex < 1 {
		return nil, ErrMismatch
	}
	r, err := n.lookup(ctx, target)
	if err != nil {
		return nil, err
	}
	return neighborFrom(r, interfaceName, interfaceIndex, target)
}

// neighborFrom accepts only the kernel's on-link host entry for target on the
// expected interface, with a usable unicast Ethernet address.
func neighborFrom(r observedRoute, interfaceName string, interfaceIndex int, target netip.Addr) (net.HardwareAddr, error) {
	if r.name != interfaceName || r.index != interfaceIndex || r.gateway.IsValid() || r.linkIndex != interfaceIndex ||
		!r.llinfo || r.destination != netip.PrefixFrom(target, 32) {
		return nil, ErrMismatch
	}
	if len(r.linkAddress) != 6 || r.linkAddress[0]&1 != 0 {
		return nil, ErrMismatch
	}
	zero := true
	for _, b := range r.linkAddress {
		zero = zero && b == 0
	}
	if zero {
		return nil, ErrMismatch
	}
	return net.HardwareAddr(append([]byte(nil), r.linkAddress...)), nil
}
