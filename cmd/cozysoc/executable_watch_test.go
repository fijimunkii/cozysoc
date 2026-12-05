package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// runWatch runs a watch over a fake executable path until it reports a
// replacement or the wait ends, and reports whether it did.
func runWatch(t *testing.T, path string, during func(), wait time.Duration) bool {
	t.Helper()
	watch, err := newExecutableWatch(path, readExecutableFingerprint, 5*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replaced := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		watch.run(ctx, func() { close(replaced) })
	}()
	during()
	select {
	case <-replaced:
		<-done
		return true
	case <-time.After(wait):
		cancel()
		<-done
		return false
	}
}

func writeExecutable(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	// Replace by rename, as an update does.
	temp := path + ".new"
	if err := os.WriteFile(temp, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(temp, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(temp, path); err != nil {
		t.Fatal(err)
	}
}

func TestExecutableWatchStopsForAReplacedBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cozysoc")
	writeExecutable(t, path, fakeMachO(1, "old"), 0o755)
	if !runWatch(t, path, func() { writeExecutable(t, path, fakeMachO(2, "new"), 0o755) }, 5*time.Second) {
		t.Fatal("a replaced build was not noticed")
	}
}

func TestExecutableWatchIgnoresTheSameBuildAndUnusableFiles(t *testing.T) {
	for name, during := range map[string]func(t *testing.T, path string){
		"unchanged": func(*testing.T, string) {},
		// Re-signing rewrites the signature but keeps the build UUID.
		"same build re-signed": func(t *testing.T, path string) { writeExecutable(t, path, fakeMachO(1, "another signature"), 0o755) },
		"removed":              func(t *testing.T, path string) { _ = os.Remove(path) },
		"not executable":       func(t *testing.T, path string) { writeExecutable(t, path, fakeMachO(2, ""), 0o644) },
		"not Mach-O":           func(t *testing.T, path string) { writeExecutable(t, path, []byte("#!/bin/sh\n"), 0o755) },
		"no build UUID":        func(t *testing.T, path string) { writeExecutable(t, path, fakeMachO(0, ""), 0o755) },
		"directory": func(t *testing.T, path string) {
			_ = os.Remove(path)
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cozysoc")
			writeExecutable(t, path, fakeMachO(1, "old"), 0o755)
			if runWatch(t, path, func() { during(t, path) }, 300*time.Millisecond) {
				t.Fatal("the controller would stop for a build launchd could not start or that did not change")
			}
		})
	}
}

func TestExecutableWatchWaitsForANewFileToSettle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cozysoc")
	writeExecutable(t, path, fakeMachO(1, "old"), 0o755)
	reads := 0
	builds := []byte{1, 2, 3, 3}
	read := func(string) (executableFingerprint, error) {
		id := builds[min(reads, len(builds)-1)]
		reads++
		var uuid [16]byte
		uuid[0] = id
		return executableFingerprint{uuid: uuid, size: int64(id)}, nil
	}
	watch, err := newExecutableWatch(path, read, time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	replaced := 0
	watch.run(context.Background(), func() { replaced++ })
	// Initial build 1, then 2 (candidate), 3 (a different candidate), 3 (settled).
	if replaced != 1 || reads != 4 {
		t.Fatalf("replaced %d after %d reads", replaced, reads)
	}
}

func TestExecutableWatchNeedsAnIdentifiableBuild(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "cozysoc")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{script, filepath.Join(dir, "missing"), ""} {
		if _, err := newExecutableWatch(path, readExecutableFingerprint, time.Second, time.Second); err == nil {
			t.Fatalf("watching %q", path)
		}
	}
	// The running test binary is a Mach-O executable on macOS.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newExecutableWatch(self, readExecutableFingerprint, time.Second, time.Second); err != nil && isMachO(self) {
		t.Fatal(err)
	}
}

func isMachO(path string) bool {
	_, err := machoUUID(path)
	return err == nil
}
