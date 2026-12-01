package core

import (
	"sync"
	"testing"
	"time"
)

// sleep passes d on both clocks without a tick, then ticks.
func sleepThenTick(controller *Controller, clock *fakeClock, d time.Duration) {
	clock.pass(d)
	controller.RecordTick()
}

func mustRecord(t *testing.T, controller *Controller) ObservationRecord {
	t.Helper()
	record, ok := controller.ObservationRecord()
	if !ok {
		t.Fatal("the observation record was not available")
	}
	return record
}

func TestObservationRecordBoundsEachGapByItsTicks(t *testing.T) {
	controller, clock := fakeController(time.Second)
	born := clock.elapsed
	sleepThenTick(controller, clock, time.Second)

	record := mustRecord(t, controller)
	if record.Lifetime != controller.Lifetime() || record.MeasuredSince != born || record.ReadAt != clock.elapsed || record.Dropped || len(record.Gaps) != 0 {
		t.Fatalf("a controller without a gap reported %+v", record)
	}

	before := clock.elapsed
	sleepThenTick(controller, clock, 10*time.Minute)
	after := clock.elapsed
	sleepThenTick(controller, clock, time.Second)

	record = mustRecord(t, controller)
	if len(record.Gaps) != 1 || record.Gaps[0] != (ObservationGap{Start: before, End: after}) {
		t.Fatalf("gap bounds = %+v, want %s to %s", record.Gaps, before, after)
	}
	record.Gaps[0].End = 0
	if again := mustRecord(t, controller); again.Gaps[0].End != after {
		t.Fatal("the record shares its gaps with the caller")
	}
}

func TestEachControllerHasItsOwnLifetime(t *testing.T) {
	first, _ := fakeController(time.Second)
	second, _ := fakeController(time.Second)
	if len(first.Lifetime()) != 32 || first.Lifetime() == second.Lifetime() || first.Lifetime() != first.Lifetime() {
		t.Fatalf("lifetimes %q and %q", first.Lifetime(), second.Lifetime())
	}
}

// A reading taken at construction is a provisional baseline that Start
// replaces. Nothing is measured from it, so nothing is reported from it: a
// delay before Start must not appear as a gap that Start then discards.
func TestObservationRecordIsUnavailableBeforeMeasurementBegins(t *testing.T) {
	controller, clock := fakeController(time.Hour)
	clock.pass(8 * time.Second)
	if record, ok := controller.ObservationRecord(); ok {
		t.Fatalf("a record was reported before Start: %+v", record)
	}
	controller.Start(t.Context())
	if record := mustRecord(t, controller); record.MeasuredSince != clock.elapsed || len(record.Gaps) != 0 {
		t.Fatalf("record after Start = %+v, want it to begin at %s with no gap", record, clock.elapsed)
	}
}

// The record is on the Elapsed clock only. Changing the wall clock during a
// gap or after it moves nothing in it, and it needs no paired sample.
func TestObservationRecordTakesNoPartFromTheWallClock(t *testing.T) {
	for name, step := range map[string]time.Duration{"backward": -2 * time.Hour, "forward": 2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			sleepThenTick(controller, clock, time.Second)
			before := clock.elapsed
			clock.pass(time.Minute)
			clock.stepWall(step)
			controller.RecordTick()
			after := clock.elapsed
			clock.stepWall(-step)
			sleepThenTick(controller, clock, time.Second)

			restore := unpairedReads(controller, clock)
			record := mustRecord(t, controller)
			restore()
			if len(record.Gaps) != 1 || record.Gaps[0] != (ObservationGap{Start: before, End: after}) {
				t.Fatalf("gaps = %+v, want one minute from %s", record.Gaps, before)
			}
		})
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

// A read is a tick: a gap that has ended but whose closing tick has not run
// yet is closed by the read, and the tick that follows at the same instant
// adds nothing.
func TestObservationRecordReadClosesAGapThatHasEnded(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)

	clock.pass(3 * time.Second)
	if record := mustRecord(t, controller); len(record.Gaps) != 0 {
		t.Fatalf("an interval of exactly the threshold was reported as a gap: %+v", record)
	}
	before := clock.elapsed
	clock.pass(3*time.Second + time.Nanosecond)
	record := mustRecord(t, controller)
	if len(record.Gaps) != 1 || record.Gaps[0] != (ObservationGap{Start: before, End: clock.elapsed}) || record.ReadAt != clock.elapsed {
		t.Fatalf("record = %+v, want the read to close the gap at %s", record, clock.elapsed)
	}
	controller.RecordTick()
	if record := mustRecord(t, controller); len(record.Gaps) != 1 {
		t.Fatalf("the tick at the read's instant added a gap: %+v", record)
	}
	if health := controller.Health(); health.State != "ok" || health.GapCount != 1 {
		t.Fatalf("health after the read closed the gap = %+v", health)
	}
}

