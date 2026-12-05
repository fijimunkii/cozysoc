package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// ControllerSettingsHandler is implemented by the controller (ADR 0012).
type ControllerSettingsHandler interface {
	ControllerCheckOptIns(context.Context) (api.CheckOptInsView, error)
	ControllerCheckOptInSet(context.Context, api.ControllerCheckOptInSetParams) (api.CheckOptInSetResult, error)
}

// ControllerRestartHandler is implemented by the controller (ADR 0012).
// RequestControllerRestart reports the outcome and returns a function that
// starts the clean shutdown, or nil when there is nothing to start. The server
// calls it only after it has written the response, so the caller learns the
// outcome before the socket closes.
type ControllerRestartHandler interface {
	RequestControllerRestart(context.Context) (api.ControllerRestartResult, func(), error)
}

// Controller-settings error codes. A handler reports them as PublicError; any
// other code, or any other error, is reported as ControllerSettingsUnavailable.
const (
	ControllerSettingsUnavailable = "unavailable"
	ControllerSettingsUnsupported = "unsupported"
)

var controllerSettingsCodes = map[string]bool{ControllerSettingsUnavailable: true, ControllerSettingsUnsupported: true}

func validCheckOptInName(check string) bool {
	switch check {
	case api.CheckOptInGateway, api.CheckOptInResolver, api.CheckOptInHTTPS:
		return true
	}
	return false
}

// controllerSettings runs after the OS-peer, session-secret and API-version
// checks. Params must be exactly the method's fields.
func (s *Server) controllerSettings(ctx context.Context, conn net.Conn, request api.Request) (any, bool) {
	handler, ok := s.handler.(ControllerSettingsHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return nil, false
	}
	var set api.ControllerCheckOptInSetParams
	fields := map[string]any{}
	if request.Method == api.MethodControllerCheckOptInSet {
		fields = map[string]any{"check": &set.Check, "enabled": &set.Enabled}
	}
	if decodeGatewayObject(request.Params, fields) != nil ||
		(request.Method == api.MethodControllerCheckOptInSet && !validCheckOptInName(set.Check)) {
		s.writeError(conn, request.ID, "invalid_request", "controller settings method requires exact fields")
		return nil, false
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var result any
	var err error
	if request.Method == api.MethodControllerCheckOptInSet {
		result, err = handler.ControllerCheckOptInSet(requestCtx, set)
	} else {
		result, err = handler.ControllerCheckOptIns(requestCtx)
	}
	if err != nil {
		// The only write, in controller.check-opt-in-set, is one storage
		// transaction that either commits and then succeeds, or is rolled back.
		code, message := ControllerSettingsUnavailable, "controller settings are unavailable; nothing was changed"
		var public PublicError
		if errors.As(err, &public) {
			message = public.Message
			if controllerSettingsCodes[public.Code] {
				code = public.Code
			}
		} else {
			s.logger.Warn("local_api_request_failed", "method", request.Method)
		}
		s.writeError(conn, request.ID, code, message)
		return nil, false
	}
	return result, true
}

// controllerRestart answers controller.restart and then starts the shutdown.
// It writes its own response, because the shutdown closes this connection.
func (s *Server) controllerRestart(ctx context.Context, conn net.Conn, request api.Request) {
	handler, ok := s.handler.(ControllerRestartHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return
	}
	if decodeGatewayObject(request.Params, map[string]any{}) != nil {
		s.writeError(conn, request.ID, "invalid_request", "controller restart takes an empty object")
		return
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	result, begin, err := handler.RequestControllerRestart(requestCtx)
	cancel()
	if err != nil {
		s.logger.Warn("local_api_request_failed", "method", request.Method)
		s.writeError(conn, request.ID, ControllerSettingsUnavailable, "the controller could not start a restart")
		return
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		s.writeError(conn, request.ID, "internal_error", "unable to encode response")
		return
	}
	_ = json.NewEncoder(conn).Encode(api.Response{Version: api.Version, ID: request.ID, Result: encoded})
	if begin != nil {
		begin()
	}
}

// CallControllerSettings calls a controller-settings or restart method.
func (c *Client) CallControllerSettings(ctx context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case api.MethodControllerCheckOptIns, api.MethodControllerCheckOptInSet, api.MethodControllerRestart:
	default:
		return nil, fmt.Errorf("unknown controller settings method")
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("encode controller request params: %w", err)
	}
	return c.callWithTimeout(ctx, method, encoded, requestTimeout+time.Second)
}
