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

func TestTakeReturnsOnlyVouchedValidCopies(t *testing.T) {
	want := stamp(10, 1, 7)
	got := Take(func() (Stamp, bool) { return want, true })
	if got == nil || *got != want {
		t.Fatalf("Take = %+v", got)
	}
	for name, src := range map[string]Source{
		"nil":     nil,
		"refused": func() (Stamp, bool) { return want, false },
		"invalid": func() (Stamp, bool) { return Stamp{Lifetime: lifetime, ElapsedNS: -1}, true },
		"panic":   func() (Stamp, bool) { panic("source failed") },
	} {
		if s := Take(src); s != nil {
			t.Errorf("%s: Take = %+v", name, s)
		}
	}
	c := Clone(got)
	c.ElapsedNS = 99
	if got.ElapsedNS != 10 || Clone(nil) != nil {
		t.Fatal("Clone aliases its input")
	}
}

func TestBracketed(t *testing.T) {
	before := stamp(1000, 1, 7)
	for name, tc := range map[string]struct {
		after Stamp
		want  bool
	}{
		"same reading":  {before, true},
		"at the bound":  {stamp(1000+int64(MaxStampBracket), 1, 7), true},
		"beyond":        {stamp(1000+int64(MaxStampBracket)+1, 1, 7), false},
		"backwards":     {stamp(999, 1, 7), false},
		"new lifetime":  {Stamp{Lifetime: strings.Repeat("cd", 16), ElapsedNS: 1, ThresholdNS: threshold}, false},
		"fewer gaps":    {stamp(1001, 0, 0), false},
		"invalid after": {Stamp{Lifetime: lifetime, ElapsedNS: -1, ThresholdNS: threshold}, false},
	} {
		after := tc.after
		if got := Bracketed(&before, &after); got != tc.want {
			t.Errorf("%s: Bracketed = %v", name, got)
		}
	}
	if Bracketed(nil, &before) || Bracketed(&before, nil) {
		t.Fatal("a missing stamp brackets nothing")
	}
}

func TestInOrder(t *testing.T) {
	sa, sb, so := stamp(100, 0, 0), stamp(200, 1, 50), stamp(300, 0, 0)
	so.Lifetime = strings.Repeat("cd", 16)
	a, b, other := &sa, &sb, &so
	sc := stamp(250, 1, 50)
	sc.ThresholdNS++
	otherThreshold := &sc
	for name, stamps := range map[string][]*Stamp{
		"none":        {nil, nil, nil},
		"one":         {nil, a, nil},
		"in order":    {a, b, b},
		"skip absent": {a, nil, b},
		// A restart or clock reset starts a new lifetime, whose counts start
		// again; only stamps of one lifetime are compared.
		"new lifetime":         {b, other},
		"new lifetime skipped": {a, nil, other},
	} {
		if !InOrder(stamps...) {
			t.Errorf("%s: rejected", name)
		}
	}
	for name, stamps := range map[string][]*Stamp{
		"backwards":         {b, a},
		"lifetime returns":  {a, other, b},
		"another threshold": {b, otherThreshold},
		"invalid":           {{Lifetime: lifetime, ElapsedNS: -1, ThresholdNS: threshold}},
	} {
		if InOrder(stamps...) {
			t.Errorf("%s: accepted", name)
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
