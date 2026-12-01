package networkquality

import (
	"testing"
	"time"
)

func TestMonotonicSpanIgnoresWallClockSteps(t *testing.T) {
	mark := time.Now() // Carries a monotonic reading; Add keeps it.
	wall := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		elapsed    time.Duration // Monotonic time between the marks.
		wallSpan   time.Duration // Recorded wall interval.
		want       time.Duration
		wantOK     bool
		zeroMarker bool
	}{
		{name: "steady clocks", elapsed: 30 * time.Millisecond, wallSpan: 30 * time.Millisecond, want: 30 * time.Millisecond, wantOK: true},
		{name: "wall stepped forward", elapsed: 30 * time.Millisecond, wallSpan: 2030 * time.Millisecond, want: 30 * time.Millisecond, wantOK: true},
		{name: "coarse wall clamps", elapsed: 30*time.Millisecond + 800*time.Microsecond, wallSpan: 30 * time.Millisecond, want: 30 * time.Millisecond, wantOK: true},
		{name: "slewing wall clamps", elapsed: 3 * time.Second, wallSpan: 2985 * time.Millisecond, want: 2985 * time.Millisecond, wantOK: true},
		{name: "stall before the monotonic read clamps", elapsed: 30 * time.Millisecond, wallSpan: 20 * time.Millisecond, want: 20 * time.Millisecond, wantOK: true},
		{name: "wall stepped back keeps the wall interval", elapsed: 500 * time.Millisecond, wallSpan: 200 * time.Millisecond, want: 200 * time.Millisecond, wantOK: true},
		{name: "wall reversed", elapsed: 30 * time.Millisecond, wallSpan: -time.Second},
		{name: "marks reversed", elapsed: -time.Millisecond, wallSpan: 30 * time.Millisecond},
		{name: "missing mark", elapsed: 30 * time.Millisecond, wallSpan: 30 * time.Millisecond, zeroMarker: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			end := mark.Add(tc.elapsed)
			if tc.zeroMarker {
				end = time.Time{}
			}
			got, ok := MonotonicSpan(mark, end, wall, wall.Add(tc.wallSpan))
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("MonotonicSpan = %s, %v; want %s, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestMonotonicSpanFallsBackToMarkWallTimes(t *testing.T) {
	start := time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC) // No monotonic reading.
	end := start.Add(40 * time.Millisecond)
	if got, ok := MonotonicSpan(start, end, start, end); !ok || got != 40*time.Millisecond {
		t.Fatalf("MonotonicSpan = %s, %v", got, ok)
	}
}
