package core

import (
	"time"

	"golang.org/x/sys/unix"
)

// suspendAwareClock names the source for documentation and tests.
const suspendAwareClock = "CLOCK_MONOTONIC_RAW"

// hostElapsedClockID is the clock readHostElapsed reads. It is a constant so
// a test can pin the choice itself, not only a reading that resembles it.
const hostElapsedClockID = unix.CLOCK_MONOTONIC_RAW

// readHostElapsed reads CLOCK_MONOTONIC_RAW. On macOS it keeps incrementing
// while the system is asleep and is unaffected by frequency or time
// adjustments. CLOCK_MONOTONIC also counts sleep but follows time adjustments,
// so a wall-clock change could disturb it. Go's own monotonic clock uses
// mach_absolute_time (CLOCK_UPTIME_RAW), which does not count sleep.
func readHostElapsed() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(hostElapsedClockID, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
