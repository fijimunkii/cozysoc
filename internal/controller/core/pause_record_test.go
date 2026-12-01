package core

import (
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
)

// sleep passes d on both clocks without a tick, then ticks.
func sleepThenTick(controller *Controller, clock *fakeClock, d time.Duration) {
	clock.pass(d)
	controller.RecordTick()
}

func mustStamp(t *testing.T, controller *Controller) runstamp.Stamp {
	t.Helper()
	stamp, ok := controller.Stamp()
	if !ok {
		t.Fatal("the controller gave no stamp")
	}
	if err := stamp.Validate(); err != nil {
		t.Fatalf("the controller gave an invalid stamp %+v", stamp)
	}
	return stamp
}

func mustBetween(t *testing.T, earlier, later runstamp.Stamp) (uint64, time.Duration) {
	t.Helper()
	gaps, paused, ok := runstamp.Between(earlier, later)
	if !ok {
		t.Fatalf("stamps %+v and %+v are not comparable", earlier, later)
	}
	return gaps, time.Duration(paused)
}

func TestStampsCountTheGapsBetweenThem(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Minute) // Before the first stamp: not between.

	first := mustStamp(t, controller)
	if first.Lifetime != controller.Lifetime() || first.ElapsedNS != int64(clock.elapsed) || first.GapCount != 1 || first.PausedNS != int64(time.Minute) {
		t.Fatalf("first stamp = %+v", first)
	}
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, 10*time.Minute)
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, 7*time.Second)
	sleepThenTick(controller, clock, 3*time.Second) // Exactly the threshold: not a gap.
	second := mustStamp(t, controller)
	if gaps, paused := mustBetween(t, first, second); gaps != 2 || paused != 10*time.Minute+7*time.Second {
		t.Fatalf("between the stamps: %d gaps, %s paused", gaps, paused)
	}
	if gaps, paused := mustBetween(t, second, mustStamp(t, controller)); gaps != 0 || paused != 0 {
		t.Fatalf("between two stamps with no gap: %d gaps, %s paused", gaps, paused)
	}
}

func TestEachControllerHasItsOwnLifetime(t *testing.T) {
	first, firstClock := fakeController(time.Second)
	second, secondClock := fakeController(time.Second)
	if len(first.Lifetime()) != 32 || first.Lifetime() == second.Lifetime() {
		t.Fatalf("lifetimes %q and %q", first.Lifetime(), second.Lifetime())
	}
	sleepThenTick(first, firstClock, time.Second)
	sleepThenTick(second, secondClock, time.Second)
	if _, _, ok := runstamp.Between(mustStamp(t, first), mustStamp(t, second)); ok {
		t.Fatal("stamps of two controllers were compared")
	}
}

// A stamp is a tick: a gap that has ended but whose closing tick has not run
// yet is closed and counted at the stamp, and the tick that follows at the
// same instant adds nothing. Work stamped just after a wake is therefore after
// the gap, not inside it.
func TestStampClosesAGapThatHasEnded(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := mustStamp(t, controller)

	clock.pass(3 * time.Second)
	if stamp := mustStamp(t, controller); stamp.GapCount != 0 {
		t.Fatalf("an interval of exactly the threshold was counted as a gap: %+v", stamp)
	}
	clock.pass(3*time.Second + time.Nanosecond)
	after := mustStamp(t, controller)
	if gaps, paused := mustBetween(t, before, after); gaps != 1 || paused != 3*time.Second+time.Nanosecond {
		t.Fatalf("the stamp after a wake counted %d gaps, %s paused", gaps, paused)
	}
	controller.RecordTick()
	if gaps, _ := mustBetween(t, after, mustStamp(t, controller)); gaps != 0 {
		t.Fatal("the tick at the stamp's instant added a gap")
	}
	if health := controller.Health(); health.State != "ok" || health.GapCount != 1 {
		t.Fatalf("health after the stamp closed the gap = %+v", health)
	}
}

