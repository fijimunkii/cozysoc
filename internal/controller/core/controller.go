package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	"github.com/fijimunkii/cozysoc/internal/controller/runstamp"
)

const gapMultiplier = 3

// maxGapRecords bounds the in-memory gap record that Health groups pauses
// from. Older gaps are dropped; gapCount and pausedTotal still count them.
const maxGapRecords = 1024

// MaxKeptGaps is how many of the most recent gaps Health groups pauses from.
const MaxKeptGaps = maxGapRecords

// pauseJoinWindow groups gaps for people: gaps separated by no more than this
// much running time are reported as one pause. A sleeping host wakes briefly
// for maintenance and sleeps again, so one sleep is recorded as several gaps.
const pauseJoinWindow = 5 * time.Minute

type capabilityLister interface {
	List() []capability.Instance
}

type Controller struct {
	version       string
	configVersion int
	startedAt     time.Time
	tickInterval  time.Duration
	capabilities  capabilityLister
	clock         hostClock

	mu sync.RWMutex
	// lifetime identifies one unbroken run of this controller's Elapsed
	// clock in the stamps it gives. Readings are comparable only between
	// stamps with the same lifetime. It is chosen at construction and chosen
	// again whenever the clock is seen going backwards or stopped.
	lifetime string
	// lastTick is the Elapsed-clock reading of the latest tick that could be
	// read. haveTick is false until one exists.
	lastTick time.Duration
	haveTick bool
	// clockFault is set when the most recent tick, or the baseline, could not
	// read an advancing Elapsed clock. It clears at the next tick that can.
	clockFault bool
	// gapCount counts the gaps of the current lifetime, and pausedTotal adds
	// up the time inside them. Both start again when the timeline breaks.
	gapCount    uint64
	pausedTotal time.Duration
	// gaps holds the most recent gaps, oldest first, at most maxGapRecords.
	// gapsDropped is set once an older gap has been dropped to keep the bound.
	gaps        []gapRecord
	gapsDropped bool
	// since is the Elapsed-clock reading from which gaps are measured. It does
	// not move once a tick has been recorded.
	since     time.Duration
	haveSince bool
	// measuring is false until Start, or a first tick, begins measurement. A
	// reading taken at construction is only a provisional baseline: Start
	// replaces it, so nothing is measured from it.
	measuring bool
	// lastTickAt is the Running clock as read just after lastTick. A later
	// Elapsed reading equal to lastTick is the same instant read again unless
	// the Running clock read just before it is more than sameInstantBound
	// past lastTickAt.
	lastTickAt time.Duration
	// broken is set when the timeline broke and no reading has begun a new
	// one yet. latestSeen is then the latest reading taken since the break.
	latestSeen time.Duration
	broken     bool
	// started makes Start take effect once. A second call would run a second
	// ticker and re-baseline over ticks already recorded.
	started bool
}

// gapRecord bounds one gap by Elapsed-clock readings: the tick before it and
// the first tick after it.
type gapRecord struct {
	start, end time.Duration
}

func New(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister) *Controller {
	return newController(version, configVersion, tickInterval, capabilities, newSystemClock())
}

// NewWithClocks is New with the clocks supplied by the caller: elapsed is a
// monotonic reading from an arbitrary origin, reporting whether the read
// succeeded, and wall the wall clock. It exists so that code outside this
// package can drive a controller through suspends and clock changes in tests.
// It has no Running clock, so equal Elapsed readings are always taken as one
// instant and a stopped clock is never noticed.
func NewWithClocks(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister, elapsed func() (time.Duration, bool), wall func() time.Time) *Controller {
	return newController(version, configVersion, tickInterval, capabilities, hostClock{Elapsed: elapsed, Wall: wall})
}

func newController(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister, clock hostClock) *Controller {
	c := &Controller{
		version:       version,
		configVersion: configVersion,
		startedAt:     time.Now(),
		tickInterval:  tickInterval,
		capabilities:  capabilities,
		clock:         clock,
		lifetime:      newLifetime(),
	}
	c.baselineLocked()
	return c
}

