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
	// A health read closes it, as the next tick would; that tick, reading the
	// same instant, adds nothing.
	if health := controller.Health(); health.GapCount != 1 || health.LastPause == nil {
		t.Fatalf("a health read did not close the pending gap: %+v", health)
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

// A tick that can read only the Elapsed clock is placed by reckoning from the
// latest paired reading. If the wall clock was changed in between, the next
// paired reading notices it against that same reading, and so does a read of
// the record that arrives first.
func TestTickWithoutAPairedSampleIsPlacedFromTheLatestPairedReading(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	before := clock.wall
	clock.pass(time.Minute)

	restore := unpairedTicks(controller, clock)
	controller.RecordTick()
	restore()
	closed := clock.wall // The fake clock moved a few milliseconds during the unpaired reads.
	record := mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(before) || !record.Gaps[0].EndedAt.Equal(closed) || record.Gaps[0].Length != closed.Sub(before) || len(record.Steps) != 0 {
		t.Fatalf("record = %+v, want one gap from %s to %s and no clock change", record, before, closed)
	}

	// The same, but the wall clock was set forward during the gap. The
	// unpaired closing tick cannot see that, so its end is reckoned on the old
	// clock; a read notices the change itself, and the next paired tick
	// records it.
	clock.pass(time.Second)
	controller.RecordTick()
	opened := clock.wall
	clock.pass(time.Minute)
	clock.stepWall(time.Hour)
	restore = unpairedTicks(controller, clock)
	controller.RecordTick()
	restore()
	reckoned := clock.wall.Add(-time.Hour)
	record = mustRecord(t, controller)
	if len(record.Gaps) != 2 || !record.Gaps[1].StartedAt.Equal(opened) || !record.Gaps[1].EndedAt.Equal(reckoned) {
		t.Fatalf("gap = %+v, want it reckoned on the old clock from %s to %s", record.Gaps, opened, reckoned)
	}
	if len(record.Steps) != 1 || record.Steps[0].Size != time.Hour || record.Steps[0].Ago != 0 {
		t.Fatalf("steps = %+v, want the read to notice a change of one hour", record.Steps)
	}
	// The read recorded it, so the paired tick that follows does not count
	// it a second time.
	sleepThenTick(controller, clock, time.Second)
	sleepThenTick(controller, clock, time.Second)
	if record = mustRecord(t, controller); len(record.Steps) != 1 || record.Steps[0].Size != time.Hour || record.Steps[0].Ago != 2*time.Second {
		t.Fatalf("steps = %+v, want the one change, noticed two seconds ago", record.Steps)
	}
}

func TestObservationRecordNoticesWallClockChanges(t *testing.T) {
	for name, size := range map[string]time.Duration{"forward": time.Hour, "backward": -time.Hour, "just over the tolerance": clockStepFloor + 2*time.Second/clockStepDrift + time.Nanosecond} {
		t.Run(name+" while running", func(t *testing.T) {
			controller, clock := fakeController(time.Second)
			sleepThenTick(controller, clock, time.Second)
			clock.stepWall(size)
			sleepThenTick(controller, clock, time.Second)
			sleepThenTick(controller, clock, 2*time.Second)
			record := mustRecord(t, controller)
			if len(record.Steps) != 1 || record.Steps[0].Size != size || record.Steps[0].Ago != 2*time.Second || len(record.Gaps) != 0 {
				t.Fatalf("record = %+v, want one change of %s noticed two seconds ago and no gap", record, size)
			}
			if !record.ReadAt.Equal(clock.wall) {
				t.Fatalf("read at %s, want the wall clock at the read %s", record.ReadAt, clock.wall)
			}
		})
	}
	t.Run("during a gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.pass(time.Minute)
		clock.stepWall(-time.Hour)
		controller.RecordTick()
		record := mustRecord(t, controller)
		if len(record.Gaps) != 1 || len(record.Steps) != 1 || record.Steps[0].Size != -time.Hour || record.Steps[0].Ago != 0 {
			t.Fatalf("record = %+v, want the closing tick to notice the change", record)
		}
		// The change is recorded with the tolerance it was tested against,
		// for the 61 seconds since the reading it was compared with.
		if want := clockStepFloor + 61*time.Second/clockStepDrift; record.Steps[0].Slack != want {
			t.Fatalf("slack = %s, want %s", record.Steps[0].Slack, want)
		}
	})
	t.Run("smaller than the tolerance", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.stepWall(clockStepFloor)
		sleepThenTick(controller, clock, time.Second)
		clock.stepWall(-clockStepFloor)
		sleepThenTick(controller, clock, time.Second)
		if record := mustRecord(t, controller); len(record.Steps) != 0 {
			t.Fatalf("a change within the tolerance was reported: %+v", record.Steps)
		}
	})
	// A read is a paired sample like a tick. What it notices is recorded, so
	// the clock moving back before the next tick cannot lose it.
	t.Run("noticed by a read, then undone before the next tick", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.stepWall(20 * time.Second)
		if record := mustRecord(t, controller); len(record.Steps) != 1 || record.Steps[0].Size != 20*time.Second || record.Steps[0].Ago != 0 {
			t.Fatalf("read before the tick: %+v", record.Steps)
		}
		clock.stepWall(-20 * time.Second)
		sleepThenTick(controller, clock, time.Second)
		record := mustRecord(t, controller)
		if len(record.Steps) != 2 || record.Steps[0].Size != 20*time.Second || record.Steps[0].Ago != time.Second || record.Steps[1].Size != -20*time.Second || record.Steps[1].Ago != 0 {
			t.Fatalf("steps = %+v, want the change the read noticed and its reversal", record.Steps)
		}
	})
	// Each change is within the tolerance for one tick interval. Against a
	// reading held across them they are noticed once they add up.
	t.Run("small changes that add up", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		var noticed time.Duration
		for range 60 {
			clock.stepWall(-clockStepFloor)
			sleepThenTick(controller, clock, time.Second)
		}
		record := mustRecord(t, controller)
		for _, step := range record.Steps {
			noticed += step.Size
		}
		if len(record.Steps) == 0 || noticed != -60*clockStepFloor {
			t.Fatalf("%d steps adding up to %s, want every one of the sixty changes accounted for", len(record.Steps), noticed)
		}
	})
	// The reference is replaced after an hour, so ordinary drift does not add
	// up into a change.
	t.Run("drift over many hours", func(t *testing.T) {
		controller, clock := fakeController(time.Minute)
		sleepThenTick(controller, clock, time.Minute)
		for range 12 * 60 {
			clock.pass(time.Minute)
			clock.stepWall(6 * time.Millisecond) // 100 parts per million.
			controller.RecordTick()
		}
		if record := mustRecord(t, controller); len(record.Steps) != 0 || len(record.Gaps) != 0 {
			t.Fatalf("twelve hours of drift at 100 ppm: %+v", record.Steps)
		}
	})
	// What the record knows about the wall clock begins with measurement.
	t.Run("before measurement begins", func(t *testing.T) {
		controller, clock := fakeController(time.Hour)
		clock.pass(time.Second)
		clock.stepWall(time.Hour) // During startup, between construction and Start.
		controller.Start(t.Context())
		if record := mustRecord(t, controller); len(record.Steps) != 0 || !record.MeasuredSince.Equal(clock.wall) {
			t.Fatalf("a change from before Start was carried into the record: %+v", record)
		}
	})
	// The monotonic clock is not disciplined, so across a long suspend the two
	// clocks part by more than they could in a tick interval.
	t.Run("drift across a long gap", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		sleepThenTick(controller, clock, time.Second)
		clock.pass(8 * time.Hour)
		clock.stepWall(5 * time.Second) // 174 parts per million.
		controller.RecordTick()
		if record := mustRecord(t, controller); len(record.Gaps) != 1 || len(record.Steps) != 0 {
			t.Fatalf("drift across a long gap was reported as a change: %+v", record)
		}
		clock.pass(8 * time.Hour)
		clock.stepWall(7 * time.Second) // 243 parts per million.
		controller.RecordTick()
		if record := mustRecord(t, controller); len(record.Steps) != 1 || record.Steps[0].Size != 7*time.Second {
			t.Fatalf("a change beyond drift went unnoticed: %+v", record.Steps)
		}
	})
	t.Run("keeps the most recent and the size of the rest", func(t *testing.T) {
		controller, clock := fakeController(time.Second)
		for i := range maxClockSteps + 3 {
			sleepThenTick(controller, clock, time.Second)
			size := time.Minute
			if i%2 == 1 {
				size = -time.Minute
			}
			clock.stepWall(size)
		}
		sleepThenTick(controller, clock, time.Second)
		record := mustRecord(t, controller)
		// Each dropped change counts its size and the tolerance it was tested
		// against: the first against the construction reading two seconds
		// earlier, the others against the reading one second earlier.
		dropped := 3*time.Minute + 3*clockStepFloor + 4*time.Second/clockStepDrift
		if len(record.Steps) != maxClockSteps || record.StepsDroppedSize != dropped || record.Steps[len(record.Steps)-1].Ago != 0 {
			t.Fatalf("%d steps, dropped size %s", len(record.Steps), record.StepsDroppedSize)
		}
	})
}

