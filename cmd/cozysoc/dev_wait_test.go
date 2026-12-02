//go:build unix

package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/statelock"
)

func exitedDevChild(t *testing.T) *devControllerProcess {
	t.Helper()
	cmd := exec.Command("/usr/bin/true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	process := &devControllerProcess{cmd: cmd, done: make(chan struct{})}
	go func() {
		process.waitErr = cmd.Wait()
		close(process.done)
	}()
	return process
}

func TestDevWaitsForAStartingControllerThatHoldsTheStateLock(t *testing.T) {
	stateDir := t.TempDir()
	lock, err := statelock.Acquire(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	child := exitedDevChild(t)
	<-child.done // Time the deadline from the exit, past the exit grace.
	ctx, cancel := context.WithTimeout(context.Background(), devControllerExitGrace+700*time.Millisecond)
	defer cancel()
	_, _, err = waitForDevController(ctx, stateDir, child)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait with another controller holding the lock = %v, want it still waiting at the deadline", err)
	}
}

func TestDevGivesUpWhenItsChildExitsAndNothingHoldsTheLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := waitForDevController(ctx, t.TempDir(), exitedDevChild(t))
	if err == nil || !strings.Contains(err.Error(), "exited before readiness") {
		t.Fatalf("wait after the child exited = %v", err)
	}
}
