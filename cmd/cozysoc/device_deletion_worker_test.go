package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// scriptedStepper answers each step from a function and records when it was
// called.
type scriptedStepper struct {
	mu     sync.Mutex
	calls  []time.Time
	next   func(ctx context.Context, n int) (storage.DeviceDeletionStep, error)
	step   chan struct{}
	marked []string
	// markErr answers MarkDeviceDeletionContended.
	markErr error
}

func (s *scriptedStepper) MarkDeviceDeletionContended(_ context.Context, deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marked = append(s.marked, deviceID)
	return s.markErr
}

func (s *scriptedStepper) markedDevices() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.marked...)
}

func newScriptedStepper(next func(context.Context, int) (storage.DeviceDeletionStep, error)) *scriptedStepper {
	return &scriptedStepper{next: next, step: make(chan struct{}, 64)}
}

func (s *scriptedStepper) RunDeviceDeletionStep(ctx context.Context, deviceID string) (storage.DeviceDeletionStep, error) {
	if deviceID != "" {
		return storage.DeviceDeletionStep{}, errors.New("the worker must ask for the next due deletion")
	}
	s.mu.Lock()
	s.calls = append(s.calls, time.Now())
	n := len(s.calls)
	s.mu.Unlock()
	step, err := s.next(ctx, n)
	select {
	case s.step <- struct{}{}:
	default:
	}
	return step, err
}

func (s *scriptedStepper) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (s *scriptedStepper) at(i int) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[i]
}

