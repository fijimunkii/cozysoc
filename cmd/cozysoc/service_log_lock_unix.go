//go:build unix

package main

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// logLockWait bounds how long a controller waits for an erase holding its log.
var logLockWait = 10 * time.Second

// lockLogShared takes a shared lock on an open log file for as long as it stays
// open. While `service erase-data` holds it exclusively, it waits up to
// logLockWait and then fails, so an erase that stalls cannot hang a controller.
// Other lock failures are ignored: the lock only protects the file from
// deletion.
func lockLogShared(file *os.File) error {
	deadline := time.Now().Add(logLockWait)
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
		switch {
		case err == nil, !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR):
			return nil
		case time.Now().After(deadline):
			return errors.New("the log file is held by `cozysoc service erase-data`; try again when it finishes")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