// A stored timestamp's age by the wall clock is off by every change made
// since it was stored, so the answer errs towards true by the total size.
func TestWallClockChangedSince(t *testing.T) {
	read := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return read.Add(-d) }
	if none := (ObservationRecord{ReadAt: read}); none.WallClockChangedSince(ago(24 * time.Hour)) {
		t.Fatal("a record without changes reported one")
	}
	hourAgo := ObservationRecord{ReadAt: read, Steps: []ObservationStep{{Ago: time.Hour, Size: -10 * time.Minute}}}
	// Beyond the size of the change: the margin, and what the wall clock could
	// have moved unnoticed in the hour since.
	slack := stepGuardMargin + unnoticedSince(time.Hour, 1)
	for _, tc := range []struct {
		name    string
		wallAge time.Duration
		want    bool
	}{
		{"stored two hours ago", 2 * time.Hour, true},
		{"stored just before the change", time.Hour + time.Second, true},
		// Set back ten minutes: a timestamp from before the change can look up
		// to ten minutes younger than the change.
		{"stored before, looking younger", 55 * time.Minute, true},
		{"within the size and slack after it", 50*time.Minute - slack, true},
		{"stored after the change, clear of its size", 50*time.Minute - slack - time.Nanosecond, false},
		{"stored just now", 0, false},
		{"stamped after the read", -time.Minute, false},
	} {
		if got := hourAgo.WallClockChangedSince(ago(tc.wallAge)); got != tc.want {
			t.Errorf("%s: got %t, want %t", tc.name, got, tc.want)
		}
	}
	// Every change widens the test for every other, including dropped ones.
	several := ObservationRecord{ReadAt: read, StepsDroppedSize: 5 * time.Minute, Steps: []ObservationStep{{Ago: 3 * time.Hour, Size: time.Minute}, {Ago: time.Hour, Size: -4 * time.Minute}}}
	if !several.WallClockChangedSince(ago(50*time.Minute-slack)) || several.WallClockChangedSince(ago(50*time.Minute-slack-time.Nanosecond)) {
		t.Fatal("the total size of all changes, kept and dropped, did not widen the test")
	}
	// A change noticed by the read itself is as recent as any timestamp.
	if now := (ObservationRecord{ReadAt: read, Steps: []ObservationStep{{Size: time.Second}}}); !now.WallClockChangedSince(read) {
		t.Fatal("a change noticed at the read did not affect a timestamp stored just before it")
	}
	// The wall clock was set back 1.25 seconds and then ran 190 parts per
	// million slow for 22 hours, each hour's 0.68 seconds within the tolerance.
	// A timestamp stored three seconds before the change now looks 16 seconds
	// younger than the change. What can go unnoticed is part of the test.
	drifted := ObservationRecord{ReadAt: read, Steps: []ObservationStep{{Ago: 22 * time.Hour, Size: -1250 * time.Millisecond}}}
	if !drifted.WallClockChangedSince(ago(22*time.Hour + 3*time.Second - 1250*time.Millisecond - 15048*time.Millisecond)) {
		t.Fatal("drift within the tolerance hid a recorded change from a timestamp stored before it")
	}
	// A change is measured net of the drift since the reading it was tested
	// against. After a 72-hour suspend in which the wall clock gained 14
	// seconds, setting it back 70 seconds is recorded as 56. A timestamp
	// stored just before the change then looks 14 seconds younger than its
	// size allows for; the tolerance it was tested against covers that.
	afterLongSleep := ObservationRecord{ReadAt: read, Steps: []ObservationStep{{Ago: 75 * time.Second, Size: -56 * time.Second, Slack: clockStepFloor + 72*time.Hour/clockStepDrift}}}
	if !afterLongSleep.WallClockChangedSince(ago(6 * time.Second)) {
		t.Fatal("drift before a change was noticed hid it from a timestamp stored before it")
	}
	if withoutSlack := (ObservationRecord{ReadAt: read, Steps: []ObservationStep{{Ago: 75 * time.Second, Size: -56 * time.Second}}}); withoutSlack.WallClockChangedSince(ago(6 * time.Second)) {
		t.Fatal("fixture: the change is caught even without its slack")
	}
	// Changes too large to add up do not wrap the bound around to nothing.
	century := 100 * 365 * 24 * time.Hour
	huge := ObservationRecord{ReadAt: read, StepsDroppedSize: century, Steps: []ObservationStep{{Ago: time.Hour, Size: century}, {Ago: time.Minute, Size: -century}, {Size: century}}}
	if !huge.WallClockChangedSince(read) || !huge.WallClockChangedSince(ago(time.Second)) {
		t.Fatal("changes too large to sum were lost")
	}
}

