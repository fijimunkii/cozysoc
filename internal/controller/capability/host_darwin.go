package capability

import "golang.org/x/sys/unix"

// hostOSVersion reads the macOS product version from the kernel. It runs no
// process and returns an empty string when the value is unavailable.
func hostOSVersion() string {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	return version
}
