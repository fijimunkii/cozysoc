package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

type automaticTestHandler struct {
	testHandler
	calls  atomic.Int32
	review api.AutomaticReviewParams
	err    error
}

func (h *automaticTestHandler) AutomaticReview(_ context.Context, p api.AutomaticReviewParams) (api.AutomaticReview, error) {
	h.calls.Add(1)
	h.review = p
	return api.AutomaticReview{SchemaVersion: 1}, h.err
}
func (h *automaticTestHandler) AutomaticConfirm(context.Context, api.AutomaticConfirmParams) (api.AutomaticStatus, error) {
	h.calls.Add(1)
	return api.AutomaticStatus{SchemaVersion: 1, State: "on"}, h.err
}
func (h *automaticTestHandler) AutomaticRevoke(context.Context) (api.AutomaticStatus, error) {
	h.calls.Add(1)
	return api.AutomaticStatus{SchemaVersion: 1, State: "off"}, h.err
}
func (h *automaticTestHandler) AutomaticStatus(context.Context) (api.AutomaticStatus, error) {
	h.calls.Add(1)
	return api.AutomaticStatus{SchemaVersion: 1, State: "off"}, h.err
}

func (h *automaticTestHandler) RouterNamesSetting(context.Context) (api.RouterNamesSetting, error) {
	return api.RouterNamesSetting{SchemaVersion: 1, Enabled: true}, nil
}
func (h *automaticTestHandler) SetRouterNamesSetting(_ context.Context, p api.RouterNamesSetParams) (api.RouterNamesSetting, error) {
	return api.RouterNamesSetting{SchemaVersion: 1, Enabled: p.Enabled}, nil
}

func TestAutomaticMethodsTakeOnlyExactParameters(t *testing.T) {
	h := &automaticTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	ctx := context.Background()
	token := strings.Repeat("ab", 32)
	id := "selection." + strings.Repeat("a", 32)
	for _, tc := range []struct {
		method string
		params any
	}{
		{api.MethodAutomaticReview, api.AutomaticReviewParams{}},
		{api.MethodAutomaticReview, api.AutomaticReviewParams{ResolverSelectionID: id}},
		{api.MethodAutomaticConfirm, api.AutomaticConfirmParams{Token: token}},
		{api.MethodAutomaticRevoke, struct{}{}},
		{api.MethodAutomaticStatus, struct{}{}},
	} {
		if _, err := client.CallWithParams(ctx, tc.method, tc.params); err != nil {
			t.Fatalf("%s: %v", tc.method, err)
		}
	}
	if h.calls.Load() != 5 || h.review.ResolverSelectionID != id {
		t.Fatalf("calls %d, last review %+v", h.calls.Load(), h.review)
	}
	for method, raws := range map[string][]string{
		api.MethodAutomaticReview:  {`{}`, `{"resolver_selection_id":"8.8.8.8"}`, `{"resolver_selection_id":""` + `,"gateway":"192.168.1.1"}`, `{"resolver_selection_id":"","interval_seconds":60}`},
		api.MethodAutomaticConfirm: {`{}`, `{"token":"short"}`, `{"token":"` + strings.ToUpper(token) + `"}`, `{"token":"` + token + `","approve":true}`},
		api.MethodAutomaticRevoke:  {`{"authorization_id":"x"}`},
		api.MethodAutomaticStatus:  {`{"verbose":true}`},
	} {
		for _, raw := range raws {
			if _, err := client.CallWithParams(ctx, method, json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "invalid_request") {
				t.Errorf("%s accepted %s: %v", method, raw, err)
			}
		}
	}
	if h.calls.Load() != 5 {
		t.Fatal("invalid parameters reached the handler")
	}
}

func TestAutomaticErrorsShowOnlyPublicMessages(t *testing.T) {
	h := &automaticTestHandler{err: PublicError{Message: "automatic checks are already on; turn them off first"}}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	_, err := client.CallWithParams(context.Background(), api.MethodAutomaticReview, api.AutomaticReviewParams{})
	if err == nil || !strings.Contains(err.Error(), "already on") {
		t.Fatalf("public message not shown: %v", err)
	}
	h.err = context.DeadlineExceeded
	_, err = client.CallWithParams(context.Background(), api.MethodAutomaticStatus, struct{}{})
	if err == nil || strings.Contains(err.Error(), "deadline") || !strings.Contains(err.Error(), "automatic checks are unavailable") {
		t.Fatalf("internal error leaked or missing: %v", err)
	}
}

func TestAutomaticErrorCodesPassOnlyWhenKnown(t *testing.T) {
	h := &automaticTestHandler{}
	s := startMutationTestServer(t, h)
	client := NewClient(s.stateDir)
	for code, want := range map[string]string{AutomaticNotOn: AutomaticNotOn, AutomaticReviewChanged: AutomaticReviewChanged, "": AutomaticUnavailable, "made_up": AutomaticUnavailable} {
		h.err = PublicError{Code: code, Message: "automatic checks are not on"}
		_, err := client.CallWithParams(context.Background(), api.MethodAutomaticRevoke, struct{}{})
		var response *ResponseError
		if !errors.As(err, &response) || response.Code != want || response.Message != "automatic checks are not on" {
			t.Errorf("code %q: %v", code, err)
		}
	}
}
