package capability

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
)

// The harness manifest copies the device-watch target: darwin/arm64, macOS
// 13.0 or newer, candidate evidence.
var catalogTargetCases = []struct {
	name        string
	environment Environment
	blocked     bool
	reason      string
}{
	{name: "supported target", environment: Environment{OS: "darwin", Arch: "arm64", OSVersion: "14.2"}},
	{name: "exact minimum version", environment: Environment{OS: "darwin", Arch: "arm64", OSVersion: "13.0"}},
	{name: "patch release above minimum", environment: Environment{OS: "darwin", Arch: "arm64", OSVersion: "15.6.1"}},
	{name: "unsupported architecture", environment: Environment{OS: "darwin", Arch: "amd64", OSVersion: "14.2"}, blocked: true, reason: "no target for darwin/amd64"},
	{name: "unsupported OS", environment: Environment{OS: "linux", Arch: "arm64"}, blocked: true, reason: "no target for linux/arm64"},
	{name: "unsupported OS and architecture", environment: Environment{OS: "linux", Arch: "amd64"}, blocked: true, reason: "no target for linux/amd64"},
	{name: "OS version too old", environment: Environment{OS: "darwin", Arch: "arm64", OSVersion: "12.7.6"}, blocked: true, reason: "requires darwin 13.0 or newer"},
	{name: "OS version unknown", environment: Environment{OS: "darwin", Arch: "arm64"}, blocked: true, reason: "OS version is missing or invalid"},
	{name: "OS version malformed", environment: Environment{OS: "darwin", Arch: "arm64", OSVersion: "14.x"}, blocked: true, reason: "OS version is missing or invalid"},
}

func assertCatalogTargetBlock(t *testing.T, report *PreflightReport, reason string) {
	t.Helper()
	if report == nil || report.Ready() || len(report.Checks) != 1 {
		t.Fatalf("catalog target block report = %+v", report)
	}
	check := report.Checks[0]
	if check.ID != CatalogTargetCheckID || check.Status != CheckFail || !check.Blocking || check.Message != reason {
		t.Fatalf("catalog target check = %+v, want blocking failure %q", check, reason)
	}
	if err := validatePreflightReport(*report); err != nil {
		t.Fatalf("catalog target report is not a valid bounded report: %v", err)
	}
}

func TestLifecycleEnableRequiresCatalogTarget(t *testing.T) {
	for _, tc := range catalogTargetCases {
		t.Run(tc.name, func(t *testing.T) {
			engine, driver := newLifecycleHarness(t, OwnershipBuiltin, DesiredEnabled)
			engine.environment = tc.environment

			result, err := engine.Run(context.Background(), "lifecycle-test", ActionEnable)
			if !tc.blocked {
				if err != nil || driver.preflightCalls != 1 || driver.executeCalls != 1 {
					t.Fatalf("supported enable err=%v preflight=%d execute=%d", err, driver.preflightCalls, driver.executeCalls)
				}
				for _, check := range result.Preflight.Checks {
					if check.ID == CatalogTargetCheckID {
						t.Fatalf("target match was reported as a passing check: %+v", check)
					}
				}
				return
			}
			if !errors.Is(err, ErrPreflightBlocked) {
				t.Fatalf("unsupported enable error = %v", err)
			}
			assertCatalogTargetBlock(t, result.Preflight, tc.reason)
			if driver.preflightCalls != 0 || driver.executeCalls != 0 {
				t.Fatalf("unsupported target reached the driver: preflight=%d execute=%d", driver.preflightCalls, driver.executeCalls)
			}
			if result.Changed || result.PreflightAttempts != 0 || result.Attempts != 0 {
				t.Fatalf("unsupported enable result = %+v", result)
			}
		})
	}
}

func TestPreflightConfigurationRequiresCatalogTarget(t *testing.T) {
	for _, tc := range catalogTargetCases {
		t.Run(tc.name, func(t *testing.T) {
			engine, driver := newLifecycleHarness(t, OwnershipBuiltin, DesiredDisabled)
			engine.environment = tc.environment
			proposed := Configuration{ID: "lifecycle-test", Ownership: OwnershipBuiltin, Desired: DesiredEnabled}

			report, err := engine.PreflightConfiguration(context.Background(), proposed, ActionEnable)
			if !tc.blocked {
				if err != nil || !report.Ready() || driver.preflightCalls != 1 {
					t.Fatalf("supported proposal report=%+v calls=%d err=%v", report, driver.preflightCalls, err)
				}
				return
			}
			if !errors.Is(err, ErrPreflightBlocked) {
				t.Fatalf("unsupported proposal error = %v", err)
			}
			assertCatalogTargetBlock(t, &report, tc.reason)
			if driver.preflightCalls != 0 {
				t.Fatalf("unsupported target reached driver preflight %d times", driver.preflightCalls)
			}
			if engine.List()[0].State.Desired != DesiredDisabled {
				t.Fatal("unsupported proposal mutated desired state")
			}
		})
	}
}

