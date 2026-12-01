package runstamp

import (
	"strings"
	"testing"
)

var lifetime = strings.Repeat("ab", 16)

const threshold = 6

func stamp(elapsed int64, gaps uint64, paused int64) Stamp {
	return Stamp{Lifetime: lifetime, ElapsedNS: elapsed, GapCount: gaps, PausedNS: paused, ThresholdNS: threshold}
}

func TestValidate(t *testing.T) {
	valid := []Stamp{
		stamp(0, 0, 0),
		stamp(10, 1, 7),
		stamp(100, 3, 21),
		stamp(1<<62, maxGapCount, 1<<61),
	}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v rejected", s)
		}
	}
	invalid := map[string]Stamp{
		"no lifetime":                  {ElapsedNS: 1, ThresholdNS: threshold},
		"upper-case lifetime":          {Lifetime: strings.Repeat("AB", 16), ElapsedNS: 1, ThresholdNS: threshold},
		"short lifetime":               {Lifetime: lifetime[:31], ElapsedNS: 1, ThresholdNS: threshold},
		"long lifetime":                {Lifetime: lifetime + "0", ElapsedNS: 1, ThresholdNS: threshold},
		"negative reading":             stamp(-1, 0, 0),
		"paused longer than elapsed":   stamp(10, 1, 11),
		"negative paused":              stamp(10, 1, -1),
		"gap without paused time":      stamp(10, 1, 0),
		"paused time without gap":      stamp(10, 0, 7),
		"count beyond JSON precision":  stamp(1<<62, maxGapCount+1, 1<<61),
		"gap no longer than threshold": stamp(10, 1, 6),
		"gaps too short together":      stamp(100, 3, 20),
		"no threshold":                 {Lifetime: lifetime, ElapsedNS: 1},
		"negative threshold":           {Lifetime: lifetime, ElapsedNS: 1, ThresholdNS: -1},
	}
	for name, s := range invalid {
		if err := s.Validate(); err == nil {
			t.Errorf("%s: %+v accepted", name, s)
		}
	}
}

func TestBetween(t *testing.T) {
	earlier := stamp(100, 2, 14)
	later := stamp(200, 5, 50)
	if gaps, paused, ok := Between(earlier, later); !ok || gaps != 3 || paused != 36 {
		t.Fatalf("Between = %d, %d, %v", gaps, paused, ok)
	}
	if gaps, paused, ok := Between(earlier, earlier); !ok || gaps != 0 || paused != 0 {
		t.Fatalf("Between a stamp and itself = %d, %d, %v", gaps, paused, ok)
	}
	other := later
	other.Lifetime = strings.Repeat("cd", 16)
	otherThreshold := later
	otherThreshold.ThresholdNS = 5
	contradictions := map[string]Stamp{
		"another lifetime":            other,
		"another threshold":           otherThreshold,
		"earlier reading":             stamp(99, 2, 14),
		"fewer gaps":                  stamp(200, 1, 50),
		"less paused":                 stamp(200, 5, 13),
		"paused longer than elapsed":  stamp(200, 5, 115),
		"gaps without paused time":    stamp(200, 3, 14),
		"paused time without gaps":    stamp(200, 2, 30),
		"gaps too short between them": stamp(200, 4, 27),
		"invalid later stamp":         stamp(200, 5, 20),
	}
	for name, s := range contradictions {
		if _, _, ok := Between(earlier, s); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}