// newLifetime returns 128 random bits, so two controllers, including two runs
// of the same process id, never share one in practice. It is never stored, so
// a restarted controller cannot take on an earlier one's lifetime.
func newLifetime() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // Never fails; it crashes the program instead.
	return hex.EncodeToString(b[:])
}

// Lifetime identifies the current unbroken run of this controller's Elapsed
// clock: from construction, or from the latest time the clock was seen going
// backwards or stopped. A new process has a new lifetime.
func (c *Controller) Lifetime() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lifetime
}

// breakTimelineLocked handles a reading before the latest tick, or a tick
// that finds the clock where the latest tick left it. Readings taken before
// and after it are not on one timeline: the clock was reset, stopped, or is
// faulty, and the time between them is unknown. Stamps on either side must not
// be compared, so the controller takes a new lifetime, starts the counts that
// stamps carry again, drops the gaps it kept for Health, whose readings are on
// the old timeline, and measures again from the next readable tick or read, as
// at startup. at is the latest reading taken: the new timeline begins at the
// first reading after the latest one taken before it, so the clock must be
// seen advancing again, and a stopped clock is not taken up as a baseline
// while it stays stopped. Measurement counts as begun, so Start does not take
// a baseline over the break. Health starts again with it: the gap count,
// the kept gaps and recorded_since all belong to one timeline.
func (c *Controller) breakTimelineLocked(at time.Duration) {
	c.lifetime = newLifetime()
	c.latestSeen, c.broken, c.measuring = at, true, true
	c.gapCount, c.pausedTotal = 0, 0
	c.haveTick, c.haveSince, c.clockFault = false, false, true
	c.gaps, c.gapsDropped = nil, false
}

// baselineLocked starts interval measurement at now, and with it the record
// of gaps. A clock that cannot be read drops any earlier baseline and marks
// the fault: the first readable tick then becomes the baseline, so time before
// it is not measured against a reading taken before this call.
//
// The same holds when a baseline exists and this reading has not advanced
// past it, unless it is the same instant read again. Time has passed since
// that reading was taken, so a clock that shows none is not one to measure
// from; keeping the older reading would count startup time as part of the
// first interval. The next baseline must then be a reading after this one.
//
// A baseline taken after a gap was recorded moves the latest tick forward but
// leaves where the record begins alone.
func (c *Controller) baselineLocked() {
	o := c.clock.observeElapsed()
	elapsed, ok := o.elapsed, o.ok
	if ok && c.haveTick && elapsed == c.lastTick && sameInstant(o, c.lastTickAt) {
		c.clockFault = false
		return
	}
	if !ok || (c.haveTick && elapsed <= c.lastTick) {
		c.haveTick, c.clockFault = false, true
		if ok {
			c.broken, c.latestSeen = true, elapsed
			c.lifetime = newLifetime()
		}
		if c.gapCount == 0 {
			c.haveSince = false
		}
		return
	}
	c.lastTick, c.lastTickAt, c.haveTick, c.clockFault = elapsed, o.after, true, false
	if c.gapCount == 0 {
		c.since, c.haveSince = elapsed, true
	}
}

func (c *Controller) Version() string {
	return c.version
}

func (c *Controller) Start(ctx context.Context) {
	// Startup work between construction and Start is not measured: the baseline
	// is taken here. The ticker is created first and its first tick is due one
	// interval after that, so a delay between creating it and taking the
	// baseline shortens the first measured interval and is not recorded. A
	// ticker goroutine that then does not get to run for more than the gap
	// threshold is recorded as a gap like any other stall.
	//
	// Start takes effect once per controller; later calls do nothing.
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	ticker := time.NewTicker(c.tickInterval)
	// Measurement normally begins here. If ticks were already recorded by
	// hand, it began with the first of them and carries on: taking a new
	// baseline now would leave the time since the latest of them unmeasured
	// inside a record that claims to cover it.
	if !c.measuring {
		c.baselineLocked()
		c.measuring = true
	}
	c.mu.Unlock()
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.RecordTick()
			}
		}
	}()
}

