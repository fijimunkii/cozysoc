package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
)

// fakeClock separates the two readings the way a host does: time passing,
// awake or suspended, advances both, and a clock change moves only the wall.
type fakeClock struct {
	elapsed    time.Duration
	wall       time.Time
	running    time.Duration // Time the process saw pass, suspends aside.
	unreadable bool          // The Elapsed clock cannot be read; time still passes.
}

func newFakeClock() *fakeClock {
	return &fakeClock{elapsed: 1000 * time.Hour, wall: time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)}
}

func (f *fakeClock) hostClock() hostClock {
	return hostClock{
		Elapsed: func() (time.Duration, bool) {
			if f.unreadable {
				return 0, false
			}
			return f.elapsed, true
		},
		Wall:    func() time.Time { return f.wall },
		Running: func() time.Duration { return f.running },
	}
}

func (f *fakeClock) pass(d time.Duration) {
	f.elapsed += d
	f.wall = f.wall.Add(d)
	f.running += d
}

func (f *fakeClock) stepWall(d time.Duration) { f.wall = f.wall.Add(d) }

// stall passes d while the Elapsed clock stands still: a clock that stopped.
func (f *fakeClock) stall(d time.Duration) {
	f.wall = f.wall.Add(d)
	f.running += d
}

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
			// The controller is running when it answers, so a read before the
			// next tick closes the gap itself.
			got := controller.Health()
			if got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(clock.wall) {
				t.Fatalf("suspend was hidden or misdated: %+v at %s", got, clock.wall)
			}
			// The next tick reads the same instant: one tick, not a fault.
			controller.RecordTick()
			if got := controller.Health(); got.State != "ok" || got.GapCount != 1 {
				t.Fatalf("the tick after a read that closed the gap: %+v", got)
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
	clock.pass(2 * time.Second) // Within the threshold, so reads record nothing.

	for _, step := range []time.Duration{0, -2 * time.Hour, 5 * time.Hour} {
		clock.stepWall(step)
		got := controller.Health()
		// The first read is itself a tick; later reads at the same instant
		// add nothing. Both labels move with the wall clock.
		if !got.LastGapAt.Equal(clock.wall.Add(-2*time.Second)) || !got.LastTickAt.Equal(clock.wall) || got.LastGapAt.After(clock.wall) {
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

// Health decides staleness on the same clock and at the same boundary as a
// tick does, before any tick has had the chance to record the gap.
// A baseline read at construction must not survive a Start that cannot read
// the clock: the first on-time tick would then be measured against it and
// record startup time as a missed-ticker gap.
func TestStartThatCannotReadTheClockDropsTheConstructionBaseline(t *testing.T) {
	// An hour interval keeps the real ticker from firing and reading the fake
	// clock while the test drives the ticks itself.
	controller, clock := fakeController(time.Hour)
	clock.pass(10 * time.Hour) // Startup work between construction and Start.
	clock.unreadable = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controller.Start(ctx)
	if got := controller.Health(); got.State != "degraded" || !got.LastTickAt.IsZero() {
		t.Fatalf("health after an unreadable Start = %+v", got)
	}

	clock.unreadable = false
	clock.pass(time.Hour)
	controller.RecordTick() // First readable tick: the baseline.
	if got := controller.Health(); got.GapCount != 0 || got.State != "ok" {
		t.Fatalf("startup before a readable baseline was recorded as a gap: %+v", got)
	}
	clock.pass(time.Hour)
	controller.RecordTick()
	if got := controller.Health(); got.GapCount != 0 || got.State != "ok" {
		t.Fatalf("on-time tick after the baseline = %+v", got)
	}
}

// The reverse order: a clock that could not be read at construction but can at
// Start has a baseline, so health is not left degraded until the first tick.
func TestStartThatCanReadTheClockClearsAConstructionFault(t *testing.T) {
	clock := newFakeClock()
	clock.unreadable = true
	controller := newController("test", 1, time.Hour, nil, clock.hostClock())
	if got := controller.Health(); got.State != "degraded" {
		t.Fatalf("health with no readable baseline = %+v", got)
	}
	clock.unreadable = false
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	controller.Start(ctx)
	if got := controller.Health(); got.State != "ok" || got.LastTickAt.IsZero() || got.GapCount != 0 {
		t.Fatalf("health after a readable Start = %+v", got)
	}
}

// Start takes effect once. A second call must not re-baseline: after a clock
// fault it would clear the fault on a reading that has not advanced, and with
// an unreadable clock it would drop the baseline that later ticks are measured
// against.
func TestStartTakesEffectOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Run("does not clear a clock fault", func(t *testing.T) {
		controller, clock := fakeController(time.Hour)
		controller.Start(ctx)
		clock.pass(time.Hour)
		controller.RecordTick()
		clock.stall(time.Hour)
		controller.RecordTick() // The clock did not advance: it stopped.
		controller.Start(ctx)
		if got := controller.Health(); got.State != "degraded" || !got.LastTickAt.IsZero() {
			t.Fatalf("a second Start cleared the clock fault: %+v", got)
		}
	})
	t.Run("does not drop the baseline", func(t *testing.T) {
		controller, clock := fakeController(time.Hour)
		controller.Start(ctx)
		clock.pass(time.Hour)
		controller.RecordTick()
		clock.unreadable = true
		controller.Start(ctx)
		clock.unreadable = false
		clock.pass(10 * time.Hour) // Longer than three intervals since the last tick.
		controller.RecordTick()
		if got := controller.Health(); got.GapCount != 1 || got.State != "ok" {
			t.Fatalf("a second Start hid a gap: %+v", got)
		}
	})
}

// While the latest tick could not read an advancing clock, the clock is known
// to be unreliable. Labels derived from it would track the wall clock and look
// current, so they are withheld along with the ok state.
func TestHealthPlacesNoTimesDuringAClockFault(t *testing.T) {
	controller, clock := fakeController(2 * time.Second)
	clock.pass(2 * time.Second)
	controller.RecordTick()
	clock.pass(20 * time.Second)
	controller.RecordTick() // One recorded gap, so last_gap_at exists.
	if got := controller.Health(); got.State != "ok" || got.GapCount != 1 || got.LastGapAt == nil || got.LastTickAt.IsZero() {
		t.Fatalf("health before the fault = %+v", got)
	}

	// The Elapsed clock stops advancing while the wall clock keeps going.
	// A tick an interval later at the same reading breaks the timeline, and
	// reads at that reading do not take it up again.
	clock.stall(time.Hour)
	controller.RecordTick()
	got := controller.Health()
	if got.State != "degraded" || !got.LastTickAt.IsZero() || got.LastGapAt != nil || got.GapCount != 0 {
		t.Fatalf("health during a frozen clock = %+v", got)
	}

	// Once it advances, measurement starts again from there, with the record
	// of the old timeline dropped.
	clock.pass(2 * time.Second)
	controller.RecordTick()
	if got := controller.Health(); got.State != "ok" || !got.LastTickAt.Equal(clock.wall) || got.LastGapAt != nil || got.GapCount != 0 || !got.RecordedSince.Equal(clock.wall) {
		t.Fatalf("health after the clock advances again = %+v", got)
	}
}

func TestHealthDegradesExactlyPastTheThresholdBeforeATick(t *testing.T) {
	controller, clock := fakeController(time.Second)
	clock.pass(time.Second)
	controller.RecordTick()

	// A read is a tick, so the threshold is measured from the latest tick or
	// read. Exactly the threshold is not a gap.
	clock.pass(3 * time.Second)
	if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || !got.LastTickAt.Equal(clock.wall) {
		t.Fatalf("exactly the threshold since the latest tick became a gap: %+v", got)
	}
	// One nanosecond past it is, and the read closes it.
	clock.pass(3*time.Second + time.Nanosecond)
	if got := controller.Health(); got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(clock.wall) {
		t.Fatalf("one nanosecond past the threshold, a read did not close the gap: %+v", got)
	}
	controller.RecordTick()
	if got := controller.Health(); got.State != "ok" || got.GapCount != 1 {
		t.Fatalf("the tick at the read's instant counted again or faulted: %+v", got)
	}
}

// A health read is a tick, so time is measured from the latest tick or read:
// an interval of no more than the threshold since a read is not a gap, and a
// read cannot answer "no gap" for a period the next tick would record as one.
func TestHealthReadIsATick(t *testing.T) {
	controller, clock := fakeController(2 * time.Second)
	clock.pass(2 * time.Second)
	controller.RecordTick()
	clock.pass(5500 * time.Millisecond) // A 5-second suspend, then a read.
	if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || !got.LastTickAt.Equal(clock.wall) {
		t.Fatalf("read after a short suspend: %+v", got)
	}
	clock.pass(1500 * time.Millisecond) // The ticker's next tick, 7 s after its previous one.
	controller.RecordTick()
	if got := controller.Health(); got.GapCount != 0 {
		t.Fatalf("a gap appeared for a period a read had already answered for: %+v", got)
	}
	// A read at the same instant as the latest tick is not a fault.
	controller.Health()
	if got := controller.Health(); got.State != "ok" {
		t.Fatalf("a repeated read at one instant faulted: %+v", got)
	}
}

// A read takes one sample for both its tick and its answer. Time passing after
// that sample, such as a suspend while the read holds the lock, cannot make its
// own answer stale.
func TestHealthReadAnswersFromTheSampleItTickedWith(t *testing.T) {
	controller, clock := fakeController(2 * time.Second)
	clock.pass(2 * time.Second)
	controller.RecordTick()
	clock.pass(time.Minute) // Asleep; the read is the first thing after waking.
	calls := 0
	base := clock.hostClock()
	controller.clock = hostClock{Wall: base.Wall, Elapsed: func() (time.Duration, bool) {
		calls++
		if calls == 3 { // Any read after the first paired sample.
			clock.pass(time.Hour)
		}
		return base.Elapsed()
	}}
	got := controller.Health()
	if got.State != "ok" || got.GapCount != 1 || got.LastPause == nil {
		t.Fatalf("health = %+v, want the gap closed and an ok answer from the same sample", got)
	}
}

// A tick reading equal to the latest tick's an interval later comes from a
// clock that stood still. It is not a tick, and nothing is measured across it.
// At one instant, as the Running clock shows, it is the same reading again.
func TestTickReadingThatDoesNotAdvanceIsAClockFault(t *testing.T) {
	controller, clock := fakeController(time.Second)
	clock.pass(time.Second)
	controller.RecordTick()
	controller.RecordTick() // The same instant: nothing changes.
	if got := controller.Health(); got.State != "ok" {
		t.Fatalf("a reading at the same instant was taken for a stopped clock: %+v", got)
	}

	clock.stall(time.Second)
	controller.RecordTick()
	// Degraded with no times: labels are withheld during a clock fault.
	if got := controller.Health(); got.State != "degraded" || got.GapCount != 0 || !got.LastTickAt.IsZero() {
		t.Fatalf("a reading that did not advance was accepted as a tick: %+v", got)
	}

	clock.pass(3 * time.Second)
	controller.RecordTick()
	if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || !got.LastTickAt.Equal(clock.wall) {
		t.Fatalf("the next readable tick did not clear the fault cleanly: %+v", got)
	}
}

// A tick reading before the latest tick comes from a clock that was reset or
// is faulty. Readings either side are not on one timeline: the controller
// takes a new lifetime and measures again from the next readable reading, so
// nothing is measured across the break.
func TestTickReadingBeforeTheLatestTickBreaksTheTimeline(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Minute) // A gap on the old timeline.
	old := controller.Lifetime()

	clock.elapsed -= 5 * time.Second
	controller.RecordTick()
	if controller.Lifetime() == old {
		t.Fatal("the lifetime survived a backward reading")
	}
	clock.pass(30 * time.Second) // Unmeasured: no baseline yet on the new timeline.
	controller.RecordTick()
	got := controller.Health()
	if got.State != "ok" || got.GapCount != 0 || got.LastGapAt != nil || got.LastPause != nil || got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
		t.Fatalf("health after the break = %+v, want measurement again from %s", got, clock.wall)
	}
}

