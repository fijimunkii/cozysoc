package networkquality

import "time"

// MaxWallLag is how far the monotonic time between two readings may exceed the
// wall interval recorded for them before MonotonicSpan rejects it. Darwin's wall
// clock is coarser than its monotonic counter, and a slewing wall clock (NTP
// adjusts up to 500 ppm) runs slightly slow; over a two-second exchange both stay
// well inside one millisecond.
const MaxWallLag = time.Millisecond

// MonotonicSpan returns the time between two marks read with time.Now(), using
// their monotonic readings, so a wall-clock step between them does not change
// it. startWall and endWall are the wall times the evidence records for the same
// two moments; the result never exceeds their difference, because a measurement
// must fit inside its own recorded interval. A monotonic span longer than the
// wall interval by at most MaxWallLag is clamped to it. A longer excess means the
// wall clock went back or ran slow between the readings, and no span is given.
// If either mark lacks a monotonic reading, the marks' own wall times are used.
func MonotonicSpan(startMark, endMark, startWall, endWall time.Time) (time.Duration, bool) {
	if startMark.IsZero() || endMark.IsZero() {
		return 0, false
	}
	span := endMark.Sub(startMark)
	wall := endWall.Sub(startWall)
	if span < 0 || wall < 0 || span-wall > MaxWallLag {
		return 0, false
	}
	return min(span, wall), true
}
