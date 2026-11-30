//go:build !darwin && !linux

package core

import "time"

// suspendAwareClock is empty: no suspend-aware source is selected here.
const suspendAwareClock = ""

var processOrigin = time.Now()

// readHostElapsed uses Go's monotonic clock. Whether a host suspend is
// detected on these platforms depends on whether that clock advances during
// one, which this package does not establish.
func readHostElapsed() (time.Duration, bool) {
	return time.Since(processOrigin), true
}
