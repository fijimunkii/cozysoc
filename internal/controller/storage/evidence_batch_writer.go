package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// openEvidenceBatchWriter owns a separate pinned connection. Its caller must
// serialize use, finish every transaction and close it before the parent store.
// Opening never installs the reserved schema or creates a missing database.
//
// Its transactions begin immediately. A deferred transaction that reads first
// and then writes fails with SQLITE_BUSY at once when another immediate
// writer (a retention clamp or deletion step) holds the write lock, because
// SQLite skips the busy handler for that promotion. Beginning immediately
// waits under busy_timeout instead. Ingestion takes the retention policy hold
// before it begins, and a retention change takes the policy lock before it
// touches SQLite, so the two waits cannot form a cycle.
//
// A step writer (step true) holds the store's lifecycle until it closes, as
// openStepWriter does. The ingestor's long-lived writer does not: its owner
// closes the ingestor before the store.
func openEvidenceBatchWriter(ctx context.Context, store *Store, step bool) (*Store, error) {
	if store == nil || store.conn == nil {
		return nil, fmt.Errorf("batch writer requires storage")
	}
	var writer *Store
	var err error
	if step {
		writer, err = store.openStepWriter(ctx, time.Now)
	} else {
		writer, err = openPinnedWriter(ctx, store, "mode=rw&_txlock=immediate", time.Now)
	}
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Store, error) { return nil, errors.Join(err, writer.Close()) }
	rows, err := writer.conn.QueryContext(ctx, `SELECT b.data,b.entries,b.next_expiry_ns,b.first_claim_ns,b.last_claim_ns,b.last_claim_expiry_ns,
 b.first_observation_ns,b.last_observation_ns,b.last_observation_expiry_ns,
 l.slot,s.scope_id,g.routing,r.kind FROM evidence_batches b
	 JOIN evidence_batch_lookup l ON l.batch_id=b.id JOIN evidence_batch_sources s ON s.id=b.source_id
	 JOIN evidence_batch_identity_groups g ON g.id=b.identity_group
	 JOIN evidence_batch_identity_routes r ON r.group_id=g.id LIMIT 0`)
	if err != nil {
		return fail(fmt.Errorf("batch writer requires reserved schema: %w", err))
	}
	if err := rows.Close(); err != nil {
		return fail(err)
	}
	return writer, nil
}

// openPinnedWriter opens a separate single-connection writer on the store's
// database. A separate pinned connection prevents any Store autocommit
// operation or history reader from joining its transactions, as they would
// join a transaction on Store.conn. query is the SQLite URI query and must
// include mode=rw, which cannot create a replacement database if the original
// path disappears. The caller closes the writer before the parent store.
func openPinnedWriter(ctx context.Context, store *Store, query string, now func() time.Time) (*Store, error) {
	if store == nil || store.conn == nil || now == nil {
		return nil, fmt.Errorf("writer requires storage")
	}
	limits, err := normalizeLimits(store.limits)
	if err != nil {
		return nil, err
	}
	dsn, err := sqliteFileURI(store.path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn+"?"+query)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	writer := &Store{db: db, conn: conn, path: store.path, limits: limits, now: now}
	if err := writer.configure(ctx); err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	// max_page_count is connection-local. A fresh writer must not bypass the
	// parent's quota, even though both connections write the same database file.
	if err := writer.applyQuota(ctx); err != nil {
		return nil, errors.Join(err, writer.Close())
	}
	return writer, nil
}

// openStepWriter opens an immediate pinned writer for one bounded write: a
// mutation (beginWrite) or a worker step such as a device deletion, retention
// or restore step. It holds the store's lifecycle from before it opens until
// it closes, so Close waits for it, and refuses to open once the store is
// closed: the writer opens the database by path, so it could otherwise write
// after Close returned. Callers must not open a second step writer while
// holding one, since a Close waiting between the two would block the second.
func (s *Store) openStepWriter(ctx context.Context, now func() time.Time) (*Store, error) {
	if s == nil || s.conn == nil || now == nil {
		return nil, fmt.Errorf("storage is unavailable")
	}
	s.lifecycle.RLock()
	if s.closed {
		s.lifecycle.RUnlock()
		return nil, sql.ErrConnDone
	}
	writer, err := openPinnedWriter(ctx, s, "mode=rw&_txlock=immediate", now)
	if err != nil {
		s.lifecycle.RUnlock()
		return nil, err
	}
	var once sync.Once
	writer.release = func() { once.Do(s.lifecycle.RUnlock) }
	return writer, nil
}

// beginWrite begins an immediate write transaction on a new step writer, for
// a mutation that reads before it writes. On the store's own connection such
// a transaction would begin deferred, and its promotion from reading to
// writing fails with SQLITE_BUSY at once, without the busy handler, while a
// worker step (device deletion, retention clamp, ingestion, restore) holds the
// write lock on its connection. Beginning immediately on its own connection
// waits under busy_timeout instead, without holding the store's connection,
// whose other callers' statements would otherwise run inside this
// transaction. The caller defers endWrite() before tx.Rollback(), so the
// transaction ends before its connection closes.
func (s *Store) beginWrite(ctx context.Context) (endWrite func(), tx *sql.Tx, err error) {
	if s == nil || s.conn == nil || s.now == nil {
		return nil, nil, fmt.Errorf("storage is unavailable")
	}
	pinned, err := s.openStepWriter(ctx, s.now)
	if err != nil {
		return nil, nil, err
	}
	endWrite = func() { _ = pinned.Close() }
	tx, err = pinned.conn.BeginTx(ctx, nil)
	if err != nil {
		endWrite()
		return nil, nil, err
	}
	return endWrite, tx, nil
}
