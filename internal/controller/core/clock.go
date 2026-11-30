package core

import (
	"sync/atomic"
	"time"
)

// hostClock is the controller's view of time. Elapsed is a monotonic reading
// from an arbitrary origin that keeps advancing while the host is suspended
// where the platform offers such a clock; it alone decides gaps. Wall labels
// times for people and is never compared against a threshold, so a wall-clock
// step can neither create a gap nor hide one.
type hostClock struct {
	Elapsed func() time.Duration
	Wall    func() time.Time
}

// newSystemClock prefers the platform's suspend-aware clock and falls back to
// Go's monotonic clock, which does not advance during a host suspend. The
// choice is made once so that readings never mix two origins.
func newSystemClock() hostClock {
	clock := hostClock{Wall: time.Now}
	if first, ok := suspendAwareElapsed(); ok {
		var last atomic.Int64
		last.Store(int64(first))
		clock.Elapsed = func() time.Duration {
			if reading, ok := suspendAwareElapsed(); ok {
				last.Store(int64(reading))
			}
			// A failed read repeats the previous reading: no time is invented.
			return time.Duration(last.Load())
		}
		return clock
	}
	origin := time.Now()
	clock.Elapsed = func() time.Duration { return time.Since(origin) }
	return clock
}

// sampleSkew bounds how far apart the two clock reads of one sample may be.
const sampleSkew = time.Millisecond

// sample reads both clocks as one instant. Labels are derived from the pair,
// so a suspension between the two reads would misplace every label by its
// length; the wall read is bracketed and retried instead. The wall reading is
// stripped of Go's monotonic reading because labels are shifted by durations
// that include suspended time, which that reading does not count.
func (c hostClock) sample() (time.Duration, time.Time) {
	var elapsed time.Duration
	var wall time.Time
	for range 3 {
		before := c.Elapsed()
		wall = c.Wall().Round(0)
		elapsed = c.Elapsed()
		if elapsed-before <= sampleSkew {
			break
		}
	}
	return elapsed, wall
}