// A reading taken at construction is a provisional baseline that Start
// replaces. Nothing is measured from it, so no stamp vouches for it: a delay
// before Start must not be counted as gap-free.
func TestStampIsRefusedBeforeMeasurementBegins(t *testing.T) {
	controller, clock := fakeController(time.Hour)
	clock.pass(8 * time.Second)
	if stamp, ok := controller.Stamp(); ok {
		t.Fatalf("a stamp was given before Start: %+v", stamp)
	}
	controller.Start(t.Context())
	if stamp := mustStamp(t, controller); stamp.GapCount != 0 || stamp.ElapsedNS != int64(clock.elapsed) {
		t.Fatalf("stamp after Start = %+v, want no gap", stamp)
	}
}

// Stamps are on the Elapsed clock only. Changing the wall clock during a gap
// or after it changes nothing in them, and they need no paired sample.
func TestStampsTakeNoPartFromTheWallClock(t *testing.T) {
	for name, step := range map[string]time.Duration{"backward": -2 * time.Hour, "forward": 2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			sleepThenTick(controller, clock, time.Second)
			before := mustStamp(t, controller)
			clock.pass(time.Minute)
			clock.stepWall(step)
			controller.RecordTick()
			clock.stepWall(-step)
			sleepThenTick(controller, clock, time.Second)

			restore := unpairedReads(controller, clock)
			after := mustStamp(t, controller)
			restore()
			if gaps, paused := mustBetween(t, before, after); gaps != 1 || paused != time.Minute {
				t.Fatalf("%d gaps, %s paused, want one minute", gaps, paused)
			}
		})
	}
}

// assertBroken checks that after is of a new lifetime that cannot be
// compared with before, and that Health dropped the gaps it kept from the old
// timeline and measures again from the break.
func assertBroken(t *testing.T, controller *Controller, before, after runstamp.Stamp) {
	t.Helper()
	if after.Lifetime == before.Lifetime || after.Lifetime != controller.Lifetime() {
		t.Fatalf("stamps %+v and %+v share a lifetime across a clock break", before, after)
	}
	if _, _, ok := runstamp.Between(before, after); ok {
		t.Fatalf("stamps %+v and %+v compare across a clock break", before, after)
	}
	if got := controller.Health(); got.LastGapAt != nil || got.LastPause != nil || got.RecordedSince == nil || got.GapCount != uint64(after.GapCount) {
		t.Fatalf("health after a clock break = %+v, want the record of the new timeline only", got)
	}
}

// unpairedReads makes every pair of clock reads too far apart to be one
// sample while the Elapsed clock itself stays readable.
func unpairedReads(controller *Controller, clock *fakeClock) (restore func()) {
	paired := controller.clock
	controller.clock = hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
		clock.pass(2 * sampleSkew)
		return clock.elapsed, true
	}}
	return func() { controller.clock = paired }
}

// Dropping old gaps from the record Health groups pauses from does not drop
// them from the counts stamps carry.
func TestStampsCountGapsTheRecordNoLongerKeeps(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := mustStamp(t, controller)
	for range maxGapRecords + 3 {
		sleepThenTick(controller, clock, time.Second)
		sleepThenTick(controller, clock, time.Minute)
	}
	if gaps, paused := mustBetween(t, before, mustStamp(t, controller)); gaps != maxGapRecords+3 || paused != (maxGapRecords+3)*time.Minute {
		t.Fatalf("%d gaps, %s paused", gaps, paused)
	}
}

// A health read whose pairing retries span two suspends records each of
// them, as ticks taking the same readings would, rather than one gap from
// its first reading to its last.
func TestHealthReadRecordsEveryReadingItTakes(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := mustStamp(t, controller)
	base := clock.elapsed
	readings := []time.Duration{base + time.Second, base + 9*time.Second, base + 9*time.Second, base + 17*time.Second, base + 17*time.Second, base + 17*time.Second}
	steady := controller.clock
	controller.clock = hostClock{Wall: steady.Wall, Running: steady.Running, Elapsed: func() (time.Duration, bool) {
		next := readings[0]
		if len(readings) > 1 {
			readings = readings[1:]
		}
		return next, true
	}}
	controller.Health()
	controller.clock = steady
	clock.elapsed = base + 18*time.Second
	if gaps, paused := mustBetween(t, before, mustStamp(t, controller)); gaps != 2 || paused != 16*time.Second {
		t.Fatalf("%d gaps, %s paused, want the two eight-second gaps the read's readings bound", gaps, paused)
	}
}

