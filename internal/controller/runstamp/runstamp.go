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
type Stamp struct {
	Lifetime  string `json:"lifetime"`
	ElapsedNS int64  `json:"elapsed_ns"`
	GapCount  uint64 `json:"gap_count"`
	PausedNS  int64  `json:"paused_ns"`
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
	if !lifetimePattern.MatchString(s.Lifetime) || s.ElapsedNS < 0 || s.PausedNS < 0 || s.PausedNS > s.ElapsedNS || s.GapCount > maxGapCount || uint64(s.PausedNS) < s.GapCount || (s.GapCount == 0) != (s.PausedNS == 0) {
		return ErrInvalid
	}
	return nil
}

// Between is what two valid stamps of one lifetime say about the time from
// earlier to later. It returns false when they are of different lifetimes or
// contradict each other: a later reading with fewer gaps, less paused time,
// more paused time than elapsed time, or gaps with less than a nanosecond of
// paused time each. Stamps carry no tick interval, so Between cannot check
// that each gap was longer than the controller's threshold; a pair that
// passes is consistent, not proven genuine.
func Between(earlier, later Stamp) (gaps uint64, pausedNS int64, ok bool) {
	if earlier.Lifetime != later.Lifetime || later.ElapsedNS < earlier.ElapsedNS || later.GapCount < earlier.GapCount || later.PausedNS < earlier.PausedNS {
		return 0, 0, false
	}
	gaps, pausedNS = later.GapCount-earlier.GapCount, later.PausedNS-earlier.PausedNS
	if pausedNS > later.ElapsedNS-earlier.ElapsedNS || uint64(pausedNS) < gaps || (gaps == 0) != (pausedNS == 0) {
		return 0, 0, false
	}
	return gaps, pausedNS, true
}
