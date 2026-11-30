package core

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func readDarwinClock(t *testing.T, id int32) time.Duration {
	t.Helper()
	var ts unix.Timespec
	if err := unix.ClockGettime(id, &ts); err != nil {
		t.Fatal(err)
	}
	return time.Duration(ts.Nano())
}

// The selected source is the suspend-inclusive clock: it is never behind the
// awake-only clock that Go's monotonic time is built on, and it is the raw
// clock rather than the one that follows time adjustments. The difference
// between the first two is the host's sleep since boot, which may be zero.
func TestDarwinSourceIsTheSuspendInclusiveRawClock(t *testing.T) {
	awakeOnly := readDarwinClock(t, unix.CLOCK_UPTIME_RAW)
	reading, ok := readHostElapsed()
	raw := readDarwinClock(t, unix.CLOCK_MONOTONIC_RAW)
	if !ok || reading < awakeOnly {
		t.Fatalf("source reads %s (ok=%t), behind the awake-only clock at %s", reading, ok, awakeOnly)
	}
	if reading > raw || raw-reading > time.Second {
		t.Fatalf("source reads %s, not CLOCK_MONOTONIC_RAW at %s", reading, raw)
	}
	t.Logf("CLOCK_MONOTONIC_RAW=%s CLOCK_MONOTONIC=%s CLOCK_UPTIME_RAW=%s sleep since boot=%s", raw, readDarwinClock(t, unix.CLOCK_MONOTONIC), awakeOnly, reading-awakeOnly)
}