// Two readings of one instant on a coarse clock, close together on the
// Running clock, are one instant whether a tick or a read took them, and
// whether at construction, Start or later.
func TestEqualReadingsCloseTogetherAreOneInstant(t *testing.T) {
	t.Run("two ticks", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		clock.stall(time.Millisecond)
		controller.RecordTick()
		controller.RecordTick()
		clock.pass(time.Second)
		if after := mustStamp(t, controller); after.Lifetime != before.Lifetime {
			t.Fatal("ticks at one instant broke the timeline")
		}
	})
	// A stall between the Elapsed reading and the Running read after it
	// must not make one instant look like a stopped clock.
	t.Run("stall after the reading", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		steady := controller.clock
		calls := 0
		controller.clock = hostClock{Wall: steady.Wall, Elapsed: steady.Elapsed, Running: func() time.Duration {
			calls++
			if calls == 2 { // The Running read just after the Elapsed reading.
				clock.running += 8 * time.Second
			}
			return clock.running
		}}
		controller.RecordTick()
		controller.clock = steady
		clock.pass(time.Second)
		if after := mustStamp(t, controller); after.Lifetime != before.Lifetime {
			t.Fatal("a stall after an equal reading broke the timeline")
		}
	})
	t.Run("first manual tick at the construction instant", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		controller.RecordTick()
		clock.pass(time.Second)
		before := mustStamp(t, controller)
		sleepThenTick(controller, clock, 8*time.Second)
		if gaps, _ := mustBetween(t, before, mustStamp(t, controller)); gaps != 1 {
			t.Fatalf("%d gaps after a first tick at the construction instant", gaps)
		}
	})
	t.Run("construction and Start", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		clock.stall(time.Millisecond)
		controller.Start(t.Context())
		before := mustStamp(t, controller)
		sleepThenTick(controller, clock, time.Minute)
		if gaps, _ := mustBetween(t, before, mustStamp(t, controller)); gaps != 1 {
			t.Fatalf("%d gaps, want the suspend right after Start counted", gaps)
		}
	})
}

// Ticks recorded by hand before Start began measurement already; Start
// then only starts the ticker: a new baseline would leave the time since the
// latest tick unmeasured.
func TestStartAfterManualTicksKeepsMeasuring(t *testing.T) {
	controller, clock := fakeController(time.Hour)
	sleepThenTick(controller, clock, time.Minute)
	before := mustStamp(t, controller)
	clock.pass(4 * time.Hour) // Longer than the threshold of three intervals.
	controller.Start(t.Context())
	if gaps, paused := mustBetween(t, before, mustStamp(t, controller)); gaps != 1 || paused != 4*time.Hour {
		t.Fatalf("after Start: %d gaps, %s paused, want the unticked four hours", gaps, paused)
	}
}

