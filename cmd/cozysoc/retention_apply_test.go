package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

type fakeRetentionApplyStore struct {
	mu        sync.Mutex
	remaining int
	steps     int
	fail      error
	finished  chan struct{}
	wake      chan struct{}
}

func (s *fakeRetentionApplyStore) RetentionApplyWake() <-chan struct{} { return s.wake }

func (s *fakeRetentionApplyStore) RetentionApplyPending(context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remaining > 0, nil
}

func (s *fakeRetentionApplyStore) RunRetentionApplyStep(ctx context.Context) (storage.RetentionApplyStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail != nil {
		return storage.RetentionApplyStep{}, s.fail
	}
	s.steps++
	s.remaining--
	step := storage.RetentionApplyStep{Applying: true, Phase: "observations", Clamped: map[string]int64{"observations": 3, "batch_claims": 2}, Batches: 1, Done: s.remaining == 0}
	if step.Done {
		close(s.finished)
	}
	return step, nil
}

func withRetentionApplyTiming(t *testing.T, poll, pace time.Duration) {
	t.Helper()
	oldPoll, oldPace := retentionApplyPollInterval, retentionApplyStepPace
	retentionApplyPollInterval, retentionApplyStepPace = poll, pace
	t.Cleanup(func() { retentionApplyPollInterval, retentionApplyStepPace = oldPoll, oldPace })
}

func TestRetentionApplyWorkerRunsPendingStepsAndStops(t *testing.T) {
	withRetentionApplyTiming(t, time.Hour, time.Millisecond)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	store := &fakeRetentionApplyStore{remaining: 3, finished: make(chan struct{})}
	stop, err := startRetentionApplyWorker(context.Background(), store, logger)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("pending steps did not run")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
	if store.steps != 3 {
		t.Fatal(store.steps)
	}
	if !strings.Contains(logs.String(), "clamped=5 batches=1 done=true") {
		t.Fatal(logs.String())
	}
	if _, err := startRetentionApplyWorker(context.Background(), nil, logger); err == nil {
		t.Fatal("nil store accepted")
	}
}

func TestRetentionApplyWorkerLogsNoErrorDetails(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	for err, want := range map[error]string{
		errors.New("scope.home 02:00:00:00:00:01"):                                     "retention_apply_step_failed",
		fmt.Errorf("%w: scope.home 02:00:00:00:00:01", storage.ErrRetentionApplyStuck): "retention_apply_stuck",
		fmt.Errorf("%w: scope.home 02:00:00:00:00:01", storage.ErrRetentionApplyBusy):  "retention_apply_busy",
	} {
		logs.Reset()
		store := &fakeRetentionApplyStore{remaining: 1, fail: err}
		wait := runRetentionApplyOnce(context.Background(), store, logger)
		if (want == "retention_apply_busy") != (wait == retentionApplyBusyRetry) || (want != "retention_apply_busy" && wait != retentionApplyPollInterval) {
			t.Fatal(want, wait)
		}
		if !strings.Contains(logs.String(), want) || strings.Contains(logs.String(), "scope.home") || strings.Contains(logs.String(), "02:00") {
			t.Fatal(logs.String())
		}
	}
}

func TestRetentionApplyWorkerFinishesAStoredChange(t *testing.T) {
	withRetentionApplyTiming(t, time.Hour, time.Millisecond)
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err := store.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	stop, err := startRetentionApplyWorker(ctx, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		pending, err := store.RetentionApplyPending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stored change not finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRetentionApplyWorkerWakesWhenAChangeCommits(t *testing.T) {
	// The poll never fires: only the wake can start the steps.
	withRetentionApplyTiming(t, time.Hour, time.Millisecond)
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	stop, err := startRetentionApplyWorker(ctx, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	// Let the worker finish its first, idle check and wait on its poll.
	time.Sleep(50 * time.Millisecond)
	if _, err := store.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		settings, err := store.RetentionSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !settings.Applying {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("worker was not woken by the change")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
