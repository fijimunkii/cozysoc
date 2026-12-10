package bonjournames

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/ipv4"
)

// ErrUnsupported means this platform has no listener.
var ErrUnsupported = errors.New("bonjour names are unsupported on this platform")

// Datagram is one received multicast DNS datagram with where it came from.
type Datagram struct {
	Source         netip.Addr
	InterfaceIndex int
	Data           []byte
}

var group = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251)}

// Listen joins the multicast DNS group on one interface and passes each
// datagram received on that interface to receive until ctx ends. Its socket
// is bound to the group address, so it receives only multicast datagrams and
// never the unicast replies meant for the system's own responder, with which
// it shares port 5353. It never writes: nothing is sent, and the group is
// joined only on iface.
func Listen(ctx context.Context, iface *net.Interface, receive func(Datagram)) error {
	if iface == nil || receive == nil {
		return errors.New("bonjour listener needs an interface and a receiver")
	}
	lc := net.ListenConfig{Control: shareSocket}
	conn, err := lc.ListenPacket(ctx, "udp4", "224.0.0.251:5353")
	if err != nil {
		return err
	}
	defer conn.Close()
	p := ipv4.NewPacketConn(conn)
	if err := p.JoinGroup(iface, group); err != nil {
		return err
	}
	defer func() { _ = p.LeaveGroup(iface, group) }()
	if err := p.SetControlMessage(ipv4.FlagInterface|ipv4.FlagSrc, true); err != nil {
		return err
	}
	buf := make([]byte, MaxDatagramBytes+1)
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		n, cm, src, err := p.ReadFrom(buf)
		if err != nil {
			var timeout net.Error
			if errors.As(err, &timeout) && timeout.Timeout() {
				continue
			}
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if n > MaxDatagramBytes || cm == nil || cm.IfIndex != iface.Index {
			continue
		}
		udp, ok := src.(*net.UDPAddr)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(udp.IP.To4())
		if !ok || udp.Port != 5353 {
			continue
		}
		receive(Datagram{Source: addr, InterfaceIndex: cm.IfIndex, Data: append([]byte(nil), buf[:n]...)})
	}
	return nil
}
