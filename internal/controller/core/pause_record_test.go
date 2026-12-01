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
	sleepThenTick(controller, clock, time.Second)

	record := mustRecord(t, controller)
	if record.MeasuredSince.IsZero() || !record.DroppedThrough.IsZero() || len(record.Gaps) != 0 || record.Pending != nil {
		t.Fatalf("a controller without a gap reported %+v", record)
	}

	before := clock.wall
	sleepThenTick(controller, clock, 10*time.Minute)
	after := clock.wall
	sleepThenTick(controller, clock, time.Second)

	record = mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) || record.Gaps[0].Length != 10*time.Minute || record.Pending != nil {
		t.Fatalf("gap bounds = %+v, want ten minutes from %s to %s", record, before, after)
	}
	if record.Gaps[0].EndedAt.Location() != time.UTC || record.Gaps[0].StartedAt.Location() != time.UTC || record.MeasuredSince.Location() != time.UTC {
		t.Fatalf("record times are not UTC: %+v", record)
	}
	record.Gaps[0].EndedAt = time.Time{}
	if again := mustRecord(t, controller); again.Gaps[0].EndedAt.IsZero() {
		t.Fatal("the record shares its gaps with the caller")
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
	if record := mustRecord(t, controller); !record.MeasuredSince.Equal(clock.wall) || len(record.Gaps) != 0 || record.Pending != nil {
		t.Fatalf("record after Start = %+v, want it to begin at %s with no gap", record, clock.wall)
	}
}

// Stored evidence keeps the wall-clock time it was written with. The record
// must stay beside it when the wall clock is changed later, where Health's
// labels move.
func TestObservationRecordDoesNotMoveWhenTheWallClockChangesLater(t *testing.T) {
	for name, step := range map[string]time.Duration{"backward": -2 * time.Hour, "forward": 2 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			born := clock.wall
			sleepThenTick(controller, clock, time.Second)
			before := clock.wall
			sleepThenTick(controller, clock, time.Minute)
			after := clock.wall

			clock.stepWall(step)
			sleepThenTick(controller, clock, time.Second)

			record := mustRecord(t, controller)
			if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) || !record.MeasuredSince.Equal(born) {
				t.Fatalf("record moved with the wall clock: %+v", record)
			}
			if health := controller.Health(); health.LastGapAt == nil || !health.LastGapAt.Equal(after.Add(step)) {
				t.Fatalf("health label = %v, want it to follow the current clock", health.LastGapAt)
			}
		})
	}
}

// A wall-clock change while paused: each end keeps the wall clock its own tick
// read, and the measured length is unaffected. A caller places the gap from
// either end, so the two ends need not be the length apart, or even in order.
func TestObservationRecordKeepsBothTickReadingsWhenTheWallClockChangedDuringAGap(t *testing.T) {
	for name, step := range map[string]time.Duration{"forward": time.Hour, "backward": -time.Hour} {
		t.Run(name, func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			sleepThenTick(controller, clock, time.Second)
			before := clock.wall
			clock.pass(time.Minute)
			clock.stepWall(step)
			controller.RecordTick()
			after := clock.wall

			record := mustRecord(t, controller)
			if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) || record.Gaps[0].Length != time.Minute {
				t.Fatalf("gap = %+v, want one minute, started %s on the old clock and ended %s on the new", record.Gaps, before, after)
			}
			if after.Sub(before) == time.Minute {
				t.Fatal("fixture does not separate the two placements")
			}
		})
	}
}

