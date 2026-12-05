package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

func optInStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(t.TempDir(), storage.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestCheckOptInsPersistFromFlagsAndFlagsOverrideForTheRun(t *testing.T) {
	ctx := context.Background()
	store := optInStore(t)

	// A run without flags and nothing stored makes nothing available.
	control, err := resolveCheckOptIns(ctx, store, map[string]bool{}, true, discardLogger())
	if err != nil || control.active[storage.CheckGateway] || control.active[storage.CheckResolver] || control.active[storage.CheckHTTPS] {
		t.Fatalf("no flags: %+v %v", control, err)
	}

	// The first run with flags stores them.
	all := map[string]bool{storage.CheckGateway: true, storage.CheckResolver: true, storage.CheckHTTPS: true}
	if control, err = resolveCheckOptIns(ctx, store, all, true, discardLogger()); err != nil || !control.active[storage.CheckResolver] {
		t.Fatalf("flags: %+v %v", control, err)
	}
	// A later run from a fixed definition without flags keeps them.
	if control, err = resolveCheckOptIns(ctx, store, nil, true, discardLogger()); err != nil ||
		!control.active[storage.CheckGateway] || !control.active[storage.CheckResolver] || !control.active[storage.CheckHTTPS] {
		t.Fatalf("stored: %+v %v", control, err)
	}

	// The user turns the gateway check off: a run without flags respects it ...
	h := &controllerAPIHandler{checkOptIns: control}
	result, err := h.ControllerCheckOptInSet(ctx, api.ControllerCheckOptInSetParams{Check: storage.CheckGateway, Enabled: false})
	if err != nil || !result.Changed || !result.RestartRequired || result.Settings.Checks[0].Stored || result.Settings.Checks[0].Source != api.CheckOptInSourceUser ||
		!result.Settings.Checks[0].ActiveThisRun {
		t.Fatalf("set off: %+v %v", result, err)
	}
	if control, err = resolveCheckOptIns(ctx, store, nil, true, discardLogger()); err != nil || control.active[storage.CheckGateway] || !control.active[storage.CheckHTTPS] {
		t.Fatalf("after off: %+v %v", control, err)
	}
	// ... while a developer definition that passes the flag still enables it
	// for its runs, without replacing the stored choice.
	var logs strings.Builder
	if control, err = resolveCheckOptIns(ctx, store, all, true, slog.New(slog.NewJSONHandler(&logs, nil))); err != nil || !control.active[storage.CheckGateway] {
		t.Fatalf("flag override: %+v %v", control, err)
	}
	// The record shows the check ran despite the stored choice.
	if !strings.Contains(logs.String(), `"overrode_stored_off":1`) {
		t.Fatalf("override not logged:\n%s", logs.String())
	}
	h.checkOptIns = control
	view, err := h.ControllerCheckOptIns(ctx)
	if err != nil || view.Checks[0].Stored || !view.Checks[0].FlagThisRun || !view.Checks[0].ActiveThisRun {
		t.Fatalf("view: %+v %v", view, err)
	}
	// Turning it off again while the flag keeps it on needs no restart.
	result, err = h.ControllerCheckOptInSet(ctx, api.ControllerCheckOptInSetParams{Check: storage.CheckGateway, Enabled: false})
	if err != nil || result.Changed || result.RestartRequired {
		t.Fatalf("repeat: %+v %v", result, err)
	}
}

func TestCheckOptInsUnsupportedPlatformStoresAndEnablesNothing(t *testing.T) {
	ctx := context.Background()
	store := optInStore(t)
	if _, _, err := store.SetCheckOptIn(ctx, storage.CheckHTTPS, true); err != nil {
		t.Fatal(err)
	}
	control, err := resolveCheckOptIns(ctx, store, map[string]bool{storage.CheckGateway: true}, false, discardLogger())
	if err != nil || control.active[storage.CheckHTTPS] || control.active[storage.CheckGateway] {
		t.Fatalf("unsupported: %+v %v", control, err)
	}
	if rows, _ := store.CheckOptIns(ctx); rows[0].Chosen {
		t.Fatal("a flag was stored where the checks are unsupported")
	}
	old := nativeChecksSupported
	nativeChecksSupported = func() bool { return false }
	t.Cleanup(func() { nativeChecksSupported = old })
	h := &controllerAPIHandler{checkOptIns: control}
	var public localapi.PublicError
	if _, err := h.ControllerCheckOptInSet(ctx, api.ControllerCheckOptInSetParams{Check: storage.CheckGateway, Enabled: true}); !errors.As(err, &public) ||
		public.Code != localapi.ControllerSettingsUnsupported {
		t.Fatalf("enabling where unsupported: %v", err)
	}
	if _, err := h.ControllerCheckOptInSet(ctx, api.ControllerCheckOptInSetParams{Check: storage.CheckHTTPS, Enabled: false}); err != nil {
		t.Fatalf("turning off where unsupported: %v", err)
	}
}

func TestCheckOptInMethodsNeedResolvedOptIns(t *testing.T) {
	h := &controllerAPIHandler{}
	if _, err := h.ControllerCheckOptIns(context.Background()); !errors.Is(err, errCheckOptInsUnavailable) {
		t.Fatal(err)
	}
	if _, _, err := h.RequestControllerRestart(context.Background()); err == nil {
		t.Fatal("restart without a restarter")
	}
}

func TestControllerRestartStopsOnceWithItsReason(t *testing.T) {
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	var logs strings.Builder
	h := &controllerAPIHandler{restarter: newControllerRestarter(stop, slog.New(slog.NewJSONHandler(&logs, nil)))}
	result, begin, err := h.RequestControllerRestart(ctx)
	if err != nil || result.Outcome != api.ControllerRestartStopping || begin == nil {
		t.Fatalf("first: %+v %v", result, err)
	}
	if ctx.Err() != nil {
		t.Fatal("the controller stopped before the response was written")
	}
	// A second request while the first has not yet stopped is idempotent.
	result, again, err := h.RequestControllerRestart(ctx)
	if err != nil || result.Outcome != api.ControllerRestartAlreadyStopping || again != nil {
		t.Fatalf("second: %+v %v", result, err)
	}
	begin()
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), errRestartRequested) || stopReason(context.Cause(ctx)) != "requested" {
		t.Fatalf("cause %v", context.Cause(ctx))
	}
	// A replaced executable after a request does not stop it twice.
	if first, _ := h.restarter.begin(errExecutableChanged); first {
		t.Fatal("stopped twice")
	}
	if !strings.Contains(logs.String(), `"requests":2`) || !strings.Contains(logs.String(), `"reason":"requested"`) || strings.Contains(logs.String(), "/") {
		t.Fatalf("logs:\n%s", logs.String())
	}
	if stopReason(context.Canceled) != "signal" || stopReason(errExecutableChanged) != "executable-replaced" {
		t.Fatal("stop reasons")
	}
}

