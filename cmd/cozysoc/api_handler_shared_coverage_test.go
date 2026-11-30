package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/core"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/domain"
)

func TestControllerAPIHandlerReturnsSharedUnconfiguredCoverage(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	handler, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), &fakeDeviceStore{}, &fakeDeviceWatchAPIControl{})
	if err != nil {
		t.Fatal(err)
	}
	handler.now = func() time.Time { return now }

	result, err := handler.DeviceWatchCoverage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Coverage == nil || result.Coverage.CapabilityID != devicewatch.CapabilityID || result.Coverage.Configured || result.Coverage.State != "unconfigured" || len(result.Coverage.ObservationPoints) != 0 {
		t.Fatalf("shared unconfigured coverage = %+v", result.Coverage)
	}
	if result.State != result.Coverage.State || result.Reason != result.Coverage.Reason || result.NextStep != result.Coverage.NextStep {
		t.Fatalf("legacy/shared state drift = top=%+v shared=%+v", result, result.Coverage)
	}
}

func TestControllerAPIHandlerProjectsSharedDeviceWatchObservationPoint(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	store := coverageControllerStore(t, now, true, false)
	control := &fakeDeviceWatchAPIControl{scopeID: "scope.home", configured: true}
	handler, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), store, control)
	if err != nil {
		t.Fatal(err)
	}
	handler.now = func() time.Time { return now }

	result, err := handler.DeviceWatchCoverage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Coverage == nil || len(result.Coverage.ObservationPoints) != 1 {
		t.Fatalf("shared coverage = %+v", result.Coverage)
	}
	shared := result.Coverage
	point := shared.ObservationPoints[0]
	if shared.State != "degraded" || shared.Reason != "source-partial" || point.Kind != "host-neighbor-cache" || point.State != shared.State || point.Reason != shared.Reason {
		t.Fatalf("shared observation point = %+v", point)
	}
	if result.State != shared.State || result.Reason != shared.Reason || result.NextStep != shared.NextStep {
		t.Fatalf("legacy/shared aggregate drift = top=%+v shared=%+v", result, shared)
	}
	if !hasAPICoverageDimension(point.Scope.Configured, "network", "scope.home") || !hasAPICoverageDimension(point.Scope.Configured, "interface", "en0") {
		t.Fatalf("shared configured scope = %+v", point.Scope)
	}
	if !hasAPICoverageDimension(point.Scope.Verified, "address-family", "ipv4") || hasAPICoverageDimension(point.Scope.Verified, "address-family", "ipv6") {
		t.Fatalf("shared verified scope = %+v", point.Scope.Verified)
	}
	if !hasAPICoverageDimension(point.Scope.ExpectedUnverified, "address-family", "ipv6") {
		t.Fatalf("shared expected-unverified scope = %+v", point.Scope.ExpectedUnverified)
	}
	if len(point.Directions) != 0 || point.Window.EndedAt == nil || point.Window.FreshUntil == nil || point.Cadence.Mode != "periodic" || point.Cadence.IntervalMS != 60_000 {
		t.Fatalf("shared point window/cadence/directions = %+v", point)
	}
	if len(point.Gaps) != 4 || point.Gaps[2].ID != "restricted-broadcast-multicast" || point.Gaps[3].ID != "no-traffic-monitoring" || len(point.Gaps[3].Directions) != 3 {
		t.Fatalf("shared gaps = %+v", point.Gaps)
	}
}