// A failed clock read is never "no time passed". While ticks cannot read the
// clock, health is degraded and places no times. When reads recover, the
// interval is measured from the latest tick that could be read.
func TestUnreadableClockAcrossTicksThenRecovery(t *testing.T) {
	t.Run("short run recovers without a gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Second)
		controller.RecordTick()

		clock.unreadable = true
		clock.pass(time.Second)
		controller.RecordTick()
		if got := controller.Health(); got.State != "degraded" || got.GapCount != 0 || !got.LastTickAt.IsZero() || got.LastGapAt != nil {
			t.Fatalf("health claimed more than it could read: %+v", got)
		}

		// Readable again: a read is a tick, so it ends the fault.
		clock.unreadable = false
		if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || !got.LastTickAt.Equal(clock.wall) {
			t.Fatalf("a read that could read the clock did not end the fault: %+v", got)
		}

		clock.pass(time.Second)
		controller.RecordTick()
		if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || !got.LastTickAt.Equal(clock.wall) {
			t.Fatalf("a second after the read became a gap: %+v", got)
		}
	})

	t.Run("run longer than the threshold is one gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Second)
		controller.RecordTick()

		clock.unreadable = true
		for range 5 {
			clock.pass(time.Second)
			controller.RecordTick()
			if got := controller.Health(); got.State != "degraded" || got.GapCount != 0 {
				t.Fatalf("an unreadable tick was ok or recorded a gap: %+v", got)
			}
		}
		clock.unreadable = false
		clock.pass(time.Second)
		controller.RecordTick()
		got := controller.Health()
		if got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(clock.wall) || !got.LastTickAt.Equal(clock.wall) {
			t.Fatalf("six unverifiable seconds were not recorded as one gap: %+v", got)
		}

		clock.pass(time.Second)
		controller.RecordTick()
		if got := controller.Health(); got.State != "ok" || got.GapCount != 1 {
			t.Fatalf("the following on-time tick changed the record: %+v", got)
		}
	})

	t.Run("suspend during unreadable ticks is not hidden", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Second)
		controller.RecordTick()

		clock.unreadable = true
		clock.pass(time.Hour) // The host slept while the clock could not be read.
		controller.RecordTick()
		if got := controller.Health(); got.State != "degraded" || got.GapCount != 0 {
			t.Fatalf("unreadable tick after a suspend: %+v", got)
		}
		clock.unreadable = false
		clock.pass(time.Second)
		controller.RecordTick()
		if got := controller.Health(); got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(clock.wall) {
			t.Fatalf("a suspend during unreadable ticks left no gap: %+v", got)
		}
	})

	t.Run("unreadable at start does not disable detection", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		// An hour-long interval keeps the real ticker out of the test.
		controller := newController("test", 1, time.Hour, nil, clock.hostClock())
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		controller.Start(ctx)
		clock.pass(time.Hour)
		controller.RecordTick()
		if got := controller.Health(); got.State != "degraded" || got.GapCount != 0 || !got.LastTickAt.IsZero() {
			t.Fatalf("a controller that never read its clock was not degraded: %+v", got)
		}

		// The first readable tick is the baseline; nothing before it is recorded.
		clock.unreadable = false
		clock.pass(100 * time.Hour)
		controller.RecordTick()
		if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || !got.LastTickAt.Equal(clock.wall) {
			t.Fatalf("first readable tick was not a clean baseline: %+v", got)
		}
		// From here a suspend is detected as usual.
		clock.pass(100 * time.Hour)
		if got := controller.Health(); got.State != "ok" || got.GapCount != 1 {
			t.Fatalf("suspend after a failed first read was not recorded: %+v", got)
		}
	})

	t.Run("unreadable only when health is read", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Hour)
		controller.RecordTick()
		clock.unreadable = true
		if got := controller.Health(); got.State != "degraded" || got.GapCount != 1 || !got.LastTickAt.IsZero() || got.LastGapAt != nil {
			t.Fatalf("health without a clock reported ok or placed times: %+v", got)
		}
		// A failed read is a fault, as a failed tick is: back at the latest
		// tick's reading the clock has not shown it advances again.
		clock.unreadable = false
		if got := controller.Health(); got.State != "degraded" || got.GapCount != 1 {
			t.Fatalf("a failed health read was forgotten at the latest tick's reading: %+v", got)
		}
		gapEnd := clock.wall
		clock.pass(time.Second)
		if got := controller.Health(); got.State != "ok" || got.GapCount != 1 || !got.LastGapAt.Equal(gapEnd) {
			t.Fatalf("health did not recover once the clock advanced: %+v", got)
		}
	})
}

