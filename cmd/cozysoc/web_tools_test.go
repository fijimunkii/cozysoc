package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/capability"
)

func TestWebStatusIsAuthenticatedReadOnlyAndMinimized(t *testing.T) {
	const host = "127.0.0.1:43821"
	calls := 0
	handler := newWebHandler(host, testUIDir(t), testBootstrapToken, testSessionToken, func(context.Context) (coverageEnvelope, error) { return testCoverageEnvelope(), nil })
	handler.loadStatus = func(context.Context) (api.Status, error) {
		calls++
		return api.Status{APIVersion: 1, ControllerVersion: "dev", BuildChannel: api.BuildChannelDeveloper, PID: 4242, StartedAt: time.Unix(1_800_000_000, 0).UTC(), UptimeMS: 999, ConfigSchemaVersion: 1, Transport: "unix"}, nil
	}

	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://"+host+"/api/status", nil))
	if unauth.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("unauthenticated status=%d calls=%d body=%s", unauth.Code, calls, unauth.Body.String())
	}
	for _, test := range []struct {
		method, url, body string
		want              int
	}{
		{http.MethodPost, "http://" + host + "/api/status", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "http://" + host + "/api/status?pid=1", "", http.StatusBadRequest},
		{http.MethodGet, "http://" + host + "/api/status", "unexpected", http.StatusBadRequest},
	} {
		request := authenticatedRequest(test.method, test.url, strings.NewReader(test.body))
		if test.body == "" {
			request.Body = http.NoBody
			request.ContentLength = 0
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatalf("%s %s status=%d want=%d body=%s", test.method, test.url, response.Code, test.want, response.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("rejected status requests reached loader %d times", calls)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, authenticatedRequest(http.MethodGet, "http://"+host+"/api/status", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || calls != 1 || !strings.Contains(body, `"controller_version":"dev"`) || !strings.Contains(body, `"build_channel":"developer"`) {
		t.Fatalf("status response status=%d calls=%d body=%s", response.Code, calls, body)
	}
	for _, forbidden := range []string{`"pid"`, `"uptime_ms"`, `"api_version"`, testBootstrapToken, testSessionToken} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("status response exposed forbidden detail %q: %s", forbidden, body)
		}
	}
}

func TestWebStorageOverviewIsAuthenticatedAndReadOnly(t *testing.T) {
	const host = "127.0.0.1:43821"
	handler := newWebHandler(host, testUIDir(t), testBootstrapToken, testSessionToken, func(context.Context) (coverageEnvelope, error) { return testCoverageEnvelope(), nil })
	calls := 0
	handler.loadStorageOverview = func(context.Context) (api.StorageOverview, error) {
		calls++
		return api.StorageOverview{AsOf: time.Unix(1_800_000_000, 0).UTC(), QuotaState: "current", DatabaseBytes: 20, UsedBytes: 15, ReusableBytes: 5, MaxBytes: 100, FilesystemState: "unavailable", Retention: []api.StorageRetention{{Class: "short", DurationSeconds: 86400}}}, nil
	}
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "http://"+host+"/api/storage", nil),
		authenticatedRequest(http.MethodPost, "http://"+host+"/api/storage", nil),
		authenticatedRequest(http.MethodGet, "http://"+host+"/api/storage?path=private", nil),
		authenticatedRequest(http.MethodGet, "http://"+host+"/api/storage", strings.NewReader("body")),
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code < 400 {
			t.Fatalf("unsafe storage read succeeded: %d", response.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("rejected storage requests reached loader %d times", calls)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, authenticatedRequest(http.MethodGet, "http://"+host+"/api/storage", nil))
	if response.Code != http.StatusOK || calls != 1 || !strings.Contains(response.Body.String(), `"used_bytes":15`) {
		t.Fatalf("storage response = %d %s", response.Code, response.Body.String())
	}
	for _, forbidden := range []string{"private", "path", testBootstrapToken, testSessionToken} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("storage response leaked %s", forbidden)
		}
	}
}

