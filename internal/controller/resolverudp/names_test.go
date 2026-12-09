package resolverudp

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
	"golang.org/x/net/dns/dnsmessage"
)

var (
	nameSource = netip.MustParseAddr("192.168.1.20")
	nameRouter = netip.MustParseAddr("192.168.1.1")
	nameDevice = netip.MustParseAddr("192.168.1.161")
)

func nameFixture(t *testing.T) (*NameSender, *fakeSocket, *binding, *time.Time, NameLookup) {
	t.Helper()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	f := &fakeSocket{attempt: true, readErr: errWouldBlock}
	var bound binding
	s := &NameSender{now: func() time.Time { return now }, random: strings.NewReader("\x12\x34\x56\x78"),
		wait: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
		open: func(_ context.Context, b binding, port uint16) (socket, error) {
			bound = b
			f.port = port
			return f, nil
		}}
	l := NameLookup{Source: nameSource, Interface: 7, Router: nameRouter, Address: nameDevice, Guard: func(context.Context) error { return nil }, Current: func() bool { return true }}
	return s, f, &bound, &now, l
}

func nameCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func ptrAnswer(t *testing.T, packet []byte, target string, rcode dnsmessage.RCode) []byte {
	t.Helper()
	var q dnsmessage.Message
	if err := q.Unpack(packet); err != nil {
		t.Fatal(err)
	}
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true, RecursionDesired: true, RCode: rcode}, Questions: q.Questions}
	if target != "" {
		m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Class: dnsmessage.ClassINET},
			Body: &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName(target)}}}
	}
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNameLookupLearnsALabel(t *testing.T) {
	s, f, bound, _, l := nameFixture(t)
	guards := 0
	l.Guard = func(context.Context) error { guards++; return nil }
	sent := false
	f.receiveFunc = func() (datagram, error) {
		if !sent {
			sent = true
			return datagram{}, errWouldBlock
		}
		return datagram{data: ptrAnswer(t, f.packet, "Living-Room.lan.", dnsmessage.RCodeSuccess), peer: netip.AddrPortFrom(nameRouter, 53), local: nameSource, index: 7}, nil
	}
	got, err := s.Lookup(nameCtx(t), l)
	if err != nil || !got.Sent || got.Outcome != resolverwire.PTRName || got.Label != "Living-Room" {
		t.Fatalf("got %+v %v", got, err)
	}
	if guards != 3 || f.sends != 1 || f.closes != 1 || f.verifies < 2 {
		t.Fatalf("guards %d sends %d closes %d verifies %d", guards, f.sends, f.closes, f.verifies)
	}
	if bound.source != nameSource || bound.index != 7 || bound.endpoint != netip.AddrPortFrom(nameRouter, 53) || !bound.allow(f.packet) || bound.allow(append(f.packet, 0)) || !bound.current() {
		t.Fatalf("socket bound to %+v", bound)
	}
	if f.port < 49152 {
		t.Fatalf("port %d", f.port)
	}
}

func TestNameLookupIgnoresStrayDatagrams(t *testing.T) {
	s, f, _, _, l := nameFixture(t)
	n := 0
	f.receiveFunc = func() (datagram, error) {
		n++
		good := ptrAnswer(t, f.packet, "tv.", dnsmessage.RCodeSuccess)
		switch n {
		case 1:
			return datagram{data: good, peer: netip.MustParseAddrPort("192.168.1.66:53"), local: nameSource, index: 7}, nil
		case 2:
			return datagram{data: good, peer: netip.AddrPortFrom(nameRouter, 53), local: nameSource, index: 8}, nil
		case 3:
			return datagram{data: good, peer: netip.AddrPortFrom(nameRouter, 53), local: netip.MustParseAddr("192.168.1.21"), index: 7}, nil
		case 4:
			return datagram{data: good, peer: netip.AddrPortFrom(nameRouter, 53), local: nameSource, index: 7, truncated: true}, nil
		case 5:
			return datagram{data: []byte("junk"), peer: netip.AddrPortFrom(nameRouter, 53), local: nameSource, index: 7}, nil
		}
		return datagram{data: ptrAnswer(t, f.packet, "", dnsmessage.RCodeNameError), peer: netip.AddrPortFrom(nameRouter, 53), local: nameSource, index: 7}, nil
	}
	got, err := s.Lookup(nameCtx(t), l)
	if err != nil || got.Outcome != resolverwire.PTRNoName || n != 6 {
		t.Fatalf("got %+v %v after %d reads", got, err, n)
	}
}