// Stamps begin where gaps are measured from, not where the process was
// constructed.
func TestStampsBeginWhereMeasurementDoes(t *testing.T) {
	t.Run("clock unreadable until the first tick", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		// An hour-long interval: only the test ticks.
		controller := newController("test", 1, time.Hour, nil, clock.hostClock())
		controller.Start(t.Context())
		clock.pass(time.Minute) // A suspend here is not measured.
		clock.unreadable = false
		// The first readable read is the baseline, as the first readable tick
		// would be, so a suspend right after it is measured.
		first := mustStamp(t, controller)
		if first.GapCount != 0 {
			t.Fatalf("stamp = %+v, want no gap before the baseline", first)
		}
		if got := controller.Health(); got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
			t.Fatalf("recorded_since = %v, want the first readable read %s", got.RecordedSince, clock.wall)
		}
		sleepThenTick(controller, clock, 4*time.Hour) // Past the threshold of three hour-long intervals.
		if gaps, paused := mustBetween(t, first, mustStamp(t, controller)); gaps != 1 || paused != 4*time.Hour {
			t.Fatalf("after the baseline: %d gaps, %s paused", gaps, paused)
		}
	})
	// The Elapsed clock shows no time since construction although time has
	// passed. Measuring from the construction reading would count startup as
	// part of the first interval.
	t.Run("start reading has not advanced", func(t *testing.T) {
		for name, back := range map[string]time.Duration{"equal": 0, "backward": time.Second} {
			t.Run(name, func(t *testing.T) {
				controller, clock := fakeController(time.Hour)
				constructed := controller.Lifetime()
				clock.stall(30 * time.Second)
				clock.elapsed -= back
				controller.Start(t.Context())
				if controller.haveTick || !controller.clockFault {
					t.Fatal("Start kept the construction reading as the baseline")
				}
				if back > 0 && controller.Lifetime() == constructed {
					t.Fatal("Start kept the lifetime across a clock that went backwards")
				}
				clock.elapsed += back
				clock.pass(2 * time.Second)
				controller.RecordTick()
				if stamp := mustStamp(t, controller); stamp.GapCount != 0 {
					t.Fatalf("stamp = %+v, want no startup gap", stamp)
				}
				if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
					t.Fatalf("health = %+v, want no gap and the same beginning", got)
				}
			})
		}
	})
}

// Stamps taken while ticks insert and drop gaps agree with each other.
func TestStampsAreConsistentWhileGapsAreRecorded(t *testing.T) {
	clock := newFakeClock()
	var clockMu sync.Mutex
	base := clock.hostClock()
	controller := newController("test", 1, time.Second, nil, hostClock{
		Elapsed: func() (time.Duration, bool) { clockMu.Lock(); defer clockMu.Unlock(); return base.Elapsed() },
		Wall:    func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return base.Wall() },
	})
	clock.pass(time.Second)
	controller.RecordTick()
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			previous, ok := controller.Stamp()
			if !ok {
				t.Error("no first stamp")
				return
			}
			for {
				select {
				case <-done:
					return
				default:
				}
				stamp, ok := controller.Stamp()
				if !ok {
					t.Error("a stamp was refused while the clock was readable")
					return
				}
				// Every gap is one minute long.
				if gaps, paused, ok := runstamp.Between(previous, stamp); !ok || stamp.Validate() != nil || time.Duration(paused) != time.Duration(gaps)*time.Minute {
					t.Errorf("stamps disagree: %+v then %+v", previous, stamp)
					return
				}
				previous = stamp
				controller.Health()
			}
		}()
	}
	for range maxGapRecords + 200 {
		clockMu.Lock()
		clock.pass(time.Minute)
		clockMu.Unlock()
		controller.RecordTick()
	}
	close(done)
	wg.Wait()
	if got := controller.Health(); got.GapCount != maxGapRecords+200 {
		t.Fatalf("gap_count = %d", got.GapCount)
	}
}

