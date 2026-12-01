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
// the record then cannot answer for anything before the latest wall-clock
// time a dropped gap can be placed at.
const maxGapRecords = 1024

// MaxObservationGaps is the most closed gaps an ObservationRecord can hold.
const MaxObservationGaps = maxGapRecords

// maxClockSteps bounds the record of noticed wall-clock changes.
const maxClockSteps = 64

// clockStepFloor and clockStepDrift decide when the wall clock has been
// changed rather than merely drifted: over a span of monotonic time the two
// clocks may part by the floor plus the span divided by clockStepDrift, 200
// parts per million. The monotonic source is not disciplined, so it drifts
// against a wall clock that is, most visibly across a long suspend.
const (
	clockStepFloor = 500 * time.Millisecond
	clockStepDrift = 5000
)

// anchorHold is how long one paired reading stays the reference that later
// readings are compared with. Comparing each reading only with the one before
// it would let a run of changes, each within the tolerance, add up unnoticed;
// against a held reference they are noticed once they add up to more than the
// tolerance for the time since it.
const anchorHold = time.Hour

// stepGuardMargin widens the test for whether a stored timestamp predates a
// wall-clock change, for the imprecision of the timestamps compared.
const stepGuardMargin = 10 * time.Second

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
	// lastTickWall is the wall-clock time of lastTick: read in the same
	// paired sample, or reckoned from the anchor when that tick could read
	// only the Elapsed clock. lastTickPlaced is false when it is neither.
	lastTickWall   time.Time
	lastTickPlaced bool
	// The latest paired reading of both clocks. A tick that can read only
	// the Elapsed clock is placed by reckoning from it.
	pairedElapsed time.Duration
	pairedWall    time.Time
	havePaired    bool
	// The anchor is the paired reading that later paired readings are
	// compared with to notice a wall-clock change. It is replaced when a
	// change is noticed, and after anchorHold.
	anchorElapsed time.Duration
	anchorWall    time.Time
	haveAnchor    bool
	// steps holds the most recent noticed wall-clock changes, oldest first,
	// at most maxClockSteps. stepsDroppedSize is the total size of the older
	// ones dropped to keep the bound.
	steps            []clockStep
	stepsDroppedSize time.Duration
	// clockFault is set when the most recent tick, or the baseline, could not
	// read an advancing Elapsed clock. It clears at the next tick that can.
	clockFault bool
	gapCount   uint64
	// gaps holds the most recent gaps, oldest first, at most maxGapRecords.
	// gapsDropped is set once an older gap has been dropped to keep the bound,
	// and droppedThrough is then the latest wall-clock time any dropped gap
	// can be placed at.
	gaps           []gapRecord
	gapsDropped    bool
	droppedThrough time.Time
	// since is the Elapsed-clock reading from which gaps are measured. Health
	// reports it; it does not move once a tick has been recorded.
	since     time.Duration
	haveSince bool
	// The observation record begins at a reading that also has a wall-clock
	// time. That is since when the baseline paired the clocks. Otherwise, while
	// no gap has been recorded, it is the first later tick that pairs them.
	// sincePlaced is false until such a reading exists.
	sinceWall   time.Time
	sincePlaced bool
	// measuring is false until Start, or a first tick, begins measurement. A
	// reading taken at construction is only a provisional baseline: Start
	// replaces it, so nothing is measured from it.
	measuring bool
	// unplaced is set for good once a gap was recorded that cannot be placed
	// in wall-clock time: no paired reading existed on one side of it, or the
	// record had no placed beginning.
	unplaced bool
	// tickByRead is set when the latest tick was recorded by a Health read
	// rather than the ticker. The ticker's next reading can then equal it on a
	// coarse clock without the clock having stood still.
	tickByRead bool
	// started makes Start take effect once. A second call would run a second
	// ticker and re-baseline over ticks already recorded.
	started bool
}

// gapRecord bounds one gap by Elapsed-clock readings: the tick before it and
// the first tick after it.
//
// startWall and endWall are the wall-clock times of those two ticks. They are
// kept so the gap can be compared with timestamps that other records took
// from the wall clock near the same moments: a later wall-clock change does
// not move them. They are meaningful only while the controller is not
// unplaced. Health does not use them.
type gapRecord struct {
	start, end         time.Duration
	startWall, endWall time.Time
}

// clockStep is one noticed wall-clock change: at is the Elapsed reading of the
// paired sample that noticed it, and size how far the wall clock had moved
// beyond the monotonic time since the anchor, positive when set forward. size
// is net of whatever the wall clock moved unnoticed while that anchor was
// held, which is at most slack, the tolerance the change was tested against.
type clockStep struct {
	at    time.Duration
	size  time.Duration
	slack time.Duration
}

