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

	mu       sync.RWMutex
	lastTick time.Duration // Elapsed-clock reading of the latest tick.
	gapCount uint64
	lastGap  *gapReadings
}

// gapReadings bounds one gap by Elapsed-clock readings: the tick before it and
// the first tick after it. Wall-time labels are derived when the gap is read,
// so they always agree with the wall clock as it is then.
type gapReadings struct {
	start, end time.Duration
}

func New(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister) *Controller {
	return newController(version, configVersion, tickInterval, capabilities, newSystemClock())
}

func newController(version string, configVersion int, tickInterval time.Duration, capabilities capabilityLister, clock hostClock) *Controller {
	return &Controller{
		version:       version,
		configVersion: configVersion,
		startedAt:     time.Now(),
		tickInterval:  tickInterval,
		capabilities:  capabilities,
		clock:         clock,
		lastTick:      clock.Elapsed(),
	}
}

func (c *Controller) Version() string {
	return c.version
}

func (c *Controller) Start(ctx context.Context) {
	// Measure the first interval from here: startup work between construction
	// and the first tick is not a gap in a running ticker.
	c.mu.Lock()
	c.lastTick = max(c.lastTick, c.clock.Elapsed())
	c.mu.Unlock()
	go func() {
		ticker := time.NewTicker(c.tickInterval)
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
// Elapsed clock: more than gapMultiplier intervals since the previous tick.
// A reading that does not advance is ignored, so the latest tick never moves
// backward.
func (c *Controller) RecordTick() {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clock.Elapsed()
	if now <= c.lastTick {
		return
	}
	if now-c.lastTick > c.tickInterval*gapMultiplier {
		c.gapCount++
		c.lastGap = &gapReadings{start: c.lastTick, end: now}
	}
	c.lastTick = now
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

func (c *Controller) Health() api.Health {
	c.mu.RLock()
	defer c.mu.RUnlock()

	// Sampled under the lock, so no later tick can precede this instant.
	now, wall := c.clock.sample()
	label := func(reading time.Duration) time.Time { return wall.Add(reading - now).UTC() }

	state := "ok"
	if now-c.lastTick > c.tickInterval*gapMultiplier {
		state = "degraded"
	}
	health := api.Health{
		State:      state,
		LastTickAt: label(c.lastTick),
		GapCount:   c.gapCount,
	}
	if c.lastGap != nil {
		lastGap := label(c.lastGap.end)
		health.LastGapAt = &lastGap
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
