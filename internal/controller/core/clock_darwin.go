package core

import (
	"time"

	"golang.org/x/sys/unix"
)

// suspendAwareElapsed reads CLOCK_MONOTONIC, which on macOS keeps
// incrementing while the system is asleep. Go's own monotonic clock uses
// mach_absolute_time (CLOCK_UPTIME_RAW), which does not.
func suspendAwareElapsed() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
