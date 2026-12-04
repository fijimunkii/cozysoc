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

// DeviceDeletionHandler is implemented by the controller (ADR 0010).
type DeviceDeletionHandler interface {
	DeviceDeletePreview(context.Context, api.DeviceDeletePreviewParams) (api.DeviceDeletionPreview, error)
	DeviceDelete(context.Context, api.DeviceDeleteParams) (api.DeviceDeleteResult, error)
	DeviceDeletions(context.Context) (api.DeviceDeletionList, error)
}

// Device-deletion error codes. A handler reports them as PublicError; any
// other code, or any other error, is reported as DeletionUnavailable.
const (
	DeletionUnavailable   = "unavailable"
	DeletionNotFound      = "not_found"
	DeletionReviewExpired = "review_expired"
	DeletionReviewChanged = "review_changed"
	DeletionRefused       = "refused"
)

var deletionCodes = map[string]bool{DeletionUnavailable: true, DeletionNotFound: true, DeletionReviewExpired: true,
	DeletionReviewChanged: true, DeletionRefused: true}

// deviceDeletionTimeout bounds one request: a preview reads one bounded
// snapshot, and a delete re-reads it and waits for the writer.
const deviceDeletionTimeout = 15 * time.Second

var (
	deletionDeviceID = regexp.MustCompile(`^[a-z][a-z0-9._:-]{0,127}$`)
	deletionReviewID = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// deviceDeletion runs after the OS-peer, session-secret and API-version
// checks. Params must be exactly the method's fields.
func (s *Server) deviceDeletion(ctx context.Context, conn net.Conn, request api.Request) (any, bool) {
	handler, ok := s.handler.(DeviceDeletionHandler)
	if !ok {
		s.writeError(conn, request.ID, "method_not_found", "method is not available")
		return nil, false
	}
	var preview api.DeviceDeletePreviewParams
	var remove api.DeviceDeleteParams
	fields := map[string]any{}
	switch request.Method {
	case api.MethodDeviceDeletePreview:
		fields = map[string]any{"device_id": &preview.DeviceID}
	case api.MethodDeviceDelete:
		fields = map[string]any{"review_id": &remove.ReviewID}
	}
	if decodeGatewayObject(request.Params, fields) != nil ||
		(request.Method == api.MethodDeviceDeletePreview && !deletionDeviceID.MatchString(preview.DeviceID)) ||
		(request.Method == api.MethodDeviceDelete && !deletionReviewID.MatchString(remove.ReviewID)) {
		s.writeError(conn, request.ID, "invalid_request", "device deletion method requires exact fields")
		return nil, false
	}
	_ = conn.SetDeadline(time.Now().Add(deviceDeletionTimeout))
	ctx, cancel := context.WithTimeout(ctx, deviceDeletionTimeout)
	defer cancel()
	var result any
	var err error
	switch request.Method {
	case api.MethodDeviceDeletePreview:
		result, err = handler.DeviceDeletePreview(ctx, preview)
	case api.MethodDeviceDelete:
		result, err = handler.DeviceDelete(ctx, remove)
	case api.MethodDeviceDeletions:
		result, err = handler.DeviceDeletions(ctx)
	}
	if err != nil {
		// Every handler error leaves state unchanged: the only write, in
		// device.delete, is one storage transaction that either commits and
		// then succeeds, or fails and is rolled back. The other methods read.
		code, message := DeletionUnavailable, "device deletion is unavailable; nothing was changed"
		var public PublicError
		if errors.As(err, &public) {
			message = public.Message
			if deletionCodes[public.Code] {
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

// CallDeviceDeletion calls a device-deletion method with the longer timeout
// those methods have.
func (c *Client) CallDeviceDeletion(ctx context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case api.MethodDeviceDeletePreview, api.MethodDeviceDelete, api.MethodDeviceDeletions:
	default:
		return nil, fmt.Errorf("unknown device deletion method")
	}
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("encode controller request params: %w", err)
	}
	return c.callWithTimeout(ctx, method, encoded, deviceDeletionTimeout+requestTimeout)
}
