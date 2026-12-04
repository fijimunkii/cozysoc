package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// A shortened retention setting clamps stored records in bounded steps
// (ADR 0011). The worker checks for pending steps on a slow poll and, while a
// change is being applied, runs one step at a modest pace. Variables let tests
// shorten the waits.
var (
	retentionApplyPollInterval = time.Minute
	retentionApplyStepPace     = 2 * time.Second
	retentionApplyStepTimeout  = time.Minute
)

type retentionApplyStore interface {
	RetentionApplyPending(context.Context) (bool, error)
	RunRetentionApplyStep(context.Context) (storage.RetentionApplyStep, error)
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
	go func() {
		defer close(done)
		for {
			wait := retentionApplyPollInterval
			if more := runRetentionApplyOnce(runCtx, store, logger); more {
				wait = retentionApplyStepPace
			}
			timer := time.NewTimer(wait)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}, nil
}

// runRetentionApplyOnce runs at most one clamp step and reports whether more
// steps remain.
func runRetentionApplyOnce(ctx context.Context, store retentionApplyStore, logger *slog.Logger) bool {
	stepCtx, cancel := context.WithTimeout(ctx, retentionApplyStepTimeout)
	defer cancel()
	pending, err := store.RetentionApplyPending(stepCtx)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("retention_apply_check_failed")
		}
		return false
	}
	if !pending {
		return false
	}
	step, err := store.RunRetentionApplyStep(stepCtx)
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("retention_apply_step_failed")
		}
		return false
	}
	var clamped int64
	for _, n := range step.Clamped {
		clamped += n
	}
	logger.Info("retention_apply_step", "clamped", clamped, "batches", step.Batches, "done", step.Done)
	return step.Applying && !step.Done
}
