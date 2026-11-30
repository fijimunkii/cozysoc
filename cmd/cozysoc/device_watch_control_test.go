package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/devicewatch"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

type controlTestDriver struct {
	ready                bool
	active               bool
	failEnableAfterStart bool
	failDisable          bool
	closeCalls           int
}

func (d *controlTestDriver) Preflight(context.Context, capability.DriverRequest) (capability.PreflightReport, error) {
	status := capability.CheckPass
	if !d.ready {
		status = capability.CheckFail
	}
	return capability.PreflightReport{Checks: []capability.PreflightCheck{{ID: "ready", Status: status, Blocking: true}}}, nil
}

func (d *controlTestDriver) Execute(_ context.Context, action capability.LifecycleAction, _ capability.DriverRequest) (capability.StepResult, error) {
	switch action {
	case capability.ActionEnable:
		if d.active {
			return capability.StepResult{Changed: false}, nil
		}
		d.active = true
		if d.failEnableAfterStart {
			return capability.StepResult{}, errors.New("fixture enable failure")
		}
		return capability.StepResult{Changed: true}, nil
	case capability.ActionDisable:
		if d.failDisable {
			return capability.StepResult{}, errors.New("fixture disable failure")
		}
		if !d.active {
			return capability.StepResult{Changed: false}, nil
		}
		d.active = false
		return capability.StepResult{Changed: true}, nil
	default:
		return capability.StepResult{}, errors.New("unexpected lifecycle action")
	}
}

func (*controlTestDriver) Verify(context.Context, capability.DriverRequest) (capability.VerificationReport, error) {
	return capability.VerificationReport{Signals: []capability.VerificationSignal{
		{ID: "network-scope-enrolled", Status: capability.SignalFresh},
		{ID: "observation-freshness", Status: capability.SignalMissing},
	}}, nil
}

func (d *controlTestDriver) Active() bool { return d.active }

func (d *controlTestDriver) Close(context.Context) error {
	d.closeCalls++
	d.active = false
	return nil
}

