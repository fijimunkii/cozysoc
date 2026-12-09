package localapi

import (
	"context"
	"errors"
	"net"
	"regexp"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// AutomaticChecksHandler is implemented by the controller (ADR 0008).
type AutomaticChecksHandler interface {
	AutomaticReview(context.Context, api.AutomaticReviewParams) (api.AutomaticReview, error)
	AutomaticConfirm(context.Context, api.AutomaticConfirmParams) (api.AutomaticStatus, error)
	AutomaticRevoke(context.Context) (api.AutomaticStatus, error)
	AutomaticStatus(context.Context) (api.AutomaticStatus, error)
	RouterNamesSetting(context.Context) (api.RouterNamesSetting, error)
	SetRouterNamesSetting(context.Context, api.RouterNamesSetParams) (api.RouterNamesSetting, error)
}

// PublicError is an automatic-check failure the caller may see. Code is a
// stable identifier for programs such as the web process; it defaults to
// "unavailable".
type PublicError struct{ Code, Message string }

// Automatic-check error codes.
const (
	AutomaticUnavailable    = "unavailable"
	AutomaticUnsupported    = "unsupported"
	AutomaticReviewExpired  = "review_expired"
	AutomaticReviewChanged  = "review_changed"
	AutomaticAlreadyOn      = "already_on"
	AutomaticNotOn          = "not_on"
	AutomaticStopIncomplete = "stop_incomplete"
	AutomaticNotAttached    = "not_attached"
	AutomaticInactive       = "inactive"
)

var automaticCodes = map[string]bool{AutomaticUnavailable: true, AutomaticUnsupported: true, AutomaticReviewExpired: true,
	AutomaticReviewChanged: true, AutomaticAlreadyOn: true, AutomaticNotOn: true, AutomaticStopIncomplete: true,
	AutomaticNotAttached: true, AutomaticInactive: true}

func (e PublicError) Error() string { return e.Message }

var automaticToken = regexp.MustCompile(`^[0-9a-f]{64}$`)

// automaticChecks runs after OS-peer, session-secret and API-version checks.
func (s *Server) automaticChecks(ctx context.Context, conn net.Conn, request api.Request) (any, bool) {
	handler, ok := s.handler.(AutomaticChecksHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return nil, false
	}
	var review api.AutomaticReviewParams
	var confirm api.AutomaticConfirmParams
	var names api.RouterNamesSetParams
	fields := map[string]any{}
	switch request.Method {
	case api.MethodAutomaticReview:
		fields = map[string]any{"resolver_selection_id": &review.ResolverSelectionID, "router_names": &review.RouterNames, "replace": &review.Replace}
	case api.MethodAutomaticConfirm:
		fields = map[string]any{"token": &confirm.Token}
	case api.MethodRouterNamesSet:
		fields = map[string]any{"enabled": &names.Enabled}
	}
	if decodeGatewayObject(request.Params, fields) != nil ||
		(request.Method == api.MethodAutomaticReview && review.ResolverSelectionID != "" && !ValidResolverSelectionID(review.ResolverSelectionID)) ||
		(request.Method == api.MethodAutomaticConfirm && !automaticToken.MatchString(confirm.Token)) {
		s.writeError(conn, request.ID, "invalid_request", "automatic-check method requires exact fields")
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var result any
	var err error
	switch request.Method {
	case api.MethodAutomaticReview:
		result, err = handler.AutomaticReview(ctx, review)
	case api.MethodAutomaticConfirm:
		result, err = handler.AutomaticConfirm(ctx, confirm)
	case api.MethodAutomaticRevoke:
		result, err = handler.AutomaticRevoke(ctx)
	case api.MethodAutomaticStatus:
		result, err = handler.AutomaticStatus(ctx)
	case api.MethodRouterNamesSetting:
		result, err = handler.RouterNamesSetting(ctx)
	case api.MethodRouterNamesSet:
		result, err = handler.SetRouterNamesSetting(ctx, names)
	}
	if err != nil {
		code, message := AutomaticUnavailable, "automatic checks are unavailable"
		var public PublicError
		if errors.As(err, &public) {
			message = public.Message
			if automaticCodes[public.Code] {
				code = public.Code
			}
		}
		s.writeError(conn, request.ID, code, message)
		return nil, false
	}
	return result, true
}
