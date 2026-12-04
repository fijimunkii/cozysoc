package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// RetentionSettingsHandler is implemented by the controller (ADR 0011).
type RetentionSettingsHandler interface {
	StorageRetention(context.Context) (api.RetentionSettingsView, error)
	StorageRetentionPreview(context.Context, api.StorageRetentionPreviewParams) (api.RetentionPreview, error)
	StorageRetentionApply(context.Context, api.StorageRetentionApplyParams) (api.RetentionApplyResult, error)
}

// Retention-settings error codes. A handler reports them as PublicError; any
// other code, or any other error, is reported as RetentionUnavailable.
const (
	RetentionUnavailable     = "unavailable"
	RetentionReviewExpired   = "review_expired"
	RetentionReviewChanged   = "review_changed"
	RetentionInvalidDuration = "invalid_duration"
)

var retentionCodes = map[string]bool{RetentionUnavailable: true, RetentionReviewExpired: true, RetentionReviewChanged: true,
	RetentionInvalidDuration: true}

// retentionSettingsTimeout bounds one request: a preview reads one bounded
// snapshot, and an apply waits for evidence writes in flight before it
// commits.
const retentionSettingsTimeout = 15 * time.Second

var retentionReviewID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// retentionSettings runs after the OS-peer, session-secret and API-version
// checks. Params must be exactly the method's fields.
func (s *Server) retentionSettings(ctx context.Context, conn net.Conn, request api.Request) (any, bool) {
	handler, ok := s.handler.(RetentionSettingsHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return nil, false
	}
	var preview api.StorageRetentionPreviewParams
	var apply api.StorageRetentionApplyParams
	fields := map[string]any{}
	switch request.Method {
	case api.MethodStorageRetentionPreview:
		fields = map[string]any{"standard_days": &preview.StandardDays}
	case api.MethodStorageRetentionApply:
		fields = map[string]any{"review_id": &apply.ReviewID}
	}
	// A duration outside 1..3650 days is malformed; one inside it that is
	// not a preset is the handler's invalid_duration.
	if decodeGatewayObject(request.Params, fields) != nil ||
		(request.Method == api.MethodStorageRetentionPreview && (preview.StandardDays < 1 || preview.StandardDays > 3650)) ||
		(request.Method == api.MethodStorageRetentionApply && !retentionReviewID.MatchString(apply.ReviewID)) {
		s.writeError(conn, request.ID, "invalid_request", "retention settings method requires exact fields")
		return nil, false
	}
	_ = conn.SetDeadline(time.Now().Add(retentionSettingsTimeout))
	ctx, cancel := context.WithTimeout(ctx, retentionSettingsTimeout)
	defer cancel()
	var result any
	var err error
	switch request.Method {
	case api.MethodStorageRetention:
		result, err = handler.StorageRetention(ctx)
	case api.MethodStorageRetentionPreview:
		result, err = handler.StorageRetentionPreview(ctx, preview)
	case api.MethodStorageRetentionApply:
		result, err = handler.StorageRetentionApply(ctx, apply)
	}
	if err != nil {
		// Every handler error leaves the setting unchanged: the only write, in
		// storage.retention-apply, is one storage transaction that either
		// commits and then succeeds, or fails and is rolled back. The other
		// methods read.
		code, message := RetentionUnavailable, "retention settings are unavailable; nothing was changed"
		var public PublicError
		if errors.As(err, &public) {
			message = public.Message
			if retentionCodes[public.Code] {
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

// CallRetentionSettings calls a retention-settings method with the longer
// timeout those methods have.
func (c *Client) CallRetentionSettings(ctx context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case api.MethodStorageRetention, api.MethodStorageRetentionPreview, api.MethodStorageRetentionApply:
	default:
		return nil, fmt.Errorf("unknown retention settings method")
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("encode controller request params: %w", err)
	}
	return c.callWithTimeout(ctx, method, encoded, retentionSettingsTimeout+requestTimeout)
}
