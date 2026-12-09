package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/checkbinding"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/networkquality"
	"github.com/fijimunkii/cozysoc/internal/controller/resolverwire"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// The browser reviews, approves and turns off automatic checks (ADR 0008 §2)
// through the same native methods as `cozysoc automatic-checks`. The
// controller's review token stays in this process; the browser holds only a
// random review ID that one decision consumes. A browser review covers the
// gateway check and, if asked, router names (ADR 0013). A DNS check is added
// with the command; while checks are on, a browser review replaces them and
// keeps the DNS check they include.

type automaticReviewLoader func(context.Context, api.AutomaticReviewParams) (api.AutomaticReview, error)
type automaticDecider func(context.Context, string) (api.AutomaticStatus, error)

type webAutomaticReviewState struct {
	id, token string
	expiresAt time.Time
}

// webAutomaticReview carries no token, scope ID or controller prose. The
// browser renders the disclosure from these fields.
type webAutomaticReview struct {
	ReviewID        string    `json:"review_id"`
	ExpiresAt       time.Time `json:"expires_at"`
	Gateway         string    `json:"gateway"`
	InterfaceName   string    `json:"interface_name"`
	Prefixes        []string  `json:"prefixes"`
	IntervalMinutes int       `json:"interval_minutes"`
	// Resolver is the DNS check a replacing review keeps.
	Resolver    *webAutomaticResolver `json:"resolver,omitempty"`
	RouterNames bool                  `json:"router_names"`
	Replaces    bool                  `json:"replaces"`
}

type webAutomaticResolver struct {
	Endpoint                string `json:"endpoint"`
	Name                    string `json:"name"`
	QueryType               string `json:"query_type"`
	OutsideEnrolledPrefixes bool   `json:"outside_enrolled_prefixes"`
	MayForwardUpstream      bool   `json:"may_forward_upstream"`
}

type webAutomaticDecision struct {
	Outcome string              `json:"outcome"` // "declined" or "approved"
	Status  *webAutomaticStatus `json:"status,omitempty"`
}

var automaticTokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func configureWebAutomaticControl(h *webHandler, stateDir string) {
	client := localapi.NewClient(stateDir)
	h.loadAutomaticReview = func(ctx context.Context, params api.AutomaticReviewParams) (api.AutomaticReview, error) {
		raw, err := client.CallWithParams(ctx, api.MethodAutomaticReview, params)
		if err != nil {
			return api.AutomaticReview{}, err
		}
		var review api.AutomaticReview
		if len(raw) > 16*1024 || json.Unmarshal(raw, &review) != nil {
			return api.AutomaticReview{}, errors.New("invalid automatic-check review")
		}
		return review, nil
	}
	status := func(method string, params any) func(context.Context) (api.AutomaticStatus, error) {
		return func(ctx context.Context) (api.AutomaticStatus, error) {
			raw, err := client.CallWithParams(ctx, method, params)
			if err != nil {
				return api.AutomaticStatus{}, err
			}
			var s api.AutomaticStatus
			if len(raw) > 16*1024 || json.Unmarshal(raw, &s) != nil {
				return api.AutomaticStatus{}, errWebAutomaticStatus
			}
			return s, nil
		}
	}
	h.confirmAutomatic = func(ctx context.Context, token string) (api.AutomaticStatus, error) {
		return status(api.MethodAutomaticConfirm, api.AutomaticConfirmParams{Token: token})(ctx)
	}
	h.revokeAutomatic = status(api.MethodAutomaticRevoke, struct{}{})
}