// The browser receives the stuck-deletion summary with only the fixed error
// classes, and an empty list rather than null.
func TestWebStorageOverviewProjectsDeviceDeletionHealth(t *testing.T) {
	oldest := time.Date(2026, 12, 4, 9, 0, 0, 0, time.FixedZone("x", 3600))
	got := projectWebStorageOverview(api.StorageOverview{DeviceDeletions: api.StorageDeviceDeletions{Pending: 1, Stuck: 2, OldestStuckRequestedAt: &oldest,
		StuckErrorClasses: []string{"corrupt-evidence", "<script>", "storage"}}})
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"device_deletions":{"pending":1,"stuck":2,"oldest_stuck_requested_at":"2026-12-04T08:00:00Z","stuck_error_classes":["corrupt-evidence","storage"]}`; !strings.Contains(string(encoded), want) {
		t.Fatalf("projection = %s", encoded)
	}
	encoded, err = json.Marshal(projectWebStorageOverview(api.StorageOverview{}))
	if err != nil || !strings.Contains(string(encoded), `"device_deletions":{"pending":0,"stuck":0,"stuck_error_classes":[]}`) {
		t.Fatalf("empty projection = %s %v", encoded, err)
	}
}

// The browser receives the retention change state with only fixed states,
// phases and error classes; anything else, or a failed read, is unavailable.
func TestWebStorageOverviewProjectsRetentionApplyHealth(t *testing.T) {
	changed := time.Date(2026, 12, 4, 9, 0, 0, 0, time.FixedZone("x", 3600))
	next := changed.Add(time.Minute)
	encode := func(apply api.StorageRetentionApply) string {
		t.Helper()
		encoded, err := json.Marshal(projectWebStorageOverview(api.StorageOverview{RetentionApply: apply}))
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	stuck := api.StorageRetentionApply{State: "stuck", Phase: "batches", ChangedAt: &changed, Attempts: 2, ErrorClass: "corrupt-evidence", NextAttemptAt: &next}
	if got, want := encode(stuck), `"retention_apply":{"state":"stuck","phase":"batches","changed_at":"2026-12-04T08:00:00Z","attempts":2,"error_class":"corrupt-evidence","next_attempt_at":"2026-12-04T08:01:00Z"}`; !strings.Contains(got, want) {
		t.Fatalf("projection = %s", got)
	}
	if got := encode(api.StorageRetentionApply{State: "idle", Phase: "batches", Attempts: 3}); !strings.Contains(got, `"retention_apply":{"state":"idle"}`) {
		t.Fatalf("idle projection = %s", got)
	}
	unavailable := `"retention_apply":{"unavailable":true}`
	for _, apply := range []api.StorageRetentionApply{
		{Unavailable: true, State: "stuck"},
		{},
		{State: "<script>"},
		{State: "applying", Phase: "device.secret"},
		{State: "stuck", Phase: "batches", ErrorClass: "02:00:00:00:00:01", NextAttemptAt: &next},
		{State: "stuck", Phase: "batches", ErrorClass: "storage"},
	} {
		if got := encode(apply); !strings.Contains(got, unavailable) {
			t.Fatalf("projection of %+v = %s", apply, got)
		}
	}
	got, err := json.Marshal(projectWebStorageOverview(api.StorageOverview{DeviceDeletions: api.StorageDeviceDeletions{Unavailable: true, Pending: 3}}))
	if err != nil || !strings.Contains(string(got), `"device_deletions":{"unavailable":true,"pending":0,"stuck":0,"stuck_error_classes":[]}`) {
		t.Fatalf("unavailable deletions = %s %v", got, err)
	}
}

func TestWebCapabilitiesProjectsOnlyToolPresentationFields(t *testing.T) {
	const host = "127.0.0.1:43821"
	calls := 0
	handler := newWebHandler(host, testUIDir(t), testBootstrapToken, testSessionToken, func(context.Context) (coverageEnvelope, error) { return testCoverageEnvelope(), nil })
	handler.loadCapabilities = func(context.Context) (api.CapabilityList, error) {
		calls++
		return api.CapabilityList{CatalogSchemaVersion: capability.SchemaVersion, Capabilities: []capability.Instance{{
			Manifest: capability.Manifest{
				SchemaVersion: capability.SchemaVersion, ID: "device-watch", DisplayName: "Device Watch", Summary: "Visible devices only.", Release: "v0.1",
				Ownership:    []capability.OwnershipMode{capability.OwnershipBuiltin},
				Targets:      []capability.Target{{OS: "darwin", Arch: "arm64", MinVersion: "13.0", Support: capability.SupportCandidate, Evidence: "private/path.md"}},
				Inputs:       []capability.InputRequirement{{ID: "hidden-input", Required: true, Description: "not browser presentation"}},
				Privileges:   []capability.PrivilegeRequirement{{ID: "local-network-access", Requirement: capability.RequirementConditional, Description: "Local permission may be required."}},
				Dependencies: []capability.Dependency{{ID: "hidden-runtime", Kind: capability.DependencyRuntime, Required: true}},
				Config:       capability.ConfigContract{SchemaVersion: 1, Fields: []capability.ConfigField{{Name: "secret_ref", Type: capability.ConfigSecretRef}}},
				Resources:    capability.ResourceBudget{Measurement: capability.MeasurementUnmeasured, Profile: "desktop-base", Evidence: "Measurements remain release-gated."},
				Provenance:   capability.Provenance{Kind: "first-party", License: "MIT", Source: "https://secret.invalid/source", VersionPolicy: "Ships with the controller."},
				Health:       capability.HealthContract{ProcessRequired: false, VerificationSignals: []string{"observation-freshness"}, CoverageRequiresVerification: true},
				DataHandling: capability.DataHandlingContract{Activation: "Only after enablement.", Sources: []string{"Local neighbor cache."}, Stored: []string{"Observed addresses."}, Excluded: []string{"Packet payloads."}},
				DeepLinks:    []capability.DeepLink{{ID: "declared-link", AllowedContexts: []string{"device"}}},
				Lifecycle:    []capability.LifecycleAction{capability.ActionPreflight, capability.ActionEnable, capability.ActionVerify, capability.ActionDisable},
			},
			Configured: true, Ownership: capability.OwnershipBuiltin,
			State: capability.InstanceState{Desired: capability.DesiredEnabled, Process: capability.ProcessNotApplicable, Verification: capability.VerificationVerified},
		}}}, nil
	}

	unauth := httptest.NewRecorder()
	handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://"+host+"/api/capabilities", nil))
	if unauth.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("unauthenticated capabilities status=%d calls=%d body=%s", unauth.Code, calls, unauth.Body.String())
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, authenticatedRequest(http.MethodGet, "http://"+host+"/api/capabilities", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || calls != 1 || !strings.Contains(body, `"display_name":"Device Watch"`) || !strings.Contains(body, `"deep_link_count":1`) || !strings.Contains(body, `"activation":"Only after enablement."`) {
		t.Fatalf("capabilities response status=%d calls=%d body=%s", response.Code, calls, body)
	}
	for _, forbidden := range []string{`"config"`, `"dependencies"`, `"inputs"`, "hidden-runtime", "hidden-input", "secret_ref", "private/path.md", "https://secret.invalid/source", testBootstrapToken, testSessionToken} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("capabilities response exposed native-only detail %q: %s", forbidden, body)
		}
	}
}

func TestWebStatusPassesOnlyKnownBuildChannels(t *testing.T) {
	for reported, want := range map[string]string{"release": "release", "developer": "developer", "nightly": "developer", "Release": "developer"} {
		if got := projectWebStatus(api.Status{ControllerVersion: "0.1.1", BuildChannel: reported, Transport: "unix"}).BuildChannel; got != want {
			t.Fatalf("reported %q: build channel = %q, want %q", reported, got, want)
		}
	}
}

func TestWebStatusReadsMissingBuildChannelAsDeveloper(t *testing.T) {
	if got := projectWebStatus(api.Status{ControllerVersion: "dev", Transport: "unix"}).BuildChannel; got != api.BuildChannelDeveloper {
		t.Fatalf("build channel = %q, want %q", got, api.BuildChannelDeveloper)
	}
}