// Health places times only from a paired sample that is not before the latest
// tick. Otherwise it is degraded and omits them instead of guessing.
func TestHealthWithoutAUsableSamplePlacesNoTimes(t *testing.T) {
	t.Run("clocks could not be paired", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Second)
		controller.RecordTick()
		// Every pair of Elapsed reads around the wall read is an hour apart, as
		// if the process were suspended between them each time.
		paired := clock.hostClock()
		controller.clock = hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
			clock.pass(time.Hour)
			return clock.elapsed, true
		}}
		got := controller.Health()
		// The read's own clock readings show hours passing, so it closes a gap;
		// it still cannot place any time.
		if got.State != "degraded" || !got.LastTickAt.IsZero() || got.LastGapAt != nil || got.LastPause != nil || got.RecordedSince != nil {
			t.Fatalf("health used an unpaired sample: %+v", got)
		}
		raw, err := json.Marshal(got)
		if err != nil || strings.Contains(string(raw), "last_tick_at") || strings.Contains(string(raw), "last_gap_at") {
			t.Fatalf("unplaced times were serialized: %s %v", raw, err)
		}
	})
	t.Run("sample is before the latest tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Hour)
		controller.RecordTick()
		clock.elapsed -= time.Minute // The clock went backward after the tick.
		if got := controller.Health(); got.State != "degraded" || !got.LastTickAt.IsZero() || got.LastGapAt != nil || got.GapCount != 0 {
			t.Fatalf("a sample before the latest tick produced a state or a label: %+v", got)
		}
		// The read broke the timeline: the next read measures again from
		// itself, with the record of the old timeline dropped.
		clock.elapsed += time.Minute
		if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.LastGapAt != nil || got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
			t.Fatalf("health after the clock went back: %+v", got)
		}
	})
}