// projectWebAutomaticReview accepts only a review the controller could have
// issued for what was asked: a private gateway inside the enrolled prefixes,
// the fixed interval, an expiry no later than the review lifetime, router
// names exactly as asked, and a DNS check only in a replacing review, which
// keeps the one of the authorization it replaces. A DNS check's disclosure
// must match its endpoint: outside the enrolled prefixes exactly when its
// endpoint is, and always forwardable upstream.
func projectWebAutomaticReview(r api.AutomaticReview, asked api.AutomaticReviewParams, now time.Time) (webAutomaticReview, error) {
	invalid := errors.New("invalid automatic-check review")
	if r.RouterNames != asked.RouterNames || r.Replaces != asked.Replace || asked.ResolverSelectionID != "" || (r.Resolver != nil && !r.Replaces) ||
		(r.Resolver != nil && !localapi.ValidResolverSelectionID(r.Resolver.SelectionID)) {
		return webAutomaticReview{}, invalid
	}
	var resolver *webAutomaticResolver
	if r.Resolver != nil {
		endpoint, err := netip.ParseAddrPort(r.Resolver.Endpoint)
		if err != nil || !endpoint.Addr().Is4() || endpoint.String() != r.Resolver.Endpoint || !checkbinding.EligibleHost(endpoint.Addr()) {
			return webAutomaticReview{}, invalid
		}
		if _, err := resolverwire.NewQuery(endpoint, r.Resolver.Name, networkquality.DNSQueryType(r.Resolver.QueryType), 0); err != nil || !r.Resolver.MayForwardUpstream {
			return webAutomaticReview{}, invalid
		}
		inside := false
		for _, raw := range r.Prefixes {
			if prefix, err := netip.ParsePrefix(raw); err == nil && prefix.Contains(endpoint.Addr()) {
				inside = true
			}
		}
		if r.Resolver.OutsideEnrolledPrefixes == inside {
			return webAutomaticReview{}, invalid
		}
		resolver = &webAutomaticResolver{Endpoint: r.Resolver.Endpoint, Name: r.Resolver.Name, QueryType: r.Resolver.QueryType,
			OutsideEnrolledPrefixes: r.Resolver.OutsideEnrolledPrefixes, MayForwardUpstream: r.Resolver.MayForwardUpstream}
	}
	if r.SchemaVersion != 1 || !automaticTokenPattern.MatchString(r.Token) || r.ScopeID == "" ||
		r.IntervalSeconds != int(storage.AutomaticCheckInterval/time.Second) || !qualityWebInterfacePattern.MatchString(r.InterfaceName) ||
		!r.ExpiresAt.After(now) || r.ExpiresAt.After(now.Add(automaticReviewLifetime+time.Second)) ||
		networkquality.ValidateGatewayPreviewTarget(r.Gateway) != nil || len(r.Prefixes) == 0 || len(r.Prefixes) > 32 {
		return webAutomaticReview{}, invalid
	}
	gateway := netip.MustParseAddr(r.Gateway)
	inside := false
	for _, raw := range r.Prefixes {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.String() != raw || prefix != prefix.Masked() {
			return webAutomaticReview{}, invalid
		}
		inside = inside || prefix.Contains(gateway)
	}
	if !inside {
		return webAutomaticReview{}, invalid
	}
	return webAutomaticReview{ExpiresAt: r.ExpiresAt.UTC(), Gateway: r.Gateway, InterfaceName: r.InterfaceName,
		Prefixes: slices.Clone(r.Prefixes), IntervalMinutes: r.IntervalSeconds / 60,
		Resolver: resolver, RouterNames: r.RouterNames, Replaces: r.Replaces}, nil
}

func automaticErrorCode(err error) string {
	var response *localapi.ResponseError
	if errors.As(err, &response) {
		return response.Code
	}
	return ""
}

func (h *webHandler) handleAutomaticReview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct {
		RouterNames *bool `json:"router_names,omitempty"`
	}
	if !decodeWebCheckBody(w, r, &input, "automatic-check") {
		return
	}
	if h.loadAutomaticReview == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic-check review is unavailable")
		return
	}
	h.automaticReviewMu.Lock()
	busy := h.automaticReview != nil && time.Now().Before(h.automaticReview.expiresAt)
	h.automaticReviewMu.Unlock()
	if busy {
		writeWebError(w, http.StatusConflict, "review_pending", "approve or decline the current automatic-check review first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	params := api.AutomaticReviewParams{RouterNames: input.RouterNames != nil && *input.RouterNames}
	// A review that does not choose follows the device-names setting, which
	// is on unless the user turned it off.
	if input.RouterNames == nil && h.loadRouterNamesSetting != nil {
		setting, err := h.loadRouterNamesSetting(ctx)
		if err != nil {
			writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic-check review is unavailable")
			return
		}
		params.RouterNames = setting.Enabled
	}
	// While an authorization is active, the review replaces it; the
	// controller keeps the DNS check of the one it replaces, read with it.
	// The status is read here, never taken from the browser.
	if input.RouterNames != nil && h.loadAutomaticStatus != nil {
		current, err := h.loadAutomaticStatus(ctx)
		if err != nil {
			writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic-check review is unavailable")
			return
		}
		params.Replace = current.AuthorizationID != ""
	}
	review, err := h.loadAutomaticReview(ctx, params)
	if err != nil || ctx.Err() != nil {
		switch automaticErrorCode(err) {
		case localapi.AutomaticNotAttached:
			writeWebError(w, http.StatusPreconditionFailed, "not_attached", "this Mac is not attached to the enrolled network through a router macOS identifies")
		case localapi.AutomaticNotOn:
			writeWebError(w, http.StatusConflict, "not_on", "automatic checks are not on; review again")
		case localapi.AutomaticAlreadyOn:
			writeWebError(w, http.StatusConflict, "already_on", "automatic checks are already on; turn them off first")
		case localapi.AutomaticUnsupported:
			writeWebError(w, http.StatusServiceUnavailable, "unsupported", "automatic checks need the macOS controller")
		default:
			writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic-check review is unavailable")
		}
		return
	}
	preview, err := projectWebAutomaticReview(review, params, time.Now())
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic-check review is unavailable")
		return
	}
	id, err := newWebToken()
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic-check review is unavailable")
		return
	}
	h.automaticReviewMu.Lock()
	if h.automaticReview != nil && time.Now().Before(h.automaticReview.expiresAt) {
		h.automaticReviewMu.Unlock()
		writeWebError(w, http.StatusConflict, "review_pending", "approve or decline the current automatic-check review first")
		return
	}
	h.automaticReview = &webAutomaticReviewState{id: id, token: review.Token, expiresAt: review.ExpiresAt}
	h.automaticReviewMu.Unlock()
	preview.ReviewID = id
	writeWebJSON(w, http.StatusOK, preview)
}

