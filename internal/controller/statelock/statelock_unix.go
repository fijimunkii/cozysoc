//go:build unix

package statelock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Acquire opens dir, following a symlink at it as earlier controllers did, and
// takes a non-blocking exclusive lock on it. It returns ErrHeld when another
// holder has it.
func Acquire(dir string) (*Lock, error) { return acquire(dir, 0) }

// AcquireNoFollow is Acquire for callers that must not act through a symlink at
// dir, such as deleting the directory's contents.
func AcquireNoFollow(dir string) (*Lock, error) { return acquire(dir, unix.O_NOFOLLOW) }

func acquire(dir string, extra int) (*Lock, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|extra, 0)
	if err != nil {
		return nil, fmt.Errorf("open state directory for locking: %w", err)
	}
	file := os.NewFile(uintptr(fd), dir)
	for {
		err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrHeld
		}
		return nil, fmt.Errorf("lock state directory: %w", err)
	}
	return &Lock{dir: file}, nil
}
