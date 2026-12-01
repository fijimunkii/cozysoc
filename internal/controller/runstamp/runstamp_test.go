package runstamp

import (
	"strings"
	"testing"
)

var lifetime = strings.Repeat("ab", 16)

func TestValidate(t *testing.T) {
	valid := []Stamp{
		{Lifetime: lifetime, ElapsedNS: 0},
		{Lifetime: lifetime, ElapsedNS: 10, GapCount: 1, PausedNS: 10},
		{Lifetime: lifetime, ElapsedNS: 1 << 62, GapCount: maxGapCount, PausedNS: 1 << 61},
	}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v rejected", s)
		}
	}
	invalid := []Stamp{
		{},
		{Lifetime: strings.Repeat("AB", 16), ElapsedNS: 1},
		{Lifetime: lifetime[:31], ElapsedNS: 1},
		{Lifetime: lifetime + "0", ElapsedNS: 1},
		{Lifetime: lifetime, ElapsedNS: -1},
		{Lifetime: lifetime, ElapsedNS: 10, GapCount: 1, PausedNS: 11},
		{Lifetime: lifetime, ElapsedNS: 10, GapCount: 1, PausedNS: -1},
		{Lifetime: lifetime, ElapsedNS: 10, GapCount: 1},
		{Lifetime: lifetime, ElapsedNS: 10, PausedNS: 1},
		{Lifetime: lifetime, ElapsedNS: 10, GapCount: maxGapCount + 1, PausedNS: 1},
		{Lifetime: lifetime, ElapsedNS: 10, GapCount: 3, PausedNS: 2},
	}
	for _, s := range invalid {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v accepted", s)
		}
	}
}

func TestBetween(t *testing.T) {
	earlier := Stamp{Lifetime: lifetime, ElapsedNS: 100, GapCount: 2, PausedNS: 50}
	later := Stamp{Lifetime: lifetime, ElapsedNS: 200, GapCount: 5, PausedNS: 120}
	if gaps, paused, ok := Between(earlier, later); !ok || gaps != 3 || paused != 70 {
		t.Fatalf("Between = %d, %d, %v", gaps, paused, ok)
	}
	if gaps, paused, ok := Between(earlier, earlier); !ok || gaps != 0 || paused != 0 {
		t.Fatalf("Between a stamp and itself = %d, %d, %v", gaps, paused, ok)
	}
	contradictions := map[string]Stamp{
		"another lifetime":              {Lifetime: strings.Repeat("cd", 16), ElapsedNS: 200, GapCount: 5, PausedNS: 120},
		"earlier reading":               {Lifetime: lifetime, ElapsedNS: 99, GapCount: 2, PausedNS: 50},
		"fewer gaps":                    {Lifetime: lifetime, ElapsedNS: 200, GapCount: 1, PausedNS: 120},
		"less paused":                   {Lifetime: lifetime, ElapsedNS: 200, GapCount: 5, PausedNS: 49},
		"paused longer than elapsed":    {Lifetime: lifetime, ElapsedNS: 200, GapCount: 5, PausedNS: 151},
		"gaps without paused time":      {Lifetime: lifetime, ElapsedNS: 200, GapCount: 3, PausedNS: 50},
		"paused time without gaps":      {Lifetime: lifetime, ElapsedNS: 200, GapCount: 2, PausedNS: 60},
		"gaps with no paused time each": {Lifetime: lifetime, ElapsedNS: 200, GapCount: 4, PausedNS: 51},
	}
	for name, s := range contradictions {
		if _, _, ok := Between(earlier, s); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}
