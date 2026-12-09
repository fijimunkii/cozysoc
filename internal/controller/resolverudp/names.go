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
	packet := query.Bytes()
	port := uint16(49152) + (binary.BigEndian.Uint16(entropy[2:]) & 16383)
	if e := guard(); e != nil {
		return answer, e
	}
	conn, e := s.open(ctx, binding{source: l.Source, index: l.Interface, endpoint: query.Endpoint(),
		current: func() bool { return time.Now().Before(deadline) && l.Current() },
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
		if d.truncated || d.local != l.Source || d.index != l.Interface {
			continue
		}
		outcome, label, e := query.MatchPTR(d.peer, d.data)
		if e != nil {
			continue
		}
		return finish(outcome, label)
	}
}