// The real clock is read concurrently by the ticker and by health reads.
func TestConcurrentHealthAndTicksOnTheSystemClock(t *testing.T) {
	controller := New("test", 1, time.Hour, nil)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 2000 {
				controller.RecordTick()
			}
		}()
		go func() {
			defer wg.Done()
			for range 2000 {
				got := controller.Health()
				if got.GapCount != 0 || (got.State == "ok" && (got.LastTickAt.IsZero() || got.LastTickAt.After(time.Now().Add(time.Second)))) {
					t.Errorf("inconsistent health under concurrency: %+v", got)
					return
				}
			}
		}()
	}
	wg.Wait()
	// Ticks from several goroutines can read the same clock value back to
	// back, and a reading that has not advanced is a clock fault by design that
	// clears at the next advancing tick. Let the clock advance and tick once
	// more, then check the settled state.
	time.Sleep(time.Millisecond)
	controller.RecordTick()
	if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.LastTickAt.IsZero() {
		t.Fatalf("health after concurrent ticks: %+v", got)
	}
}

func TestStatusSeparatesAPIVersionFromControllerVersion(t *testing.T) {
	controller := New("v0.1-test", 2, time.Second, nil)
	status := controller.Status()
	if status.APIVersion != 1 || status.ControllerVersion != "v0.1-test" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Transport != "unix" || status.ConfigSchemaVersion != 2 || status.BuildChannel != "developer" {
		t.Fatalf("unexpected status contract: %+v", status)
	}
}