// A read of the record is a paired sample. Ticks that then cannot pair the
// clocks reckon from it, not from an older tick on a clock since changed.
func TestUnpairedTicksReckonFromAReadOfTheRecord(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	clock.pass(time.Second)
	clock.stepWall(20 * time.Second)
	if record := mustRecord(t, controller); len(record.Steps) != 1 {
		t.Fatalf("the read did not notice the change: %+v", record.Steps)
	}

	restore := unpairedTicks(controller, clock)
	controller.RecordTick()
	opened := clock.wall
	restore()
	clock.pass(time.Minute)
	restore = unpairedTicks(controller, clock)
	controller.RecordTick()
	closed := clock.wall
	restore()

	record := mustRecord(t, controller)
	if len(record.Gaps) != 1 || !record.Gaps[0].StartedAt.Equal(opened) || !record.Gaps[0].EndedAt.Equal(closed) {
		t.Fatalf("gap = %+v, want it on the clock as changed, %s to %s", record.Gaps, opened, closed)
	}
}

// A tick that could not read an advancing clock makes the record unavailable,
// but a read still takes a good paired sample, and what that shows about the
// wall clock is kept.
func TestReadDuringAClockFaultStillNoticesAClockChange(t *testing.T) {
	controller, clock := fakeController(time.Second)
	sleepThenTick(controller, clock, time.Second)
	clock.stepWall(time.Second)
	controller.RecordTick() // The Elapsed reading has not advanced: a fault.
	clock.stepWall(-time.Second)
	clock.pass(100 * time.Millisecond)
	clock.stepWall(5 * time.Second)
	clock.pass(400 * time.Millisecond)
	if _, ok := controller.ObservationRecord(); ok {
		t.Fatal("a record was reported during a clock fault")
	}
	clock.stepWall(-5 * time.Second) // Undone before the next tick.
	sleepThenTick(controller, clock, 500*time.Millisecond)
	record := mustRecord(t, controller)
	if len(record.Steps) != 2 || record.Steps[0].Size != 5*time.Second || record.Steps[1].Size != -5*time.Second {
		t.Fatalf("steps = %+v, want the change the read saw during the fault, and its reversal", record.Steps)
	}
}