func TestObservationRecordKeepsTheMostRecentGapsAndSaysWhatItDropped(t *testing.T) {
	controller, clock := fakeController(time.Second)
	born := clock.elapsed
	var starts, ends []time.Duration
	for range maxGapRecords {
		sleepThenTick(controller, clock, time.Second)
		starts = append(starts, clock.elapsed)
		sleepThenTick(controller, clock, time.Minute)
		ends = append(ends, clock.elapsed)
	}
	record := mustRecord(t, controller)
	if len(record.Gaps) != maxGapRecords || record.Dropped || record.Gaps[0].Start != starts[0] {
		t.Fatalf("a full record: %d gaps, dropped %v", len(record.Gaps), record.Dropped)
	}

	sleepThenTick(controller, clock, time.Minute)
	record = mustRecord(t, controller)
	if len(record.Gaps) != MaxObservationGaps || record.Gaps[0].Start != starts[1] || !record.Dropped || record.DroppedThrough != ends[0] || record.MeasuredSince != born {
		t.Fatalf("after dropping the oldest gap: %d gaps, first %s, dropped through %s", len(record.Gaps), record.Gaps[0].Start, record.DroppedThrough)
	}
	sleepThenTick(controller, clock, time.Minute)
	if record := mustRecord(t, controller); record.DroppedThrough != ends[1] {
		t.Fatalf("dropped through %s, want the newest dropped gap's end %s", record.DroppedThrough, ends[1])
	}
	if health := controller.Health(); health.GapCount != maxGapRecords+2 {
		t.Fatalf("gap_count = %d, want every gap counted", health.GapCount)
	}
}

func TestStampIsAReadOfTheRecordsClock(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := clock.elapsed

	// Work stamped just after a wake, before the ticker's next tick: the
	// stamp closes the gap, so the gap ends at the stamp and not after it.
	clock.pass(time.Hour)
	clock.stepWall(-time.Hour)
	stamp, ok := controller.Stamp()
	if !ok || stamp != (Stamp{Lifetime: controller.Lifetime(), Elapsed: clock.elapsed}) {
		t.Fatalf("stamp = %+v, %v", stamp, ok)
	}
	record := mustRecord(t, controller)
	if len(record.Gaps) != 1 || record.Gaps[0] != (ObservationGap{Start: before, End: stamp.Elapsed}) {
		t.Fatalf("gaps = %+v, want one closed at the stamp", record.Gaps)
	}

	// A stamp needs only the Elapsed clock.
	restore := unpairedReads(controller, clock)
	if _, ok := controller.Stamp(); !ok {
		t.Fatal("a stamp needed a paired sample")
	}
	restore()

	clock.unreadable = true
	if stamp, ok := controller.Stamp(); ok {
		t.Fatalf("a stamp was taken from an unreadable clock: %+v", stamp)
	}
	clock.unreadable = false
	clock.elapsed -= time.Minute
	if stamp, ok := controller.Stamp(); ok {
		t.Fatalf("a stamp was taken from a reading before the latest tick: %+v", stamp)
	}
}

// Ticks recorded by hand before Start began measurement already; Start
// then only starts the ticker: a new baseline would leave the time since the
// latest tick unmeasured inside a record that claims to cover it.
func TestStartAfterManualTicksKeepsMeasuring(t *testing.T) {
	controller, clock := fakeController(time.Hour)
	sleepThenTick(controller, clock, time.Minute)
	since := mustRecord(t, controller).MeasuredSince
	latest := clock.elapsed
	clock.pass(4 * time.Hour) // Longer than the threshold of three intervals.
	controller.Start(t.Context())
	record := mustRecord(t, controller)
	if record.MeasuredSince != since || len(record.Gaps) != 1 || record.Gaps[0] != (ObservationGap{Start: latest, End: clock.elapsed}) {
		t.Fatalf("record after Start = %+v, want the unticked four hours still measured", record)
	}
}

