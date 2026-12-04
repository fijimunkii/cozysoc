package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// The deletion worker removes accepted device deletions (ADR 0010 section 4)
// in bounded storage steps on storage's own pinned writer. Storage picks the
// next due deletion and owns the stuck backoff (next_attempt_at); the worker
// only decides when to ask again.
const (
	// deviceDeletionPoll is how often the worker looks for due deletions when
	// nothing woke it, so stuck deletions get their backoff retries. Storage's
	// shortest backoff is one minute.
	deviceDeletionPoll = 30 * time.Second
	// deviceDeletionStepPause separates steps, so other writers such as
	// ingestion and retention pruning get the database between them.
	deviceDeletionStepPause = 100 * time.Millisecond
	// A busy database or a failed step is retried after this, doubling up to
	// the poll interval. It is not a stuck deletion.
	deviceDeletionRetryMin = 5 * time.Second
	// A pass that keeps making progress yields after this many steps.
	deviceDeletionStepsPerPass = 256
	// A deletion whose steps are busy this many times in a row is marked
	// stuck, so it stops holding up the deletions behind it. With the retry
	// delays above that is about nine minutes of contention. The count is
	// kept in memory and starts over when the controller restarts.
	deviceDeletionBusyLimit = 20
)

type deviceDeletionStepper interface {
	RunDeviceDeletionStep(context.Context, string) (storage.DeviceDeletionStep, error)
	MarkDeviceDeletionContended(context.Context, string) error
}

type deviceDeletionWorker struct {
	store  deviceDeletionStepper
	logger *slog.Logger
	wake   chan struct{}
	// Tests shorten these.
	poll, pause, retryMin time.Duration
	busyLimit             int
	retry                 time.Duration
	// The deletion whose consecutive steps were busy, and how many.
	busyDevice string
	busyCount  int
}

func newDeviceDeletionWorker(store deviceDeletionStepper, logger *slog.Logger) (*deviceDeletionWorker, error) {
	if store == nil {
		return nil, fmt.Errorf("device deletion worker requires a store")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &deviceDeletionWorker{store: store, logger: logger, wake: make(chan struct{}, 1),
		poll: deviceDeletionPoll, pause: deviceDeletionStepPause, retryMin: deviceDeletionRetryMin, busyLimit: deviceDeletionBusyLimit}, nil
}

// Wake asks the worker to look for due deletions now. It never blocks.
func (w *deviceDeletionWorker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// start runs the worker until ctx ends or the returned function is called;
// that function waits for the step in progress to return, so storage can be
// closed after it.
func (w *deviceDeletionWorker) start(ctx context.Context) func() {
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(runCtx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (w *deviceDeletionWorker) run(ctx context.Context) {
	for {
		wait := w.pass(ctx)
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-w.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// pass runs steps until nothing is due, an error defers the work, or the
// pass's step budget is spent. It returns how long to wait before the next
// pass when nothing wakes the worker.
func (w *deviceDeletionWorker) pass(ctx context.Context) time.Duration {
	for steps := 0; steps < deviceDeletionStepsPerPass; steps++ {
		step, err := w.store.RunDeviceDeletionStep(ctx, "")
		if busy := errors.Is(err, storage.ErrDeviceDeletionBusy); !busy || (step.DeviceID != "" && step.DeviceID != w.busyDevice) {
			w.busyDevice, w.busyCount = "", 0
		}
		switch {
		case ctx.Err() != nil:
			return 0
		case errors.Is(err, storage.ErrDeviceDeletionStuck):
			// Storage recorded the stuck state and its backoff; the next due
			// deletion, if any, is picked by the next step.
			w.retry = 0
			w.logger.Warn("device_deletion_stuck", "error_class", string(step.ErrorClass))
		case errors.Is(err, storage.ErrDeviceDeletionBusy):
			w.logger.Info("device_deletion_deferred", "reason", "database-busy")
			w.contended(ctx, step.DeviceID)
			return w.backoff()
		case err != nil:
			w.logger.Warn("device_deletion_deferred", "reason", "step-failed")
			return w.backoff()
		case !step.Found:
			w.retry = 0
			return w.poll
		default:
			w.retry = 0
			w.logger.Debug("device_deletion_step", "observations", step.Removed.Observations, "claims", step.Removed.Claims,
				"links", step.Removed.Links, "findings", step.Removed.Findings)
			if step.Done {
				w.logger.Info("device_deletion_complete")
			}
		}
		if !sleepContext(ctx, w.pause) {
			return 0
		}
	}
	return w.pause
}

// contended counts consecutive busy steps of one deletion, and marks it stuck
// once they reach the limit. A busy database before a deletion is picked
// names none, and is not counted against any deletion.
func (w *deviceDeletionWorker) contended(ctx context.Context, deviceID string) {
	if deviceID == "" {
		return
	}
	w.busyDevice = deviceID
	w.busyCount++
	if w.busyCount < w.busyLimit {
		return
	}
	if err := w.store.MarkDeviceDeletionContended(ctx, deviceID); err != nil {
		// Busy again, or gone: try again after the next busy step.
		w.logger.Info("device_deletion_contention_unrecorded")
		return
	}
	w.busyDevice, w.busyCount = "", 0
	w.logger.Warn("device_deletion_stuck", "error_class", string(storage.DeviceDeletionStorageError), "reason", "database-busy")
}

func (w *deviceDeletionWorker) backoff() time.Duration {
	if w.retry < w.retryMin {
		w.retry = w.retryMin
	} else {
		w.retry = min(2*w.retry, w.poll)
	}
	return max(w.retry, w.pause)
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
