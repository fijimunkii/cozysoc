//go:build !darwin && !linux

package core

import "time"

// suspendAwareElapsed has no implementation here, so the controller falls
// back to Go's monotonic clock and a host suspend is not detected.
func suspendAwareElapsed() (time.Duration, bool) {
	return 0, false
}
