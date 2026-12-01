package networkquality

import "time"

// MonotonicSpan returns the time between two marks read with time.Now(), using
// their monotonic readings, so a wall-clock step forward between them does not
// lengthen it. startWall and endWall are the wall times the evidence records for
// the same two readings. The result never exceeds their difference, because a
// measurement must fit inside its own recorded interval: when the monotonic span
// is longer, the wall interval is used. That happens when the thread stalls
// between the wall and monotonic halves of a reading, when Darwin's coarser wall
// clock rounds, and when the wall clock runs slow or goes back, which shortens
// the result by as much as it did with wall-clock timing and never lengthens it.
// A reversed wall interval or reversed marks give no span. If either mark lacks
// a monotonic reading, as Go omits outside the years 1885 to 2157, the marks' own
// wall times are used.
func MonotonicSpan(startMark, endMark, startWall, endWall time.Time) (time.Duration, bool) {
	if startMark.IsZero() || endMark.IsZero() {
		return 0, false
	}
	span := endMark.Sub(startMark)
	wall := endWall.Sub(startWall)
	if span < 0 || wall < 0 {
		return 0, false
	}
	return min(span, wall), true
}