// ObservationStep is one noticed wall-clock change. Ago is how long before
// the read, on the monotonic clock, it was noticed; the change itself happened
// at or before that. Size is how far the wall clock moved beyond the time that
// passed since the reading it was compared with, positive when set forward.
// That is the change net of any drift over the same time, which can have
// hidden up to Slack of it: the change itself was Size give or take Slack.
type ObservationStep struct {
	Ago   time.Duration
	Size  time.Duration
	Slack time.Duration
}

// ObservationGap is one gap. StartedAt is the wall clock as the last tick
// before the gap read it, EndedAt as the first tick after the gap read it, and
// Length the gap's measured length.
//
// EndedAt minus StartedAt equals Length only while the wall clock ran
// undisturbed across the gap. If it was changed in between, the two differ by
// the change, and EndedAt can even precede StartedAt. A timestamp stored
// before the gap is on the clock StartedAt was read from and one stored after
// it on the clock EndedAt was read from, so a caller comparing the gap with
// stored timestamps places it both ways: from StartedAt for Length, and for
// Length up to EndedAt.
//
// That holds for one wall-clock change between the two ticks. After two or
// more, a timestamp stored between them is on a clock neither reading was
// taken from, and neither placement need reach it. Likewise a change inside
// the sample of a tick, within sampleSkew of its wall-clock read, leaves that
// reading on the old clock while timestamps stored from then on are on the
// new one. Each time is otherwise accurate to within sampleSkew.
type ObservationGap struct {
	StartedAt time.Time
	EndedAt   time.Time
	Length    time.Duration
}

// ObservationRecord is this process's gap record as of one read. It is held
// in memory and lost when the process exits.
//
// MeasuredSince is the wall-clock time of the reading the record begins at:
// normally the baseline taken at Start. The record says nothing about time
// before it, including time after the process was constructed.
//
// DroppedThrough is zero while the record holds every gap since
// MeasuredSince. Once older gaps were dropped to keep the bound it is the
// latest wall-clock time at which any dropped gap can be placed, and the
// record cannot answer for anything before that time. It is a wall-clock time
// and not a position in the record, because gaps recorded either side of a
// wall-clock change are not in wall-clock order.
//
// Pending is nil unless more than the gap threshold has passed since the
// latest tick: a gap is then open, or has ended without its closing tick
// having run. It has the shape of a closed gap, with the read standing in for
// the closing tick: EndedAt is the wall clock and Length the time since the
// latest tick, both from the one sample this read took.
//
// Steps are the wall-clock changes the controller noticed, oldest first, and
// StepsDroppedSize the total size and slack of older ones no longer listed. A change
// made while the controller is running is noticed at the next paired sample,
// one made while it was paused at the tick that closes the gap, and one that
// no tick has seen yet by the read itself, which records it. Changes are
// measured against a held reading, so they are noticed once
// they add up to more than the tolerance, half a second plus 200 parts per
// million of the time since that reading. The reading is replaced at the
// first paired sample at least an hour after it was taken, later if the host
// was suspended then. Smaller changes are not noticed, nor
// are changes that cancel out between two consecutive paired samples.
//
// ReadAt is the wall clock as this read's own sample read it. Ages in the
// record are as of that sample.
//
// Unlike the times in Health, these are not re-derived from the current wall
// clock, so a wall-clock change after a gap does not move it relative to
// timestamps stored near it.
type ObservationRecord struct {
	ReadAt           time.Time
	MeasuredSince    time.Time
	DroppedThrough   time.Time
	Gaps             []ObservationGap // Closed gaps, in the order they happened.
	Pending          *ObservationGap
	Steps            []ObservationStep
	StepsDroppedSize time.Duration
}

// WallClockChangedSince reports whether the wall clock may have been changed
// since the timestamp stored was taken from it. Such a timestamp cannot be
// compared with timestamps stored after the change, or with the gaps in this
// record.
//
// The timestamp's age is taken against ReadAt, the same sample the ages of
// the changes are measured from, so time that passes before or after this
// read, including a suspend, does not enter the comparison. That age is not
// exact. It is off by the size of every change made since the timestamp was
// stored, and by whatever the wall clock moved without being noticed: up to
// the tolerance for every reference reading held since, including the one
// each change was noticed against, whose drift is hidden inside that change's
// measured size. So each noticed change is tested against the age widened by
// the total size and slack of all noticed changes, the most that could have
// gone unnoticed since that change, and a margin. The answer errs towards true: it is also true for a timestamp stored
// shortly after a change.
func (r ObservationRecord) WallClockChangedSince(stored time.Time) bool {
	bound := r.ReadAt.Sub(stored) // Saturates, as do the additions below.
	bound = addSaturating(bound, stepGuardMargin)
	bound = addSaturating(bound, r.StepsDroppedSize)
	for _, step := range r.Steps {
		bound = addSaturating(bound, addSaturating(step.Size.Abs(), step.Slack))
	}
	for i, step := range r.Steps {
		if step.Ago <= addSaturating(bound, unnoticedSince(step.Ago, len(r.Steps)-i)) {
			return true
		}
	}
	return false
}

