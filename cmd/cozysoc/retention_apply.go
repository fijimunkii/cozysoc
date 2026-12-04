package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// A shortened retention setting clamps stored records in bounded steps
// (ADR 0011). Storage signals the worker when a change that needs steps
// commits; otherwise it checks on a slow poll, which also retries a stuck
// apply once its backoff passes. While a change is being applied it runs one
// step at a modest pace. Variables let tests shorten the waits.
var (
	retentionApplyPollInterval = time.Minute
	retentionApplyStepPace     = 2 * time.Second
	retentionApplyBusyRetry    = 5 * time.Second
	retentionApplyStepTimeout  = time.Minute
)

type retentionApplyStore interface {
	RetentionApplyPending(context.Context) (bool, error)
	RunRetentionApplyStep(context.Context) (storage.RetentionApplyStep, error)
	RetentionApplyWake() <-chan struct{}
}

// startRetentionApplyWorker resumes any change left pending by a restart. The
// returned stop cancels the worker and waits for the step in progress, which
// rolls back if cancelled, so the worker ends before the parent Store closes.
// Logs carry counts only.
func startRetentionApplyWorker(ctx context.Context, store retentionApplyStore, logger *slog.Logger) (func(), error) {
	if store == nil {
		return nil, fmt.Errorf("retention apply requires a store")
	}
	if logger == nil {
		logger = slog.Default()
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	wake := store.RetentionApplyWake()
	go func() {
		defer close(done)
		for {
			wait := runRetentionApplyOnce(runCtx, store, logger)
			timer := time.NewTimer(wait)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-wake:
				timer.Stop()
			case <-timer.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}, nil
}

// runRetentionApplyOnce runs at most one clamp step and returns how long to
// wait before the next one when nothing wakes the worker.
func runRetentionApplyOnce(ctx context.Context, store retentionApplyStore, logger *slog.Logger) time.Duration {
	stepCtx, cancel := context.WithTimeout(ctx, retentionApplyStepTimeout)
	defer cancel()
	pending, err := store.RetentionApplyPending(stepCtx)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("retention_apply_check_failed")
		}
		return retentionApplyPollInterval
	}
	if !pending {
		return retentionApplyPollInterval
	}
	step, err := store.RunRetentionApplyStep(stepCtx)
	switch {
	case ctx.Err() != nil:
		return retentionApplyPollInterval
	case errors.Is(err, storage.ErrRetentionApplyBusy):
		logger.Info("retention_apply_busy")
		return retentionApplyBusyRetry
	case errors.Is(err, storage.ErrRetentionApplyStuck):
		// Storage recorded the error class and backoff; the poll retries it.
		logger.Warn("retention_apply_stuck", "error_class", retentionApplyErrorClassLabel(step.ErrorClass))
		return retentionApplyPollInterval
	case err != nil:
		logger.Warn("retention_apply_step_failed")
		return retentionApplyPollInterval
	}
	var clamped int64
	for _, n := range step.Clamped {
		clamped += n
	}
	if step.Superseded {
		// A new change replaced the one this step failed on; start on it.
		logger.Info("retention_apply_superseded")
		return retentionApplyStepPace
	}
	logger.Info("retention_apply_step", "clamped", clamped, "batches", step.Batches, "done", step.Done)
	if step.Applying && !step.Done && !step.Stuck {
		return retentionApplyStepPace
	}
	return retentionApplyPollInterval
}

// retentionApplyErrorClassLabel passes only the fixed error classes to logs.
func retentionApplyErrorClassLabel(class storage.RetentionApplyErrorClass) string {
	switch class {
	case storage.RetentionApplyCorruptEvidence, storage.RetentionApplyWorkBudget, storage.RetentionApplyStorageError:
		return string(class)
	}
	return "unknown"
}
