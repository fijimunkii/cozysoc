package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

type deletionTestHandler struct {
	testHandler
	calls   atomic.Int32
	bounded atomic.Bool
	device  string
	review  string
	err     error
}

func (h *deletionTestHandler) record(ctx context.Context) {
	h.calls.Add(1)
	deadline, ok := ctx.Deadline()
	h.bounded.Store(ok && time.Until(deadline) <= deviceDeletionTimeout)
}

func (h *deletionTestHandler) DeviceDeletePreview(ctx context.Context, p api.DeviceDeletePreviewParams) (api.DeviceDeletionPreview, error) {
	h.record(ctx)
	h.device = p.DeviceID
	return api.DeviceDeletionPreview{SchemaVersion: 1, DeviceID: p.DeviceID}, h.err
}
func (h *deletionTestHandler) DeviceDelete(ctx context.Context, p api.DeviceDeleteParams) (api.DeviceDeleteResult, error) {
	h.record(ctx)
	h.review = p.ReviewID
	return api.DeviceDeleteResult{SchemaVersion: 1, Outcome: api.DeviceDeleteAccepted}, h.err
}
func (h *deletionTestHandler) DeviceDeletions(ctx context.Context) (api.DeviceDeletionList, error) {
	h.record(ctx)
	return api.DeviceDeletionList{SchemaVersion: 1}, h.err
}

func TestDeviceDeletionMethodsTakeOnlyExactParameters(t *testing.T) {
	h := &deletionTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	ctx := context.Background()
	review := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		method string
		params any
	}{
		{api.MethodDeviceDeletePreview, api.DeviceDeletePreviewParams{DeviceID: "device.one"}},
		{api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: review}},
		{api.MethodDeviceDeletions, struct{}{}},
	} {
		if _, err := client.CallDeviceDeletion(ctx, tc.method, tc.params); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
	}
	if h.calls.Load() != 3 || h.device != "device.one" || h.review != review || !h.bounded.Load() {
		t.Fatalf("calls %d, device %q, review %q, bounded %v", h.calls.Load(), h.device, h.review, h.bounded.Load())
	}
	for method, raws := range map[string][]string{
		api.MethodDeviceDeletePreview: {`{}`, `{"device_id":""}`, `{"device_id":"Device.One"}`, `{"device_id":"device.one","apply":true}`,
			`{"device_id":"device.one","device_id":"device.two"}`, `{"device_id":null}`, `{"device_id":"` + strings.Repeat("a", 129) + `"}`},
		api.MethodDeviceDelete: {`{}`, `{"review_id":"short"}`, `{"review_id":"` + strings.ToUpper(review) + `"}`,
			`{"review_id":"` + review + `","device_id":"device.one"}`, `{"device_id":"device.one"}`},
		api.MethodDeviceDeletions: {`{"verbose":true}`, `[]`, `null`},
	} {
		for _, raw := range raws {
			if _, err := client.CallWithParams(ctx, method, json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "invalid_request") {
				t.Errorf("%s accepted %s: %v", method, raw, err)
			}
		}
	}
	// Absent params are refused too.
	for _, method := range []string{api.MethodDeviceDeletePreview, api.MethodDeviceDelete, api.MethodDeviceDeletions} {
		if _, err := client.Call(ctx, method); err == nil || !strings.Contains(err.Error(), "invalid_request") {
			t.Errorf("%s accepted absent params: %v", method, err)
		}
	}
	if h.calls.Load() != 3 {
		t.Fatal("invalid parameters reached the handler")
	}
}