func (h *webHandler) handleAutomaticConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct {
		ReviewID string `json:"review_id"`
		Approve  *bool  `json:"approve"`
	}
	if !decodeWebCheckBody(w, r, &input, "automatic-check") {
		return
	}
	if !webGatewayReviewIDPattern.MatchString(input.ReviewID) || input.Approve == nil {
		writeWebError(w, http.StatusBadRequest, "invalid_request", "automatic-check decision is invalid")
		return
	}
	h.automaticReviewMu.Lock()
	pending := h.automaticReview
	if pending == nil || len(pending.id) != len(input.ReviewID) || subtle.ConstantTimeCompare([]byte(pending.id), []byte(input.ReviewID)) != 1 || !time.Now().Before(pending.expiresAt) {
		h.automaticReviewMu.Unlock()
		writeWebError(w, http.StatusConflict, "review_expired", "the review is unavailable or expired; it was not used")
		return
	}
	h.automaticReview = nil // A decision consumes the review before any controller call.
	h.automaticReviewMu.Unlock()
	if !*input.Approve {
		writeWebJSON(w, http.StatusOK, webAutomaticDecision{Outcome: "declined"})
		return
	}
	if h.confirmAutomatic == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic checks are unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	native, err := h.confirmAutomatic(ctx, pending.token)
	if err != nil || ctx.Err() != nil {
		switch automaticErrorCode(err) {
		case localapi.AutomaticUnsupported:
			writeWebError(w, http.StatusServiceUnavailable, "unsupported", "automatic checks need the macOS controller")
		case localapi.AutomaticReviewExpired:
			writeWebError(w, http.StatusConflict, "review_expired", "the review expired or was replaced; automatic checks were not turned on")
		case localapi.AutomaticReviewChanged, localapi.AutomaticNotAttached:
			writeWebError(w, http.StatusConflict, "review_changed", "the network changed since the review; automatic checks were not turned on")
		case localapi.AutomaticAlreadyOn:
			writeWebError(w, http.StatusConflict, "not_approved", "automatic checks are already on; turn them off first")
		default:
			// The controller may have committed the approval before failing.
			writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the automatic-check status to see whether checks are on")
		}
		return
	}
	out, err := projectWebAutomaticStatus(native)
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the automatic-check status to see whether checks are on")
		return
	}
	writeWebJSON(w, http.StatusOK, webAutomaticDecision{Outcome: "approved", Status: &out})
}

func (h *webHandler) handleAutomaticOff(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.authorizeMutation(w, r) {
		return
	}
	var input struct{}
	if !decodeWebCheckBody(w, r, &input, "automatic-check") {
		return
	}
	if h.revokeAutomatic == nil {
		writeWebError(w, http.StatusServiceUnavailable, "unavailable", "automatic checks are unavailable")
		return
	}
	// The controller stops a run in progress before it answers; a slower answer
	// is reported as unknown.
	ctx, cancel := context.WithTimeout(r.Context(), webRequestTimeout)
	defer cancel()
	native, err := h.revokeAutomatic(ctx)
	if err != nil || ctx.Err() != nil {
		switch automaticErrorCode(err) {
		case localapi.AutomaticUnsupported:
			writeWebError(w, http.StatusServiceUnavailable, "unsupported", "automatic checks need the macOS controller")
		case localapi.AutomaticNotOn:
			writeWebError(w, http.StatusConflict, "not_on", "automatic checks are not on")
		case localapi.AutomaticStopIncomplete:
			writeWebError(w, http.StatusServiceUnavailable, "stop_incomplete", "automatic checks are stopped, but turning them off has not finished; try again. Until it succeeds, they may resume if the controller restarts.")
		default:
			writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the automatic-check status to see whether checks are off")
		}
		return
	}
	out, err := projectWebAutomaticStatus(native)
	if err != nil {
		writeWebError(w, http.StatusServiceUnavailable, "status_unknown", "read the automatic-check status to see whether checks are off")
		return
	}
	writeWebJSON(w, http.StatusOK, out)
}
