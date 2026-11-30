package core

import (
	"time"

	"golang.org/x/sys/unix"
)

// suspendAwareClock names the source for documentation and tests.
const suspendAwareClock = "CLOCK_BOOTTIME"

// readHostElapsed reads CLOCK_BOOTTIME, which includes time the system spent
// suspended. CLOCK_MONOTONIC, Go's monotonic source on Linux, does not.
func readHostElapsed() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
