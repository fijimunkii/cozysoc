package main

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// checkOptInStore is the storage the check opt-ins use.
type checkOptInStore interface {
	CheckOptIns(context.Context) ([]storage.CheckOptIn, error)
	RecordCheckOptInFlags(context.Context, []string) ([]string, []string, error)
	SetCheckOptIn(context.Context, string, bool) (storage.CheckOptIn, storage.CheckOptIn, error)
}

// checkOptInControl holds this run's check opt-ins. A check is available in a
// run when its stored opt-in is on or the run was started with its serve flag
// (ADR 0012). Availability is fixed when the controller starts; a stored change
// applies at the next start.
type checkOptInControl struct {
	store  checkOptInStore
	flags  map[string]bool
	active map[string]bool
	mu     sync.Mutex // serializes changes
}

// nativeChecksSupported reports whether the active checks have a validated
// native path here. A variable so tests can exercise either platform.
var nativeChecksSupported = func() bool { return runtime.GOOS == "darwin" }

var errCheckOptInsUnavailable = localapi.PublicError{Code: localapi.ControllerSettingsUnavailable, Message: "controller settings are unavailable; nothing was changed"}

// resolveCheckOptIns works out which checks this run makes available. The
// first run with a check's serve flag stores that check as on, so a later run
// from a fixed launchd definition without flags keeps it; a flag never
// replaces a choice the local user stored. supported is false where the checks
// have no validated native path; nothing is then stored and nothing is
// available.
func resolveCheckOptIns(ctx context.Context, store checkOptInStore, flags map[string]bool, supported bool, logger *slog.Logger) (*checkOptInControl, error) {
	control := &checkOptInControl{store: store, flags: map[string]bool{}, active: map[string]bool{}}
	var flagged []string
	for _, check := range storage.CheckNames {
		if flags[check] {
			control.flags[check] = true
			flagged = append(flagged, check)
		}
	}
	recorded, overridden := 0, 0
	if supported && len(flagged) > 0 {
		saved, overrides, err := store.RecordCheckOptInFlags(ctx, flagged)
		if err != nil {
			return nil, err
		}
		recorded, overridden = len(saved), len(overrides)
	}
	stored, err := store.CheckOptIns(ctx)
	if err != nil {
		return nil, err
	}
	activeCount, ignored := 0, 0
	for _, row := range stored {
		on := row.Enabled || control.flags[row.Check]
		if on && !supported {
			ignored++
			on = false
		}
		control.active[row.Check] = on
		if on {
			activeCount++
		}
	}
	if logger != nil {
		logger.Info("check_opt_ins_loaded", "available", activeCount, "from_flags", len(flagged), "stored_from_flags", recorded,
			"overrode_stored_off", overridden, "ignored_unsupported", ignored)
	}
	return control, nil
}

func (c *checkOptInControl) view(stored []storage.CheckOptIn) api.CheckOptInsView {
	view := api.CheckOptInsView{SchemaVersion: 1, Checks: make([]api.CheckOptIn, 0, len(stored))}
	for _, row := range stored {
		item := api.CheckOptIn{Check: row.Check, Stored: row.Enabled, Chosen: row.Chosen, FlagThisRun: c.flags[row.Check], ActiveThisRun: c.active[row.Check]}
		if row.Chosen {
			item.Source = row.Source
			changed := row.ChangedAt.UTC()
			item.ChangedAt = &changed
		}
		view.Checks = append(view.Checks, item)
	}
	return view
}

func (h *controllerAPIHandler) ControllerCheckOptIns(ctx context.Context) (api.CheckOptInsView, error) {
	if h == nil || h.checkOptIns == nil {
		return api.CheckOptInsView{}, errCheckOptInsUnavailable
	}
	stored, err := h.checkOptIns.store.CheckOptIns(ctx)
	if err != nil {
		return api.CheckOptInsView{}, err
	}
	return h.checkOptIns.view(stored), nil
}

func (h *controllerAPIHandler) ControllerCheckOptInSet(ctx context.Context, params api.ControllerCheckOptInSetParams) (api.CheckOptInSetResult, error) {
	if h == nil || h.checkOptIns == nil {
		return api.CheckOptInSetResult{}, errCheckOptInsUnavailable
	}
	if params.Enabled && !nativeChecksSupported() {
		return api.CheckOptInSetResult{}, localapi.PublicError{Code: localapi.ControllerSettingsUnsupported, Message: "active checks need the validated macOS native path; nothing was changed"}
	}
	c := h.checkOptIns
	c.mu.Lock()
	defer c.mu.Unlock()
	previous, _, err := c.store.SetCheckOptIn(ctx, params.Check, params.Enabled)
	if err != nil {
		return api.CheckOptInSetResult{}, err
	}
	stored, err := c.store.CheckOptIns(ctx)
	if err != nil {
		return api.CheckOptInSetResult{}, err
	}
	nextStart := params.Enabled || c.flags[params.Check]
	return api.CheckOptInSetResult{
		SchemaVersion:   1,
		Changed:         previous.Enabled != params.Enabled,
		RestartRequired: nextStart != c.active[params.Check],
		Settings:        c.view(stored),
	}, nil
}

// Why a controller stops on its own.
var (
	errRestartRequested  = errors.New("restart requested")
	errExecutableChanged = errors.New("executable replaced")
)

// controllerRestarter stops the controller cleanly, once, so that launchd's
// KeepAlive starts it again: after a controller.restart request, or when the
// executable on disk was replaced. A stop it starts is the same clean shutdown
// as SIGTERM, and the process exits 0.
type controllerRestarter struct {
	stop   context.CancelCauseFunc
	logger *slog.Logger

	mu       sync.Mutex
	stopping bool
	requests int
}

func newControllerRestarter(stop context.CancelCauseFunc, logger *slog.Logger) *controllerRestarter {
	return &controllerRestarter{stop: stop, logger: logger}
}

// begin reports whether this call is the first; only the first stops the
// controller. Log lines carry counts and a fixed reason, never identifiers.
func (r *controllerRestarter) begin(cause error) (first bool, start func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests++
	if r.stopping {
		r.logger.Info("controller_restart_repeated", "requests", r.requests)
		return false, nil
	}
	r.stopping = true
	return true, func() {
		r.logger.Info("controller_restart_starting", "reason", restartReason(cause))
		r.stop(cause)
	}
}

func restartReason(cause error) string {
	switch {
	case errors.Is(cause, errRestartRequested):
		return "requested"
	case errors.Is(cause, errExecutableChanged):
		return "executable-replaced"
	default:
		return "other"
	}
}

func (h *controllerAPIHandler) RequestControllerRestart(context.Context) (api.ControllerRestartResult, func(), error) {
	if h == nil || h.restarter == nil {
		return api.ControllerRestartResult{}, nil, errors.New("controller restart is not available")
	}
	first, start := h.restarter.begin(errRestartRequested)
	if !first {
		return api.ControllerRestartResult{SchemaVersion: 1, Outcome: api.ControllerRestartAlreadyStopping}, nil, nil
	}
	// Give the response a moment to leave before the shutdown closes the
	// connection; the server writes it before calling this.
	return api.ControllerRestartResult{SchemaVersion: 1, Outcome: api.ControllerRestartStopping}, func() {
		time.AfterFunc(restartResponseGrace, start)
	}, nil
}

// restartResponseGrace lets the encoded restart response flush before the
// listener and connections close.
const restartResponseGrace = 100 * time.Millisecond
