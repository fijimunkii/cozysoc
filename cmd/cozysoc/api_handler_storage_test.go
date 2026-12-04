package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

type storageOverviewFixture struct {
	health    storage.Health
	inventory storage.Inventory
	deletions storage.DeviceDeletionHealth
	apply     storage.RetentionApplyHealth
	err       error
	// Errors for one summary only.
	deletionsErr, applyErr error
	policy                 map[domain.RetentionClass]time.Duration
}

func (f storageOverviewFixture) Health(context.Context) (storage.Health, error) {
	return f.health, f.err
}
func (f storageOverviewFixture) Inventory(context.Context) (storage.Inventory, error) {
	return f.inventory, f.err
}
func (f storageOverviewFixture) DeviceDeletionHealth(context.Context) (storage.DeviceDeletionHealth, error) {
	return f.deletions, errors.Join(f.err, f.deletionsErr)
}
func (f storageOverviewFixture) RetentionApplyHealth(context.Context) (storage.RetentionApplyHealth, error) {
	return f.apply, errors.Join(f.err, f.applyErr)
}
func (f storageOverviewFixture) RetentionDurations() map[domain.RetentionClass]time.Duration {
	return f.policy
}

func TestControllerStorageOverviewUsesActivePolicyAndIndependentCapacities(t *testing.T) {
	handler, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), &fakeDeviceStore{}, &fakeDeviceWatchAPIControl{})
	if err != nil {
		t.Fatal(err)
	}
	readAt := time.Unix(1_800_000_000, 0).UTC()
	oldestStuck := readAt.Add(-time.Hour)
	handler.now = func() time.Time { return readAt }
	handler.storageOverview = storageOverviewFixture{
		health:    storage.Health{QuotaState: storage.HealthPressure, DatabaseBytes: 80, UsedBytes: 70, ReusableBytes: 10, MaxBytes: 100, FilesystemState: storage.FilesystemCapacityFull, FilesystemSupported: true, FilesystemTotalBytes: 1000, FilesystemAvailableBytes: 0},
		inventory: storage.Inventory{BatchEvidenceRecords: 12, LabeledDevices: 2},
		deletions: storage.DeviceDeletionHealth{Pending: 1, Stuck: 2, OldestStuckRequestedAt: &oldestStuck,
			StuckErrorClasses: []storage.DeviceDeletionErrorClass{storage.DeviceDeletionCorruptEvidence, storage.DeviceDeletionWorkBudget}},
		policy: map[domain.RetentionClass]time.Duration{
			domain.RetentionEphemeral: time.Hour, domain.RetentionShort: 48 * time.Hour,
			domain.RetentionStandard: 14 * 24 * time.Hour, domain.RetentionAudit: 90 * 24 * time.Hour,
		},
	}
	got, err := handler.StorageOverview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !got.AsOf.Equal(readAt) || got.QuotaState != "pressure" || got.FilesystemState != "full" || got.UsedBytes != 70 || got.ReusableBytes != 10 || len(got.Retention) != 4 || got.Retention[2].DurationSeconds != 14*86400 || got.Inventory.BatchEvidenceRecords != 12 || got.Inventory.LabeledDevices != 2 {
		t.Fatalf("storage overview = %+v", got)
	}
	if d := got.DeviceDeletions; d.Pending != 1 || d.Stuck != 2 || d.OldestStuckRequestedAt == nil || !d.OldestStuckRequestedAt.Equal(oldestStuck) ||
		strings.Join(d.StuckErrorClasses, ",") != "corrupt-evidence,work-budget" {
		t.Fatalf("device deletions = %+v", d)
	}
	handler.storageOverview = storageOverviewFixture{err: errors.New("private database path")}
	if _, err := handler.StorageOverview(context.Background()); err == nil {
		t.Fatal("expected failed storage read")
	}
}

func TestControllerStorageOverviewReportsRetentionApplyAndDegradesEachSummary(t *testing.T) {
	handler, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), &fakeDeviceStore{}, &fakeDeviceWatchAPIControl{})
	if err != nil {
		t.Fatal(err)
	}
	readAt := time.Unix(1_800_000_000, 0).UTC()
	changed, next := readAt.Add(-time.Hour), readAt.Add(time.Minute)
	handler.now = func() time.Time { return readAt }
	fixture := storageOverviewFixture{
		health:    storage.Health{QuotaState: storage.HealthCurrent, DatabaseBytes: 80, UsedBytes: 70, ReusableBytes: 10, MaxBytes: 100, FilesystemState: storage.FilesystemCapacityCurrent},
		deletions: storage.DeviceDeletionHealth{Pending: 1},
		apply: storage.RetentionApplyHealth{State: storage.RetentionApplyStuck, Phase: "batches", ChangedAt: &changed, Attempts: 2,
			ErrorClass: storage.RetentionApplyCorruptEvidence, NextAttemptAt: &next},
		policy: map[domain.RetentionClass]time.Duration{
			domain.RetentionEphemeral: time.Hour, domain.RetentionShort: 48 * time.Hour,
			domain.RetentionStandard: 7 * 24 * time.Hour, domain.RetentionAudit: 90 * 24 * time.Hour,
		},
	}
	handler.storageOverview = fixture
	got, err := handler.StorageOverview(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if a := got.RetentionApply; a.Unavailable || a.State != "stuck" || a.Phase != "batches" || a.Attempts != 2 || a.ErrorClass != "corrupt-evidence" ||
		a.ChangedAt == nil || !a.ChangedAt.Equal(changed) || a.NextAttemptAt == nil || !a.NextAttemptAt.Equal(next) {
		t.Fatalf("retention apply = %+v", a)
	}
	// A failing summary read marks only that summary unavailable.
	for _, tc := range []struct {
		name                   string
		deletionsErr, applyErr error
	}{
		{"deletions", errors.New("private database path"), nil},
		{"retention apply", nil, errors.New("private database path")},
		{"both", errors.New("private database path"), errors.New("private database path")},
	} {
		f := fixture
		f.deletionsErr, f.applyErr = tc.deletionsErr, tc.applyErr
		handler.storageOverview = f
		got, err := handler.StorageOverview(context.Background())
		if err != nil {
			t.Fatal(tc.name, err)
		}
		if got.UsedBytes != 70 || len(got.Retention) != 4 {
			t.Fatal(tc.name, "overview lost", got)
		}
		if d := got.DeviceDeletions; d.Unavailable != (tc.deletionsErr != nil) || (d.Unavailable && (d.Pending != 0 || d.StuckErrorClasses == nil)) || (!d.Unavailable && d.Pending != 1) {
			t.Fatal(tc.name, "deletions", d)
		}
		if a := got.RetentionApply; a.Unavailable != (tc.applyErr != nil) || (a.Unavailable && a.State != "") || (!a.Unavailable && a.State != "stuck") {
			t.Fatal(tc.name, "retention apply", a)
		}
	}
}
