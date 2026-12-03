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
}

// PublicError carries a fixed, controller-authored message a client may show.
type PublicError struct{ Message string }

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
	fields := map[string]any{}
	switch request.Method {
	case api.MethodAutomaticReview:
		fields = map[string]any{"resolver_selection_id": &review.ResolverSelectionID}
	case api.MethodAutomaticConfirm:
		fields = map[string]any{"token": &confirm.Token}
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
	}
	if err != nil {
		message := "automatic checks are unavailable"
		var public PublicError
		if errors.As(err, &public) {
			message = public.Message
		}
		s.writeError(conn, request.ID, "unavailable", message)
		return nil, false
	}
	return result, true
}