func testDeletionWorker(t *testing.T, store deviceDeletionStepper) (*deviceDeletionWorker, *lockedBuffer) {
	t.Helper()
	logs := &lockedBuffer{}
	w, err := newDeviceDeletionWorker(store, slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	w.poll, w.pause, w.retryMin, w.busyLimit = time.Hour, time.Millisecond, 50*time.Millisecond, deviceDeletionBusyLimit
	return w, logs
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A woken worker runs every step of a multi-step deletion without being
// woken again, then waits.
func TestDeletionWorkerWakesAndFinishesMultiStepDeletion(t *testing.T) {
	var mu sync.Mutex
	remaining := 0
	stepper := newScriptedStepper(func(context.Context, int) (storage.DeviceDeletionStep, error) {
		mu.Lock()
		defer mu.Unlock()
		if remaining == 0 {
			return storage.DeviceDeletionStep{}, nil
		}
		remaining--
		return storage.DeviceDeletionStep{Found: true, DeviceID: "device.secret", State: storage.DeviceDeletionPending,
			Removed: storage.DeviceDeletionCounts{Observations: 64}, Done: remaining == 0}, nil
	})
	w, logs := testDeletionWorker(t, stepper)
	stop := w.start(context.Background())
	defer stop()
	waitFor(t, "the first pass", func() bool { return stepper.count() == 1 })
	time.Sleep(50 * time.Millisecond)
	if stepper.count() != 1 {
		t.Fatal("an idle worker polled before its interval", stepper.count())
	}

	mu.Lock()
	remaining = 4
	mu.Unlock()
	w.Wake()
	// Four steps, the last one done, then one step that finds nothing.
	waitFor(t, "the deletion to finish", func() bool { return stepper.count() == 6 })
	time.Sleep(50 * time.Millisecond)
	if stepper.count() != 6 {
		t.Fatal("the worker kept stepping with nothing due", stepper.count())
	}
	text := logs.String()
	if !strings.Contains(text, "device_deletion_complete") || strings.Contains(text, "device.secret") {
		t.Fatalf("logs = %s", text)
	}
}

// A busy database defers the work with a growing delay. It is not stuck.
func TestDeletionWorkerTreatsBusyAsRetryLater(t *testing.T) {
	stepper := newScriptedStepper(func(_ context.Context, n int) (storage.DeviceDeletionStep, error) {
		if n <= 3 {
			return storage.DeviceDeletionStep{}, fmt.Errorf("%w: database is locked", storage.ErrDeviceDeletionBusy)
		}
		return storage.DeviceDeletionStep{}, nil
	})
	w, logs := testDeletionWorker(t, stepper)
	stop := w.start(context.Background())
	waitFor(t, "the retries", func() bool { return stepper.count() == 4 })
	stop()
	first, second, third := stepper.at(1).Sub(stepper.at(0)), stepper.at(2).Sub(stepper.at(1)), stepper.at(3).Sub(stepper.at(2))
	if first < 45*time.Millisecond || second < 95*time.Millisecond || third < 190*time.Millisecond {
		t.Fatal("busy retries did not back off", first, second, third)
	}
	text := logs.String()
	if !strings.Contains(text, "database-busy") || strings.Contains(text, "stuck") {
		t.Fatalf("logs = %s", text)
	}
	// After the busy spell the delay starts over.
	if w.retry != 0 {
		t.Fatal("backoff not reset", w.retry)
	}
}

// A deletion that is busy on every attempt is marked stuck after the limit;
// busy steps that name no deletion never count against one.
func TestDeletionWorkerEscalatesADeletionThatIsAlwaysBusy(t *testing.T) {
	busy := fmt.Errorf("%w: database is locked", storage.ErrDeviceDeletionBusy)
	stepper := newScriptedStepper(func(_ context.Context, n int) (storage.DeviceDeletionStep, error) {
		switch {
		case n <= 2: // busy before any deletion was picked
			return storage.DeviceDeletionStep{}, busy
		case n == 3:
			return storage.DeviceDeletionStep{Found: true, DeviceID: "device.secret"}, busy
		case n == 4: // another deletion starts the count over
			return storage.DeviceDeletionStep{Found: true, DeviceID: "device.other"}, busy
		case n == 5: // and so does a busy step that names none
			return storage.DeviceDeletionStep{}, busy
		case n <= 8:
			return storage.DeviceDeletionStep{Found: true, DeviceID: "device.secret"}, busy
		}
		return storage.DeviceDeletionStep{}, nil
	})
	stepper.markErr = fmt.Errorf("%w: still locked", storage.ErrDeviceDeletionBusy)
	w, logs := testDeletionWorker(t, stepper)
	w.retryMin, w.busyLimit = time.Millisecond, 2
	stop := w.start(context.Background())
	waitFor(t, "the steps", func() bool { return stepper.count() == 9 })
	stop()
	// Steps 6 and 7 reach the limit; marking fails, so step 8 tries again.
	if got := strings.Join(stepper.markedDevices(), ","); got != "device.secret,device.secret" {
		t.Fatal("marked", got)
	}
	if text := logs.String(); strings.Contains(text, "device.secret") || !strings.Contains(text, "device_deletion_contention_unrecorded") {
		t.Fatalf("logs = %s", text)
	}

	// Once marked, the count starts over.
	stepper = newScriptedStepper(func(_ context.Context, n int) (storage.DeviceDeletionStep, error) {
		if n <= 3 {
			return storage.DeviceDeletionStep{Found: true, DeviceID: "device.secret"}, busy
		}
		return storage.DeviceDeletionStep{}, nil
	})
	w, logs = testDeletionWorker(t, stepper)
	w.retryMin, w.busyLimit = time.Millisecond, 2
	stop = w.start(context.Background())
	waitFor(t, "the steps", func() bool { return stepper.count() == 4 })
	stop()
	if got := strings.Join(stepper.markedDevices(), ","); got != "device.secret" || w.busyCount != 0 {
		t.Fatal("marked", got, w.busyCount)
	}
	if text := logs.String(); !strings.Contains(text, `"error_class":"storage","reason":"database-busy"`) {
		t.Fatalf("logs = %s", text)
	}
}

// A stuck step moves on to the next due deletion at once and never spins.
func TestDeletionWorkerMovesPastAStuckDeletion(t *testing.T) {
	stepper := newScriptedStepper(func(_ context.Context, n int) (storage.DeviceDeletionStep, error) {
		switch n {
		case 1:
			return storage.DeviceDeletionStep{Found: true, DeviceID: "device.secret", State: storage.DeviceDeletionStuck, ErrorClass: storage.DeviceDeletionWorkBudget},
				fmt.Errorf("%w (work-budget): limit", storage.ErrDeviceDeletionStuck)
		case 2:
			return storage.DeviceDeletionStep{Found: true, DeviceID: "device.other", Done: true, State: storage.DeviceDeletionComplete}, nil
		}
		return storage.DeviceDeletionStep{}, nil
	})
	w, logs := testDeletionWorker(t, stepper)
	stop := w.start(context.Background())
	defer stop()
	waitFor(t, "the pass", func() bool { return stepper.count() == 3 })
	time.Sleep(50 * time.Millisecond)
	if stepper.count() != 3 {
		t.Fatal("the worker spun", stepper.count())
	}
	text := logs.String()
	if !strings.Contains(text, `"error_class":"work-budget"`) || strings.Contains(text, "device.secret") || strings.Contains(text, "device.other") {
		t.Fatalf("logs = %s", text)
	}
}

// Stopping cancels the step in progress and waits for it; nothing runs after.
func TestDeletionWorkerStopsCleanly(t *testing.T) {
	started := make(chan struct{})
	stepper := newScriptedStepper(func(ctx context.Context, n int) (storage.DeviceDeletionStep, error) {
		if n == 1 {
			close(started)
		}
		<-ctx.Done()
		return storage.DeviceDeletionStep{}, ctx.Err()
	})
	w, logs := testDeletionWorker(t, stepper)
	stop := w.start(context.Background())
	<-started
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not return")
	}
	w.Wake()
	time.Sleep(20 * time.Millisecond)
	if stepper.count() != 1 || strings.Contains(logs.String(), "device_deletion_deferred") {
		t.Fatal("work after stop", stepper.count(), logs.String())
	}
	// The parent context ending stops it too.
	ctx, cancel := context.WithCancel(context.Background())
	idle := newScriptedStepper(func(context.Context, int) (storage.DeviceDeletionStep, error) {
		return storage.DeviceDeletionStep{}, nil
	})
	w2, _ := testDeletionWorker(t, idle)
	stop2 := w2.start(ctx)
	waitFor(t, "the first pass", func() bool { return idle.count() == 1 })
	cancel()
	stop2()
}

type countingDeletionStore struct {
	*storage.Store
	mu    sync.Mutex
	found int
}

func (s *countingDeletionStore) RunDeviceDeletionStep(ctx context.Context, deviceID string) (storage.DeviceDeletionStep, error) {
	step, err := s.Store.RunDeviceDeletionStep(ctx, deviceID)
	if step.Found {
		s.mu.Lock()
		s.found++
		s.mu.Unlock()
	}
	return step, err
}

func (s *countingDeletionStore) foundSteps() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.found
}

