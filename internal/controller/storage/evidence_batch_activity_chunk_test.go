package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

// chunkedActivityFixture stores the same history in a legacy store and in
// evidence batches spread over several batches for one device.
func chunkedActivityFixture(t *testing.T) (*Store, *sql.DB, time.Time) {
	t.Helper()
	legacy, _ := detailBatchFixture(t)
	_, db := detailBatchFixture(t)
	base := batchRecordFixture().Claims[0].Claim.ObservedAt
	for n := 1; n <= 2*EvidenceBatchMaxRecords+5; n++ {
		r := activityRecord(n, "device.fixture", time.Duration(n)*time.Minute, fmt.Sprintf("192.168.50.%d", 10+n%3), domain.ClaimIPv4)
		storeLegacyDetailRecord(t, legacy, r)
		if ok, err := batchSQLAppend(t, db, r); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	var batches int
	if err := db.QueryRow(`SELECT count(*) FROM evidence_batches`).Scan(&batches); err != nil || batches < 3 {
		t.Fatalf("fixture needs several batches, got %d (%v)", batches, err)
	}
	return legacy, db, base
}

func setActivityDecodeChunk(t *testing.T, n int) {
	t.Helper()
	previous := activityDecodeChunk
	activityDecodeChunk = n
	t.Cleanup(func() { activityDecodeChunk = previous })
}

func TestMixedActivityChunkedDecodeMatchesLegacy(t *testing.T) {
	legacy, db, base := chunkedActivityFixture(t)
	now := base.Add(6 * time.Hour)
	legacy.now = func() time.Time { return now }
	q := DeviceActivityQuery{ScopeID: "scope.fixture", AsOf: base.Add(5 * time.Hour), Limit: 100}
	want, err := legacy.ListDeviceActivity(context.Background(), q)
	if err != nil || len(want.Items) == 0 {
		t.Fatal(len(want.Items), err)
	}
	for _, chunk := range []int{1, 2, 32} {
		t.Run(fmt.Sprint(chunk), func(t *testing.T) {
			setActivityDecodeChunk(t, chunk)
			got, err := readMixedActivity(t, db, now, q)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("chunk %d: mixed=%d items (%v), legacy=%d items", chunk, len(got.Items), err, len(want.Items))
			}
		})
	}
}

func TestMixedActivityChunkedDecodeKeepsFailures(t *testing.T) {
	_, db, base := chunkedActivityFixture(t)
	now := base.Add(6 * time.Hour)
	q := DeviceActivityQuery{ScopeID: "scope.fixture", AsOf: base.Add(5 * time.Hour)}
	t.Run("budget ends inside a chunk", func(t *testing.T) {
		setActivityDecodeChunk(t, 32)
		budget := defaultActivityQueryBudget()
		budget.batches = 1
		tx, err := db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		got, err := readMixedDeviceActivity(context.Background(), tx, now, q, &budget)
		if !errors.Is(err, ErrEvidenceBatchQueryLimit) || !reflect.DeepEqual(got, DeviceActivityPage{}) {
			t.Fatal(got, err)
		}
	})
	for _, chunk := range []int{1, 32} {
		t.Run(fmt.Sprintf("corrupt later batch, chunk %d", chunk), func(t *testing.T) {
			setActivityDecodeChunk(t, chunk)
			tx, err := db.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`UPDATE evidence_batches SET data=x'00' WHERE id=(SELECT max(id) FROM evidence_batches)`); err != nil {
				t.Fatal(err)
			}
			reader, err := NewMixedIdentitySnapshot(tx, now)
			if err != nil {
				t.Fatal(err)
			}
			got, err := reader.ListDeviceActivity(context.Background(), q)
			if !errors.Is(err, ErrEvidenceBatchFormat) || !reflect.DeepEqual(got, DeviceActivityPage{}) {
				t.Fatal(got, err)
			}
		})
	}
}