func TestObservationRecordReportsAGapWhoseTickHasNotRunYetAsPending(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := clock.wall

	clock.pass(3 * time.Second)
	if record := mustRecord(t, controller); len(record.Gaps) != 0 || record.Pending != nil {
		t.Fatalf("an interval of exactly the threshold was reported as a gap: %+v", record)
	}
	clock.pass(time.Nanosecond)
	// The wall clock changes while the gap is open. Its opening reading stays
	// on the old clock; its length and its end come from this read's one
	// sample, so the two placements are from "before" for the length and for
	// the length up to the read on the new clock.
	clock.stepWall(-time.Hour)
	record := mustRecord(t, controller)
	want := ObservationGap{StartedAt: before, EndedAt: clock.wall, Length: 3*time.Second + time.Nanosecond}
	if len(record.Gaps) != 0 || record.Pending == nil || !record.Pending.StartedAt.Equal(want.StartedAt) || !record.Pending.EndedAt.Equal(want.EndedAt) || record.Pending.Length != want.Length {
		t.Fatalf("pending gap = %+v, want %+v", record.Pending, want)
	}
	if record.Pending.EndedAt.Location() != time.UTC {
		t.Fatalf("pending end is not UTC: %s", record.Pending.EndedAt)
	}
	if health := controller.Health(); health.GapCount != 0 || health.LastPause != nil {
		t.Fatalf("a read recorded the pending gap: %+v", health)
	}

	controller.RecordTick()
	record = mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(clock.wall) || record.Gaps[0].Length != 3*time.Second+time.Nanosecond || record.Pending != nil {
		t.Fatalf("recorded gap = %+v", record)
	}
}

func TestObservationRecordKeepsTheMostRecentGapsAndSaysWhatItDropped(t *testing.T) {
	controller, clock := fakeController(time.Second)
	born := clock.wall
	var starts, ends []time.Time
	for range maxGapRecords {
		sleepThenTick(controller, clock, time.Second)
		starts = append(starts, clock.wall)
		sleepThenTick(controller, clock, time.Minute)
		ends = append(ends, clock.wall)
	}
	record := mustRecord(t, controller)
	if len(record.Gaps) != maxGapRecords || !record.DroppedThrough.IsZero() || !record.Gaps[0].StartedAt.Equal(starts[0]) {
		t.Fatalf("a full record: %d gaps, dropped through %s", len(record.Gaps), record.DroppedThrough)
	}

	// A gap that has not been ticked yet is reported beside the kept gaps and
	// does not displace one.
	clock.pass(time.Minute)
	record = mustRecord(t, controller)
	if len(record.Gaps) != MaxObservationGaps || record.Pending == nil || record.Pending.Length != time.Minute || !record.DroppedThrough.IsZero() || !record.Gaps[0].StartedAt.Equal(starts[0]) {
		t.Fatalf("a pending gap displaced a recorded one: %d gaps, first %s, pending %+v, dropped through %s", len(record.Gaps), record.Gaps[0].StartedAt, record.Pending, record.DroppedThrough)
	}

	controller.RecordTick()
	record = mustRecord(t, controller)
	if len(record.Gaps) != maxGapRecords || !record.Gaps[0].StartedAt.Equal(starts[1]) || !record.DroppedThrough.Equal(ends[0]) || !record.MeasuredSince.Equal(born) {
		t.Fatalf("after dropping the oldest gap: %d gaps, first %s, dropped through %s", len(record.Gaps), record.Gaps[0].StartedAt, record.DroppedThrough)
	}
	if health := controller.Health(); health.GapCount != maxGapRecords+1 {
		t.Fatalf("gap_count = %d, want every gap counted", health.GapCount)
	}
}

// Gaps recorded either side of a backward wall-clock change are not in
// wall-clock order, so the oldest kept gap does not say what the record can
// answer for. The latest time a dropped gap can be placed at does.
func TestDroppedThroughIsTheLatestPlacementAmongDroppedGaps(t *testing.T) {
	fill := func(controller *Controller, clock *fakeClock) {
		for range maxGapRecords {
			sleepThenTick(controller, clock, time.Second)
			sleepThenTick(controller, clock, 7*time.Second)
		}
	}
	t.Run("clock set back after the gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		sleepThenTick(controller, clock, time.Minute)
		lateEnd := clock.wall // Ends at about 12:01 on the clock as it was.

		clock.stepWall(-time.Hour)
		fill(controller, clock) // Drops that gap; every later label is earlier than it.

		record := mustRecord(t, controller)
		if !record.DroppedThrough.Equal(lateEnd) {
			t.Fatalf("dropped through %s, want the dropped gap's end %s", record.DroppedThrough, lateEnd)
		}
		if !record.Gaps[0].StartedAt.Before(lateEnd) {
			t.Fatalf("fixture does not put the oldest kept gap %s before the dropped gap's end %s", record.Gaps[0].StartedAt, lateEnd)
		}
	})
	t.Run("clock set back during the gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		before := clock.wall
		clock.pass(time.Minute)
		clock.stepWall(-time.Hour)
		controller.RecordTick()
		fill(controller, clock)

		// On the clock it started on, the dropped gap ran for a minute from
		// "before"; its closing tick read a time an hour earlier.
		if record := mustRecord(t, controller); !record.DroppedThrough.Equal(before.Add(time.Minute)) {
			t.Fatalf("dropped through %s, want %s", record.DroppedThrough, before.Add(time.Minute))
		}
	})
}

