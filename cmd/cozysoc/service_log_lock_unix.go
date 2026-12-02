//go:build unix

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// lockLogShared takes a shared lock on an open log file for as long as it stays
// open, waiting while `service erase-data` holds it exclusively. Other failures
// are ignored: the lock only protects the file from deletion.
func lockLogShared(file *os.File) {
	for {
		if err := unix.Flock(int(file.Fd()), unix.LOCK_SH); !errors.Is(err, unix.EINTR) {
			return
		}
	}
}