func TestStatusReportsTheSetBuildChannel(t *testing.T) {
	controller := New("0.1.1", 2, time.Second, nil)
	if err := controller.SetBuildChannel("release"); err != nil {
		t.Fatal(err)
	}
	if got := controller.Status().BuildChannel; got != "release" {
		t.Fatalf("build channel = %q, want release", got)
	}
	if err := controller.SetBuildChannel("nightly"); err == nil {
		t.Fatal("an unknown build channel was accepted")
	}
	if got := controller.Status().BuildChannel; got != "release" {
		t.Fatalf("a refused channel changed the status to %q", got)
	}
}

// Uptime counts time the host was suspended and ignores wall-clock changes.
func TestStatusUptimeCountsSuspendedTimeAndIgnoresClockChanges(t *testing.T) {
	controller, clock := fakeController(time.Second)
	started := clock.wall
	if got := controller.Status(); got.UptimeMS != 0 || !got.StartedAt.Equal(started) {
		t.Fatalf("status at construction: %+v", got)
	}
	clock.pass(90 * time.Minute) // Awake or suspended: the Elapsed clock counts both.
	clock.stepWall(-3 * time.Hour)
	if got := controller.Status(); got.UptimeMS != (90*time.Minute).Milliseconds() || !got.StartedAt.Equal(started) {
		t.Fatalf("uptime = %dms, want 90 minutes whatever the wall clock says", got.UptimeMS)
	}
}

