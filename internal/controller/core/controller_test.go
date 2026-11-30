package core

import (
	"context"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
)

// fakeClock separates the two readings the way a host does: time passing,
// awake or suspended, advances both, and a clock change moves only the wall.
type fakeClock struct {
	elapsed time.Duration
	wall    time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{elapsed: 1000 * time.Hour, wall: time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)}
}

func (f *fakeClock) hostClock() hostClock {
	return hostClock{Elapsed: func() time.Duration { return f.elapsed }, Wall: func() time.Time { return f.wall }}
}

func (f *fakeClock) pass(d time.Duration) {
	f.elapsed += d
	f.wall = f.wall.Add(d)
}

func (f *fakeClock) stepWall(d time.Duration) { f.wall = f.wall.Add(d) }

func fakeController(tick time.Duration) (*Controller, *fakeClock) {
	clock := newFakeClock()
	return newController("test", 1, tick, nil, clock.hostClock()), clock
}

func TestRecordTickDecidesAGapAtTheThreshold(t *testing.T) {
	controller, clock := fakeController(time.Second)

	clock.pass(3 * time.Second)
	controller.RecordTick()
	if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.LastGapAt != nil {
		t.Fatalf("an interval of exactly the threshold recorded a gap: %+v", got)
	}

	clock.pass(3*time.Second + time.Nanosecond)
	controller.RecordTick()
	got := controller.Health()
	if got.State != "ok" || got.GapCount != 1 || got.LastGapAt == nil || !got.LastGapAt.Equal(clock.wall) || !got.LastTickAt.Equal(clock.wall) {
		t.Fatalf("an interval one nanosecond over the threshold was not recorded: %+v", got)
	}

	clock.pass(time.Second)
	controller.RecordTick()
	if got := controller.Health(); got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(clock.wall.Add(-time.Second)) {
		t.Fatalf("the following on-time tick changed the gap record: %+v", got)
	}
}

func TestHostSuspendIsAGapWhateverTheWallClockDoes(t *testing.T) {
	for name, correction := range map[string]time.Duration{
		"wall clock kept time":       0,
		"wall clock set back as far": -time.Hour,
		"wall clock set back more":   -3 * time.Hour,
		"wall clock set forward":     5 * time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			clock.pass(time.Second)
			controller.RecordTick()

			clock.pass(time.Hour)
			clock.stepWall(correction)
			if got := controller.Health(); got.State != "degraded" || got.GapCount != 0 {
				t.Fatalf("a resumed controller looked healthy before its next tick: %+v", got)
			}
			controller.RecordTick()
			got := controller.Health()
			if got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(clock.wall) {
				t.Fatalf("suspend was hidden or misdated: %+v at %s", got, clock.wall)
			}
		})
	}
}

func TestWallClockStepAloneIsNotAGap(t *testing.T) {
	for name, step := range map[string]time.Duration{"forward": 6 * time.Hour, "backward": -6 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			clock.pass(time.Second)
			controller.RecordTick()

			clock.stepWall(step)
			if got := controller.Health(); got.State != "ok" || got.GapCount != 0 {
				t.Fatalf("a clock step looked like a stalled ticker: %+v", got)
			}
			clock.pass(time.Second)
			controller.RecordTick()
			if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.LastGapAt != nil || !got.LastTickAt.Equal(clock.wall) {
				t.Fatalf("a clock step was recorded as a gap: %+v", got)
			}
		})
	}
}

// Labels are derived when read, so a gap recorded before the wall clock was
// set back is never reported as ending in the future.
func TestGapLabelsFollowTheCurrentWallClock(t *testing.T) {
	controller, clock := fakeController(time.Second)
	clock.pass(time.Hour)
	controller.RecordTick()
	clock.pass(10 * time.Second)

	for _, step := range []time.Duration{0, -2 * time.Hour, 5 * time.Hour} {
		clock.stepWall(step)
		got := controller.Health()
		if !got.LastGapAt.Equal(clock.wall.Add(-10*time.Second)) || !got.LastTickAt.Equal(clock.wall.Add(-10*time.Second)) || got.LastGapAt.After(clock.wall) {
			t.Fatalf("after a %s step the gap label left the current timeline: %+v at %s", step, got, clock.wall)
		}
		if got.LastGapAt.Location() != time.UTC {
			t.Fatalf("label is not UTC: %s", got.LastGapAt)
		}
	}
}

func TestStartMeasuresTheFirstIntervalFromStart(t *testing.T) {
	controller, clock := fakeController(time.Hour)
	clock.pass(10 * time.Hour) // Startup work between construction and Start.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controller.Start(ctx)

	clock.pass(time.Hour)
	controller.RecordTick()
	if got := controller.Health(); got.GapCount != 0 || got.State != "ok" {
		t.Fatalf("time before Start was recorded as a gap: %+v", got)
	}
}

func TestTickReadingThatDoesNotAdvanceIsIgnored(t *testing.T) {
	controller, clock := fakeController(time.Second)
	clock.pass(time.Second)
	controller.RecordTick()
	latest := controller.Health().LastTickAt

	clock.elapsed -= 5 * time.Second // A reading from before the latest tick.
	controller.RecordTick()
	clock.elapsed += 5 * time.Second
	if got := controller.Health(); got.GapCount != 0 || !got.LastTickAt.Equal(latest) {
		t.Fatalf("an earlier reading moved the latest tick: %+v", got)
	}

	clock.pass(3 * time.Second)
	controller.RecordTick()
	if got := controller.Health(); got.GapCount != 0 {
		t.Fatalf("an ignored reading later produced a gap: %+v", got)
	}
}

func TestStatusSeparatesAPIVersionFromControllerVersion(t *testing.T) {
	controller := New("v0.1-test", 2, time.Second, nil)
	status := controller.Status()
	if status.APIVersion != 1 || status.ControllerVersion != "v0.1-test" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Transport != "unix" || status.ConfigSchemaVersion != 2 {
		t.Fatalf("unexpected status contract: %+v", status)
	}
}

func TestCapabilitiesExposeCatalogWithoutRestoringVerification(t *testing.T) {
	registry, err := capability.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	instances, err := capability.NewInstances(registry, []capability.Configuration{
		{ID: "device-watch", Ownership: capability.OwnershipBuiltin, Desired: capability.DesiredDisabled},
	})
	if err != nil {
		t.Fatal(err)
	}
	controller := New("test", 2, time.Second, instances)
	list := controller.Capabilities()
	if list.CatalogSchemaVersion != capability.SchemaVersion || len(list.Capabilities) != len(registry.List()) {
		t.Fatalf("unexpected capability list: %+v", list)
	}
	for _, item := range list.Capabilities {
		if item.State.Verification != capability.VerificationUnverified {
			t.Fatalf("capability verification was restored from configuration: %+v", item)
		}
	}
}
