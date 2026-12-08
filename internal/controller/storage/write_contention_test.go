package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

var contentionScope = json.RawMessage(`{"device_watch":{"interface_name":"en0","interface_index":7,"prefixes":["192.168.1.0/24"]}}`)

type mutationResult struct {
	err error
	at  time.Time
}

// A worker step (device deletion, retention clamp, evidence ingestion) holds
// an immediate write transaction on its own pinned connection, and an
// exclusive lock while it commits. A store mutation that starts meanwhile,
// and reads before it writes, must wait for it under busy_timeout, not fail at
// once with SQLITE_BUSY as a deferred transaction on the store's connection
// did: its promotion from reading to writing skips the busy handler. The
// controller's device deletion worker runs such a step as soon as it starts,
// so enrolling a network right after startup used to fail. While it waits
// behind a reserved lock, the store's own connection stays free.
func TestStoreMutationsWaitForAWorkerWriteTransaction(t *testing.T) {
	mutations := []struct {
		name string
		run  func(context.Context, *Store) error
	}{
		{"enroll network", func(ctx context.Context, store *Store) error {
			_, _, err := store.EnrollDeviceWatchScope(ctx, contentionScope)
			return err
		}},
		{"set check opt-in", func(ctx context.Context, store *Store) error {
			_, _, err := store.SetCheckOptIn(ctx, CheckGateway, true)
			return err
		}},
	}
	for _, lock := range []string{"immediate", "exclusive"} {
		for _, mutation := range mutations {
			t.Run(lock+"/"+mutation.name, func(t *testing.T) {
				store := openTestStore(t)
				ctx := context.Background()
				writer, err := openPinnedWriter(ctx, store, "mode=rw&_txlock="+lock, time.Now)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = writer.Close() })
				tx, err := writer.conn.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				// The worker's transaction ends before the stores close, even
				// when an assertion fails first.
				defer tx.Rollback()

				done := make(chan mutationResult, 1)
				go func() {
					err := mutation.run(ctx, store)
					done <- mutationResult{err: err, at: time.Now()}
				}()
				time.Sleep(100 * time.Millisecond)
				select {
				case got := <-done:
					t.Fatalf("returned while the worker held the write lock: %v", got.err)
				default:
				}
				if lock == "immediate" {
					// A reserved lock still admits readers: a read on the
					// store's own connection answers at once rather than
					// queuing behind the wait, where it would run inside the
					// mutation's transaction.
					readStarted := time.Now()
					if _, err := store.ListActiveDeviceWatchScopes(ctx); err != nil {
						t.Fatalf("read while a mutation waits: %v", err)
					}
					if read := time.Since(readStarted); read > 150*time.Millisecond {
						t.Fatalf("read on the store's connection took %v while a mutation waited", read)
					}
				}

				releasedAt := time.Now()
				if err := tx.Rollback(); err != nil {
					t.Fatal(err)
				}
				got := <-done
				if got.err != nil {
					t.Fatalf("after the worker released the write lock: %v", got.err)
				}
				if got.at.Before(releasedAt) {
					t.Fatalf("returned at %v, before the worker released the write lock at %v", got.at, releasedAt)
				}
			})
		}
	}
}

// A mutation opens its own writer by path, so after Close it must be refused
// rather than reopening the database, as one on the closed store connection
// was.
func TestStoreMutationAfterCloseWritesNothing(t *testing.T) {
	store, err := Open(t.TempDir(), testLimits())
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := sqliteFileURI(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EnrollDeviceWatchScope(context.Background(), contentionScope); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("enrollment after Close: %v", err)
	}
	db, err := sql.Open("sqlite", dsn+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var scopes int
	if err := db.QueryRow(`SELECT count(*) FROM network_scopes`).Scan(&scopes); err != nil || scopes != 0 {
		t.Fatalf("network scopes after a refused enrollment: %d %v", scopes, err)
	}
}

// Worker steps (device deletion, retention apply, restore, expiry pruning)
// open their own writers by path. Close waits for one in flight, and a step
// writer cannot open after Close, so no step writes to a closed store.
func TestCloseWaitsForAStepWriterAndRefusesLaterOnes(t *testing.T) {
	store, err := Open(t.TempDir(), testLimits())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	writer, err := store.openStepWriter(ctx, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- store.Close() }()
	select {
	case err := <-closed:
		t.Fatalf("Close returned while a step writer was open: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := writer.conn.ExecContext(ctx, `PRAGMA user_version`); err != nil {
		t.Fatalf("the open step writer stopped working while Close waited: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	// Closing a writer twice must not release the parent's lifecycle twice.
	_ = writer.Close()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the step writer closed")
	}

	if _, err := store.openStepWriter(ctx, time.Now); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("step writer after Close: %v", err)
	}
	if _, err := store.RunRetentionApplyStep(ctx); err == nil {
		t.Fatal("retention apply step after Close succeeded")
	}
	if _, err := store.PruneEvidenceBatchExpired(ctx, time.Now(), 10, 10); err == nil {
		t.Fatal("expiry pruning after Close succeeded")
	}
	if err := store.MarkDeviceDeletionContended(ctx, "device-1"); !errors.Is(err, sql.ErrConnDone) {
		t.Fatalf("marking a deletion after Close: %v", err)
	}
}
