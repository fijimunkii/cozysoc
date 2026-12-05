package main

import (
	"context"
	"errors"
	"os"
	"time"
)

// Under launchd the controller notices when the executable at its own path is
// replaced, for example when an update swaps the app, and stops cleanly so
// launchd's KeepAlive starts the new one from the same path (ADR 0012). macOS
// keeps a running process alive when the file behind it is replaced, so
// without this the old build would run until the next login.
const (
	executableWatchInterval = time.Minute
	// executableWatchSettle is how long a new build must stay the same before
	// the controller stops for it, so a file still being copied is not run.
	executableWatchSettle = 10 * time.Second
)

// executableFingerprint identifies the build at a path by its Mach-O LC_UUID,
// the build identity service_app.go also matches on. Size and modification
// time only confirm that a new file has stopped changing.
type executableFingerprint struct {
	uuid    [16]byte
	size    int64
	modTime time.Time
}

var errExecutableNotReady = errors.New("executable is not a regular executable file")

// readExecutableFingerprint follows symlinks, as starting the path would.
func readExecutableFingerprint(path string) (executableFingerprint, error) {
	before, err := os.Stat(path)
	if err != nil {
		return executableFingerprint{}, err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0o111 == 0 {
		return executableFingerprint{}, errExecutableNotReady
	}
	uuid, err := machoUUID(path)
	if err != nil {
		return executableFingerprint{}, err
	}
	after, err := os.Stat(path)
	if err != nil {
		return executableFingerprint{}, err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return executableFingerprint{}, errExecutableNotReady
	}
	return executableFingerprint{uuid: uuid, size: after.Size(), modTime: after.ModTime()}, nil
}

type executableWatch struct {
	path     string
	read     func(string) (executableFingerprint, error)
	interval time.Duration
	settle   time.Duration
	initial  [16]byte
}

// newExecutableWatch records the build now at path. It fails when that build
// cannot be identified; the controller then runs without the watch.
func newExecutableWatch(path string, read func(string) (executableFingerprint, error), interval, settle time.Duration) (*executableWatch, error) {
	if path == "" || read == nil || interval <= 0 || settle <= 0 {
		return nil, errors.New("invalid executable watch")
	}
	current, err := read(path)
	if err != nil {
		return nil, err
	}
	return &executableWatch{path: path, read: read, interval: interval, settle: settle, initial: current.uuid}, nil
}

// run checks the path every interval until ctx ends. A different build must
// read the same twice, settle apart, before replaced is called, once. A path
// that is missing, unreadable, not executable or not a Mach-O file with a build
// UUID never counts as replaced: launchd could not start it, so the running
// controller keeps going.
func (w *executableWatch) run(ctx context.Context, replaced func()) {
	var candidate *executableFingerprint
	wait := w.interval
	for {
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		current, err := w.read(w.path)
		switch {
		case err != nil || current.uuid == w.initial:
			candidate, wait = nil, w.interval
		case candidate != nil && candidate.uuid == current.uuid && candidate.size == current.size && candidate.modTime.Equal(current.modTime):
			replaced()
			return
		default:
			candidate, wait = &current, w.settle
		}
	}
}
