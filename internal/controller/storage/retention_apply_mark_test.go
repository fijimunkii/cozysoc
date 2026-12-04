package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

func withClampStepHooks(t *testing.T, step func(context.Context) error, beforeMark func()) {
	t.Helper()
	retentionClampStepHook, retentionApplyBeforeMark = step, beforeMark
	t.Cleanup(func() { retentionClampStepHook, retentionApplyBeforeMark = nil, nil })
}

func waitForStepDeadline(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// A replacing change can commit between a failed step's rollback and its
// stuck mark. The mark must not land on the new change.
func TestRetentionStuckMarkDoesNotLandOnAReplacingChange(t *testing.T) {
	ctx := context.Background()
	f := seedRetentionFixture(t, t.TempDir())
	if _, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	replaced := false
	withClampStepHooks(t, func(context.Context) error { return ErrEvidenceBatchData }, func() {
		change, err := f.s.ApplyRetentionChange(ctx, domain.RetentionStandard, 14*day)
		if err != nil || !change.Replaced {
			t.Error("replacing change", change, err)
		}
		replaced = true
	})
	step, err := f.s.RunRetentionApplyStep(ctx)
	if err != nil || !replaced || !step.Superseded || step.Stuck {
		t.Fatal(step, err)
	}
	health, err := f.s.RetentionApplyHealth(ctx)
	if err != nil || health.State != RetentionApplyApplying || health.Attempts != 0 || health.ErrorClass != "" || health.NextAttemptAt != nil || health.Phase != "observations" {
		t.Fatal("stuck mark landed on the replacing change", health, err)
	}
	if settings, _ := f.s.RetentionSettings(ctx); settings.Standard != 14*day {
		t.Fatal(settings)
	}
	// Without a replacement the same failure is recorded.
	withClampStepHooks(t, func(context.Context) error { return ErrEvidenceBatchData }, nil)
	if _, err := f.s.RunRetentionApplyStep(ctx); !errors.Is(err, ErrRetentionApplyStuck) {
		t.Fatal(err)
	}
	if health, _ := f.s.RetentionApplyHealth(ctx); health.State != RetentionApplyStuck || health.Attempts != 1 || health.ErrorClass != RetentionApplyCorruptEvidence {
		t.Fatal(health)
	}
}

func TestRetentionStepDeadlineIsStuckButCancellationIsNot(t *testing.T) {
	f := seedRetentionFixture(t, t.TempDir())
	if _, err := f.s.ApplyRetentionChange(context.Background(), domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	withClampStepHooks(t, waitForStepDeadline, nil)

	// Cancellation, as at shutdown, records nothing.
	cancelled, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := f.s.RunRetentionApplyStep(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if health, _ := f.s.RetentionApplyHealth(context.Background()); health.State != RetentionApplyApplying || health.Attempts != 0 {
		t.Fatal("cancellation marked the apply stuck", health)
	}

	// Overrunning the step deadline is a work-budget failure with backoff.
	deadline, cancelDeadline := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelDeadline()
	step, err := f.s.RunRetentionApplyStep(deadline)
	if !errors.Is(err, ErrRetentionApplyStuck) || !step.Stuck || step.ErrorClass != RetentionApplyWorkBudget {
		t.Fatal(step, err)
	}
	health, err := f.s.RetentionApplyHealth(context.Background())
	if err != nil || health.State != RetentionApplyStuck || health.ErrorClass != RetentionApplyWorkBudget || health.Attempts != 1 ||
		!health.NextAttemptAt.Equal(f.now.Add(time.Minute)) {
		t.Fatal(health, err)
	}
}

func TestRetentionStuckMarkFailureIsRetriedLater(t *testing.T) {
	f := seedRetentionFixture(t, t.TempDir())
	if _, err := f.s.ApplyRetentionChange(context.Background(), domain.RetentionStandard, 7*day); err != nil {
		t.Fatal(err)
	}
	withClampStepHooks(t, waitForStepDeadline, nil)
	old := retentionApplyMarkTimeout
	retentionApplyMarkTimeout = time.Nanosecond
	t.Cleanup(func() { retentionApplyMarkTimeout = old })
	deadline, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := f.s.RunRetentionApplyStep(deadline); !errors.Is(err, ErrRetentionApplyBusy) || errors.Is(err, ErrRetentionApplyStuck) {
		t.Fatal(err)
	}
	if health, _ := f.s.RetentionApplyHealth(context.Background()); health.State != RetentionApplyApplying || health.Attempts != 0 {
		t.Fatal(health)
	}
}