func TestNameLookupTimesOutAsNoAnswer(t *testing.T) {
	s, f, _, now, l := nameFixture(t)
	start := *now
	got, err := s.Lookup(nameCtx(t), l)
	if err != nil || !got.Sent || got.Outcome != resolverwire.PTRNoAnswer || now.Sub(start) < NameExchangeTimeout || f.closes != 1 {
		t.Fatalf("got %+v %v after %v", got, err, now.Sub(start))
	}
}

func TestNameLookupGuardFailures(t *testing.T) {
	for _, failAt := range []int{1, 2, 3} {
		s, f, _, _, l := nameFixture(t)
		calls := 0
		l.Guard = func(context.Context) error {
			calls++
			if calls == failAt {
				return errors.New("attachment changed")
			}
			return nil
		}
		got, err := s.Lookup(nameCtx(t), l)
		if !errors.Is(err, ErrBinding) || got.Outcome != resolverwire.PTRNoAnswer || got.Label != "" {
			t.Fatalf("guard %d: got %+v %v", failAt, got, err)
		}
		if failAt == 1 && f.sends != 0 {
			t.Fatalf("sent after the first guard failed")
		}
		if failAt == 2 && f.sends != 0 {
			t.Fatalf("sent after the guard after open failed")
		}
	}
}

func TestNameLookupRefusesBadRequests(t *testing.T) {
	s, f, _, _, l := nameFixture(t)
	bad := []NameLookup{
		{Source: nameSource, Interface: 7, Router: nameRouter, Address: nameDevice},
		{Source: nameSource, Interface: 7, Router: nameRouter, Address: nameDevice, Guard: l.Guard},
		{Source: nameSource, Interface: 0, Router: nameRouter, Address: nameDevice, Guard: l.Guard, Current: l.Current},
		{Source: nameSource, Interface: 7, Router: nameRouter, Address: nameSource, Guard: l.Guard, Current: l.Current},
		{Source: nameSource, Interface: 7, Router: netip.MustParseAddr("fe80::1"), Address: nameDevice, Guard: l.Guard, Current: l.Current},
		{Source: nameSource, Interface: 7, Router: nameRouter, Address: netip.MustParseAddr("224.0.0.1"), Guard: l.Guard, Current: l.Current},
	}
	for i, b := range bad {
		if _, err := s.Lookup(nameCtx(t), b); !errors.Is(err, ErrBinding) {
			t.Errorf("%d: %v", i, err)
		}
	}
	if _, err := s.Lookup(context.Background(), l); !errors.Is(err, ErrBinding) {
		t.Errorf("no deadline: %v", err)
	}
	if f.sends != 0 {
		t.Fatal("sent for a refused request")
	}
}

func TestNameLookupReportsSendFailure(t *testing.T) {
	s, f, _, _, l := nameFixture(t)
	f.sendErr = errors.New("no route")
	got, err := s.Lookup(nameCtx(t), l)
	if err == nil || !got.Sent || got.Accepted || got.Outcome != resolverwire.PTRNoAnswer {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestNameLookupSocketRefusesASendPastTheSuspendAwareDeadline(t *testing.T) {
	s, _, bound, _, l := nameFixture(t)
	past := false
	l.Current = func() bool { return !past }
	if _, err := s.Lookup(nameCtx(t), l); err != nil {
		t.Fatal(err)
	}
	past = true
	if bound.current() {
		t.Fatal("the socket would still send after the cycle deadline")
	}
}