func TestStatusUptimeFallsBackToTheWallClockWhenTheElapsedClockCannotBeRead(t *testing.T) {
	t.Run("unreadable now", func(t *testing.T) {
		controller, clock := fakeController(time.Hour) // Start runs a real ticker; keep it idle.
		controller.Start(t.Context())
		clock.pass(time.Minute)
		controller.RecordTick()
		clock.pass(time.Minute)
		clock.unreadable = true
		// Uptime holds at the latest reading the controller accepted.
		if got := controller.Status(); got.UptimeMS != time.Minute.Milliseconds() {
			t.Fatalf("uptime = %dms, want the minute up to the latest tick", got.UptimeMS)
		}
	})
	t.Run("unpaired at construction", func(t *testing.T) {
		clock := newFakeClock()
		base := clock.hostClock()
		controller := newController("test", 1, time.Second, nil, hostClock{Wall: base.Wall, Running: base.Running, Elapsed: func() (time.Duration, bool) {
			clock.elapsed += time.Hour // Every pair of reads is far apart.
			return clock.elapsed, true
		}})
		controller.clock = base
		started := controller.Status().StartedAt
		clock.pass(time.Minute)
		if got := controller.Status(); got.UptimeMS != clock.wall.Sub(started).Milliseconds() {
			t.Fatalf("uptime = %dms, want the wall-clock difference from started_at %s", got.UptimeMS, started)
		}
	})
	t.Run("unreadable at construction", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		controller := newController("test", 1, time.Second, nil, clock.hostClock())
		clock.unreadable = false
		clock.pass(time.Minute)
		if got := controller.Status(); got.UptimeMS != time.Minute.Milliseconds() {
			t.Fatalf("uptime = %dms, want the wall-clock minute", got.UptimeMS)
		}
	})
}