func TestLifecyclePreflightActionReportsCatalogTarget(t *testing.T) {
	engine, driver := newLifecycleHarness(t, OwnershipBuiltin, DesiredDisabled)
	engine.environment = Environment{OS: "darwin", Arch: "amd64", OSVersion: "14.2"}

	result, err := engine.Run(context.Background(), "lifecycle-test", ActionPreflight)
	if err != nil {
		t.Fatal(err)
	}
	assertCatalogTargetBlock(t, result.Preflight, "no target for darwin/amd64")
	if driver.preflightCalls != 0 {
		t.Fatalf("unsupported target reached driver preflight %d times", driver.preflightCalls)
	}
}

func TestCatalogTargetNeverBlocksWithdrawingActions(t *testing.T) {
	unsupported := Environment{OS: "linux", Arch: "amd64"}
	for _, tc := range []struct {
		ownership OwnershipMode
		action    LifecycleAction
	}{
		{OwnershipBuiltin, ActionDisable},
		{OwnershipExternal, ActionDisconnect},
		{OwnershipManagedLocal, ActionStop},
		{OwnershipManagedLocal, ActionUninstall},
	} {
		t.Run(string(tc.action), func(t *testing.T) {
			engine, driver := newLifecycleHarness(t, tc.ownership, DesiredDisabled)
			engine.environment = unsupported
			if _, err := engine.Run(context.Background(), "lifecycle-test", tc.action); err != nil {
				t.Fatalf("%s was blocked on an untargeted host: %v", tc.action, err)
			}
			if driver.preflightCalls != 1 || driver.executeCalls != 1 {
				t.Fatalf("%s preflight=%d execute=%d", tc.action, driver.preflightCalls, driver.executeCalls)
			}
		})
	}
}

func TestCatalogTargetMatchIsNotASupportClaim(t *testing.T) {
	engine, _ := newLifecycleHarness(t, OwnershipBuiltin, DesiredEnabled)
	result, err := engine.Run(context.Background(), "lifecycle-test", ActionEnable)
	if err != nil {
		t.Fatal(err)
	}
	if result.State.Verification != VerificationUnverified {
		t.Fatalf("target match changed verification to %s", result.State.Verification)
	}
	instance := engine.List()[0]
	match := MatchTarget(instance.Manifest, supportedTestEnvironment)
	if !match.Matched || match.Target.Support != SupportCandidate {
		t.Fatalf("matched target evidence level = %+v, want candidate", match)
	}
}

// Externally owned connections are configured without a lifecycle driver, so
// the target gate must not change where they can be connected.
func TestCatalogTargetDoesNotGateExternalConnectionConfiguration(t *testing.T) {
	registry, err := Builtins()
	if err != nil {
		t.Fatal(err)
	}
	instances, err := NewInstances(registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	environment := Environment{OS: "linux", Arch: "amd64"}
	engine, err := NewLifecycleEngine(instances, nil, environment, nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest, ok := registry.Get("adguard-home")
	if !ok {
		t.Fatal("adguard-home builtin missing")
	}
	if MatchTarget(manifest, environment).Matched {
		t.Fatal("fixture environment unexpectedly matches the adguard-home target")
	}
	endpoint, err := json.Marshal("http://127.0.0.1:3000")
	if err != nil {
		t.Fatal(err)
	}
	configuration := Configuration{
		ID: "adguard-home", Ownership: OwnershipExternal, Desired: DesiredEnabled,
		Values: map[string]json.RawMessage{"endpoint": endpoint},
	}
	if err := engine.ApplyConfiguration(configuration); err != nil {
		t.Fatalf("external connection configuration was gated by the catalog target: %v", err)
	}
	if err := engine.RemoveConfiguration("adguard-home"); err != nil {
		t.Fatal(err)
	}
}

func TestNewLifecycleEngineRequiresEnvironment(t *testing.T) {
	registry, err := Builtins()
	if err != nil {
		t.Fatal(err)
	}
	instances, err := NewInstances(registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, environment := range []Environment{{}, {OS: "darwin"}, {Arch: "arm64"}} {
		if _, err := NewLifecycleEngine(instances, nil, environment, nil); err == nil || !strings.Contains(err.Error(), "environment") {
			t.Fatalf("engine accepted incomplete environment %+v: %v", environment, err)
		}
	}
}

func TestHostEnvironmentReportsRunningPlatform(t *testing.T) {
	environment := HostEnvironment()
	if environment.OS != runtime.GOOS || environment.Arch != runtime.GOARCH {
		t.Fatalf("host environment = %+v", environment)
	}
	if runtime.GOOS == "darwin" {
		if _, err := parseVersion(environment.OSVersion); err != nil {
			t.Fatalf("macOS product version %q is not comparable: %v", environment.OSVersion, err)
		}
	}
}