// unnoticedSince bounds how far the wall clock can have moved without a
// change being recorded over a span of monotonic time in which later changes
// were recorded: the drift allowance for the span, plus the floor once for
// every reference reading held in it. A reference is replaced after
// anchorHold and whenever a change is recorded.
func unnoticedSince(span time.Duration, later int) time.Duration {
	references := span/anchorHold + time.Duration(later) + 1
	return addSaturating(span/clockStepDrift, references*clockStepFloor)
}

// addSaturating adds a non-negative duration without wrapping.
func addSaturating(a, b time.Duration) time.Duration {
	if sum := a + b; sum >= a {
		return sum
	}
	return 1<<63 - 1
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
	}
	c.baselineLocked()
	return c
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
	// Measurement begins here, and so does what the record knows about the
	// wall clock: nothing noticed against a reading from before this call is
	// carried over.
	c.havePaired, c.haveAnchor = false, false
	c.steps, c.stepsDroppedSize = nil, 0
	now := c.clock.read()
	if !now.ok || (c.haveTick && now.elapsed <= c.lastTick) {
		c.haveTick, c.clockFault = false, true
		if c.gapCount == 0 {
			c.haveSince, c.sincePlaced = false, false
		}
		return
	}
	c.lastTick, c.haveTick, c.clockFault = now.elapsed, true, false
	c.lastTickWall, c.lastTickPlaced = c.placeLocked(now)
	if c.gapCount == 0 {
		c.since, c.haveSince = now.elapsed, true
		c.sinceWall, c.sincePlaced = now.wall, now.paired
	}
}

// placeLocked gives a tick's reading its wall-clock time. A paired sample
// supplies its own and is checked for a wall-clock change. A reading without
// one is reckoned from the latest paired sample by the monotonic time since:
// if the wall clock was changed in between, the next paired sample, or the
// next read of the record, notices it. With no paired sample the reading
// cannot be placed.
func (c *Controller) placeLocked(now clockRead) (time.Time, bool) {
	if !now.paired {
		if c.havePaired && now.elapsed >= c.pairedElapsed {
			return c.pairedWall.Add(now.elapsed - c.pairedElapsed), true
		}
		return time.Time{}, false
	}
	c.noticeStepLocked(now.elapsed, now.wall)
	c.pairedElapsed, c.pairedWall, c.havePaired = now.elapsed, now.wall, true
	return now.wall, true
}