func TestDeviceWatchControlPersistsLiveEnableDisableAndAudit(t *testing.T) {
	control, manager, driver, store := newDeviceWatchControlHarness(t, true)
	ctx := context.Background()

	enabled, err := control.Enable(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled.Changed || !enabled.Active || enabled.State.Desired != capability.DesiredEnabled || enabled.State.Verification != capability.VerificationUnverified {
		t.Fatalf("unexpected enable result: %+v", enabled)
	}
	configured, ok := manager.Capability(devicewatch.CapabilityID)
	if !ok || configured.Desired != capability.DesiredEnabled {
		t.Fatalf("enabled durable configuration = %+v ok=%v", configured, ok)
	}
	if count, err := store.CapabilityIntentAuditCount(ctx, devicewatch.CapabilityID); err != nil || count != 2 {
		t.Fatalf("enable audit count=%d err=%v", count, err)
	}

	again, err := control.Enable(ctx)
	if err != nil || again.Changed || !again.Active {
		t.Fatalf("idempotent enable result=%+v err=%v", again, err)
	}
	if count, _ := store.CapabilityIntentAuditCount(ctx, devicewatch.CapabilityID); count != 2 {
		t.Fatalf("idempotent enable added audit transitions: %d", count)
	}

	disabled, err := control.Disable(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !disabled.Changed || disabled.Active || disabled.State.Desired != capability.DesiredDisabled {
		t.Fatalf("unexpected disable result: %+v", disabled)
	}
	configured, ok = manager.Capability(devicewatch.CapabilityID)
	if !ok || configured.Desired != capability.DesiredDisabled {
		t.Fatalf("disabled durable configuration = %+v ok=%v", configured, ok)
	}
	if driver.active {
		t.Fatal("runtime remained active after disable")
	}
	if count, err := store.CapabilityIntentAuditCount(ctx, devicewatch.CapabilityID); err != nil || count != 4 {
		t.Fatalf("enable+disable audit count=%d err=%v", count, err)
	}
}

func TestDeviceWatchRetirementRequiresStoppedIntentAndFreshScope(t *testing.T) {
	control, _, driver, store := newDeviceWatchControlHarness(t, true)
	ctx := context.Background()
	scopes, err := store.ListActiveDeviceWatchScopes(ctx)
	if err != nil || len(scopes) != 1 {
		t.Fatalf("fixture scopes=%+v err=%v", scopes, err)
	}
	id := scopes[0].ID
	if _, err := control.Enable(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := control.RetireScope(ctx, id); !errors.Is(err, localapi.ErrMutationPrecondition) {
		t.Fatalf("retirement while enabled: %v", err)
	}
	if _, err := control.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	driver.active = true
	if _, err := control.RetireScope(ctx, id); !errors.Is(err, localapi.ErrMutationPrecondition) {
		t.Fatalf("retirement while runtime active: %v", err)
	}
	driver.active = false
	if _, err := control.RetireScope(ctx, "scope.other"); !errors.Is(err, localapi.ErrMutationConflict) {
		t.Fatalf("stale retirement: %v", err)
	}
	retired, err := control.RetireScope(ctx, id)
	if err != nil || !retired.Changed || retired.ScopeID != id {
		t.Fatalf("retirement=%+v err=%v", retired, err)
	}
	if _, err := control.Enable(ctx); !errors.Is(err, localapi.ErrMutationPrecondition) {
		t.Fatalf("old scope re-enabled: %v", err)
	}
	metadata, err := devicewatch.EncodeScopeMetadata(devicewatch.ScopeBinding{InterfaceName: "en1", InterfaceIndex: 8, Prefixes: []string{"10.0.0.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	replacement, _, err := store.EnrollDeviceWatchScope(ctx, metadata)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := control.Enable(ctx)
	if err != nil || enabled.ScopeID != replacement.ID || !enabled.Active {
		t.Fatalf("replacement enable=%+v err=%v", enabled, err)
	}
}

func TestDeviceWatchControlBlockedEnableDoesNotPersistIntent(t *testing.T) {
	control, manager, driver, store := newDeviceWatchControlHarness(t, false)
	_, err := control.Enable(context.Background())
	if !errors.Is(err, localapi.ErrMutationPrecondition) {
		t.Fatalf("blocked enable error = %v", err)
	}
	if _, ok := manager.Capability(devicewatch.CapabilityID); ok {
		t.Fatal("blocked enable persisted capability intent")
	}
	if driver.active {
		t.Fatal("blocked enable activated runtime")
	}
	if count, _ := store.CapabilityIntentAuditCount(context.Background(), devicewatch.CapabilityID); count != 0 {
		t.Fatalf("blocked preflight wrote %d intent audits", count)
	}
}

func TestDeviceWatchControlEnableRequiresCatalogTarget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		environment capability.Environment
		blocked     bool
	}{
		{name: "supported target", environment: capability.Environment{OS: "darwin", Arch: "arm64", OSVersion: "14.2"}},
		{name: "unsupported architecture", environment: capability.Environment{OS: "darwin", Arch: "amd64", OSVersion: "14.2"}, blocked: true},
		{name: "unsupported OS", environment: capability.Environment{OS: "linux", Arch: "arm64"}, blocked: true},
		{name: "OS version too old", environment: capability.Environment{OS: "darwin", Arch: "arm64", OSVersion: "12.7.6"}, blocked: true},
		{name: "OS version unknown", environment: capability.Environment{OS: "darwin", Arch: "arm64"}, blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, manager, driver, store := newDeviceWatchControlHarnessOn(t, true, tc.environment)
			result, err := control.Enable(context.Background())
			if !tc.blocked {
				if err != nil || !result.Active || !driver.active {
					t.Fatalf("supported enable result=%+v err=%v", result, err)
				}
				return
			}
			if !errors.Is(err, localapi.ErrMutationPrecondition) {
				t.Fatalf("unsupported target enable error = %v", err)
			}
			if _, ok := manager.Capability(devicewatch.CapabilityID); ok {
				t.Fatal("unsupported target enable persisted capability intent")
			}
			if driver.active {
				t.Fatal("unsupported target enable activated runtime")
			}
			if count, _ := store.CapabilityIntentAuditCount(context.Background(), devicewatch.CapabilityID); count != 0 {
				t.Fatalf("unsupported target enable wrote %d intent audits", count)
			}
		})
	}
}

// A configuration enabled elsewhere must not start on an untargeted host, and
// the user must still be able to withdraw that intent there.
func TestDeviceWatchControlUntargetedHostRefusesStoredEnableButAllowsDisable(t *testing.T) {
	control, manager, driver, store := newDeviceWatchControlHarnessOn(t, true, capability.Environment{OS: "darwin", Arch: "amd64", OSVersion: "14.2"})
	ctx := context.Background()
	scopes, err := store.ListActiveDeviceWatchScopes(ctx)
	if err != nil || len(scopes) != 1 {
		t.Fatalf("fixture scopes=%+v err=%v", scopes, err)
	}
	stored := capability.Configuration{
		ID: devicewatch.CapabilityID, Ownership: capability.OwnershipBuiltin, Desired: capability.DesiredEnabled,
		Values: map[string]json.RawMessage{"network_scope_id": rawScopeValue(t, scopes[0].ID)},
	}
	if _, _, err := manager.ReplaceCapability(devicewatch.CapabilityID, &stored); err != nil {
		t.Fatal(err)
	}
	if err := control.lifecycle.ApplyConfiguration(stored); err != nil {
		t.Fatal(err)
	}

	if _, err := control.Enable(ctx); !errors.Is(err, localapi.ErrMutationPrecondition) {
		t.Fatalf("stored enable on untargeted host error = %v", err)
	}
	if driver.active {
		t.Fatal("stored enable started the runtime on an untargeted host")
	}
	disabled, err := control.Disable(ctx)
	if err != nil || disabled.Active || disabled.State.Desired != capability.DesiredDisabled {
		t.Fatalf("disable on untargeted host result=%+v err=%v", disabled, err)
	}
}

func TestDeviceWatchControlRollsBackFailedEnableAndStopsSideEffect(t *testing.T) {
	control, manager, driver, store := newDeviceWatchControlHarness(t, true)
	driver.failEnableAfterStart = true
	if _, err := control.Enable(context.Background()); err == nil {
		t.Fatal("failed enable unexpectedly succeeded")
	}
	if _, ok := manager.Capability(devicewatch.CapabilityID); ok {
		t.Fatal("failed enable left durable enabled configuration")
	}
	if driver.active {
		t.Fatal("failed enable left runtime active")
	}
	if driver.closeCalls == 0 {
		t.Fatal("failed enable did not invoke emergency runtime stop")
	}
	if count, _ := store.CapabilityIntentAuditCount(context.Background(), devicewatch.CapabilityID); count != 2 {
		t.Fatalf("failed enable audit count = %d, want requested+failed", count)
	}
}

func TestDeviceWatchControlFailedDisableStaysDurablyDisabled(t *testing.T) {
	control, manager, driver, store := newDeviceWatchControlHarness(t, true)
	if _, err := control.Enable(context.Background()); err != nil {
		t.Fatal(err)
	}
	driver.failDisable = true
	if _, err := control.Disable(context.Background()); err == nil {
		t.Fatal("failed disable unexpectedly succeeded")
	}
	configured, ok := manager.Capability(devicewatch.CapabilityID)
	if !ok || configured.Desired != capability.DesiredDisabled {
		t.Fatalf("failed disable did not preserve disabled durable intent: %+v ok=%v", configured, ok)
	}
	if driver.active {
		t.Fatal("emergency stop did not contain failed disable")
	}
	if count, _ := store.CapabilityIntentAuditCount(context.Background(), devicewatch.CapabilityID); count != 4 {
		t.Fatalf("failed disable audit count = %d, want enable requested/applied + disable requested/failed", count)
	}
}

// controlTestEnvironment satisfies the device-watch catalog target so control
// tests behave the same on every CI host.
var controlTestEnvironment = capability.Environment{OS: "darwin", Arch: "arm64", OSVersion: "13.0"}

func newDeviceWatchControlHarness(t *testing.T, ready bool) (*deviceWatchControl, *config.Manager, *controlTestDriver, *storage.Store) {
	t.Helper()
	return newDeviceWatchControlHarnessOn(t, ready, controlTestEnvironment)
}

func newDeviceWatchControlHarnessOn(t *testing.T, ready bool, environment capability.Environment) (*deviceWatchControl, *config.Manager, *controlTestDriver, *storage.Store) {
	t.Helper()
	dir := t.TempDir()
	registry, err := capability.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	initial, err := config.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := config.NewManager(dir, registry, initial)
	if err != nil {
		t.Fatal(err)
	}
	instances, err := capability.NewInstances(registry, initial.Capabilities)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(dir, storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	metadata, err := devicewatch.EncodeScopeMetadata(devicewatch.ScopeBinding{
		InterfaceName: "en0", InterfaceIndex: 7, Prefixes: []string{"192.168.1.0/24"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, changed, err := store.EnrollDeviceWatchScope(context.Background(), metadata); err != nil || !changed {
		t.Fatalf("fixture scope enrollment changed=%v err=%v", changed, err)
	}
	driver := &controlTestDriver{ready: ready}
	lifecycle, err := capability.NewLifecycleEngine(instances, map[string]capability.LifecycleDriver{
		devicewatch.CapabilityID: driver,
	}, environment, nil)
	if err != nil {
		t.Fatal(err)
	}
	control, err := newDeviceWatchControl(manager, lifecycle, driver, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	return control, manager, driver, store
}

func rawScopeValue(t *testing.T, scopeID string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(scopeID)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
