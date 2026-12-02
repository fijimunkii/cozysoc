// Package statelock holds an exclusive lock on a controller state directory.
//
// A controller holds it for its whole lifetime, from before it reads its
// configuration until it exits. Anything that must know no controller is using
// the directory, such as deleting its data, takes the same lock: while it is
// held, no controller can be running there or start.
package statelock

import (
	"errors"
	"os"
)

// ErrHeld means another process holds the lock. Its message matches the one a
// second controller reports when the first already owns the socket.
var ErrHeld = errors.New("controller is already running")

// Lock is an acquired state-directory lock. The open directory it locks is
// the directory the holder works in, even if the path is later replaced.
type Lock struct {
	dir *os.File
}

// Dir returns the locked, open directory. It stays valid until Release.
func (l *Lock) Dir() *os.File { return l.dir }

// Release unlocks the directory and closes it.
func (l *Lock) Release() error {
	if l == nil || l.dir == nil {
		return nil
	}
	err := l.dir.Close() // Closing the last descriptor releases the lock.
	l.dir = nil
	return err
}
