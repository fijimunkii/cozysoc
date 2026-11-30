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
	lastGap    *gapReadings
	// started makes Start take effect once. A second call would run a second
	// ticker and re-baseline over ticks already recorded.
	started bool
}

// gapReadings bounds one gap by Elapsed-clock readings: the tick before it and
// the first tick after it. Wall-time labels are derived when the gap is read,
// from the wall clock as it is then.
type gapReadings struct {
	start, end time.Duration
}

func New(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister) *Controller {
	return newController(version, configVersion, tickInterval, capabilities, newSystemClock())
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
		c.lastGap = &gapReadings{start: c.lastTick, end: now}
	}
	c.lastTick, c.haveTick, c.clockFault = now, true, false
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
	if c.lastGap != nil {
		lastGap := label(c.lastGap.end)
		health.LastGapAt = &lastGap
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