func TestStampIsRefusedWhenTheClockCannotVouchForIt(t *testing.T) {
	t.Run("latest tick could not read an advancing clock", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.stall(2 * time.Second)
		controller.RecordTick() // The clock stood still for an interval.
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("a stamp was given during a clock fault: %+v", stamp)
		}
		clock.pass(time.Second)
		if _, ok := controller.Stamp(); !ok {
			t.Fatal("a stamp that could read an advancing clock was refused")
		}
	})
	t.Run("clock unreadable at the stamp", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.unreadable = true
		if _, ok := controller.Stamp(); ok {
			t.Fatal("a stamp was given without a clock reading")
		}
	})
	t.Run("reading is before the latest tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Hour)
		before := mustStamp(t, controller)
		clock.elapsed -= time.Minute
		if _, ok := controller.Stamp(); ok {
			t.Fatal("a stamp was given from a reading before the latest tick")
		}
		// The clock went backwards: readings either side of that are not on
		// one timeline, so later stamps are of a new lifetime.
		clock.elapsed += time.Minute
		after := mustStamp(t, controller)
		assertBroken(t, controller, before, after)
	})
	// A health read that retries its pairing must not lose a backward
	// reading from a failed attempt, nor a failed read: a tick taking the
	// same readings would have marked the fault.
	t.Run("health read sees the clock go back while pairing", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		readings := []time.Duration{clock.elapsed, clock.elapsed - time.Second, clock.elapsed, clock.elapsed}
		steady := controller.clock
		controller.clock = hostClock{Wall: steady.Wall, Elapsed: func() (time.Duration, bool) {
			next := readings[0]
			if len(readings) > 1 {
				readings = readings[1:]
			}
			return next, true
		}}
		// The read saw the clock go back, then advance from there: a new
		// timeline, taken up within the read.
		controller.Health()
		controller.clock = steady
		clock.pass(time.Second) // The new timeline begins once the clock advances.
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A read whose later readings advance past the latest tick still saw the
	// clock go back first, and must not record its final reading as a tick.
	t.Run("health read goes back but ends past the latest tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		base := clock.elapsed
		readings := []time.Duration{base + 10*time.Second, base + time.Second, base + time.Second, base + time.Second}
		steady := controller.clock
		controller.clock = hostClock{Wall: steady.Wall, Elapsed: func() (time.Duration, bool) {
			next := readings[0]
			if len(readings) > 1 {
				readings = readings[1:]
			}
			return next, true
		}}
		controller.Health()
		controller.clock = steady
		// The new timeline begins only after the lowest reading the read saw.
		clock.elapsed = base + time.Second
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("a stamp was given at the reading the timeline broke at: %+v", stamp)
		}
		clock.elapsed = base + 2*time.Second
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A tick that finds the clock reset, then a suspend that carries it past
	// the latest tick again: the stamps either side must not compare as no
	// time passing.
	t.Run("clock reset then carried past the latest tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		base := clock.elapsed
		clock.elapsed = time.Second
		controller.RecordTick()
		clock.elapsed = base + time.Second
		controller.RecordTick()
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A read that saw the clock advance and then failed must not forget the
	// reading it saw: a later, lower reading went backwards from it.
	t.Run("health read sees a reading and then fails", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		base := clock.elapsed
		first := true
		steady := controller.clock
		controller.clock = hostClock{Wall: steady.Wall, Elapsed: func() (time.Duration, bool) {
			if first {
				first = false
				return base + 10*time.Second, true
			}
			return 0, false
		}}
		controller.Health()
		controller.clock = steady
		clock.elapsed = base + time.Second
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("a stamp at %s was given after the clock read %s: %+v", clock.elapsed, base+10*time.Second, stamp)
		}
		clock.elapsed = base + 2*time.Second
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A clock reset after a gap: stamps of the new lifetime count from zero,
	// so they stay valid.
	t.Run("clock reset after a gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		sleepThenTick(controller, clock, time.Minute)
		before := mustStamp(t, controller)
		clock.elapsed = time.Second
		controller.RecordTick()
		clock.elapsed = 2 * time.Second
		after := mustStamp(t, controller)
		if after.GapCount != 0 || after.PausedNS != 0 {
			t.Fatalf("the new lifetime carried the old one's counts: %+v", after)
		}
		assertBroken(t, controller, before, after)
	})
	// A frozen clock the ticker has noticed: stamps either side of it must not
	// compare as no time passing, though the read just before the freeze let
	// the ticker's first reading of it pass as the same instant.
	t.Run("frozen clock noticed by the ticker", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.pass(time.Second)
		before := mustStamp(t, controller) // A read-tick.
		clock.stall(time.Minute)           // A minute passes; the Elapsed clock is frozen.
		controller.RecordTick()
		clock.pass(time.Second)
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A read that stalls after its highest reading is timed at that reading,
	// so a ticker reading the same value long afterwards is not taken for
	// the same instant.
	t.Run("health read stalls after its reading", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		frozen := clock.elapsed + time.Second
		first := true
		steady := controller.clock
		controller.clock = hostClock{Wall: steady.Wall, Elapsed: func() (time.Duration, bool) {
			if first {
				first = false
				return frozen, true
			}
			clock.stall(10 * time.Second) // The read stalls; the clock is frozen.
			return 0, false
		}}
		controller.Health()
		controller.clock = steady
		clock.elapsed = frozen
		clock.stall(10 * time.Millisecond)
		controller.RecordTick()
		clock.pass(time.Second)
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A read that goes back to a reading and stays there: the new timeline
	// waits for the clock to advance from where it was last seen.
	t.Run("health read goes back and the clock stays stopped", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		base := clock.elapsed
		readings := []time.Duration{base + time.Second, base + 10*time.Second, base + 5*time.Second, base + 5*time.Second}
		steady := controller.clock
		controller.clock = hostClock{Wall: steady.Wall, Elapsed: func() (time.Duration, bool) {
			next := readings[0]
			if len(readings) > 1 {
				readings = readings[1:]
			}
			return next, true
		}}
		controller.Health()
		controller.clock = steady
		clock.elapsed = base + 5*time.Second
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("a stamp was given on a clock stopped since the break: %+v", stamp)
		}
	})
	// A reset noticed while recovering from a stop: once the new clock is
	// seen advancing, measurement starts again; it does not wait for the old
	// clock's reading.
	t.Run("clock reset while recovering from a stop", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := mustStamp(t, controller)
		clock.stall(time.Minute)
		controller.RecordTick() // Stopped: the timeline breaks at the old reading.
		clock.elapsed = time.Second
		controller.RecordTick()
		clock.elapsed = 3 * time.Second
		controller.RecordTick()
		assertBroken(t, controller, before, mustStamp(t, controller))
	})
	// A stop seen by a tick before Start is not undone by Start.
	t.Run("stop seen before Start", func(t *testing.T) {
		controller, clock := fakeController(time.Hour)
		clock.stall(time.Second)
		controller.RecordTick() // At the construction reading a second later: stopped.
		controller.Start(t.Context())
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("Start took up a stopped clock as its baseline: %+v", stamp)
		}
		clock.pass(time.Second)
		mustStamp(t, controller)
	})
	// The ticker reading the instant a read just read is one tick.
	t.Run("ticker reads the instant a read just read", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.pass(time.Second)
		before := mustStamp(t, controller)
		clock.stall(sameInstantBound)
		controller.RecordTick()
		if after := mustStamp(t, controller); after.Lifetime != before.Lifetime {
			t.Fatal("a tick at the instant a read had just read broke the timeline")
		}
	})
	t.Run("health read cannot read the clock", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		mustStamp(t, controller)
		clock.unreadable = true
		controller.Health()
		clock.unreadable = false
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("a stamp was given at the latest tick's reading after a failed read: %+v", stamp)
		}
		clock.pass(time.Second)
		mustStamp(t, controller)
	})
	t.Run("stamp cannot read the clock", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.unreadable = true
		if _, ok := controller.Stamp(); ok {
			t.Fatal("a stamp was given without a clock reading")
		}
		clock.unreadable = false
		if _, ok := controller.Stamp(); ok {
			t.Fatal("a stamp was given at the latest tick's reading after a failed stamp")
		}
	})
	t.Run("negative reading", func(t *testing.T) {
		clock := newFakeClock()
		clock.elapsed = -9 * time.Second
		controller := newController("test", 1, time.Second, nil, clock.hostClock())
		controller.Start(t.Context())
		clock.pass(8 * time.Second)
		if stamp, ok := controller.Stamp(); ok {
			t.Fatalf("a stamp was given from a negative reading: %+v", stamp)
		}
		clock.pass(2 * time.Second)
		if stamp := mustStamp(t, controller); stamp.GapCount != 0 {
			t.Fatalf("stamp = %+v, want nothing counted from negative readings", stamp)
		}
	})
}

