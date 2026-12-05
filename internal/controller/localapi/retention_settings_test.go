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

type retentionTestHandler struct {
	testHandler
	calls   atomic.Int32
	bounded atomic.Bool
	days    int
	review  string
	err     error
}

func (h *retentionTestHandler) record(ctx context.Context) {
	h.calls.Add(1)
	deadline, ok := ctx.Deadline()
	h.bounded.Store(ok && time.Until(deadline) <= retentionSettingsTimeout)
}

func (h *retentionTestHandler) StorageRetention(ctx context.Context) (api.RetentionSettingsView, error) {
	h.record(ctx)
	return api.RetentionSettingsView{SchemaVersion: 1}, h.err
}
func (h *retentionTestHandler) StorageRetentionPreview(ctx context.Context, p api.StorageRetentionPreviewParams) (api.RetentionPreview, error) {
	h.record(ctx)
	h.days = p.StandardDays
	return api.RetentionPreview{SchemaVersion: 1}, h.err
}
func (h *retentionTestHandler) StorageRetentionApply(ctx context.Context, p api.StorageRetentionApplyParams) (api.RetentionApplyResult, error) {
	h.record(ctx)
	h.review = p.ReviewID
	return api.RetentionApplyResult{SchemaVersion: 1}, h.err
}

func retentionCalls(review string) []struct {
	method string
	params any
} {
	return []struct {
		method string
		params any
	}{
		{api.MethodStorageRetention, struct{}{}},
		{api.MethodStorageRetentionPreview, api.StorageRetentionPreviewParams{StandardDays: 14}},
		{api.MethodStorageRetentionApply, api.StorageRetentionApplyParams{ReviewID: review}},
	}
}

func TestRetentionSettingsMethodsTakeOnlyExactParameters(t *testing.T) {
	h := &retentionTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	ctx := context.Background()
	review := strings.Repeat("ab", 32)
	for _, tc := range retentionCalls(review) {
		if _, err := client.CallRetentionSettings(ctx, tc.method, tc.params); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
	}
	if h.calls.Load() != 3 || h.days != 14 || h.review != review || !h.bounded.Load() {
		t.Fatalf("calls %d, days %d, review %q, bounded %v", h.calls.Load(), h.days, h.review, h.bounded.Load())
	}
	for method, raws := range map[string][]string{
		api.MethodStorageRetention: {`{"verbose":true}`, `[]`, `null`},
		api.MethodStorageRetentionPreview: {`{}`, `{"standard_days":0}`, `{"standard_days":-7}`, `{"standard_days":3651}`, `{"standard_days":"14"}`,
			`{"standard_days":14.5}`, `{"standard_days":null}`, `{"standard_days":14,"class":"audit"}`, `{"standard_days":14,"standard_days":7}`},
		api.MethodStorageRetentionApply: {`{}`, `{"review_id":"short"}`, `{"review_id":"` + strings.ToUpper(review) + `"}`,
			`{"review_id":"` + review + `","standard_days":14}`, `{"standard_days":14}`},
	} {
		for _, raw := range raws {
			if _, err := client.CallWithParams(ctx, method, json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "invalid_request") {
				t.Errorf("%s accepted %s: %v", method, raw, err)
			}
		}
	}
	// Absent params are refused too.
	for _, tc := range retentionCalls(review) {
		if _, err := client.Call(ctx, tc.method); err == nil || !strings.Contains(err.Error(), "invalid_request") {
			t.Errorf("%s accepted absent params: %v", tc.method, err)
		}
	}
	if h.calls.Load() != 3 {
		t.Fatal("invalid parameters reached the handler")
	}
}

func TestRetentionSettingsErrorCodesPassOnlyWhenKnown(t *testing.T) {
	h := &retentionTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	for code, want := range map[string]string{
		RetentionReviewExpired: RetentionReviewExpired, RetentionReviewChanged: RetentionReviewChanged, RetentionInvalidDuration: RetentionInvalidDuration,
		RetentionUnavailable: RetentionUnavailable, "": RetentionUnavailable, "made_up": RetentionUnavailable, DeletionRefused: RetentionUnavailable,
		"internal_error": RetentionUnavailable,
	} {
		h.err = PublicError{Code: code, Message: "the retention review is unknown"}
		_, err := client.CallRetentionSettings(context.Background(), api.MethodStorageRetentionApply, api.StorageRetentionApplyParams{ReviewID: strings.Repeat("0", 64)})
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != want || response.Message != "the retention review is unknown" {
			t.Errorf("code %q: %v", code, err)
		}
	}
	// An internal error is reported without its text, and says nothing was
	// changed, for every method.
	h.err = errors.New("open /Users/someone/state: 02:00:00:00:00:01")
	for _, tc := range retentionCalls(strings.Repeat("0", 64)) {
		_, err := client.CallRetentionSettings(context.Background(), tc.method, tc.params)
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != RetentionUnavailable || response.Message != "retention settings are unavailable; nothing was changed" ||
			strings.Contains(err.Error(), "someone") || strings.Contains(err.Error(), "02:00") {
			t.Fatalf("%s: internal error leaked or missing: %v", tc.method, err)
		}
	}
}

func TestRetentionSettingsRequireAuthenticationAndVerifiedPeer(t *testing.T) {
	h := &retentionTestHandler{}
	s := startMutationTestServer(t, h)
	for _, method := range []string{api.MethodStorageRetention, api.MethodStorageRetentionPreview, api.MethodStorageRetentionApply} {
		conn, err := net.Dial("unix", s.SocketPath())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if err := json.NewEncoder(conn).Encode(api.Request{Version: api.Version, ID: "test", Method: method, Auth: "wrong",
			Params: json.RawMessage(`{"standard_days":14}`)}); err != nil {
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
	for _, tc := range retentionCalls(strings.Repeat("ab", 32)) {
		if _, err := client.CallRetentionSettings(context.Background(), tc.method, tc.params); err == nil || !strings.Contains(err.Error(), "unauthorized") {
			t.Fatal(tc.method, "unverified identity accepted", err)
		}
	}
	if h.calls.Load() != 0 {
		t.Fatal("an unauthenticated request reached the handler")
	}
}

func TestRetentionSettingsUnavailableWithoutHandler(t *testing.T) {
	s := startMutationTestServer(t, testHandler{})
	if _, err := NewClient(s.stateDir).CallRetentionSettings(context.Background(), api.MethodStorageRetention, struct{}{}); err == nil || !strings.Contains(err.Error(), "method_not_found") {
		t.Fatal("retention without handler", err)
	}
	if _, err := NewClient(s.stateDir).CallRetentionSettings(context.Background(), api.MethodStorageOverview, struct{}{}); err == nil {
		t.Fatal("client sent a non-retention method")
	}
}
