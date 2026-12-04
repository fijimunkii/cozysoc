package storage

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// retentionPolicy is the one live retention policy of an open store (ADR 0011
// section 2). The store, every pinned writer opened from it, the batch stager
// and legacy repair share the same pointer and read it whenever they compute
// an expiry; none keeps a copy. Only the standard duration can change. The
// other classes are fixed when the store opens.
//
// writes excludes evidence writes from a change. A writer that stores a
// standard-class expiry takes the read side (hold) before it computes the
// expiry and keeps it until its write commits or rolls back. A change takes
// the write side, so it waits for writes in flight and holds out new ones,
// then commits the setting and stores the new duration before it releases the
// lock. No write can therefore commit an expiry computed from the old
// duration after the change commits.
type retentionPolicy struct {
	fixed    map[domain.RetentionClass]time.Duration // never written after construction
	standard atomic.Int64
	writes   sync.RWMutex
	// wake holds one pending signal that a change needs clamp steps.
	wake chan struct{}
}

// newRetentionPolicy takes normalized durations for all four classes.
func newRetentionPolicy(durations map[domain.RetentionClass]time.Duration) *retentionPolicy {
	p := &retentionPolicy{fixed: make(map[domain.RetentionClass]time.Duration, 3), wake: make(chan struct{}, 1)}
	for class, duration := range durations {
		if class == domain.RetentionStandard {
			p.standard.Store(int64(duration))
			continue
		}
		p.fixed[class] = duration
	}
	return p
}

func (p *retentionPolicy) duration(class domain.RetentionClass) (time.Duration, bool) {
	if p == nil {
		return 0, false
	}
	if class == domain.RetentionStandard {
		d := time.Duration(p.standard.Load())
		return d, d > 0
	}
	d, ok := p.fixed[class]
	return d, ok
}

func (p *retentionPolicy) durations() map[domain.RetentionClass]time.Duration {
	result := make(map[domain.RetentionClass]time.Duration, 4)
	if p == nil {
		return result
	}
	for class, duration := range p.fixed {
		result[class] = duration
	}
	result[domain.RetentionStandard] = time.Duration(p.standard.Load())
	return result
}

// hold takes the read side of the write exclusion and returns its release.
// It must never be nested: a pending change blocks a second hold, so a
// goroutine that already holds one would wait for itself.
func (p *retentionPolicy) hold() func() {
	if p == nil {
		return func() {}
	}
	p.writes.RLock()
	return p.writes.RUnlock
}

// retentionPolicy returns the shared live policy of limits taken from an open
// store, or a new policy built from the configured durations.
func (l Limits) retentionPolicy() (*retentionPolicy, error) {
	if l.policy != nil {
		return l.policy, nil
	}
	normalized, err := normalizeLimits(l)
	if err != nil {
		return nil, err
	}
	return newRetentionPolicy(normalized.Retention), nil
}

// holdRetention holds out a retention change until the returned release is
// called. Public writers that may store a standard-class expiry call it first,
// before they begin a transaction, and release it after commit or rollback.
func (s *Store) holdRetention() func() {
	return s.limits.policy.hold()
}
