package main

import (
	"regexp"

	"golang.org/x/sys/unix"
)

var bootSessionPattern = regexp.MustCompile(`^[0-9A-Fa-f-]{36}$`)

// bootSession identifies this boot, so a suspend-aware uptime reading recorded
// before a controller restart can be compared only within the same boot.
func bootSession() (string, bool) {
	id, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil || !bootSessionPattern.MatchString(id) {
		return "", false
	}
	return id, true
}
