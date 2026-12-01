// Package runstamp is the controller's mark on a saved record: which
// controller wrote it, and where on that controller's own monotonic timeline.
// Two stamps with the same lifetime can be compared without the wall clock,
// and say how many health gaps the controller recorded between them.
package runstamp

import (
	"errors"
	"regexp"
)

// Stamp is persisted inside audit payloads. Its values are read back from
// storage, so they are validated like any other stored input.
//
// Lifetime identifies one controller: 128 random bits chosen when it is
// created and never reused. ElapsedNS is the controller's monotonic clock,
// which counts host suspend and has an arbitrary origin, so it is comparable
// only within one lifetime. GapCount and PausedNS are the number of health
// gaps the controller had recorded when the stamp was taken and the total time
// inside them. A stamp is itself a health tick, so no gap is open at a stamp:
// the gaps between two stamps of one lifetime are exactly the difference of
// their counts, and the time inside them the difference of PausedNS.
// ThresholdNS is the controller's gap threshold: every gap is longer than it,
// so a count and a paused time that could not both be true are rejected.
//
// A lifetime is one unbroken run of the monotonic clock. It begins when the
// controller is created and again whenever the controller sees that clock go
// backwards, so two lifetimes mean a restart or a clock reset in between.
type Stamp struct {
	Lifetime    string `json:"lifetime"`
	ElapsedNS   int64  `json:"elapsed_ns"`
	GapCount    uint64 `json:"gap_count"`
	PausedNS    int64  `json:"paused_ns"`
	ThresholdNS int64  `json:"threshold_ns"`
}

// Source returns a stamp for a record about to be written, or false when the
// controller cannot vouch for one. A record is then written without a stamp,
// and nothing can later be said about controller pauses around it.
type Source func() (Stamp, bool)

var ErrInvalid = errors.New("controller stamp is invalid")

var lifetimePattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// maxGapCount keeps a stored count within what JSON numbers and the browser
// can carry exactly.
const maxGapCount = 1<<53 - 1

func (s Stamp) Validate() error {
	if !lifetimePattern.MatchString(s.Lifetime) || s.ElapsedNS < 0 || s.PausedNS < 0 || s.PausedNS > s.ElapsedNS || s.GapCount > maxGapCount ||
		s.ThresholdNS <= 0 || !possible(s.GapCount, s.PausedNS, s.ThresholdNS) {
		return ErrInvalid
	}
	return nil
}

// possible reports whether gaps gaps, each longer than threshold, can add up
// to exactly paused.
func possible(gaps uint64, paused, threshold int64) bool {
	if gaps == 0 || paused == 0 {
		return gaps == 0 && paused == 0
	}
	// Each gap is at least threshold+1. Divide rather than multiply, so a
	// large count cannot overflow.
	return uint64(paused)/uint64(threshold+1) >= gaps
}

// Between is what two valid stamps of one lifetime say about the time from
// earlier to later. It returns false when either is invalid, they are of
// different lifetimes or thresholds, or they contradict each other: a later
// reading with fewer gaps, less paused time, more paused time than elapsed
// time, or gaps that could not each be longer than the threshold. A pair that
// passes is consistent, not proven genuine.
func Between(earlier, later Stamp) (gaps uint64, pausedNS int64, ok bool) {
	if earlier.Validate() != nil || later.Validate() != nil || earlier.Lifetime != later.Lifetime || earlier.ThresholdNS != later.ThresholdNS ||
		later.ElapsedNS < earlier.ElapsedNS || later.GapCount < earlier.GapCount || later.PausedNS < earlier.PausedNS {
		return 0, 0, false
	}
	gaps, pausedNS = later.GapCount-earlier.GapCount, later.PausedNS-earlier.PausedNS
	if pausedNS > later.ElapsedNS-earlier.ElapsedNS || !possible(gaps, pausedNS, later.ThresholdNS) {
		return 0, 0, false
	}
	return gaps, pausedNS, true
}