// After the controller finds its clock reset or stopped, uptime keeps what it
// had counted, counts nothing across the break, and counts on from the new
// timeline's first tick. It never goes backwards.
func TestStatusUptimeAcrossATimelineBreak(t *testing.T) {
	for name, breakClock := range map[string]func(*fakeClock){
		"reset":   func(c *fakeClock) { c.elapsed -= 50 * time.Second },
		"stopped": func(c *fakeClock) { c.stall(10 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			clock.pass(time.Minute)
			controller.RecordTick()
			breakClock(clock)
			controller.RecordTick() // Breaks the timeline.
			if got := controller.Status(); got.UptimeMS != time.Minute.Milliseconds() {
				t.Fatalf("uptime at the break = %dms, want the minute counted before it", got.UptimeMS)
			}
			clock.pass(time.Second)
			controller.RecordTick() // The new timeline's first tick.
			clock.pass(2 * time.Second)
			if got := controller.Status(); got.UptimeMS != (time.Minute + 2*time.Second).Milliseconds() {
				t.Fatalf("uptime after the break = %dms, want a minute and two seconds", got.UptimeMS)
			}
		})
	}
	t.Run("reading before the base not yet noticed", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.pass(time.Minute)
		controller.RecordTick()
		clock.elapsed -= 2 * time.Minute
		if got := controller.Status(); got.UptimeMS != time.Minute.Milliseconds() {
			t.Fatalf("uptime = %dms, want the minute up to the latest tick", got.UptimeMS)
		}
	})
}

// A clock that could not be read at Start and was reset before the next
// reading: uptime starts a new segment there instead of waiting for the old
// base.
func TestStatusUptimeAfterAnUnreadableStartAndAReset(t *testing.T) {
	controller, clock := fakeController(time.Hour) // Start runs a real ticker; keep it idle.
	clock.unreadable = true
	controller.Start(t.Context())
	clock.unreadable = false
	clock.elapsed = time.Second
	controller.RecordTick()
	clock.pass(2 * time.Second)
	if got := controller.Status(); got.UptimeMS != (2 * time.Second).Milliseconds() {
		t.Fatalf("uptime = %dms, want the two seconds since the new baseline", got.UptimeMS)
	}
}

// Uptime reported before Start is not hidden by the floor once a new segment
// starts: it counts on from what was reported.
func TestStatusUptimeCountsOnFromWhatWasReported(t *testing.T) {
	controller, clock := fakeController(time.Hour) // Start runs a real ticker; keep it idle.
	clock.pass(time.Minute)
	if got := controller.Status(); got.UptimeMS != time.Minute.Milliseconds() {
		t.Fatalf("uptime before Start = %dms", got.UptimeMS)
	}
	clock.unreadable = true
	controller.Start(t.Context())
	clock.unreadable = false
	clock.elapsed = time.Second
	controller.RecordTick()
	clock.pass(2 * time.Second)
	if got := controller.Status(); got.UptimeMS != (time.Minute + 2*time.Second).Milliseconds() {
		t.Fatalf("uptime = %dms, want a minute and two seconds", got.UptimeMS)
	}
}

// Before Start, a status read counts uptime from the one reading it takes.
func TestStatusBeforeStartUsesItsOneReading(t *testing.T) {
	clock := newFakeClock()
	base := clock.hostClock()
	controller := newController("test", 1, time.Hour, nil, base)
	failNext := false
	controller.clock = hostClock{Wall: base.Wall, Running: base.Running, Elapsed: func() (time.Duration, bool) {
		failNext = !failNext
		if !failNext {
			return 0, false
		}
		return base.Elapsed()
	}}
	clock.pass(time.Minute)
	if got := controller.Status(); got.UptimeMS != time.Minute.Milliseconds() {
		t.Fatalf("uptime = %dms, want the minute from the status read's own reading", got.UptimeMS)
	}
}

