package resolverudp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
)

// Router names (ADR 0013) reuse this package's bound socket for one reverse
// lookup at a time. Only the automatic-checks scheduler calls it, inside a
// cycle admitted under the standing authorization, with that cycle's guard.

const (
	// NameExchangeTimeout is how long one question waits for its reply.
	NameExchangeTimeout = 2 * time.Second
	// NameOperationTimeout is the time a cycle must have left to admit a
	// question: its exchange plus the guards and socket setup around it.
	NameOperationTimeout = 3 * time.Second

	nameMaxDatagrams = 16
	nameMaxReads     = 512
)

// NameLookup is one admitted reverse lookup. Every field is required.
type NameLookup struct {
	// Source is the enrolled interface's address, from route inspection.
	Source netip.Addr
	// Interface is the enrolled interface's index.
	Interface int
	// Router is the approved router; the question goes to its port 53.
	Router netip.Addr
	// Address is the device address the question asks about.
	Address netip.Addr
	// Guard is the cycle's ADR 0008 guard. It runs before the question is
	// sent and again before any outcome counts.
	Guard func(context.Context) error
	// Current reports, on the suspend-aware clock, whether the cycle's
	// deadline is still ahead. The socket checks it immediately before its
	// send, after any sleep during the guard or socket checks.
	Current func() bool
}

// NameAnswer is what one lookup learned. Sent reports whether a send was
// attempted; it is not proof of delivery.
type NameAnswer struct {
	Sent bool
	// Accepted reports that the kernel accepted the datagram for sending.
	Accepted bool
	Outcome  resolverwire.PTROutcome
	Label    string
}

// NameSender sends at most one reverse lookup at a time.
type NameSender struct {
	busy   atomic.Bool
	open   func(context.Context, binding, uint16) (socket, error)
	now    func() time.Time
	wait   func(context.Context, time.Duration) error
	random io.Reader
}

// NewNameSender creates no socket and sends nothing.
func NewNameSender() *NameSender {
	return &NameSender{open: openBound, now: time.Now, wait: waitContext, random: rand.Reader}
}

func validLookup(l NameLookup) bool {
	usable := func(a netip.Addr) bool {
		return a.Is4() && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLoopback() && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
	}
	return usable(l.Source) && usable(l.Router) && usable(l.Address) && l.Interface > 0 && l.Guard != nil && l.Current != nil &&
		l.Address != l.Source && l.Router != l.Source
}

// Lookup asks the router for the PTR record of l.Address. A guard failure,
// cancellation or transport fault ends it with an error and no outcome; a
// reply that never arrives is PTRNoAnswer.
func (s *NameSender) Lookup(ctx context.Context, l NameLookup) (answer NameAnswer, err error) {
	if e := contextError(ctx); e != nil {
		return answer, e
	}
	deadline, ok := ctx.Deadline()
	if !ok || !validLookup(l) {
		return answer, ErrBinding
	}
	if s == nil || s.open == nil || s.now == nil || s.wait == nil || s.random == nil {
		return answer, ErrUnavailable
	}
	if !s.busy.CompareAndSwap(false, true) {
		return answer, ErrBusy
	}
	defer s.busy.Store(false)
	guard := func() error {
		if e := l.Guard(ctx); e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrBinding
		}
		return contextError(ctx)
	}
	var entropy [4]byte
	if _, e := io.ReadFull(s.random, entropy[:]); e != nil {
		return answer, ErrUnavailable
	}
	query, e := resolverwire.NewPTRQuery(netip.AddrPortFrom(l.Router, 53), l.Address, binary.BigEndian.Uint16(entropy[:2]))
	if e != nil {
		return answer, ErrBinding
	}
	port := uint16(49152) + (binary.BigEndian.Uint16(entropy[2:]) & 16383)
	return s.exchange(ctx, deadline, l.Source, l.Interface, query.Endpoint(), query.Bytes(), port, guard, l.Current, query.MatchPTR)
}

// DeviceQuestion is one admitted question to a device about its own name
// (ADR 0015): a unicast multicast-DNS question sent to the device's own
// address, port 5353, from an ephemeral port. Every field is required.
type DeviceQuestion struct {
	// Source is this Mac's address on the enrolled interface.
	Source netip.Addr
	// Interface is the enrolled interface's index.
	Interface int
	// Endpoint is the device's address and port 5353.
	Endpoint netip.AddrPort
	// Packet is the question, sent exactly as given.
	Packet []byte
	// Match reads one reply datagram: the name, or answered false for a
	// conclusive reply without one; an error for a datagram that is not
	// this question's reply.
	Match func(peer netip.AddrPort, packet []byte) (name string, answered bool, err error)
	// Guard runs before the question is sent and again before any outcome
	// counts.
	Guard func(context.Context) error
	// Current reports whether the question is still wanted; the socket
	// checks it immediately before its send.
	Current func() bool
}

// DeviceAnswer is what one question learned. Sent reports whether a send was
// attempted; it is not proof of delivery.
type DeviceAnswer struct {
	Sent     bool
	Accepted bool
	// Name is the device's name for itself, empty when it gave none.
	Name string
}

