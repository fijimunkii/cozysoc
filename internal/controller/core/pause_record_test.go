package core

import (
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
	born := clock.wall

	record := mustRecord(t, controller)
	if !record.ProcessStartedAt.Equal(born) || !record.CompleteSince.Equal(born) || len(record.Gaps) != 0 {
		t.Fatalf("a new controller reported %+v", record)
	}

	sleepThenTick(controller, clock, time.Second)
	before := clock.wall
	sleepThenTick(controller, clock, 10*time.Minute)
	after := clock.wall
	sleepThenTick(controller, clock, time.Second)

	record = mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) {
		t.Fatalf("gap bounds = %+v, want %s to %s", record.Gaps, before, after)
	}
	if record.Gaps[0].EndedAt.Location() != time.UTC || record.ProcessStartedAt.Location() != time.UTC {
		t.Fatalf("record times are not UTC: %+v", record)
	}
	record.Gaps[0].EndedAt = time.Time{}
	if again := mustRecord(t, controller); again.Gaps[0].EndedAt.IsZero() {
		t.Fatal("the record shares its gaps with the caller")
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
			if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) || !record.ProcessStartedAt.Equal(born) {
				t.Fatalf("record moved with the wall clock: %+v", record)
			}
			if health := controller.Health(); health.LastGapAt == nil || !health.LastGapAt.Equal(after.Add(step)) {
				t.Fatalf("health label = %v, want it to follow the current clock", health.LastGapAt)
			}
		})
	}
}

// A wall-clock change while paused: the end is the wall clock at the tick that
// ended the gap, and the start is that minus the measured length.
func TestObservationRecordPlacesAGapFromItsEndWhenTheWallClockChangedDuringIt(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	clock.pass(time.Minute)
	clock.stepWall(time.Hour)
	controller.RecordTick()
	after := clock.wall

	record := mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].EndedAt.Equal(after) || !record.Gaps[0].StartedAt.Equal(after.Add(-time.Minute)) {
		t.Fatalf("gap = %+v, want one minute ending at %s", record.Gaps, after)
	}
}

func TestObservationRecordIncludesAGapWhoseTickHasNotRunYet(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := clock.wall

	clock.pass(3 * time.Second)
	if record := mustRecord(t, controller); len(record.Gaps) != 0 {
		t.Fatalf("an interval of exactly the threshold was reported as a gap: %+v", record.Gaps)
	}
	clock.pass(time.Nanosecond)
	record := mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(clock.wall) {
		t.Fatalf("pending gap = %+v, want %s to the read at %s", record.Gaps, before, clock.wall)
	}
	if health := controller.Health(); health.GapCount != 0 || health.LastPause != nil {
		t.Fatalf("a read recorded the pending gap: %+v", health)
	}

	controller.RecordTick()
	if record := mustRecord(t, controller); len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(clock.wall) {
		t.Fatalf("recorded gap = %+v", record.Gaps)
	}
}

func TestObservationRecordKeepsTheMostRecentGapsAndSaysWhereItStarts(t *testing.T) {
	controller, clock := fakeController(time.Second)
	born := clock.wall
	var starts []time.Time
	for range maxGapRecords {
		sleepThenTick(controller, clock, time.Second)
		starts = append(starts, clock.wall)
		sleepThenTick(controller, clock, time.Minute)
	}
	record := mustRecord(t, controller)
	if len(record.Gaps) != maxGapRecords || !record.CompleteSince.Equal(born) || !record.Gaps[0].StartedAt.Equal(starts[0]) {
		t.Fatalf("a full record: %d gaps, complete since %s", len(record.Gaps), record.CompleteSince)
	}

	// A gap that has not been ticked yet is reported beyond the bound and does
	// not displace a recorded one.
	clock.pass(time.Minute)
	record = mustRecord(t, controller)
	if len(record.Gaps) != maxGapRecords+1 || !record.CompleteSince.Equal(born) || !record.Gaps[0].StartedAt.Equal(starts[0]) {
		t.Fatalf("a pending gap displaced a recorded one: %d gaps, first %s, complete since %s", len(record.Gaps), record.Gaps[0].StartedAt, record.CompleteSince)
	}

	controller.RecordTick()
	record = mustRecord(t, controller)
	if len(record.Gaps) != maxGapRecords || !record.Gaps[0].StartedAt.Equal(starts[1]) || !record.CompleteSince.Equal(starts[1]) || !record.ProcessStartedAt.Equal(born) {
		t.Fatalf("after dropping the oldest gap: %d gaps, first %s, complete since %s", len(record.Gaps), record.Gaps[0].StartedAt, record.CompleteSince)
	}
	if health := controller.Health(); health.GapCount != maxGapRecords+1 {
		t.Fatalf("gap_count = %d, want every gap counted", health.GapCount)
	}
}

// A tick that records a gap but cannot pair the clocks leaves the gap without
// a stored label. Reads place it from their own sample until a tick can.
func TestGapRecordedWithoutAPairedSampleIsLabelledByALaterTick(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := clock.wall
	clock.pass(time.Minute)
	after := clock.wall

	paired := controller.clock
	reads := 0
	controller.clock = hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
		// The tick's own read is exact; the reads of each sample that follows
		// are too far apart to pair.
		reads++
		return clock.elapsed + time.Duration(reads-1)*2*sampleSkew, true
	}}
	controller.RecordTick()
	controller.clock = paired
	if controller.gaps[0].labelled {
		t.Fatal("a gap was labelled from clocks that could not be paired")
	}
	if record := mustRecord(t, controller); len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) {
		t.Fatalf("unlabelled gap = %+v, want %s to %s", record.Gaps, before, after)
	}

	sleepThenTick(controller, clock, time.Second)
	if !controller.gaps[0].labelled {
		t.Fatal("the next tick did not label the gap")
	}
	clock.stepWall(-time.Hour)
	if record := mustRecord(t, controller); !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(after) {
		t.Fatalf("labelled gap moved with the wall clock: %+v", record.Gaps)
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
