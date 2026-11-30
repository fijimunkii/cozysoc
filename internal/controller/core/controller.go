package core

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/capability"
)

const gapMultiplier = 3

// maxGapRecords bounds the in-memory gap record. Older gaps are dropped, and
// the record is then complete only from the oldest gap kept.
const maxGapRecords = 1024

// MaxObservationGaps is the most gaps an ObservationRecord can hold: every
// kept gap and one whose closing tick has not run yet.
const MaxObservationGaps = maxGapRecords + 1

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
	// lastTick is the Elapsed-clock reading of the latest tick that could be
	// read. haveTick is false until one exists.
	lastTick time.Duration
	haveTick bool
	// clockFault is set when the most recent tick, or the baseline, could not
	// read an advancing Elapsed clock. It clears at the next tick that can.
	clockFault bool
	gapCount   uint64
	// gaps holds the most recent gaps, oldest first, at most maxGapRecords.
	// gapsDropped is set once an older gap has been dropped to keep the bound.
	gaps        []gapRecord
	gapsDropped bool
	// since is the Elapsed-clock reading from which gaps are measured.
	since     time.Duration
	haveSince bool
	// started makes Start take effect once. A second call would run a second
	// ticker and re-baseline over ticks already recorded.
	started bool
}

// gapRecord bounds one gap by Elapsed-clock readings: the tick before it and
// the first tick after it.
//
// endWall is the wall-clock time of the tick that ended the gap, taken from
// the first paired clock sample at or after that tick; labelled is false until
// one could be taken. It is kept so the gap can be compared with timestamps
// that other records took from the wall clock near the same moment: a later
// wall-clock change does not move it. Health does not use it.
type gapRecord struct {
	start, end time.Duration
	endWall    time.Time
	labelled   bool
}

// ObservationGap bounds one gap in wall-clock time as it was when the gap
// ended: EndedAt is the first tick after the gap and StartedAt is EndedAt
// minus the gap's measured length, the last tick before it. For a gap whose
// next tick has not run yet, EndedAt is the read.
type ObservationGap struct {
	StartedAt time.Time
	EndedAt   time.Time
}

// ObservationRecord is this process's gap record as of one read. It is held
// in memory and lost when the process exits. Gaps are in the order they
// happened. GapsDropped means older gaps were dropped to keep the bound: the
// record is then complete only from the start of its first gap.
//
// Unlike the times in Health, these are not re-derived from the current wall
// clock, so a wall-clock change after a gap does not move it relative to
// timestamps stored near it. A wall-clock change while the controller was
// paused moves that gap's StartedAt by the size of the change, and gaps
// recorded either side of a change are then not in wall-clock order.
type ObservationRecord struct {
	ProcessStartedAt time.Time
	GapsDropped      bool
	Gaps             []ObservationGap
}

func New(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister) *Controller {
	return newController(version, configVersion, tickInterval, capabilities, newSystemClock())
}

func newController(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister, clock hostClock) *Controller {
	c := &Controller{
		version:       version,
		configVersion: configVersion,
		startedAt:     clock.Wall(),
		tickInterval:  tickInterval,
		capabilities:  capabilities,
		clock:         clock,
	}
	c.baselineLocked()
	return c
}

// baselineLocked starts interval measurement at now. A readable clock moves
// the latest tick forward, never backward, and clears an earlier fault. A
// clock that cannot be read drops any earlier baseline and marks the fault:
// the first readable tick then becomes the baseline, so time before it is not
// measured against a reading taken before this call.
func (c *Controller) baselineLocked() {
	now, ok := c.clock.Elapsed()
	if !ok {
		c.haveTick, c.clockFault = false, true
		return
	}
	if !c.haveTick || now > c.lastTick {
		c.lastTick, c.haveTick = now, true
	}
	// Until a gap is recorded, measurement starts at the latest baseline.
	if c.gapCount == 0 {
		c.since, c.haveSince = c.lastTick, true
	}
	c.clockFault = false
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
	c.baselineLocked()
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

	now, ok := c.clock.Elapsed()
	if !ok || (c.haveTick && now <= c.lastTick) {
		c.clockFault = true
		return
	}
	if c.haveTick && now-c.lastTick > c.tickInterval*gapMultiplier {
		c.gapCount++
		if len(c.gaps) == maxGapRecords {
			c.gaps = append(c.gaps[:0], c.gaps[1:]...)
			c.gapsDropped = true
		}
		c.gaps = append(c.gaps, gapRecord{start: c.lastTick, end: now})
	}
	if !c.haveTick && c.gapCount == 0 {
		// The first readable tick is the baseline; measurement starts here.
		c.since, c.haveSince = now, true
	}
	c.lastTick, c.haveTick, c.clockFault = now, true, false
	c.labelGapsLocked()
}

// labelGapsLocked gives every gap that has none yet its wall-clock label. It
// runs at each tick, so a gap is normally labelled by the tick that records
// it; a gap whose tick could not pair the clocks is labelled by the first
// later tick that can. Unlabelled gaps are always the most recent ones.
func (c *Controller) labelGapsLocked() {
	last := len(c.gaps) - 1
	if last < 0 || c.gaps[last].labelled {
		return
	}
	now := c.clock.sample()
	if !now.ok || now.elapsed < c.lastTick {
		return
	}
	for i := last; i >= 0 && !c.gaps[i].labelled; i-- {
		c.gaps[i].endWall, c.gaps[i].labelled = now.wall.Add(c.gaps[i].end-now.elapsed).UTC(), true
	}
}

// ObservationRecord returns an owned copy of the gap record, or false when
// the clocks cannot place it: no paired sample could be taken, the latest tick
// could not read an advancing clock, or no tick exists yet. A caller must then
// treat the record as unknown, not as empty.
//
// A gap is normally recorded by the first tick after it. A read that arrives
// before that tick still reports the gap, ended by the read itself, so a
// reader cannot miss a gap that has already ended. That entry is added beyond
// the bound and never displaces a recorded gap.
func (c *Controller) ObservationRecord() (ObservationRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	now := c.clock.sample()
	if !now.ok || !c.haveTick || c.clockFault || now.elapsed < c.lastTick {
		return ObservationRecord{}, false
	}
	record := ObservationRecord{ProcessStartedAt: c.startedAt.Round(0).UTC(), GapsDropped: c.gapsDropped, Gaps: make([]ObservationGap, 0, len(c.gaps)+1)}
	for _, gap := range c.gaps {
		ended := gap.endWall
		if !gap.labelled {
			ended = now.wall.Add(gap.end - now.elapsed).UTC()
		}
		record.Gaps = append(record.Gaps, ObservationGap{StartedAt: ended.Add(gap.start - gap.end), EndedAt: ended})
	}
	if now.elapsed-c.lastTick > c.tickInterval*gapMultiplier {
		ended := now.wall.UTC()
		record.Gaps = append(record.Gaps, ObservationGap{StartedAt: ended.Add(c.lastTick - now.elapsed), EndedAt: ended})
	}
	return record, true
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
	c.mu.RLock()
	defer c.mu.RUnlock()

	health := api.Health{State: "degraded", GapCount: c.gapCount}
	// Sampled under the lock, so no later tick can precede this instant.
	now := c.clock.sample()
	if !now.ok || !c.haveTick || c.clockFault || now.elapsed < c.lastTick {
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
