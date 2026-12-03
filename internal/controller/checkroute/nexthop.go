package checkroute

import (
	"context"
	"net/netip"
)

// Hop is the kernel's current route to one destination: the interface it
// leaves through and its next hop. Gateway is invalid for an on-link
// destination.
type Hop struct {
	InterfaceName  string
	InterfaceIndex int
	Gateway        netip.Addr
}

// RouteReader reads the unscoped route to a destination and the route an
// interface-bound socket on scope would use. It sends no packets.
type RouteReader interface {
	Route(ctx context.Context, target netip.Addr, scope int) (unscoped, scoped Hop, err error)
}

type routeReader struct {
	lookup func(context.Context, netip.Addr) (observedRoute, error)
	scoped func(context.Context, netip.Addr, int) (observedRoute, error)
}

func (r routeReader) Route(ctx context.Context, target netip.Addr, scope int) (Hop, Hop, error) {
	if ctx.Err() != nil {
		return Hop{}, Hop{}, ctx.Err()
	}
	if r.lookup == nil || r.scoped == nil {
		return Hop{}, Hop{}, ErrUnsupported
	}
	if !target.Is4() || scope < 1 {
		return Hop{}, Hop{}, ErrMismatch
	}
	u, err := r.lookup(ctx, target)
	if err != nil {
		return Hop{}, Hop{}, err
	}
	s, err := r.scoped(ctx, target, scope)
	if err != nil {
		return Hop{}, Hop{}, err
	}
	return hopFrom(u), hopFrom(s), nil
}

func hopFrom(r observedRoute) Hop {
	return Hop{InterfaceName: r.name, InterfaceIndex: r.index, Gateway: r.gateway}
}