// Against real storage: an accepted deletion is woken and finished; a stuck one
// waits for its storage backoff, and is finished once it is due again.
func TestDeletionWorkerRunsRealDeletionsAndRespectsBackoff(t *testing.T) {
	h, s, _, _ := deletionHandler(t)
	ctx := context.Background()
	store := &countingDeletionStore{Store: s}
	w, _ := testDeletionWorker(t, store)
	w.poll = 20 * time.Millisecond
	h.deletionWake = w.Wake
	stop := w.start(ctx)
	defer func() { stop() }()

	accept := func(device string) {
		t.Helper()
		preview, err := h.DeviceDeletePreview(ctx, api.DeviceDeletePreviewParams{DeviceID: device})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.DeviceDelete(ctx, api.DeviceDeleteParams{ReviewID: preview.ReviewID}); err != nil {
			t.Fatal(err)
		}
	}
	state := func(device string) api.DeviceDeletionRecord {
		for _, record := range deletionList(t, h) {
			if record.DeviceID == device {
				return record
			}
		}
		return api.DeviceDeletionRecord{}
	}
	accept(deletionDevice)
	waitFor(t, "the deletion to complete", func() bool { return state(deletionDevice).State == "complete" })

	// A malformed record is stuck with a one-minute storage backoff.
	db, err := sql.Open("sqlite", s.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	before := store.foundSteps()
	accept("device.merge-source")
	waitFor(t, "the step", func() bool { return store.foundSteps() > before })
	waitFor(t, "the deletion to complete", func() bool { return state("device.merge-source").State == "complete" })
	before = store.foundSteps()
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		t.Fatal(err)
	}
	// Accept with the worker unable to see the record until it is corrupted.
	stop()
	accept("device.merge-target")
	if _, err := db.Exec(`UPDATE device_deletions SET hardware_addresses='["not-a-mac"]' WHERE device_id='device.merge-target'`); err != nil {
		t.Fatal(err)
	}
	stop = w.start(ctx)
	waitFor(t, "the stuck state", func() bool { return state("device.merge-target").State == "stuck" })
	time.Sleep(200 * time.Millisecond) // ten poll intervals
	record := state("device.merge-target")
	if store.foundSteps() != before+1 || record.Attempts != 1 || record.ErrorClass != "corrupt-evidence" || record.NextAttemptAt == nil ||
		!record.NextAttemptAt.After(time.Now().Add(30*time.Second)) || record.HardwareAddressesKept != 1 {
		t.Fatalf("stuck deletion retried early: steps %d, record %+v", store.foundSteps()-before, record)
	}
	// Repaired and due again, the next poll finishes it.
	if _, err := db.Exec(`UPDATE device_deletions SET hardware_addresses='["02:00:00:00:00:73"]',next_attempt_at_ns=0 WHERE device_id='device.merge-target'`); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the repaired deletion to complete", func() bool { return state("device.merge-target").State == "complete" })
}
