//go:build unix

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// lockLogShared takes a shared lock on an open log file for as long as it stays
// open. Failure is ignored: the lock only protects the file from deletion.
func lockLogShared(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
}