// Ticks recorded by hand before Start have already begun measurement. Start
// then only starts the ticker: a new baseline would leave the time since the
// latest tick unmeasured inside a record that claims to cover it.
func TestStartAfterManualTicksKeepsMeasuring(t *testing.T) {
	controller, clock := fakeController(time.Hour)
	sleepThenTick(controller, clock, time.Minute)
	since := mustRecord(t, controller).MeasuredSince
	clock.pass(4 * time.Hour) // Longer than the threshold of three intervals.
	controller.Start(t.Context())
	record := mustRecord(t, controller)
	if !record.MeasuredSince.Equal(since) || record.Pending == nil || record.Pending.Length != 4*time.Hour {
		t.Fatalf("record after Start = %+v, want the unticked four hours still measured", record)
	}
}

// With no paired reading at all, nothing can be reckoned.
func TestTickWithoutAnyPairedReadingCannotBePlaced(t *testing.T) {
	clock := newFakeClock()
	paired := clock.hostClock()
	controller := newController("test", 1, time.Hour, nil, hostClock{Wall: paired.Wall, Elapsed: func() (time.Duration, bool) {
		clock.pass(2 * sampleSkew)
		return clock.elapsed, true
	}})
	controller.Start(t.Context())
	controller.RecordTick()
	controller.clock = paired
	if record, ok := controller.ObservationRecord(); ok {
		t.Fatalf("a record was reported with no paired reading to place it by: %+v", record)
	}
	if got := controller.Health(); got.State != "ok" || got.LastTickAt.IsZero() {
		t.Fatalf("health = %+v, want it unaffected", got)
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
		// A health read is a tick; this one is the first to pair the clocks.
		firstPaired := clock.wall
		if got := controller.Health(); got.RecordedSince == nil || !got.RecordedSince.Equal(baseline) {
			t.Fatalf("recorded_since = %v, want the baseline %s", got.RecordedSince, baseline)
		}
		sleepThenTick(controller, clock, time.Second)
		if record := mustRecord(t, controller); !record.MeasuredSince.Equal(firstPaired) {
			t.Fatalf("record begins at %s, want the first paired tick %s", record.MeasuredSince, firstPaired)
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
