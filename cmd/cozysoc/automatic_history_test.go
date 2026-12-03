package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/gatewayrun"
	nq "github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverrun"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const (
	testAuthorizationID = "automatic-checks.0123"
	testCycleID         = "cycle.4567"
)

func TestNativeHistoryCarriesAutomaticProvenance(t *testing.T) {
	h, base, _ := qualityFixture(t)
	end := h.now().Add(-time.Second)
	gateway := gatewayrun.RetainedRun{RunID: strings.Repeat("a", 32), ScopeID: "scope.home", SchemaVersion: gatewayrun.EventSchemaVersion, Profile: gatewayrun.Profile,
		InterfaceName: "en0", InterfaceIndex: 7, Target: "192.168.50.1", Source: "192.168.50.23", LastAuditAt: end, AuthorizationRetained: true, Outcome: "unknown",
		Assessment: gatewayrun.HistoricalAssessment{State: "unknown", Confidence: "unknown"},
		Automatic:  &gatewayrun.Automatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}}
	person := gateway
	person.RunID, person.Automatic = strings.Repeat("b", 32), nil
	h.store = &historyStoreStub{fakeDeviceStore: base, page: storage.GatewayHistoryPage{Runs: []gatewayrun.RetainedRun{gateway, person}}}
	got, err := h.GatewayHistory(context.Background(), api.GatewayHistoryParams{})
	if err != nil {
		t.Fatal(err)
	}
	if a := got.Runs[0].Automatic; a == nil || *a != (api.HistoryAutomatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}) {
		t.Fatalf("gateway automatic = %+v", a)
	}
	if got.Runs[1].Automatic != nil {
		t.Fatal("a person-approved gateway run was marked automatic")
	}
	got.Runs[0].Automatic.CycleID = "cycle.other"
	if gateway.Automatic.CycleID != testCycleID {
		t.Fatal("gateway output aliases stored provenance")
	}

	resolver := resolverrun.RetainedRun{RunID: strings.Repeat("c", 32), SchemaVersion: resolverrun.EventSchemaVersion, Profile: resolverrun.Profile,
		Observer:    nq.Observer{ScopeID: "scope.home", SensorID: "local", InterfaceName: "en0", InterfaceIndex: 7},
		LastAuditAt: end, AuthorizationRetained: true, Outcome: "unknown",
		Assessment: resolverrun.HistoricalAssessment{State: "unknown", Confidence: "unknown"},
		Automatic:  &resolverrun.Automatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}}
	h.store = &dnsHistoryStoreStub{fakeDeviceStore: base, page: storage.ResolverHistoryPage{Runs: []resolverrun.RetainedRun{resolver}}}
	dns, err := h.ResolverHistory(context.Background(), api.ResolverHistoryParams{})
	if err != nil {
		t.Fatal(err)
	}
	if a := dns.Runs[0].Automatic; a == nil || *a != (api.HistoryAutomatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}) {
		t.Fatalf("resolver automatic = %+v", a)
	}
}

func TestWebHistoryMarksApprovalWithoutIdentifiers(t *testing.T) {
	native := historyWebFixture(t)
	person, err := projectWebGatewayHistory(native)
	if err != nil || person.Runs[0].Approval != "one-shot" {
		t.Fatalf("person-approved gateway run: %+v %v", person.Runs, err)
	}
	native.Runs[0].AuditSchemaVersion = gatewayrun.EventSchemaVersion
	native.Runs[0].Automatic = &api.HistoryAutomatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}
	automatic, err := projectWebGatewayHistory(native)
	if err != nil || automatic.Runs[0].Approval != "automatic" {
		t.Fatalf("automatic gateway run: %+v %v", automatic.Runs, err)
	}
	assertNoProvenanceIdentifiers(t, automatic)

	dnsNative := resolverHistoryWebFixture(t)
	dnsPerson, err := projectWebResolverHistory(dnsNative)
	if err != nil || dnsPerson.Runs[0].Approval != "one-shot" {
		t.Fatalf("person-approved resolver run: %+v %v", dnsPerson.Runs, err)
	}
	dnsNative.Runs[0].AuditSchemaVersion = resolverrun.EventSchemaVersion
	dnsNative.Runs[0].Automatic = &api.HistoryAutomatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}
	dnsAutomatic, err := projectWebResolverHistory(dnsNative)
	if err != nil || dnsAutomatic.Runs[0].Approval != "automatic" {
		t.Fatalf("automatic resolver run: %+v %v", dnsAutomatic.Runs, err)
	}
	assertNoProvenanceIdentifiers(t, dnsAutomatic)
}

func assertNoProvenanceIdentifiers(t *testing.T, projection any) {
	t.Helper()
	raw, _ := json.Marshal(projection)
	for _, forbidden := range []string{testAuthorizationID, testCycleID, "authorization_id", "cycle_id"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("browser projection leaked %s", forbidden)
		}
	}
}

func TestWebHistoryRejectsInvalidProvenance(t *testing.T) {
	valid := api.HistoryAutomatic{AuthorizationID: testAuthorizationID, CycleID: testCycleID}
	for name, c := range map[string]struct {
		gatewayVersion, resolverVersion int
		automatic                       api.HistoryAutomatic
	}{
		// The first audit versions that can carry provenance are 4 and 3.
		"older audit version":     {gatewayrun.AutomaticSchemaVersion - 1, resolverrun.EventSchemaVersion - 1, valid},
		"malformed authorization": {gatewayrun.EventSchemaVersion, resolverrun.EventSchemaVersion, api.HistoryAutomatic{AuthorizationID: "Not Valid", CycleID: testCycleID}},
		"missing cycle":           {gatewayrun.EventSchemaVersion, resolverrun.EventSchemaVersion, api.HistoryAutomatic{AuthorizationID: testAuthorizationID}},
	} {
		t.Run(name, func(t *testing.T) {
			native := historyWebFixture(t)
			gatewayAutomatic := c.automatic
			native.Runs[0].AuditSchemaVersion, native.Runs[0].Automatic = c.gatewayVersion, &gatewayAutomatic
			if _, err := projectWebGatewayHistory(native); err == nil {
				t.Fatal("gateway projection accepted invalid provenance")
			}
			dns := resolverHistoryWebFixture(t)
			dnsAutomatic := c.automatic
			dns.Runs[0].AuditSchemaVersion, dns.Runs[0].Automatic = c.resolverVersion, &dnsAutomatic
			if _, err := projectWebResolverHistory(dns); err == nil {
				t.Fatal("resolver projection accepted invalid provenance")
			}
		})
	}
}
