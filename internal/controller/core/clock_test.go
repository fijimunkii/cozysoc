package core

import (
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestSystemClockReadsThePlatformSource(t *testing.T) {
	want := map[string]string{"darwin": "CLOCK_MONOTONIC_RAW", "linux": "CLOCK_BOOTTIME"}[runtime.GOOS]
	if suspendAwareClock != want {
		t.Fatalf("suspend-aware source on %s is %q, want %q", runtime.GOOS, suspendAwareClock, want)
	}

	clock := newSystemClock()
	before, ok := clock.Elapsed()
	if !ok {
		t.Fatal("system clock could not be read")
	}
	started := time.Now()
	time.Sleep(20 * time.Millisecond)
	slept := time.Since(started)
	after, ok := clock.Elapsed()
	// While the host is awake the reading tracks Go's monotonic clock.
	if advanced := after - before; !ok || advanced < 20*time.Millisecond || advanced > slept+time.Second {
		t.Fatalf("elapsed clock advanced %s across a %s sleep (ok=%t)", advanced, slept, ok)
	}
}

// Every caller gets its own fresh reading. With a shared cached value, a
// slower reader could overwrite a newer reading and a caller could then see
// the clock go backward.
func TestElapsedNeverGoesBackwardForConcurrentCallers(t *testing.T) {
	clock := newSystemClock()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var last time.Duration
			for range 20000 {
				reading, ok := clock.Elapsed()
				if !ok || reading < last {
					t.Errorf("reading %s after %s (ok=%t)", reading, last, ok)
					return
				}
				last = reading
			}
		}()
	}
	wg.Wait()
}

// scriptedClock replays Elapsed readings and counts the reads of both clocks.
type scriptedClock struct {
	readings []time.Duration
	failed   map[int]bool // Indexes of Elapsed reads that fail.
	wall     time.Time
	elapsed  int
	walls    int
}

func (s *scriptedClock) hostClock() hostClock {
	return hostClock{
		Elapsed: func() (time.Duration, bool) {
			i := s.elapsed
			s.elapsed++
			return s.readings[i], !s.failed[i]
		},
		Wall: func() time.Time {
			s.walls++
			return s.wall.Add(time.Duration(s.walls) * time.Hour)
		},
	}
}

// A suspension between the two reads of a sample would shift every label by
// its length, so such a sample is taken again.
func TestSampleRetriesWhenTheClocksWereReadFarApart(t *testing.T) {
	script := &scriptedClock{readings: []time.Duration{0, time.Hour, time.Hour, time.Hour + sampleSkew}, wall: time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)}
	got := script.hostClock().read()
	if !got.paired || got.elapsed != time.Hour+sampleSkew || !got.wall.Equal(script.wall.Add(2*time.Hour)) || script.elapsed != 4 || script.walls != 2 {
		t.Fatalf("sample did not retry to a pair within the bound: %+v after %d reads", got, script.elapsed)
	}
}

func TestSampleIsNotOkUnlessAPairWasTaken(t *testing.T) {
	wall := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	for name, script := range map[string]*scriptedClock{
		"three attempts further apart than the bound": {readings: []time.Duration{0, time.Hour, time.Hour, 2 * time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour}},
		"just over the bound every time":              {readings: []time.Duration{0, sampleSkew + 1, 10, 11 + sampleSkew, 20, 21 + sampleSkew, 30}},
		"second read before the first":                {readings: []time.Duration{10, 5, 10, 5, 10, 5, 10}},
		"first read fails":                            {readings: []time.Duration{0, 1, 0, 1, 0, 1, 2}, failed: map[int]bool{0: true, 2: true, 4: true}},
		"second read fails":                           {readings: []time.Duration{1, 0, 1, 0, 1, 0, 2}, failed: map[int]bool{1: true, 3: true, 5: true}},
	} {
		t.Run(name, func(t *testing.T) {
			script.wall = wall
			got := script.hostClock().read()
			if got.paired || !got.wall.IsZero() {
				t.Fatalf("an unpaired sample was returned as paired: %+v", got)
			}
			// After the attempts, one bare reading: usable for a gap, not for a label.
			if last := script.readings[len(script.readings)-1]; !got.ok || got.elapsed != last {
				t.Fatalf("the fallback reading = %+v, want %s", got, last)
			}
			if script.elapsed != 2*sampleAttempts+1 || script.walls != sampleAttempts || len(got.observations) != 2*sampleAttempts+1 {
				t.Fatalf("read made %d elapsed and %d wall reads and kept %d observations, want %d, %d and %d", script.elapsed, script.walls, len(got.observations), 2*sampleAttempts+1, sampleAttempts, 2*sampleAttempts+1)
			}
		})
	}
}

func TestSampleAcceptsEqualReadingsAndRecoversWithinItsAttempts(t *testing.T) {
	wall := time.Date(2026, 9, 10, 12, 0, 0, 0, time.UTC)
	// A coarse clock can return the same reading for two reads this close.
	coarse := &scriptedClock{readings: []time.Duration{7, 7}, wall: wall}
	if got := coarse.hostClock().read(); !got.paired || got.elapsed != 7 || coarse.elapsed != 2 {
		t.Fatalf("equal readings were rejected: %+v", got)
	}
	// Two bad attempts, then a pair on the last one.
	late := &scriptedClock{readings: []time.Duration{9, 5, 0, 0, 20, 21}, failed: map[int]bool{2: true}, wall: wall}
	if got := late.hostClock().read(); !got.paired || got.elapsed != 21 || !got.wall.Equal(wall.Add(3*time.Hour)) {
		t.Fatalf("a pair on the last attempt was not used: %+v", got)
	}
}

func TestSampleStripsGoMonotonicReading(t *testing.T) {
	got := newSystemClock().read()
	if !got.paired || got.wall != got.wall.Round(0) {
		t.Fatalf("label base keeps a monotonic reading that does not count suspended time: %+v", got)
	}
}
