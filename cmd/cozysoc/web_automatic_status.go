package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/networkquality"
)

// webAutomaticStatus is the browser's read-only view of automatic checks
// (ADR 0008 §6). It carries no authorization, scope or selection identifier
// and no way to turn checks on or off.
type webAutomaticStatus struct {
	State            string            `json:"state"`
	Reason           string            `json:"reason,omitempty"`
	Gateway          string            `json:"gateway,omitempty"`
	ResolverIncluded bool              `json:"resolver_included"`
	LastCycleAt      *time.Time        `json:"last_cycle_at,omitempty"`
	LastCycle        *webAutomaticLast `json:"last_cycle,omitempty"`
}

type webAutomaticLast struct {
	Gateway  string `json:"gateway"`
	Resolver string `json:"resolver"`
}

var errWebAutomaticStatus = errors.New("invalid automatic-check status projection")

func configureWebAutomaticStatus(h *webHandler, stateDir string) {
	h.loadAutomaticStatus = func(ctx context.Context) (api.AutomaticStatus, error) {
		raw, err := localapi.NewClient(stateDir).CallWithParams(ctx, api.MethodAutomaticStatus, struct{}{})
		if err != nil {
			return api.AutomaticStatus{}, err
		}
		var status api.AutomaticStatus
		if len(raw) > 16*1024 || json.Unmarshal(raw, &status) != nil {
			return api.AutomaticStatus{}, errWebAutomaticStatus
		}
		return status, nil
	}
}

// projectWebAutomaticStatus treats the controller's answer as untrusted and
// accepts only the states, reasons and layer results the controller produces.
func projectWebAutomaticStatus(native api.AutomaticStatus) (webAutomaticStatus, error) {
	if native.SchemaVersion != 1 {
		return webAutomaticStatus{}, errWebAutomaticStatus
	}
	out := webAutomaticStatus{State: native.State}
	switch native.State {
	case "off":
		switch native.Reason {
		case "":
		case "unavailable":
			out.Reason = "unavailable"
		default:
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		if native.AuthorizationID != "" || native.ScopeID != "" || native.Gateway != "" || native.ResolverSelectionID != "" ||
			native.LastCycleAt != nil || native.LastCycle != nil {
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		return out, nil
	case "on":
		if native.Reason != "" {
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
	case "paused":
		switch native.Reason {
		case "not-attached", "clock-unavailable", "storage-unavailable":
			out.Reason = native.Reason
		default:
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		// Storage that cannot be read reports no authorization at all.
		if native.Reason == "storage-unavailable" && native.Gateway == "" {
			if native.AuthorizationID != "" || native.ScopeID != "" || native.ResolverSelectionID != "" || native.LastCycleAt != nil || native.LastCycle != nil {
				return webAutomaticStatus{}, errWebAutomaticStatus
			}
			return out, nil
		}
	case "stopped":
		// The controller's reason is prose; the browser gets a fixed code.
		// Stopped means turning off has not finished, whether or not the stop
		// marker was saved.
		if native.Reason == "" {
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		out.Reason = "stop-incomplete"
	default:
		return webAutomaticStatus{}, errWebAutomaticStatus
	}
	if native.AuthorizationID == "" || native.ScopeID == "" || networkquality.ValidateGatewayPreviewTarget(native.Gateway) != nil ||
		(native.ResolverSelectionID != "" && !localapi.ValidResolverSelectionID(native.ResolverSelectionID)) {
		return webAutomaticStatus{}, errWebAutomaticStatus
	}
	out.Gateway, out.ResolverIncluded = native.Gateway, native.ResolverSelectionID != ""
	if (native.LastCycleAt == nil) != (native.LastCycle == nil) {
		return webAutomaticStatus{}, errWebAutomaticStatus
	}
	if native.LastCycleAt != nil {
		if !webHistoryTime(*native.LastCycleAt) || len(native.LastCycle) != 2 {
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		gateway, resolver := native.LastCycle["gateway"], native.LastCycle["resolver"]
		switch gateway {
		case layerRan, layerSkipped, layerDisabled:
		default:
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		switch resolver {
		case layerRan, layerSkipped, layerDisabled:
			if !out.ResolverIncluded {
				return webAutomaticStatus{}, errWebAutomaticStatus
			}
		case layerNotIncl:
			if out.ResolverIncluded {
				return webAutomaticStatus{}, errWebAutomaticStatus
			}
		default:
			return webAutomaticStatus{}, errWebAutomaticStatus
		}
		at := native.LastCycleAt.UTC()
		out.LastCycleAt, out.LastCycle = &at, &webAutomaticLast{Gateway: gateway, Resolver: resolver}
	}
	return out, nil
}

func (h *webHandler) handleAutomaticStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if !validateParameterlessWebRead(w, r, "automatic-check status") {
		return
	}
	if r.URL.ForceQuery || r.ContentLength < 0 {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "automatic-check status takes no query or body")
		return
	}
	unavailable := func() {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "automatic-check status is unavailable")
	}
	if h.loadAutomaticStatus == nil {
		unavailable()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	native, err := h.loadAutomaticStatus(ctx)
	if err != nil || ctx.Err() != nil {
		unavailable()
		return
	}
	out, err := projectWebAutomaticStatus(native)
	if err != nil {
		unavailable()
		return
	}
	writeWebJSON(w, http.StatusOK, out)
}
