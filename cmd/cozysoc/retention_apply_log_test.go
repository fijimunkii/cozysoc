package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

type scriptedRetentionApplyStore struct {
	step storage.RetentionApplyStep
	err  error
}

func (s scriptedRetentionApplyStore) RetentionApplyPending(context.Context) (bool, error) {
	return true, nil
}
func (s scriptedRetentionApplyStore) RunRetentionApplyStep(context.Context) (storage.RetentionApplyStep, error) {
	return s.step, s.err
}
func (s scriptedRetentionApplyStore) RetentionApplyWake() <-chan struct{} { return nil }

func TestRetentionApplyWorkerLogsStuckClassAndContinuesAfterSupersededStep(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	stuck := scriptedRetentionApplyStore{step: storage.RetentionApplyStep{Applying: true, Stuck: true, ErrorClass: storage.RetentionApplyWorkBudget},
		err: fmt.Errorf("%w: scope.home", storage.ErrRetentionApplyStuck)}
	if wait := runRetentionApplyOnce(context.Background(), stuck, logger); wait != retentionApplyPollInterval ||
		!strings.Contains(logs.String(), "retention_apply_stuck error_class=work-budget") || strings.Contains(logs.String(), "scope.home") {
		t.Fatal(wait, logs.String())
	}
	logs.Reset()
	odd := scriptedRetentionApplyStore{step: storage.RetentionApplyStep{Stuck: true, ErrorClass: "02:00:00:00:00:01"}, err: storage.ErrRetentionApplyStuck}
	if runRetentionApplyOnce(context.Background(), odd, logger); !strings.Contains(logs.String(), "error_class=unknown") || strings.Contains(logs.String(), "02:00") {
		t.Fatal(logs.String())
	}
	logs.Reset()
	// A failed stuck mark is reported as busy: retried soon, with no details.
	markFailed := scriptedRetentionApplyStore{err: fmt.Errorf("%w: record stuck retention change: scope.home", storage.ErrRetentionApplyBusy)}
	if wait := runRetentionApplyOnce(context.Background(), markFailed, logger); wait != retentionApplyBusyRetry || strings.Contains(logs.String(), "scope.home") {
		t.Fatal(wait, logs.String())
	}
	logs.Reset()
	superseded := scriptedRetentionApplyStore{step: storage.RetentionApplyStep{Applying: true, Superseded: true}}
	if wait := runRetentionApplyOnce(context.Background(), superseded, logger); wait != retentionApplyStepPace || !strings.Contains(logs.String(), "retention_apply_superseded") {
		t.Fatal(wait, logs.String())
	}
}
