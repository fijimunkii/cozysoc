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
)

const gapMultiplier = 3

// maxGapRecords bounds the in-memory gap record. Older gaps are dropped, and
// the record then cannot answer for anything before the end of the newest
// dropped gap.
const maxGapRecords = 1024

// MaxObservationGaps is the most gaps an ObservationRecord can hold.
const MaxObservationGaps = maxGapRecords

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
	// lifetime identifies this controller. Elapsed-clock readings are
	// comparable only between readings with the same lifetime.
	lifetime string

	mu sync.RWMutex
	// lastTick is the Elapsed-clock reading of the latest tick that could be
	// read. haveTick is false until one exists.
	lastTick time.Duration
	haveTick bool
	// clockFault is set when the most recent tick, or the baseline, could not
	// read an advancing Elapsed clock. It clears at the next tick that can.
	clockFault bool
	gapCount   uint64
	// gaps holds the most recent gaps, oldest first, at most maxGapRecords.
	// gapsDropped is set once an older gap has been dropped to keep the bound,
	// and droppedThrough is then the end of the newest dropped gap.
	gaps           []gapRecord
	gapsDropped    bool
	droppedThrough time.Duration
	// since is the Elapsed-clock reading from which gaps are measured. It does
	// not move once a tick has been recorded.
	since     time.Duration
	haveSince bool
	// measuring is false until Start, or a first tick, begins measurement. A
	// reading taken at construction is only a provisional baseline: Start
	// replaces it, so nothing is measured from it.
	measuring bool
	// tickByRead is set when the latest tick was recorded by a read rather
	// than the ticker. The ticker's next reading can then equal it on a coarse
	// clock without the clock having stood still.
	tickByRead bool
	// started makes Start take effect once. A second call would run a second
	// ticker and re-baseline over ticks already recorded.
	started bool
}

// gapRecord bounds one gap by Elapsed-clock readings: the tick before it and
// the first tick after it.
type gapRecord struct {
	start, end time.Duration
}

// ObservationGap is one gap: Start is the Elapsed-clock reading of the last
// tick before it, End that of the first tick after it.
type ObservationGap struct {
	Start, End time.Duration
}

// ObservationRecord is this controller's gap record as of one read, on the
// Elapsed clock of the controller identified by Lifetime. It is held in memory
// and lost when the process exits. Its readings are comparable with a Stamp
// of the same lifetime and with nothing else: the Elapsed clock has an
// arbitrary origin and starts again with the host.
//
// The record covers the time from MeasuredSince to ReadAt. Every gap of more
// than the threshold between two readable ticks in that time is listed, except
// that once older gaps were dropped to keep the bound, Dropped is set and the
// record cannot answer for anything before DroppedThrough. The read is itself
// a tick, so a gap that had ended before the read, without the ticker's next
// tick having run yet, is closed by the read and listed.
type ObservationRecord struct {
	Lifetime       string
	ReadAt         time.Duration
	MeasuredSince  time.Duration
	Dropped        bool
	DroppedThrough time.Duration
	Gaps           []ObservationGap // In the order they happened.
}

// Stamp is one reading of a controller's Elapsed clock, identified by the
// controller's lifetime.
type Stamp struct {
	Lifetime string
	Elapsed  time.Duration
}

func New(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister) *Controller {
	return newController(version, configVersion, tickInterval, capabilities, newSystemClock())
}

// NewWithClocks is New with the clocks supplied by the caller: elapsed is a
// monotonic reading from an arbitrary origin, reporting whether the read
// succeeded, and wall the wall clock. It exists so that code outside this
// package can drive a controller through suspends and clock changes in tests.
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
// of the same process id, never share one in practice.
func newLifetime() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // Never fails; it crashes the program instead.
	return hex.EncodeToString(b[:])
}

// Lifetime identifies this controller for as long as it exists. A new process
// has a new lifetime.
func (c *Controller) Lifetime() string {
	return c.lifetime
}

// baselineLocked starts interval measurement at now, and with it the record
// of gaps. A clock that cannot be read drops any earlier baseline and marks
// the fault: the first readable tick then becomes the baseline, so time before
// it is not measured against a reading taken before this call.
//
// The same holds when a baseline exists and this reading has not advanced
// past it. Time has passed since that reading was taken, so a clock that shows
// none is not one to measure from; keeping the older reading would count
// startup time as part of the first interval.
//
// A baseline taken after a gap was recorded moves the latest tick forward but
// leaves where the record begins alone.
func (c *Controller) baselineLocked() {
	elapsed, ok := c.clock.Elapsed()
	if !ok || (c.haveTick && elapsed <= c.lastTick) {
		c.haveTick, c.clockFault = false, true
		if c.gapCount == 0 {
			c.haveSince = false
		}
		return
	}
	c.lastTick, c.haveTick, c.clockFault = elapsed, true, false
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
// A tick whose clock read fails, or whose reading has not advanced past the
// latest tick, is not a tick. It is never taken to mean that no time passed:
// the latest tick stays where it was and the fault is kept until a tick can
// read the clock again. That tick is measured against the latest readable
// one, so a run of unreadable ticks longer than the threshold is recorded as
// one gap bounded by the readable ticks either side of it. The controller
// cannot show that it ran without a suspend during such a run, and does not
// assume it did. If no tick could ever be read, the first readable one becomes
// the baseline and nothing before it is recorded.
func (c *Controller) RecordTick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	elapsed, ok := c.clock.Elapsed()
	c.recordTickLocked(elapsed, ok)
}

