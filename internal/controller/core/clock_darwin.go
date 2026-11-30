package core

import (
	"time"

	"golang.org/x/sys/unix"
)

// suspendAwareClock names the source for documentation and tests.
const suspendAwareClock = "CLOCK_MONOTONIC_RAW"

// readHostElapsed reads CLOCK_MONOTONIC_RAW. On macOS it keeps incrementing
// while the system is asleep and is unaffected by frequency or time
// adjustments. CLOCK_MONOTONIC also counts sleep but follows time adjustments,
// so a wall-clock change could disturb it. Go's own monotonic clock uses
// mach_absolute_time (CLOCK_UPTIME_RAW), which does not count sleep.
func readHostElapsed() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC_RAW, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