// One host sleep is recorded as several gaps separated by short maintenance
// wakes. Health groups them into one pause and still counts every gap.
func TestHealthGroupsGapsSeparatedByShortRunsIntoOnePause(t *testing.T) {
	controller, clock := fakeController(time.Second)
	since := clock.wall

	// An earlier, separate pause.
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Minute)
	// More than the join window of running: ticks every second.
	for range int(pauseJoinWindow/time.Second) + 1 {
		sleepThenTick(controller, clock, time.Second)
	}

	started := clock.wall
	gaps := []time.Duration{14 * time.Second, 571 * time.Second, 901 * time.Second}
	var paused time.Duration
	for i, gap := range gaps {
		if i > 0 {
			// Exactly the join window of running between two gaps still joins.
			for range int(pauseJoinWindow / time.Second) {
				sleepThenTick(controller, clock, time.Second)
			}
		}
		sleepThenTick(controller, clock, gap)
		paused += gap
	}
	ended := clock.wall
	sleepThenTick(controller, clock, time.Second)

	got := controller.Health()
	if got.State != "ok" || got.GapCount != 4 || got.LastGapAt == nil || !got.LastGapAt.Equal(ended) {
		t.Fatalf("health = %+v", got)
	}
	if got.RecordedSince == nil || !got.RecordedSince.Equal(since) {
		t.Fatalf("recorded_since = %v, want %s", got.RecordedSince, since)
	}
	pause := got.LastPause
	if pause == nil || !pause.StartedAt.Equal(started) || !pause.EndedAt.Equal(ended) || pause.GapCount != 3 || pause.PausedMS != paused.Milliseconds() || pause.Truncated {
		t.Fatalf("last pause = %+v, want %s to %s, 3 gaps, %s paused", pause, started, ended, paused)
	}
}

