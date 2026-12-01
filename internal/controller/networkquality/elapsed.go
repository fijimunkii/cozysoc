package networkquality

import "time"

// MaxWallLag and MaxWallSlew bound how far the monotonic time between two
// readings may exceed the wall interval recorded for them: MaxWallLag plus
// 1/MaxWallSlew of the wall interval. Darwin's wall clock is coarser than its
// monotonic counter, and a wall clock being slewed runs slow; macOS slews by up
// to 0.5% during a large correction.
const (
	MaxWallLag  = time.Millisecond
	MaxWallSlew = 100
)

// MonotonicSpan returns the time between two marks read with time.Now(), using
// their monotonic readings, so a wall-clock step between them does not change
// it. startWall and endWall are the wall times the evidence records for the same
// two readings; the result never exceeds their difference, because a measurement
// must fit inside its own recorded interval. A monotonic span longer than the
// wall interval by no more than the allowance above is clamped to it, so the
// wall clock running slow or going back by that much can shorten the result by
// that much. A longer excess means the wall clock went back or ran slow by more,
// and no span is given. If either mark lacks a monotonic reading, as Go omits
// outside the years 1885 to 2157, the marks' own wall times are used.
func MonotonicSpan(startMark, endMark, startWall, endWall time.Time) (time.Duration, bool) {
	if startMark.IsZero() || endMark.IsZero() {
		return 0, false
	}
	span := endMark.Sub(startMark)
	wall := endWall.Sub(startWall)
	if span < 0 || wall < 0 || span-wall > MaxWallLag+wall/MaxWallSlew {
		return 0, false
	}
	return min(span, wall), true
}
