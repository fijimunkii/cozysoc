//go:build !unix

package statelock

import (
	"fmt"
	"os"
)

// Acquire opens dir without an exclusive lock: this platform has no supported
// controller service, so nothing relies on exclusion here.
func Acquire(dir string) (*Lock, error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open state directory: %w", err)
	}
	return &Lock{dir: file}, nil
}

// AcquireNoFollow is Acquire; this platform has no supported data deletion.
func AcquireNoFollow(dir string) (*Lock, error) { return Acquire(dir) }