func TestHealthDoesNotJoinGapsSeparatedByMoreThanTheWindow(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Minute)
	for range int(pauseJoinWindow / time.Second) {
		sleepThenTick(controller, clock, time.Second)
	}
	sleepThenTick(controller, clock, time.Second) // One second past the window.
	started := clock.wall
	sleepThenTick(controller, clock, time.Minute)

	pause := controller.Health().LastPause
	if pause == nil || pause.GapCount != 1 || !pause.StartedAt.Equal(started) || pause.PausedMS != time.Minute.Milliseconds() {
		t.Fatalf("last pause = %+v, want only the latest gap", pause)
	}
}

func TestHealthMarksAPauseThatReachesTheOldestKeptGap(t *testing.T) {
	controller, clock := fakeController(time.Second)
	for range maxGapRecords {
		sleepThenTick(controller, clock, time.Second)
		sleepThenTick(controller, clock, time.Minute)
	}
	if pause := controller.Health().LastPause; pause == nil || pause.GapCount != maxGapRecords || pause.Truncated {
		t.Fatalf("a complete record was marked truncated: %+v", pause)
	}
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Minute)
	if pause := controller.Health().LastPause; pause == nil || pause.GapCount != maxGapRecords || !pause.Truncated {
		t.Fatalf("a pause reaching the oldest kept gap was not marked: %+v", pause)
	}
}

func TestHealthOmitsPauseFieldsWhenItPlacesNoTimes(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Minute)
	if got := controller.Health(); got.LastPause == nil || got.RecordedSince == nil {
		t.Fatalf("health = %+v", got)
	}
	clock.unreadable = true
	if got := controller.Health(); got.State != "degraded" || got.LastPause != nil || got.RecordedSince != nil || got.GapCount != 1 {
		t.Fatalf("health placed pause times without a clock sample: %+v", got)
	}
}

// Measurement starts at Start, so that is where the record says it starts.
func TestRecordedSinceIsTheBaselineInUse(t *testing.T) {
	t.Run("start re-baselines", func(t *testing.T) {
		controller, clock := fakeController(time.Hour)
		clock.pass(time.Minute)
		// The construction reading is not yet a baseline anything is
		// measured from, so it is not reported as one.
		if got := controller.Health(); got.State != "degraded" || got.RecordedSince != nil || !got.LastTickAt.IsZero() {
			t.Fatalf("health before Start = %+v", got)
		}
		controller.Start(t.Context())
		if got := controller.Health(); got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
			t.Fatalf("recorded_since = %v, want the start baseline %s", got.RecordedSince, clock.wall)
		}
	})
	t.Run("first readable tick", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		controller := newController("test", 1, time.Second, nil, clock.hostClock())
		clock.pass(time.Minute)
		clock.unreadable = false
		controller.RecordTick()
		if got := controller.Health(); got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) || got.GapCount != 0 {
			t.Fatalf("health = %+v, want the record to start at the first readable tick %s", got, clock.wall)
		}
	})
}