func TestDeviceDeletionErrorCodesPassOnlyWhenKnown(t *testing.T) {
	h := &deletionTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	for code, want := range map[string]string{
		DeletionNotFound: DeletionNotFound, DeletionReviewExpired: DeletionReviewExpired, DeletionReviewChanged: DeletionReviewChanged,
		DeletionRefused: DeletionRefused, DeletionUnavailable: DeletionUnavailable, "": DeletionUnavailable, "made_up": DeletionUnavailable,
		AutomaticAlreadyOn: DeletionUnavailable,
	} {
		h.err = PublicError{Code: code, Message: "the deletion review is unknown"}
		_, err := client.CallDeviceDeletion(context.Background(), api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: strings.Repeat("0", 64)})
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != want || response.Message != "the deletion review is unknown" {
			t.Errorf("code %q: %v", code, err)
		}
	}
	// An internal error is reported without its text, and says nothing was
	// changed, for every method.
	h.err = errors.New("Living room TV 02:00:00:00:00:01")
	for _, tc := range []struct {
		method string
		params any
	}{
		{api.MethodDeviceDeletePreview, api.DeviceDeletePreviewParams{DeviceID: "device.one"}},
		{api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: strings.Repeat("0", 64)}},
		{api.MethodDeviceDeletions, struct{}{}},
	} {
		_, err := client.CallDeviceDeletion(context.Background(), tc.method, tc.params)
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != DeletionUnavailable || response.Message != "device deletion is unavailable; nothing was changed" ||
			strings.Contains(err.Error(), "Living") || strings.Contains(err.Error(), "02:00") {
			t.Fatalf("%s: internal error leaked or missing: %v", tc.method, err)
		}
	}
}

func TestDeviceDeletionRequiresAuthenticationAndVerifiedPeer(t *testing.T) {
	h := &deletionTestHandler{}
	s := startMutationTestServer(t, h)
	for _, method := range []string{api.MethodDeviceDeletePreview, api.MethodDeviceDelete, api.MethodDeviceDeletions} {
		conn, err := net.Dial("unix", s.SocketPath())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if err := json.NewEncoder(conn).Encode(api.Request{Version: api.Version, ID: "test", Method: method, Auth: "wrong",
			Params: json.RawMessage(`{"device_id":"device.one"}`)}); err != nil {
			t.Fatal(err)
		}
		var response api.Response
		err = json.NewDecoder(conn).Decode(&response)
		conn.Close()
		if err != nil || response.Error == nil || response.Error.Code != "unauthorized" {
			t.Fatal(method, "before authentication", err, response.Error)
		}
	}

	unverified, err := newServer(socketTestDir(t), h, nil, func(net.Conn) (PeerIdentity, error) { return PeerIdentity{UID: os.Geteuid(), Verified: false}, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = unverified.Serve(ctx) }()
	defer func() { cancel(); _ = unverified.Close(); <-done }()
	client := NewClient(unverified.stateDir)
	for _, tc := range []struct {
		method string
		params any
	}{
		{api.MethodDeviceDeletePreview, api.DeviceDeletePreviewParams{DeviceID: "device.one"}},
		{api.MethodDeviceDelete, api.DeviceDeleteParams{ReviewID: strings.Repeat("ab", 32)}},
		{api.MethodDeviceDeletions, struct{}{}},
	} {
		if _, err := client.CallDeviceDeletion(context.Background(), tc.method, tc.params); err == nil || !strings.Contains(err.Error(), "unauthorized") {
			t.Fatal(tc.method, "unverified identity accepted", err)
		}
	}
	if h.calls.Load() != 0 {
		t.Fatal("an unauthenticated request reached the handler")
	}
}

func TestDeviceDeletionUnavailableWithoutHandler(t *testing.T) {
	s := startMutationTestServer(t, testHandler{})
	if _, err := NewClient(s.stateDir).CallDeviceDeletion(context.Background(), api.MethodDeviceDeletions, struct{}{}); err == nil || !strings.Contains(err.Error(), "method_not_found") {
		t.Fatal("deletion without handler", err)
	}
	if _, err := NewClient(s.stateDir).CallDeviceDeletion(context.Background(), api.MethodDeviceLabel, struct{}{}); err == nil {
		t.Fatal("client sent a non-deletion method")
	}
}