// RecordTick records that the ticker ran now. A gap is decided only from the
// Elapsed clock: more than gapMultiplier intervals since the latest tick that
// could be read.
//
// A tick whose clock read fails is not a tick. It is never taken to mean that
// no time passed: the latest tick stays where it was and the fault is kept
// until a tick can read the clock again. That tick is measured against the
// latest readable one, so a run of unreadable ticks longer than the threshold
// is recorded as one gap bounded by the readable ticks either side of it. The
// controller cannot show that it ran without a suspend during such a run, and
// does not assume it did. If no tick could ever be read, the first readable
// one becomes the baseline and nothing before it is recorded.
//
// A tick whose reading has not advanced past the latest tick breaks the
// timeline instead, unless it is the same instant read again; see
// observeLocked and breakTimelineLocked.
func (c *Controller) RecordTick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.observeLocked(c.clock.observeElapsed())
}

// sameInstantBound bounds how far apart on the Running clock two equal
// Elapsed readings may be taken and still be one instant read twice on a
// coarse clock. Further apart, equal readings come from a clock that stopped.
// The host clocks resolve far finer.
const sameInstantBound = 100 * time.Millisecond

// sameInstant reports whether o may have been read within sameInstantBound
// of an earlier reading whose Running clock read just after it was
// earlierAfter. The Running clock read just before o bounds the separation
// from below, so a stall between a reading and its Running reads can only
// make a stopped clock pass for one instant, never the reverse.
func sameInstant(o clockObservation, earlierAfter time.Duration) bool {
	return o.before-earlierAfter <= sameInstantBound
}

// observeLocked records one Elapsed reading, taken by a tick or a read, with
// the Running clock read either side of it. Every reading the controller takes
// goes through here, in the order taken, so a read that takes several records
// what a tick taking each of them would.
//
// A failed reading marks the fault. A reading equal to the latest tick's is
// the same instant read again if at shows it came within sameInstantBound,
// and changes nothing; otherwise the clock stopped. A reading before the
// latest tick's, or a stop, breaks the timeline. Otherwise the reading is a
// tick: more than gapMultiplier intervals since the latest tick is a gap.
// While the timeline is broken, a reading begins the new one only if it is
// after the latest reading taken since the break.
func (c *Controller) observeLocked(o clockObservation) {
	elapsed, ok := o.elapsed, o.ok
	switch {
	case !ok:
		c.clockFault = true
		return
	case !c.haveTick && c.broken && elapsed <= c.latestSeen:
		// Not yet seen advancing since the break.
		c.latestSeen, c.clockFault = elapsed, true
		return
	case c.haveTick && elapsed == c.lastTick && sameInstant(o, c.lastTickAt):
		// One instant read again: a tick, but nothing new to record.
		c.measuring = true
		return
	case c.haveTick && elapsed <= c.lastTick:
		c.breakTimelineLocked(elapsed)
		return
	}
	if c.haveTick && elapsed-c.lastTick > c.tickInterval*gapMultiplier {
		c.gapCount++
		c.pausedTotal += elapsed - c.lastTick
		if len(c.gaps) == maxGapRecords {
			c.gaps = append(c.gaps[:0], c.gaps[1:]...)
			c.gapsDropped = true
		}
		c.gaps = append(c.gaps, gapRecord{start: c.lastTick, end: elapsed})
	}
	c.lastTick, c.lastTickAt, c.haveTick, c.clockFault, c.measuring = elapsed, o.after, true, false, true
	c.broken = false
	if !c.haveSince {
		// The first readable tick is the baseline.
		c.since, c.haveSince = elapsed, true
	}
}

// readTickLocked records a read's readings as ticks. The controller is running
// while it answers, so a read that finds more than the gap threshold since the
// latest tick closes the gap, as the ticker's next tick would. Otherwise a
// read taken just after the host wakes, before the ticker's next tick, would
// answer without a gap that has already ended, and a caller could not tell
// that answer from one with nothing to report. A read is also the first
// readable tick when measurement has begun without one. Before measurement has
// begun, a read records nothing.
func (c *Controller) readTickLocked(now clockRead) {
	if !c.measuring {
		return
	}
	for _, o := range now.observations {
		c.observeLocked(o)
	}
}