// recordTickLocked records that the controller ran at the Elapsed reading.
func (c *Controller) recordTickLocked(elapsed time.Duration, ok bool) {
	if ok && c.haveTick && c.tickByRead && elapsed == c.lastTick {
		// The read that recorded the latest tick and this tick read the same
		// instant. That is one tick, not a clock that stood still.
		c.tickByRead = false
		return
	}
	if !ok || (c.haveTick && elapsed <= c.lastTick) {
		c.clockFault = true
		return
	}
	if c.haveTick && elapsed-c.lastTick > c.tickInterval*gapMultiplier {
		c.gapCount++
		if len(c.gaps) == maxGapRecords {
			// Gaps are in Elapsed order, so the one dropped is the newest
			// dropped so far.
			c.droppedThrough, c.gapsDropped = c.gaps[0].end, true
			c.gaps = append(c.gaps[:0], c.gaps[1:]...)
		}
		c.gaps = append(c.gaps, gapRecord{start: c.lastTick, end: elapsed})
	}
	first := !c.haveTick
	c.lastTick, c.haveTick, c.clockFault, c.measuring = elapsed, true, false, true
	c.tickByRead = false
	if c.gapCount == 0 && (first || !c.haveSince) {
		// The first readable tick is the baseline.
		c.since, c.haveSince = elapsed, true
	}
}

// readTickLocked records a read as a tick. The controller is running while it
// answers, so a read that finds more than the gap threshold since the latest
// tick closes the gap, as the ticker's next tick would. Otherwise a read taken
// just after the host wakes, before the ticker's next tick, would answer
// without a gap that has already ended, and a caller could not tell that
// answer from one with nothing to report. A read whose clock has not advanced
// records nothing and is not a fault: a concurrent tick may have read the same
// instant.
func (c *Controller) readTickLocked(elapsed time.Duration, ok bool) {
	if c.measuring && c.haveTick && ok && elapsed > c.lastTick {
		c.recordTickLocked(elapsed, true)
		c.tickByRead = true
	}
}

// ObservationRecord returns an owned copy of the gap record, or false when
// the controller cannot vouch for it. A caller must then treat the record as
// unknown, not as empty. That is the case before measurement has begun, when
// the Elapsed clock cannot be read at the read or reads before the latest
// tick, and while the latest tick could not read an advancing clock.
func (c *Controller) ObservationRecord() (ObservationRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elapsed, ok := c.clock.Elapsed()
	c.readTickLocked(elapsed, ok)
	if !c.measuring || !ok || !c.haveTick || !c.haveSince || c.clockFault || elapsed < c.lastTick {
		return ObservationRecord{}, false
	}
	record := ObservationRecord{
		Lifetime: c.lifetime, ReadAt: elapsed, MeasuredSince: c.since,
		Dropped: c.gapsDropped, DroppedThrough: c.droppedThrough,
		Gaps: make([]ObservationGap, 0, len(c.gaps)),
	}
	for _, gap := range c.gaps {
		record.Gaps = append(record.Gaps, ObservationGap{Start: gap.start, End: gap.end})
	}
	return record, true
}

// Stamp reads the Elapsed clock for a record that is to be compared with the
// gap record later, or returns false when it cannot be read or reads before
// the latest tick. A stamp is a read and so a tick: a gap that ended before
// it is closed at or before the stamp, so work stamped after a wake never
// appears to overlap the gap the wake ended.
func (c *Controller) Stamp() (Stamp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elapsed, ok := c.clock.Elapsed()
	c.readTickLocked(elapsed, ok)
	if !ok || (c.haveTick && elapsed < c.lastTick) {
		return Stamp{}, false
	}
	return Stamp{Lifetime: c.lifetime, Elapsed: elapsed}, true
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

// Health reports "ok" only when the clocks could be sampled as a pair, the
// latest tick could read the clock, and no more than gapMultiplier intervals
// have passed since it. Otherwise the state is "degraded".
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
	c.readTickLocked(now.elapsed, now.ok)

	health := api.Health{State: "degraded", GapCount: c.gapCount}
	if !now.paired || !c.haveTick || c.clockFault || now.elapsed < c.lastTick {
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
