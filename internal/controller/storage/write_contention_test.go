package storage

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// A worker step (device deletion, retention clamp, evidence ingestion) holds
// an immediate write transaction on its own pinned connection. A store
// mutation that starts meanwhile, and reads before it writes, must wait for it
// under busy_timeout, not fail at once with SQLITE_BUSY as a deferred
// transaction on the store's connection did: its promotion from reading to
// writing skips the busy handler. The controller's device deletion worker runs
// such a step as soon as it starts, so enrolling a network right after startup
// used to fail.
func TestStoreMutationsWaitForAWorkerWriteTransaction(t *testing.T) {
	metadata := json.RawMessage(`{"device_watch":{"interface_name":"en0","interface_index":7,"prefixes":["192.168.1.0/24"]}}`)
	for _, mutation := range []struct {
		name string
		run  func(context.Context, *Store) error
	}{
		{"enroll network", func(ctx context.Context, store *Store) error {
			_, _, err := store.EnrollDeviceWatchScope(ctx, metadata)
			return err
		}},
		{"set check opt-in", func(ctx context.Context, store *Store) error {
			_, _, err := store.SetCheckOptIn(ctx, CheckGateway, true)
			return err
		}},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			store := openTestStore(t)
			ctx := context.Background()
			writer, err := openPinnedWriter(ctx, store, "mode=rw&_txlock=immediate", time.Now)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = writer.Close() })
			tx, err := writer.conn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			released := make(chan struct{})
			var releasedAt time.Time
			time.AfterFunc(300*time.Millisecond, func() { releasedAt = time.Now(); _ = tx.Rollback(); close(released) })
			// The worker's transaction ends before the stores close, even when
			// the mutation fails.
			defer func() { <-released }()

			started := time.Now()
			result := make(chan error, 1)
			go func() { result <- mutation.run(ctx, store) }()
			// While the mutation waits, the store's own connection stays free:
			// a read on it answers at once instead of queuing behind the wait,
			// and could not run inside the mutation's transaction.
			time.Sleep(50 * time.Millisecond)
			readStarted := time.Now()
			if _, err := store.ListActiveDeviceWatchScopes(ctx); err != nil {
				t.Errorf("read while a mutation waits: %v", err)
			}
			if read := time.Since(readStarted); read > 150*time.Millisecond {
				t.Errorf("read on the store's connection took %v while a mutation waited", read)
			}
			err = <-result
			returned := time.Now()
			if err != nil {
				t.Fatalf("during a worker write, after %v: %v", returned.Sub(started), err)
			}
			<-released
			// A mutation that finished first would have written while the
			// worker held the write lock.
			if returned.Before(releasedAt) {
				t.Fatalf("returned at %v, before the worker released the write lock at %v", returned, releasedAt)
			}
		})
	}
}