// The record begins where gaps are measured from, not where the process was
// constructed. Time between the two is not measured and must not look
// gap-free.
func TestObservationRecordBeginsWhereMeasurementDoes(t *testing.T) {
	t.Run("start re-baselines", func(t *testing.T) {
		controller, clock := fakeController(time.Hour)
		clock.pass(time.Minute) // Startup work, or a suspend, before Start.
		controller.Start(t.Context())
		if record := mustRecord(t, controller); record.MeasuredSince != clock.elapsed || len(record.Gaps) != 0 {
			t.Fatalf("record = %+v, want it to begin at Start, %s", record, clock.elapsed)
		}
	})
	t.Run("clock unreadable until the first tick", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		// An hour-long interval: only the test ticks.
		controller := newController("test", 1, time.Hour, nil, clock.hostClock())
		controller.Start(t.Context())
		clock.pass(time.Minute) // A suspend here is not measured.
		clock.unreadable = false
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported before measurement began")
		}
		controller.RecordTick()
		if record := mustRecord(t, controller); record.MeasuredSince != clock.elapsed || len(record.Gaps) != 0 {
			t.Fatalf("record = %+v, want it to begin at the first readable tick, %s", record, clock.elapsed)
		}
	})
	// The Elapsed clock shows no time since construction although time has
	// passed. Measuring from the construction reading would count startup as
	// part of the first interval.
	t.Run("start reading has not advanced", func(t *testing.T) {
		for name, back := range map[string]time.Duration{"equal": 0, "backward": time.Second} {
			t.Run(name, func(t *testing.T) {
				controller, clock := fakeController(time.Hour)
				clock.stepWall(30 * time.Second)
				clock.elapsed -= back
				controller.Start(t.Context())
				if got := controller.Health(); got.State != "degraded" || got.RecordedSince != nil {
					t.Fatalf("health after a start that could not measure = %+v", got)
				}
				if _, ok := controller.ObservationRecord(); ok {
					t.Fatal("a record was reported from the construction reading")
				}
				clock.elapsed += back
				clock.pass(2 * time.Second)
				controller.RecordTick()
				record := mustRecord(t, controller)
				if record.MeasuredSince != clock.elapsed || len(record.Gaps) != 0 {
					t.Fatalf("record = %+v, want it to begin at the first advancing tick %s with no startup gap", record, clock.elapsed)
				}
				if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
					t.Fatalf("health = %+v, want no gap and the same beginning", got)
				}
			})
		}
	})
}

// Reads and stamps run while ticks insert and drop gaps.
func TestObservationRecordIsConsistentWhileGapsAreInsertedAndDropped(t *testing.T) {
	clock := newFakeClock()
	var clockMu sync.Mutex
	base := clock.hostClock()
	controller := newController("test", 1, time.Second, nil, hostClock{
		Elapsed: func() (time.Duration, bool) { clockMu.Lock(); defer clockMu.Unlock(); return base.Elapsed() },
		Wall:    func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return base.Wall() },
	})
	controller.RecordTick()
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				if record, ok := controller.ObservationRecord(); ok {
					if len(record.Gaps) > MaxObservationGaps {
						t.Errorf("record holds %d gaps", len(record.Gaps))
						return
					}
					for i, gap := range record.Gaps {
						if gap.End-gap.Start != time.Minute || gap.End > record.ReadAt || (i > 0 && gap.Start < record.Gaps[i-1].End) || (record.Dropped && gap.Start < record.DroppedThrough) {
							t.Errorf("gap read inconsistently: %+v in %+v", gap, record)
							return
						}
					}
				}
				controller.Stamp()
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
	if record := mustRecord(t, controller); len(record.Gaps) != maxGapRecords || !record.Dropped {
		t.Fatalf("record after the run: %d gaps, dropped %v", len(record.Gaps), record.Dropped)
	}
}

func TestObservationRecordIsUnknownWhenTheClockCannotVouchForIt(t *testing.T) {
	t.Run("latest tick could not read the clock", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.elapsed -= time.Millisecond // A tick that reads backwards is a fault.
		controller.RecordTick()
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported during a clock fault")
		}
		sleepThenTick(controller, clock, time.Second)
		if _, ok := controller.ObservationRecord(); !ok {
			t.Fatal("the record did not return with the clock")
		}
	})
	t.Run("clock unreadable at the read", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.unreadable = true
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported without a clock reading")
		}
	})
	t.Run("no tick yet", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		controller := newController("test", 1, time.Second, nil, clock.hostClock())
		clock.unreadable = false
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported before any baseline")
		}
	})
	t.Run("reading is before the latest tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Hour)
		clock.elapsed -= time.Minute
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported from a reading before the latest tick")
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
