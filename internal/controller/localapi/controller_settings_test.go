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

type controllerSettingsTestHandler struct {
	testHandler
	calls    atomic.Int32
	set      api.ControllerCheckOptInSetParams
	err      error
	restarts atomic.Int32
	begun    chan struct{}
}

func (h *controllerSettingsTestHandler) ControllerCheckOptIns(context.Context) (api.CheckOptInsView, error) {
	h.calls.Add(1)
	return api.CheckOptInsView{SchemaVersion: 1}, h.err
}

func (h *controllerSettingsTestHandler) ControllerCheckOptInSet(_ context.Context, p api.ControllerCheckOptInSetParams) (api.CheckOptInSetResult, error) {
	h.calls.Add(1)
	h.set = p
	return api.CheckOptInSetResult{SchemaVersion: 1, Changed: true}, h.err
}

func (h *controllerSettingsTestHandler) RequestControllerRestart(context.Context) (api.ControllerRestartResult, func(), error) {
	if h.err != nil {
		return api.ControllerRestartResult{}, nil, h.err
	}
	if h.restarts.Add(1) > 1 {
		return api.ControllerRestartResult{SchemaVersion: 1, Outcome: api.ControllerRestartAlreadyStopping}, nil, nil
	}
	return api.ControllerRestartResult{SchemaVersion: 1, Outcome: api.ControllerRestartStopping}, func() { close(h.begun) }, nil
}

func TestControllerSettingsMethodsTakeOnlyExactParameters(t *testing.T) {
	h := &controllerSettingsTestHandler{begun: make(chan struct{})}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	ctx := context.Background()
	if _, err := client.CallControllerSettings(ctx, api.MethodControllerCheckOptIns, struct{}{}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CallControllerSettings(ctx, api.MethodControllerCheckOptInSet, api.ControllerCheckOptInSetParams{Check: "resolver", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if h.calls.Load() != 2 || h.set != (api.ControllerCheckOptInSetParams{Check: "resolver", Enabled: true}) {
		t.Fatalf("calls %d, set %+v", h.calls.Load(), h.set)
	}
	for method, raws := range map[string][]string{
		api.MethodControllerCheckOptIns: {`{"verbose":true}`, `[]`, `null`},
		api.MethodControllerCheckOptInSet: {`{}`, `{"check":"gateway"}`, `{"enabled":true}`, `{"check":"dns","enabled":true}`, `{"check":"Gateway","enabled":true}`,
			`{"check":"gateway","enabled":"true"}`, `{"check":"gateway","enabled":null}`, `{"check":"gateway","enabled":true,"all":true}`,
			`{"check":"gateway","check":"https","enabled":true}`},
		api.MethodControllerRestart: {`{"now":true}`, `[]`, `null`},
	} {
		for _, raw := range raws {
			if _, err := client.CallWithParams(ctx, method, json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "invalid_request") {
				t.Errorf("%s accepted %s: %v", method, raw, err)
			}
		}
		if _, err := client.Call(ctx, method); err == nil || !strings.Contains(err.Error(), "invalid_request") {
			t.Errorf("%s accepted absent params: %v", method, err)
		}
	}
	if h.calls.Load() != 2 || h.restarts.Load() != 0 {
		t.Fatal("invalid parameters reached the handler")
	}
	if _, err := client.CallControllerSettings(ctx, api.MethodStatus, struct{}{}); err == nil {
		t.Fatal("client sent a method that is not a controller setting")
	}
}

func TestControllerSettingsErrorCodesPassOnlyWhenKnownAndHideInternalErrors(t *testing.T) {
	h := &controllerSettingsTestHandler{begun: make(chan struct{})}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	for code, want := range map[string]string{ControllerSettingsUnsupported: ControllerSettingsUnsupported, ControllerSettingsUnavailable: ControllerSettingsUnavailable,
		"made_up": ControllerSettingsUnavailable, RetentionReviewExpired: ControllerSettingsUnavailable} {
		h.err = PublicError{Code: code, Message: "public message"}
		_, err := client.CallControllerSettings(context.Background(), api.MethodControllerCheckOptInSet, api.ControllerCheckOptInSetParams{Check: "https", Enabled: true})
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != want || response.Message != "public message" {
			t.Errorf("code %q: %v", code, err)
		}
	}
	h.err = errors.New("open /Users/someone/state")
	for _, method := range []string{api.MethodControllerCheckOptIns, api.MethodControllerRestart} {
		_, err := client.CallControllerSettings(context.Background(), method, struct{}{})
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != ControllerSettingsUnavailable || strings.Contains(err.Error(), "someone") {
			t.Fatalf("%s: internal error leaked or missing: %v", method, err)
		}
	}
}

func TestControllerRestartAnswersBeforeItStopsAndOnlyOnce(t *testing.T) {
	h := &controllerSettingsTestHandler{begun: make(chan struct{})}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	raw, err := client.CallControllerSettings(context.Background(), api.MethodControllerRestart, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	var result api.ControllerRestartResult
	if json.Unmarshal(raw, &result) != nil || result.Outcome != api.ControllerRestartStopping {
		t.Fatalf("restart result %s", raw)
	}
	select {
	case <-h.begun:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not start the shutdown after answering")
	}
	raw, err = client.CallControllerSettings(context.Background(), api.MethodControllerRestart, struct{}{})
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Outcome != api.ControllerRestartAlreadyStopping {
		t.Fatalf("second restart: %s %v", raw, err)
	}
}

func TestControllerSettingsRequireAuthenticationAndVerifiedPeer(t *testing.T) {
	h := &controllerSettingsTestHandler{begun: make(chan struct{})}
	s := startMutationTestServer(t, h)
	methods := []string{api.MethodControllerCheckOptIns, api.MethodControllerCheckOptInSet, api.MethodControllerRestart}
	for _, method := range methods {
		conn, err := net.Dial("unix", s.SocketPath())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if err := json.NewEncoder(conn).Encode(api.Request{Version: api.Version, ID: "test", Method: method, Auth: "wrong", Params: json.RawMessage(`{}`)}); err != nil {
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
	for _, method := range methods {
		params := any(struct{}{})
		if method == api.MethodControllerCheckOptInSet {
			params = api.ControllerCheckOptInSetParams{Check: "gateway", Enabled: true}
		}
		if _, err := client.CallControllerSettings(context.Background(), method, params); err == nil || !strings.Contains(err.Error(), "unauthorized") {
			t.Fatal(method, "unverified identity accepted", err)
		}
	}
	if h.calls.Load() != 0 || h.restarts.Load() != 0 {
		t.Fatal("an unauthenticated request reached the handler")
	}
}

func TestControllerSettingsUnavailableWithoutHandler(t *testing.T) {
	s := startMutationTestServer(t, testHandler{})
	for _, method := range []string{api.MethodControllerCheckOptIns, api.MethodControllerRestart} {
		if _, err := NewClient(s.stateDir).CallControllerSettings(context.Background(), method, struct{}{}); err == nil || !strings.Contains(err.Error(), "method_not_found") {
			t.Fatal(method, "without handler", err)
		}
	}
}
