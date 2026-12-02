package gatewayicmp

import (
	"context"
	"errors"
	"testing"
	"time"
)

// guardedFixture is fixture with lookups that tolerate a Guard (a func, which
// reflect.DeepEqual never treats as equal).
func guardedFixture(t *testing.T, guard func(context.Context) error) (*Sender, Request, *fakeSocket) {
	t.Helper()
	s, r, conn, now, _ := fixture(t)
	r.Guard = guard
	conn.r = r
	s.lookup = func(ctx context.Context, req Request) (routeEvidence, error) {
		return routeEvidence{name: r.Plan.Binding.InterfaceName, index: r.Plan.Binding.InterfaceIndex, source: r.Source,
			observedAt: *now, freshUntil: now.Add(30 * time.Second)}, nil
	}
	s.open = func(ctx context.Context, req Request) (socket, error) { return conn, ctx.Err() }
	return s, r, conn
}

func TestGuardRunsWithEveryRouteCheckAndOnceMoreBeforeCompletion(t *testing.T) {
	calls := 0
	s, r, conn := guardedFixture(t, func(context.Context) error { calls++; return nil })
	got, err := s.Measure(context.Background(), r)
	if err != nil || !got.Complete || len(conn.sends) != 3 {
		t.Fatalf("guarded sample = %+v, %v", got, err)
	}
	// One check before the socket, one before each of three sends, one final.
	if calls != 5 {
		t.Fatalf("guard calls = %d; want 5", calls)
	}
}

func TestFailingGuardStopsSendsAndLeavesTheSampleIncomplete(t *testing.T) {
	for _, failOn := range []int{1, 2, 3, 5} {
		calls := 0
		s, r, conn := guardedFixture(t, func(context.Context) error {
			calls++
			if calls == failOn {
				return errors.New("attachment changed")
			}
			return nil
		})
		got, err := s.Measure(context.Background(), r)
		if !errors.Is(err, ErrBinding) || got.Complete || got.MeanRTT != nil {
			t.Fatalf("fail on check %d: sample %+v, err %v", failOn, got, err)
		}
		if want := max(0, min(failOn-2, 3)); len(conn.sends) != want {
			t.Fatalf("fail on check %d: %d sends; want %d", failOn, len(conn.sends), want)
		}
	}
}

func TestUnguardedRunsKeepTheirChecks(t *testing.T) {
	s, r, _, _, lookups := fixture(t)
	if _, err := s.Measure(context.Background(), r); err != nil || *lookups != 4 {
		t.Fatalf("unguarded run: err %v, lookups %d; want 4", err, *lookups)
	}
}

func TestGuardKeepsCancellationDistinct(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, r, conn := guardedFixture(t, func(ctx context.Context) error { cancel(); return ctx.Err() })
	got, err := s.Measure(ctx, r)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrBinding) || got.Complete || len(conn.sends) != 0 {
		t.Fatalf("canceled guard: sample %+v, err %v", got, err)
	}
}
