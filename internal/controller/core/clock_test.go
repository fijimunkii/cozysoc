package core

import (
	"runtime"
	"testing"
	"time"
)

func TestSystemClockUsesTheSuspendAwareSourceWhereOneExists(t *testing.T) {
	_, ok := suspendAwareElapsed()
	if want := runtime.GOOS == "darwin" || runtime.GOOS == "linux"; ok != want {
		t.Fatalf("suspend-aware clock available=%t on %s, want %t", ok, runtime.GOOS, want)
	}

	clock := newSystemClock()
	before := clock.Elapsed()
	started := time.Now()
	time.Sleep(20 * time.Millisecond)
	slept := time.Since(started)
	advanced := clock.Elapsed() - before
	// While the host is awake the reading tracks Go's monotonic clock.
	if advanced < 20*time.Millisecond || advanced > slept+time.Second {
		t.Fatalf("elapsed clock advanced %s across a %s sleep", advanced, slept)
	}
	for range 1000 {
		next := clock.Elapsed()
		if next < before {
			t.Fatalf("elapsed clock went backward: %s after %s", next, before)
		}
		before = next
	}
}

// A suspension between the two reads of a sample would shift every label by
// its length, so such a sample is taken again.
func TestSampleRetriesWhenTheClocksWereReadFarApart(t *testing.T) {
	wall := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	readings := []time.Duration{0, time.Hour, time.Hour, time.Hour + time.Microsecond}
	walls := []time.Time{wall, wall.Add(time.Hour)}
	var elapsedReads, wallReads int
	clock := hostClock{
		Elapsed: func() time.Duration { elapsedReads++; return readings[elapsedReads-1] },
		Wall:    func() time.Time { wallReads++; return walls[wallReads-1] },
	}
	elapsed, at := clock.sample()
	if elapsed != time.Hour+time.Microsecond || !at.Equal(wall.Add(time.Hour)) || elapsedReads != 4 || wallReads != 2 {
		t.Fatalf("sample paired readings taken %s apart: %s at %s after %d reads", time.Hour, elapsed, at, elapsedReads)
	}
}

func TestSampleStripsGoMonotonicReading(t *testing.T) {
	clock := newSystemClock()
	_, at := clock.sample()
	if at != at.Round(0) {
		t.Fatalf("label base keeps a monotonic reading that does not count suspended time: %v", at)
	}
}
