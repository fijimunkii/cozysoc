package storage

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// A worker step (device deletion, retention clamp, evidence ingestion) holds
// an immediate write transaction on its own pinned connection. A mutation on
// the store's connection that starts meanwhile, and reads before it writes,
// must wait for it under busy_timeout, not fail at once with SQLITE_BUSY: a
// deferred transaction's promotion from reading to writing skips the busy
// handler. The controller's device deletion worker runs such a step as soon
// as it starts, so enrolling a network right after startup used to fail.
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
			time.AfterFunc(300*time.Millisecond, func() { _ = tx.Rollback(); close(released) })
			// The worker's transaction ends before the stores close, even when
			// the mutation fails.
			defer func() { <-released }()

			started := time.Now()
			if err := mutation.run(ctx, store); err != nil {
				t.Fatalf("during a worker write, after %v: %v", time.Since(started), err)
			}
			if waited := time.Since(started); waited < 250*time.Millisecond {
				t.Fatalf("returned after %v, before the worker released the write lock", waited)
			}
		})
	}
}
