package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// The device-names setting in the browser (ADR 0013 §1). Reading it sends
// nothing. Setting it stores the local user's choice: off pauses lookups at
// once, on resumes them under an approval that includes them. Adding router
// names to an approval that does not include them still needs a review.

type webRouterNamesSetting struct {
	Enabled    bool `json:"enabled"`
	ApprovalOn bool `json:"approval_on"`
	Included   bool `json:"included"`
}

var errWebRouterNamesSetting = errors.New("invalid device-names setting")

func configureWebRouterNamesSetting(h *webHandler, stateDir string) {
	client := localapi.NewClient(stateDir)
	call := func(ctx context.Context, method string, params any) (api.RouterNamesSetting, error) {
		raw, err := client.CallWithParams(ctx, method, params)
		if err != nil {
			return api.RouterNamesSetting{}, err
		}
		return decodeRouterNamesSetting(raw)
	}
	h.loadRouterNamesSetting = func(ctx context.Context) (api.RouterNamesSetting, error) {
		return call(ctx, api.MethodRouterNamesSetting, struct{}{})
	}
	h.setRouterNamesSetting = func(ctx context.Context, enabled bool) (api.RouterNamesSetting, error) {
		return call(ctx, api.MethodRouterNamesSet, api.RouterNamesSetParams{Enabled: enabled})
	}
}

func (h *webHandler) handleRouterNamesSetting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	unavailable := func() {
		writeWebError(w, http.StatusServiceUnavailable, "controller_unavailable", "the device-names setting is unavailable")
	}
	if r.Method == http.MethodPost {
		if !h.authorizeMutation(w, r) {
			return
		}
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		if !decodeWebCheckBody(w, r, &input, "device-names setting") {
			return
		}
		if input.Enabled == nil {
			writeWebError(w, http.StatusBadRequest, "invalid_request", "the device-names setting needs enabled")
			return
		}
		if h.setRouterNamesSetting == nil {
			unavailable()
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
		defer cancel()
		setting, err := h.setRouterNamesSetting(ctx, *input.Enabled)
		if err != nil || ctx.Err() != nil || setting.Enabled != *input.Enabled {
			// The choice may or may not have been saved.
			writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the device-names setting to see whether it changed")
			return
		}
		writeWebJSON(w, http.StatusOK, webRouterNamesSetting(setting.View()))
		return
	}
	if !h.authenticated(r) {
		writeWebError(w, http.StatusUnauthorized, "web_session_required", "open the authenticated local Cozy SOC web URL")
		return
	}
	if !validateParameterlessWebRead(w, r, "device-names setting") {
		return
	}
	if r.URL.ForceQuery || r.ContentLength < 0 {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "the device-names setting takes no query or body")
		return
	}
	if h.loadRouterNamesSetting == nil {
		unavailable()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	setting, err := h.loadRouterNamesSetting(ctx)
	if err != nil || ctx.Err() != nil {
		unavailable()
		return
	}
	writeWebJSON(w, http.StatusOK, webRouterNamesSetting(setting.View()))
}

// decodeRouterNamesSetting treats the controller's answer as untrusted:
// exactly the four known keys, each once, schema_version 1 and three booleans.
func decodeRouterNamesSetting(raw []byte) (api.RouterNamesSetting, error) {
	invalid := func() (api.RouterNamesSetting, error) { return api.RouterNamesSetting{}, errWebRouterNamesSetting }
	if len(raw) > 1024 {
		return invalid()
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return invalid()
	}
	var out api.RouterNamesSetting
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || seen[key] {
			return invalid()
		}
		seen[key] = true
		v, err := d.Token()
		if err != nil {
			return invalid()
		}
		switch key {
		case "schema_version":
			if n, ok := v.(json.Number); !ok || n.String() != "1" {
				return invalid()
			}
			out.SchemaVersion = 1
		case "enabled", "approval_on", "included":
			b, ok := v.(bool)
			if !ok {
				return invalid()
			}
			switch key {
			case "enabled":
				out.Enabled = b
			case "approval_on":
				out.ApprovalOn = b
			default:
				out.Included = b
			}
		default:
			return invalid()
		}
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || len(seen) != 4 || (out.Included && !out.ApprovalOn) {
		return invalid()
	}
	if _, err := d.Token(); err == nil {
		return invalid()
	}
	return out, nil
}
