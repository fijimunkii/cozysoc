package resolverudp

import (
	"context"
	"errors"
	"testing"
	"time"

	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
)

func TestGuardJoinsEveryRouteCheckIncludingAfterTheLastReceive(t *testing.T) {
	for _, answer := range []bool{false, true} {
		s, f, r, now := fixture(t)
		if answer {
			f.receiveFunc = func() (datagram, error) { *now = now.Add(time.Millisecond); return reply(f, r), nil }
		}
		calls := 0
		r.Selection.Guard = func(context.Context) error { calls++; return nil }
		m, err := s.ExecuteResolver(deadline(t), r)
		if err != nil || f.sends != 1 || calls != 3 {
			t.Fatalf("answer=%v: %+v, %v, guard calls %d; want 3", answer, m, err, calls)
		}
	}
}

func TestFailingGuardNeverYieldsAUsableResult(t *testing.T) {
	for _, failOn := range []int{1, 2, 3} {
		for _, answer := range []bool{false, true} {
			s, f, r, now := fixture(t)
			if answer {
				f.receiveFunc = func() (datagram, error) { *now = now.Add(time.Millisecond); return reply(f, r), nil }
			}
			calls := 0
			r.Selection.Guard = func(context.Context) error {
				calls++
				if calls == failOn {
					return errors.New("attachment changed")
				}
				return nil
			}
			m, err := s.ExecuteResolver(deadline(t), r)
			if !errors.Is(err, ErrBinding) || m.Exchange == nq.DNSTimeout || m.Exchange == nq.DNSResponseReceived || m.Reply != nil {
				t.Fatalf("fail on %d, answer=%v: %+v, %v", failOn, answer, m, err)
			}
			if wantSends := map[int]int{1: 0, 2: 0, 3: 1}[failOn]; f.sends != wantSends {
				t.Fatalf("fail on %d: %d sends; want %d", failOn, f.sends, wantSends)
			}
		}
	}
}