// noticeStepLocked compares a paired reading with the anchor and records a
// wall-clock change when the wall clock moved by more or less than the
// monotonic time between them, beyond what drift explains. The reading
// becomes the anchor when there is none, when a change was recorded, or once
// the anchor has been held for anchorHold.
func (c *Controller) noticeStepLocked(elapsed time.Duration, wall time.Time) {
	if !c.haveAnchor || elapsed < c.anchorElapsed {
		c.anchorElapsed, c.anchorWall, c.haveAnchor = elapsed, wall, true
		return
	}
	span := elapsed - c.anchorElapsed
	size := wall.Sub(c.anchorWall) - span
	tolerance := clockStepFloor + span/clockStepDrift
	stepped := size.Abs() > tolerance
	if stepped {
		if len(c.steps) == maxClockSteps {
			dropped := c.steps[0]
			c.stepsDroppedSize = addSaturating(c.stepsDroppedSize, addSaturating(dropped.size.Abs(), dropped.slack))
			c.steps = append(c.steps[:0], c.steps[1:]...)
		}
		c.steps = append(c.steps, clockStep{at: elapsed, size: size, slack: tolerance})
	}
	if stepped || span >= anchorHold {
		c.anchorElapsed, c.anchorWall = elapsed, wall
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
	c.recordTickLocked(c.clock.read())
}

// recordTickLocked records that the controller ran at the reading now.
func (c *Controller) recordTickLocked(now clockRead) {
	if now.ok && c.haveTick && c.tickByRead && now.elapsed == c.lastTick {
		// The read that recorded the latest tick and this tick read the same
		// instant. That is one tick, not a clock that stood still.
		c.tickByRead = false
		return
	}
	if !now.ok || (c.haveTick && now.elapsed <= c.lastTick) {
		c.clockFault = true
		return
	}
	gap := c.haveTick && now.elapsed-c.lastTick > c.tickInterval*gapMultiplier
	if gap {
		c.gapCount++
		if len(c.gaps) == maxGapRecords {
			dropped := c.gaps[0]
			for _, at := range []time.Time{dropped.endWall, dropped.startWall.Add(dropped.end - dropped.start)} {
				if at.After(c.droppedThrough) {
					c.droppedThrough = at
				}
			}
			c.gaps = append(c.gaps[:0], c.gaps[1:]...)
			c.gapsDropped = true
		}
	}
	wall, placed := c.placeLocked(now)
	if gap {
		// A gap can be placed in wall-clock time only if the ticks either
		// side of it could be, and the record has a placed beginning. Without
		// a paired reading to reckon from, nothing can place it later: the
		// wall clock may have changed in between. The observation record is
		// unavailable from then on rather than guessed.
		if !placed || !c.lastTickPlaced || !c.sincePlaced {
			c.unplaced = true
		}
		c.gaps = append(c.gaps, gapRecord{start: c.lastTick, end: now.elapsed, startWall: c.lastTickWall, endWall: wall})
	}
	first := !c.haveTick
	c.lastTick, c.haveTick, c.clockFault, c.measuring = now.elapsed, true, false, true
	c.tickByRead = false
	c.lastTickWall, c.lastTickPlaced = wall, placed
	if c.gapCount > 0 {
		return
	}
	if first || !c.haveSince {
		// The first readable tick is the baseline.
		c.since, c.haveSince = now.elapsed, true
		c.sinceWall, c.sincePlaced = now.wall, now.paired
	} else if !c.sincePlaced && now.paired {
		// The baseline has no wall-clock time, so the observation record
		// cannot begin there. While no gap has been recorded it can begin at
		// this tick instead: nothing is lost by starting it later. What Health
		// reports as recorded_since stays at the baseline.
		c.sinceWall, c.sincePlaced = now.wall, true
	}
}

// ObservationRecord returns an owned copy of the gap record, or false when
// it cannot be placed in wall-clock time. A caller must then treat the record
// as unknown, not as empty. That is the case before measurement has begun,
// when no paired sample could be taken at the read, when the latest tick could
// not read an advancing clock or be placed, while the record has no placed
// beginning, and, for the rest of the process's life, once a gap was recorded
// that could not be placed.
//
// A gap is normally recorded by the first tick after it. A read that arrives
// before that tick reports it as Pending, so a reader cannot miss a gap that
// has already ended. In the same way a wall-clock change is normally noticed
// by the next paired tick; a read that arrives first notices and records it
// itself, so a later tick cannot lose it if the clock has moved back by then.
func (c *Controller) ObservationRecord() (ObservationRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clock.sample()
	if !c.measuring || !now.ok || (c.haveTick && now.elapsed < c.lastTick) {
		return ObservationRecord{}, false
	}
	// This is a paired sample like a tick's, whatever state the ticks are in:
	// what it shows about the wall clock is recorded, and later ticks that
	// cannot pair the clocks reckon from it.
	wall := now.wall.UTC()
	c.noticeStepLocked(now.elapsed, wall)
	c.pairedElapsed, c.pairedWall, c.havePaired = now.elapsed, wall, true
	if !c.haveTick || c.clockFault || !c.lastTickPlaced || !c.sincePlaced || c.unplaced {
		return ObservationRecord{}, false
	}
	record := ObservationRecord{ReadAt: wall, MeasuredSince: c.sinceWall, DroppedThrough: c.droppedThrough, StepsDroppedSize: c.stepsDroppedSize,
		Gaps: make([]ObservationGap, 0, len(c.gaps)), Steps: make([]ObservationStep, 0, len(c.steps))}
	for _, gap := range c.gaps {
		record.Gaps = append(record.Gaps, ObservationGap{StartedAt: gap.startWall, EndedAt: gap.endWall, Length: gap.end - gap.start})
	}
	if pending := now.elapsed - c.lastTick; pending > c.tickInterval*gapMultiplier {
		record.Pending = &ObservationGap{StartedAt: c.lastTickWall, EndedAt: wall, Length: pending}
	}
	for _, step := range c.steps {
		record.Steps = append(record.Steps, ObservationStep{Ago: now.elapsed - step.at, Size: step.size, Slack: step.slack})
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
	c.mu.Lock()
	defer c.mu.Unlock()

	// The controller is running while it answers, so a read is a tick: one
	// that finds more than the gap threshold since the latest tick closes the
	// gap, as the ticker's next tick would. Otherwise a read taken just after
	// the host wakes, before the ticker's next tick, would answer without a
	// gap that has already ended, or without one the next tick would then
	// record, and a caller could not tell that answer from one with nothing to
	// report. A read whose clock has not advanced records nothing and is not a
	// fault: a concurrent tick may have read the same instant.
	// One sample serves both as the tick and as the instant the answer is
	// labelled at, so nothing the read does can make its own answer stale.
	now := c.clock.read()
	if c.measuring && c.haveTick && now.ok && now.elapsed > c.lastTick {
		c.recordTickLocked(now)
		c.tickByRead = true
	}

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