// unpairedTicks makes every pair of clock reads too far apart to be one
// sample while the Elapsed clock itself stays readable.
func unpairedTicks(controller *Controller, clock *fakeClock) (restore func()) {
	paired := controller.clock
	controller.clock = hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
		clock.pass(2 * sampleSkew)
		return clock.elapsed, true
	}}
	return func() { controller.clock = paired }
}

// A gap whose closing tick could not pair the clocks cannot be placed in
// wall-clock time, and a later sample cannot place it either: the wall clock
// may have changed in between. The record is unavailable from then on.
func TestGapRecordedWithoutAPairedSampleMakesTheRecordUnavailable(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	clock.pass(time.Minute)

	restore := unpairedTicks(controller, clock)
	controller.RecordTick()
	restore()
	if got := controller.Health(); got.GapCount != 1 || got.State != "ok" || got.LastPause == nil {
		t.Fatalf("health did not record the gap: %+v", got)
	}
	if record, ok := controller.ObservationRecord(); ok {
		t.Fatalf("a gap without a wall-clock label was reported: %+v", record)
	}

	// The wall clock changes before any later sample. Nothing recovers the
	// label, so nothing reports a guessed one.
	clock.stepWall(time.Hour)
	for range 3 {
		sleepThenTick(controller, clock, time.Second)
	}
	sleepThenTick(controller, clock, time.Minute)
	if record, ok := controller.ObservationRecord(); ok {
		t.Fatalf("the record came back with a gap it cannot place: %+v", record)
	}
	if got := controller.Health(); got.GapCount != 2 || got.State != "ok" {
		t.Fatalf("health stopped counting gaps: %+v", got)
	}
}