// Ask sends one question to a device about its own name. A guard failure,
// cancellation or transport fault ends it with an error and no name; a reply
// that never arrives leaves Name empty.
func (s *NameSender) Ask(ctx context.Context, q DeviceQuestion) (DeviceAnswer, error) {
	var answer DeviceAnswer
	if e := contextError(ctx); e != nil {
		return answer, e
	}
	deadline, ok := ctx.Deadline()
	usable := func(a netip.Addr) bool {
		return a.Is4() && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLoopback() && a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
	}
	if !ok || !usable(q.Source) || !usable(q.Endpoint.Addr()) || q.Endpoint.Port() != 5353 || q.Endpoint.Addr() == q.Source ||
		q.Interface <= 0 || len(q.Packet) == 0 || len(q.Packet) > 512 || q.Match == nil || q.Guard == nil || q.Current == nil {
		return answer, ErrBinding
	}
	if s == nil || s.open == nil || s.now == nil || s.wait == nil || s.random == nil {
		return answer, ErrUnavailable
	}
	if !s.busy.CompareAndSwap(false, true) {
		return answer, ErrBusy
	}
	defer s.busy.Store(false)
	guard := func() error {
		if e := q.Guard(ctx); e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return ErrBinding
		}
		return contextError(ctx)
	}
	var entropy [2]byte
	if _, e := io.ReadFull(s.random, entropy[:]); e != nil {
		return answer, ErrUnavailable
	}
	// An ephemeral source port, never 5353, asks for a plain unicast reply.
	port := uint16(49152) + (binary.BigEndian.Uint16(entropy[:]) & 16383)
	match := func(peer netip.AddrPort, data []byte) (resolverwire.PTROutcome, string, error) {
		name, answered, err := q.Match(peer, data)
		switch {
		case err != nil:
			return resolverwire.PTRNoAnswer, "", err
		case !answered:
			return resolverwire.PTRNoName, "", nil
		}
		return resolverwire.PTRName, name, nil
	}
	got, err := s.exchange(ctx, deadline, q.Source, q.Interface, q.Endpoint, append([]byte(nil), q.Packet...), port, guard, q.Current, match)
	answer = DeviceAnswer{Sent: got.Sent, Accepted: got.Accepted}
	if err == nil && got.Outcome == resolverwire.PTRName {
		answer.Name = got.Label
	}
	return answer, err
}

// exchange sends packet once from port on the bound interface to endpoint
// and reads replies until match accepts one or NameExchangeTimeout passes.
func (s *NameSender) exchange(ctx context.Context, deadline time.Time, source netip.Addr, index int, endpoint netip.AddrPort, packet []byte, port uint16,
	guard func() error, current func() bool, match func(netip.AddrPort, []byte) (resolverwire.PTROutcome, string, error)) (answer NameAnswer, err error) {
	if e := guard(); e != nil {
		return answer, e
	}
	conn, e := s.open(ctx, binding{source: source, index: index, endpoint: endpoint,
		current: func() bool { return time.Now().Before(deadline) && current() },
		allow:   func(b []byte) bool { return bytes.Equal(b, packet) }}, port)
	if e != nil {
		return answer, safeError(e)
	}
	if conn == nil {
		return answer, ErrUnavailable
	}
	defer func() {
		if e := conn.close(); e != nil && err == nil {
			err = ErrUnavailable
		}
	}()
	if e := guard(); e != nil {
		return answer, e
	}
	if e := conn.verify(ctx); e != nil {
		return answer, safeError(e)
	}
	sentAt := s.now()
	attempted, sendErr := conn.send(ctx, packet)
	answer.Sent, answer.Accepted = attempted, attempted && sendErr == nil
	if sendErr != nil {
		return answer, safeError(sendErr)
	}
	if !attempted {
		return answer, ErrUnavailable
	}
	finish := func(outcome resolverwire.PTROutcome, label string) (NameAnswer, error) {
		if e := guard(); e != nil {
			return NameAnswer{Sent: true, Accepted: true}, e
		}
		if e := conn.verify(ctx); e != nil {
			return NameAnswer{Sent: true, Accepted: true}, safeError(e)
		}
		return NameAnswer{Sent: true, Accepted: true, Outcome: outcome, Label: label}, nil
	}
	received, reads := 0, 0
	for {
		now := s.now()
		elapsed := now.Sub(sentAt)
		if elapsed < 0 {
			return answer, ErrClock
		}
		if elapsed >= NameExchangeTimeout {
			return finish(resolverwire.PTRNoAnswer, "")
		}
		if received >= nameMaxDatagrams || reads >= nameMaxReads {
			return answer, ErrReceiveBudget
		}
		reads++
		d, readErr := conn.receive(ctx)
		if errors.Is(readErr, errWouldBlock) {
			if e := s.wait(ctx, min(10*time.Millisecond, NameExchangeTimeout-elapsed)); e != nil {
				return answer, safeError(e)
			}
			continue
		}
		if readErr != nil {
			return answer, safeError(readErr)
		}
		received++
		if s.now().Sub(sentAt) >= NameExchangeTimeout {
			continue
		}
		if d.truncated || d.local != source || d.index != index {
			continue
		}
		outcome, label, e := match(d.peer, d.data)
		if e != nil {
			continue
		}
		return finish(outcome, label)
	}
}