// A status read is a tick even when uptime is counted on the wall clock.
func TestStatusIsATickWithAnUnpairedConstruction(t *testing.T) {
	clock := newFakeClock()
	base := clock.hostClock()
	controller := newController("test", 1, time.Second, nil, hostClock{Wall: base.Wall, Running: base.Running, Elapsed: func() (time.Duration, bool) {
		clock.elapsed += time.Hour // Every pair of reads is far apart.
		return clock.elapsed, true
	}})
	controller.clock = base
	clock.pass(time.Second)
	controller.RecordTick()
	before := mustStamp(t, controller)
	clock.pass(3 * time.Second)
	controller.Status()
	clock.pass(3 * time.Second)
	if gaps, _ := mustBetween(t, before, mustStamp(t, controller)); gaps != 0 {
		t.Fatalf("%d gaps, want the status read to have ticked between two three-second intervals", gaps)
	}
}

// Uptime never goes backwards, whatever the clock does before a tick notices.
func TestStatusUptimeNeverGoesBackwards(t *testing.T) {
	controller, clock := fakeController(time.Hour) // Start runs a real ticker; keep it idle.
	controller.Start(t.Context())
	clock.pass(60 * time.Second)
	controller.RecordTick()
	clock.pass(time.Second)
	if got := controller.Status(); got.UptimeMS != (61 * time.Second).Milliseconds() {
		t.Fatalf("uptime = %dms, want 61s", got.UptimeMS)
	}
	clock.elapsed -= 11 * time.Second // Reset, not yet noticed by a tick.
	if got := controller.Status(); got.UptimeMS != (61 * time.Second).Milliseconds() {
		t.Fatalf("uptime after a reset = %dms, want no less than 61s", got.UptimeMS)
	}
	clock.pass(time.Second)
	controller.RecordTick() // The new timeline's first tick: nothing across the break.
	clock.pass(2 * time.Second)
	if got := controller.Status(); got.UptimeMS != (61*time.Second + 2*time.Second).Milliseconds() {
		t.Fatalf("uptime on the new timeline = %dms, want 63s", got.UptimeMS)
	}
}

// A stop that Start finds is a break: uptime counts nothing across it.
func TestStatusUptimeAcrossAStopFoundAtStart(t *testing.T) {
	controller, clock := fakeController(time.Hour) // Start runs a real ticker; keep it idle.
	clock.stall(30 * time.Second)
	controller.Start(t.Context())
	clock.pass(time.Second)
	if got := controller.Status(); got.UptimeMS != 0 {
		t.Fatalf("uptime = %dms, want nothing counted across the stop", got.UptimeMS)
	}
	clock.pass(2 * time.Second)
	if got := controller.Status(); got.UptimeMS != (2 * time.Second).Milliseconds() {
		t.Fatalf("uptime = %dms, want 2s from the new timeline's first tick", got.UptimeMS)
	}
}

// started_at and the uptime base come from one sample, so a suspend at
// construction, here between the Elapsed and wall reads, cannot set them
// apart.
func TestStatusStartsFromOneSample(t *testing.T) {
	clock := newFakeClock()
	base := clock.hostClock()
	suspended := false
	controller := newController("test", 1, time.Second, nil, hostClock{Elapsed: base.Elapsed, Running: base.Running, Wall: func() time.Time {
		if !suspended {
			suspended = true
			clock.pass(time.Hour)
		}
		return base.Wall()
	}})
	controller.clock = base
	if got := controller.Status(); got.UptimeMS != 0 || !got.StartedAt.Equal(clock.wall) {
		t.Fatalf("status = %+v, want started_at %s with no uptime", got, clock.wall)
	}
}

// Status reads the clock under the controller's lock, so an injected clock
// need not be safe for concurrent use.
func TestConcurrentStatusReadsTheClockOneAtATime(t *testing.T) {
	clock := newFakeClock()
	base := clock.hostClock()
	reads := 0
	controller := newController("test", 1, time.Second, nil, hostClock{Wall: base.Wall, Running: base.Running, Elapsed: func() (time.Duration, bool) {
		reads++ // Unsynchronized: the race detector reports concurrent calls.
		return base.Elapsed()
	}})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				controller.Status()
			}
		}()
	}
	wg.Wait()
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
