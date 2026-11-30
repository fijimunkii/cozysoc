package core

import (
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
)

func TestHealthDegradesWhenTickerIsStaleAndRecovers(t *testing.T) {
	controller := New("test", 1, time.Second, nil)
	controller.lastTick = time.Now().Add(-4 * time.Second)

	stale := controller.Health()
	if stale.State != "degraded" {
		t.Fatalf("stale controller should be degraded: %+v", stale)
	}

	controller.RecordTick(time.Now())
	recovered := controller.Health()
	if recovered.State != "ok" || recovered.GapCount != 1 || recovered.LastGapAt == nil {
		t.Fatalf("controller did not recover while retaining gap history: %+v", recovered)
	}
}

// A suspended host stops Go's monotonic clock, so the ticks around a sleep are
// one interval apart monotonically and much further apart on the wall clock.
func TestHostSleepIsRecordedAlthoughTheMonotonicClockStopped(t *testing.T) {
	controller := New("test", 1, time.Second, nil)
	now := time.Now()

	controller.recordTickLocked(now, time.Second, time.Second)
	if got := controller.Health(); got.GapCount != 0 || got.LastGapAt != nil {
		t.Fatalf("steady tick recorded a gap: %+v", got)
	}

	resumed := now.Add(time.Hour)
	controller.recordTickLocked(resumed, time.Second, time.Hour)
	got := controller.Health()
	if got.GapCount != 1 || got.LastGapAt == nil || !got.LastGapAt.Equal(resumed) {
		t.Fatalf("host sleep was not recorded: %+v", got)
	}

	// A stall with the wall clock stepped backwards is still a gap.
	controller.recordTickLocked(resumed.Add(time.Second), time.Minute, -time.Hour)
	if got := controller.Health(); got.GapCount != 2 {
		t.Fatalf("scheduling stall was not recorded: %+v", got)
	}

	controller.recordTickLocked(resumed.Add(2*time.Second), time.Second, time.Second)
	if got := controller.Health(); got.GapCount != 2 {
		t.Fatalf("resumed tick recorded another gap: %+v", got)
	}
}

func TestStatusSeparatesAPIVersionFromControllerVersion(t *testing.T) {
	controller := New("v0.1-test", 2, time.Second, nil)
	status := controller.Status()
	if status.APIVersion != 1 || status.ControllerVersion != "v0.1-test" {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Transport != "unix" || status.ConfigSchemaVersion != 2 {
		t.Fatalf("unexpected status contract: %+v", status)
	}
}

func TestCapabilitiesExposeCatalogWithoutRestoringVerification(t *testing.T) {
	registry, err := capability.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	instances, err := capability.NewInstances(registry, []capability.Configuration{
		{ID: "device-watch", Ownership: capability.OwnershipBuiltin, Desired: capability.DesiredDisabled},
	})
	if err != nil {
		t.Fatal(err)
	}
	controller := New("test", 2, time.Second, instances)
	list := controller.Capabilities()
	if list.CatalogSchemaVersion != capability.SchemaVersion || len(list.Capabilities) != len(registry.List()) {
		t.Fatalf("unexpected capability list: %+v", list)
	}
	for _, item := range list.Capabilities {
		if item.State.Verification != capability.VerificationUnverified {
			t.Fatalf("capability verification was restored from configuration: %+v", item)
		}
	}
}