// Stamp marks a record about to be written with this controller's lifetime,
// its Elapsed reading, and the gaps recorded so far. A stamp is a read and so
// a tick: a gap that ended before it is closed and counted at the stamp, so no
// gap is open at any stamp, and work stamped just after a wake is after the
// gap the wake ended rather than inside it. The gaps between two stamps of one
// controller are then exactly the difference of their counts.
//
// It returns false when the controller cannot vouch for that: before
// measurement has begun, when the Elapsed clock cannot be read or reads before
// the latest tick, and while the latest tick could not read an advancing
// clock. Time before measurement began is not measured, so a stamp from then
// would count no gap for time that may have held one.
func (c *Controller) Stamp() (runstamp.Stamp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clock.readOne()
	c.readTickLocked(now)
	elapsed := now.elapsed
	if !c.measuring || !now.ok || !c.haveTick || c.clockFault || elapsed < c.lastTick {
		return runstamp.Stamp{}, false
	}
	return runstamp.Stamp{Lifetime: c.lifetime, ElapsedNS: int64(elapsed), GapCount: c.gapCount, PausedNS: int64(c.pausedTotal), ThresholdNS: int64(c.tickInterval * gapMultiplier)}, true
}

func (c *Controller) Status() api.Status {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return api.Status{
		APIVersion:          api.Version,
		ControllerVersion:   c.version,
		PID:                 os.Getpid(),
		StartedAt:           c.startedAt.UTC(),
		UptimeMS:            time.Since(c.startedAt).Milliseconds(),
		ConfigSchemaVersion: c.configVersion,
		Transport:           "unix",
	}
}

// Health reports "ok" only when measurement has begun, the clocks could be
// sampled as a pair, the latest tick could read an advancing clock, and no
// more than gapMultiplier intervals have passed since it. Otherwise the state
// is "degraded".
//
// Times are labels: the wall time of the sample shifted by the Elapsed time
// since the reading they label. They are present only when a paired sample was
// taken, it is not before the latest tick, and the latest tick could read an
// advancing clock; they are then never later than that sample's wall time.
// During a clock fault, or when the clocks cannot be read or paired, the times
// are omitted rather than derived from a clock known to be unreliable.
func (c *Controller) Health() api.Health {
	c.mu.Lock()
	defer c.mu.Unlock()

	// A read is a tick. One sample serves both as the tick and as the instant
	// the answer is labelled at, so nothing the read does can make its own
	// answer stale.
	now := c.clock.read()
	c.readTickLocked(now)

	health := api.Health{State: "degraded", GapCount: c.gapCount}
	if !c.measuring || !now.paired || !c.haveTick || c.clockFault || now.elapsed < c.lastTick {
		return health
	}
	label := func(reading time.Duration) time.Time { return now.wall.Add(reading - now.elapsed).UTC() }
	health.LastTickAt = label(c.lastTick)
	if c.haveSince {
		since := label(c.since)
		health.RecordedSince = &since
	}
	if last := len(c.gaps) - 1; last >= 0 {
		lastGap := label(c.gaps[last].end)
		health.LastGapAt = &lastGap
		// Walk back over the gaps that belong to the same pause.
		first, paused := last, c.gaps[last].end-c.gaps[last].start
		for first > 0 && c.gaps[first].start-c.gaps[first-1].end <= pauseJoinWindow {
			first--
			paused += c.gaps[first].end - c.gaps[first].start
		}
		health.LastPause = &api.HealthPause{
			StartedAt: label(c.gaps[first].start),
			EndedAt:   lastGap,
			GapCount:  uint64(last - first + 1),
			PausedMS:  paused.Milliseconds(),
			Truncated: first == 0 && c.gapsDropped,
		}
	}
	if now.elapsed-c.lastTick <= c.tickInterval*gapMultiplier {
		health.State = "ok"
	}
	return health
}

func (c *Controller) Capabilities() api.CapabilityList {
	var instances []capability.Instance
	if c.capabilities != nil {
		instances = c.capabilities.List()
	}
	return api.CapabilityList{
		CatalogSchemaVersion: capability.SchemaVersion,
		Capabilities:         instances,
	}
}