// The tick before a gap is one of its two wall-clock readings. If it could not
// pair the clocks, the gap cannot be placed from that side.
func TestGapAfterAnUnpairedTickMakesTheRecordUnavailable(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)

	restore := unpairedTicks(controller, clock)
	controller.RecordTick() // An ordinary tick, but without a wall time.
	restore()
	if _, ok := controller.ObservationRecord(); ok {
		t.Fatal("a record was reported whose latest tick has no wall time: a pending gap could not be placed")
	}

	sleepThenTick(controller, clock, time.Second)
	if record := mustRecord(t, controller); len(record.Gaps) != 0 {
		t.Fatalf("the record did not return after a paired tick: %+v", record)
	}

	restore = unpairedTicks(controller, clock)
	controller.RecordTick()
	restore()
	sleepThenTick(controller, clock, time.Minute) // A gap that starts at the unpaired tick.
	sleepThenTick(controller, clock, time.Second)
	if record, ok := controller.ObservationRecord(); ok {
		t.Fatalf("a gap was reported whose start has no wall time: %+v", record)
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
		if record := mustRecord(t, controller); !record.MeasuredSince.Equal(clock.wall) || len(record.Gaps) != 0 {
			t.Fatalf("record = %+v, want it to begin at Start, %s", record, clock.wall)
		}
	})
	t.Run("clock unreadable until the first tick", func(t *testing.T) {
		clock := newFakeClock()
		clock.unreadable = true
		// An hour-long interval: only the test ticks.
		controller := newController("test", 1, time.Hour, nil, clock.hostClock())
		controller.Start(t.Context())
		clock.pass(time.Minute) // A suspend here is not measured.
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported before measurement began")
		}
		clock.unreadable = false
		controller.RecordTick()
		if record := mustRecord(t, controller); !record.MeasuredSince.Equal(clock.wall) || len(record.Gaps) != 0 {
			t.Fatalf("record = %+v, want it to begin at the first readable tick, %s", record, clock.wall)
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
				if !record.MeasuredSince.Equal(clock.wall) || len(record.Gaps) != 0 || record.Pending != nil {
					t.Fatalf("record = %+v, want it to begin at the first advancing tick %s with no startup gap", record, clock.wall)
				}
				if got := controller.Health(); got.State != "ok" || got.GapCount != 0 || got.RecordedSince == nil || !got.RecordedSince.Equal(clock.wall) {
					t.Fatalf("health = %+v, want no gap and the same beginning", got)
				}
			})
		}
	})
	t.Run("baseline without a wall time: the record begins at the first paired tick", func(t *testing.T) {
		clock := newFakeClock()
		paired := clock.hostClock()
		controller := newController("test", 1, time.Hour, nil, hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
			clock.pass(2 * sampleSkew)
			return clock.elapsed, true
		}})
		controller.Start(t.Context())
		baseline := clock.wall // The Start baseline: readable, but without a wall time.
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported whose beginning has no wall time")
		}
		controller.clock = paired
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a read placed the beginning; only a tick may")
		}
		if got := controller.Health(); got.RecordedSince == nil || !got.RecordedSince.Equal(baseline) {
			t.Fatalf("recorded_since = %v, want the baseline %s", got.RecordedSince, baseline)
		}
		sleepThenTick(controller, clock, time.Second)
		if record := mustRecord(t, controller); !record.MeasuredSince.Equal(clock.wall) {
			t.Fatalf("record begins at %s, want the first paired tick %s", record.MeasuredSince, clock.wall)
		}
		// Health reported the baseline before that tick and must not move it.
		if got := controller.Health(); got.RecordedSince == nil || !got.RecordedSince.Equal(baseline) {
			t.Fatalf("recorded_since moved to %v, want it to stay at the baseline %s", got.RecordedSince, baseline)
		}
	})
	t.Run("gap before the beginning could be placed", func(t *testing.T) {
		clock := newFakeClock()
		paired := clock.hostClock()
		controller := newController("test", 1, time.Second, nil, hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
			clock.pass(2 * sampleSkew)
			return clock.elapsed, true
		}})
		controller.clock = paired
		sleepThenTick(controller, clock, time.Minute) // A gap, measured from a beginning with no wall time.
		sleepThenTick(controller, clock, time.Second)
		if record, ok := controller.ObservationRecord(); ok {
			t.Fatalf("a record was reported whose beginning cannot be placed: %+v", record)
		}
		if got := controller.Health(); got.GapCount != 1 {
			t.Fatalf("health = %+v, want the gap counted", got)
		}
	})
}

// Reads run while ticks insert and drop gaps.
func TestObservationRecordIsConsistentWhileGapsAreInsertedAndDropped(t *testing.T) {
	clock := newFakeClock()
	var clockMu sync.Mutex
	base := clock.hostClock()
	controller := newController("test", 1, time.Second, nil, hostClock{
		Elapsed: func() (time.Duration, bool) { clockMu.Lock(); defer clockMu.Unlock(); return base.Elapsed() },
		Wall:    func() time.Time { clockMu.Lock(); defer clockMu.Unlock(); return base.Wall() },
	})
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
				// A sample can straddle a tick of the fake clock and fail to
				// pair; that read is unavailable, which is allowed.
				if record, ok := controller.ObservationRecord(); ok {
					if len(record.Gaps) > MaxObservationGaps {
						t.Errorf("record holds %d gaps", len(record.Gaps))
						return
					}
					for _, gap := range record.Gaps {
						if gap.Length != time.Minute || gap.EndedAt.Sub(gap.StartedAt) != time.Minute {
							t.Errorf("gap read inconsistently: %+v", gap)
							return
						}
					}
				}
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
	if record := mustRecord(t, controller); len(record.Gaps) != maxGapRecords || record.DroppedThrough.IsZero() {
		t.Fatalf("record after the run: %d gaps, dropped through %s", len(record.Gaps), record.DroppedThrough)
	}
}

func TestObservationRecordIsUnknownWhenTheClocksCannotPlaceIt(t *testing.T) {
	t.Run("latest tick could not read the clock", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.unreadable = true
		sleepThenTick(controller, clock, time.Second)
		clock.unreadable = false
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
			t.Fatal("a record was reported without a clock sample")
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
	t.Run("sample is before the latest tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Hour)
		clock.elapsed -= time.Minute
		if _, ok := controller.ObservationRecord(); ok {
			t.Fatal("a record was reported from a sample before the latest tick")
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