func TestCheckOptInsViewValidation(t *testing.T) {
	good := api.CheckOptInsView{SchemaVersion: 1, Checks: []api.CheckOptIn{
		{Check: "gateway", Stored: true, Chosen: true, Source: "serve-flag"},
		{Check: "resolver"},
		{Check: "https", Chosen: true, Source: "local-user"},
	}}
	if !validCheckOptInsView(good) {
		t.Fatal("valid view refused")
	}
	var out strings.Builder
	if err := writeCheckOptIns(&out, good); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Gateway check: saved on, saved from a --experimental-gateway-checks flag", "Resolver check: saved off (never chosen)",
		"HTTPS check: saved off, chosen with", "approve each run"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
	for _, mutate := range []func(*api.CheckOptInsView){
		func(v *api.CheckOptInsView) { v.SchemaVersion = 2 },
		func(v *api.CheckOptInsView) { v.Checks = v.Checks[:2] },
		func(v *api.CheckOptInsView) { v.Checks[0].Check = "https" },
		func(v *api.CheckOptInsView) { v.Checks[0].Stored = false },
		func(v *api.CheckOptInsView) { v.Checks[1].Stored = true },
		func(v *api.CheckOptInsView) { v.Checks[2].Source = "web" },
	} {
		view := good
		view.Checks = append([]api.CheckOptIn{}, good.Checks...)
		mutate(&view)
		if validCheckOptInsView(view) {
			t.Fatalf("accepted %+v", view)
		}
	}
}
