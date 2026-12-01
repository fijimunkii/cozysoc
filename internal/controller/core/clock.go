package core

import "time"

// hostClock is the controller's view of time. Elapsed is a monotonic reading
// from an arbitrary origin and reports whether the read succeeded; it alone
// decides gaps. Where the platform offers a suspend-aware source it keeps
// advancing while the host is suspended. Wall labels times for people and is
// never compared against a threshold, so a wall-clock step can neither create
// a gap nor hide one.
//
// Elapsed returns each caller its own fresh reading. Nothing is cached, so one
// reader can never hand another an older reading, and a failed read is
// reported as failed instead of repeating an earlier value: a caller must not
// take it to mean that no time passed.
//
// Running is a second monotonic clock, used only to tell two equal Elapsed
// readings taken at one instant from a clock that stopped between them. It
// need not count suspend and has its own origin; it is never compared with
// Elapsed. When it is nil, equal readings are always taken as one instant.
type hostClock struct {
	Elapsed func() (time.Duration, bool)
	Wall    func() time.Time
	Running func() time.Duration
}

// newSystemClock uses the source this platform was built with for the whole
// process lifetime. There is no runtime fallback: readings of two clocks do
// not share an origin, and a read that fails once must not switch suspend
// detection off for good.
func newSystemClock() hostClock {
	origin := time.Now()
	return hostClock{Elapsed: readHostElapsed, Wall: time.Now, Running: func() time.Duration { return time.Since(origin) }}
}

// running reads the Running clock, or zero when there is none.
func (c hostClock) running() time.Duration {
	if c.Running == nil {
		return 0
	}
	return c.Running()
}

// sampleSkew bounds how far apart the two clock reads of one sample may be.
const sampleSkew = time.Millisecond

// sampleAttempts is how often a sample is retried before it is given up.
const sampleAttempts = 3

// clockSample is one Elapsed reading with the wall time read alongside it.
// When ok is false no trustworthy pair was taken and neither value may be used.
type clockSample struct {
	elapsed time.Duration
	wall    time.Time
	ok      bool
}

// sample reads both clocks as one instant. Labels are derived from the pair,
// so a suspension between the two reads would misplace every label by its
// length. The wall read is therefore bracketed by two Elapsed reads, and the
// pair is accepted only if both succeeded, the second is not before the first
// and they are at most sampleSkew apart. Equal readings are accepted: on a
// coarse clock two reads this close can share a tick. After sampleAttempts
// failures the sample is reported as not ok rather than returned unpaired.
//
// The wall reading is stripped of Go's monotonic reading because labels are
// shifted by durations that include suspended time, which that reading does
// not count.
func (c hostClock) sample() clockSample {
	for range sampleAttempts {
		before, beforeOK := c.elapsed()
		wall := c.Wall().Round(0)
		after, afterOK := c.elapsed()
		if beforeOK && afterOK && after >= before && after-before <= sampleSkew {
			return clockSample{elapsed: after, wall: wall, ok: true}
		}
	}
	return clockSample{}
}

// clockRead is the clock reading of one read. When paired is true it comes
// from one sample and wall is the wall-clock time of elapsed. When only the
// Elapsed clock could be read, paired is false and wall is zero: the reading
// can still decide a gap, but nothing can be placed in wall-clock time from it.
//
// A read can take several Elapsed readings before it settles on one.
// observations holds every one of them in the order taken, each with the
// Running clock read just before and just after it, so a caller can record what a tick taking each of
// them would have noticed rather than only the one the read settled on.
type clockRead struct {
	elapsed      time.Duration
	wall         time.Time
	ok, paired   bool
	observations []clockObservation
}

type clockObservation struct {
	elapsed       time.Duration
	ok            bool
	before, after time.Duration // The Running clock either side of the reading.
}

// observeElapsed takes one Elapsed reading bracketed by Running readings.
func (c hostClock) observeElapsed() clockObservation {
	before := c.running()
	elapsed, ok := c.elapsed()
	return clockObservation{elapsed: elapsed, ok: ok, before: before, after: c.running()}
}

// read takes a paired sample and, if none can be taken, falls back to a bare
// Elapsed reading. A tick uses the sample's own Elapsed reading, so its wall
// time belongs to exactly the reading the gap is decided from. It retries
// pairing as sample does.
func (c hostClock) read() clockRead {
	var r clockRead
	observe := func() (time.Duration, bool) {
		o := c.observeElapsed()
		r.observations = append(r.observations, o)
		return o.elapsed, o.ok
	}
	for range sampleAttempts {
		before, beforeOK := observe()
		wall := c.Wall().Round(0)
		after, afterOK := observe()
		if beforeOK && afterOK && after >= before && after-before <= sampleSkew {
			r.elapsed, r.wall, r.ok, r.paired = after, wall.UTC(), true, true
			return r
		}
	}
	r.elapsed, r.ok = observe()
	return r
}

// readOne is a read of the Elapsed clock alone.
func (c hostClock) readOne() clockRead {
	o := c.observeElapsed()
	return clockRead{elapsed: o.elapsed, ok: o.ok, observations: []clockObservation{o}}
}

// elapsed reads the Elapsed clock and treats a negative reading as unreadable.
// The host clocks count up from boot, so a negative one is not a reading of
// them, and keeping readings non-negative means no difference between two of
// them, and no sum of such differences, can overflow.
func (c hostClock) elapsed() (time.Duration, bool) {
	elapsed, ok := c.Elapsed()
	return elapsed, ok && elapsed >= 0
}