func TestControllerAPIHandlerCoverageExpectsOnlyEnrolledNeighborFamilies(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	tests := []struct {
		name        string
		prefixes    []string
		wantState   string
		wantReason  string
		wantSources []string
		wantGap     bool
	}{
		{name: "IPv4-only scope", prefixes: []string{"192.168.1.0/24"}, wantState: "active-limited", wantReason: "fresh-limited", wantSources: []string{"arp-cache"}, wantGap: true},
		{name: "link-local IPv6 scope", prefixes: []string{"192.168.1.0/24", "fe80::/64"}, wantState: "degraded", wantReason: "source-partial", wantSources: []string{"arp-cache", "ndp-cache"}},
		{name: "dual-stack scope", prefixes: []string{"192.168.1.0/24", "2001:db8::/64"}, wantState: "degraded", wantReason: "source-partial", wantSources: []string{"arp-cache", "ndp-cache"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			metadata, err := devicewatch.EncodeScopeMetadata(devicewatch.ScopeBinding{InterfaceName: "en0", InterfaceIndex: 7, Prefixes: test.prefixes})
			if err != nil {
				t.Fatal(err)
			}
			// ARP is current and the NDP utility is unavailable.
			store := coverageControllerStore(t, now, true, false)
			store.activeScopes = []domain.NetworkScope{{ID: "scope.home", Kind: "lan", EnrolledAt: now, Metadata: metadata}}
			control := &fakeDeviceWatchAPIControl{scopeID: "scope.home", configured: true}
			handler, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), store, control)
			if err != nil {
				t.Fatal(err)
			}
			handler.now = func() time.Time { return now }

			result, err := handler.DeviceWatchCoverage(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if result.State != test.wantState || result.Reason != test.wantReason || result.Coverage == nil || result.Coverage.State != test.wantState {
				t.Fatalf("coverage = %+v", result)
			}
			point := result.Coverage.ObservationPoints[0]
			if len(result.Sources) != len(test.wantSources) || len(point.Sources) != len(test.wantSources) {
				t.Fatalf("sources = legacy %+v shared %+v, want %v", result.Sources, point.Sources, test.wantSources)
			}
			for index, id := range test.wantSources {
				if result.Sources[index].ID != id || point.Sources[index].ID != id || !point.Sources[index].Expected {
					t.Fatalf("sources = legacy %+v shared %+v, want %v", result.Sources, point.Sources, test.wantSources)
				}
			}
			if hasAPICoverageDimension(point.Scope.Configured, "address-family", "ipv6") == test.wantGap {
				t.Fatalf("configured scope = %+v", point.Scope.Configured)
			}
			gap := false
			for _, item := range point.Gaps {
				if item.ID == "ipv6-not-enrolled" {
					gap = item.Kind == "address-family-not-enrolled" && hasAPICoverageDimension(item.Dimensions, "address-family", "ipv6")
				}
			}
			blindSpot := false
			for _, item := range result.BlindSpots {
				blindSpot = blindSpot || item.ID == "ipv6-not-enrolled"
			}
			if gap != test.wantGap || blindSpot != test.wantGap {
				t.Fatalf("IPv6 not-enrolled limit = shared %t legacy %t, want %t", gap, blindSpot, test.wantGap)
			}
		})
	}
}

func hasAPICoverageDimension(dimensions []api.CoverageDimension, kind, value string) bool {
	for _, dimension := range dimensions {
		if dimension.Kind == kind && dimension.Value == value {
			return true
		}
	}
	return false
}

// A scope that is not in the active list keeps both sources expected, so the
// NDP failure in the retained evidence stays visible. A failed scope read is
// an error: guessing would verify a family or an interface the scope never
// enrolled.
func TestControllerAPIHandlerCoverageWithoutAReadableScope(t *testing.T) {
	now := time.Unix(1_800_000_000, 0).UTC()
	handlerFor := func(t *testing.T, store *fakeCoverageControllerStore) *controllerAPIHandler {
		t.Helper()
		control := &fakeDeviceWatchAPIControl{scopeID: "scope.home", configured: true}
		handler, err := newControllerAPIHandler(core.New("test", 1, time.Second, nil), store, control)
		if err != nil {
			t.Fatal(err)
		}
		handler.now = func() time.Time { return now }
		return handler
	}
	t.Run("scope is not active", func(t *testing.T) {
		// ARP is current and the NDP utility is unavailable.
		store := coverageControllerStore(t, now, true, false)
		store.activeScopes = nil
		result, err := handlerFor(t, store).DeviceWatchCoverage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if result.State != "degraded" || result.Reason != "source-partial" || len(result.Sources) != 2 {
			t.Fatalf("coverage = %s/%s with sources %+v", result.State, result.Reason, result.Sources)
		}
	})
	t.Run("scope list fails", func(t *testing.T) {
		// Both utilities are current: a guessed dual-stack reading would be healthy.
		store := coverageControllerStore(t, now, true, true)
		store.activeErr = errors.New("scope read failed")
		result, err := handlerFor(t, store).DeviceWatchCoverage(context.Background())
		if err == nil {
			t.Fatalf("coverage was reported without a readable scope: %+v", result)
		}
	})
}
