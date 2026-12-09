package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

func TestWebDeviceNamesSettingReadsAndSets(t *testing.T) {
	h := newMutationTestHandler(t)
	stored := api.RouterNamesSetting{SchemaVersion: 1, Enabled: true, ApprovalOn: true}
	var set []bool
	h.loadRouterNamesSetting = func(context.Context) (api.RouterNamesSetting, error) { return stored, nil }
	h.setRouterNamesSetting = func(_ context.Context, enabled bool) (api.RouterNamesSetting, error) {
		set = append(set, enabled)
		stored.Enabled = enabled
		return stored, nil
	}
	const target = "http://127.0.0.1:43821/api/settings/device-names"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated read: %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authenticatedRequest(http.MethodGet, target, nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"enabled":true,"approval_on":true,"included":false}` {
		t.Fatalf("read %d: %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, gatewayWebRequest("/api/settings/device-names", `{"enabled":false}`))
	if w.Code != http.StatusOK || len(set) != 1 || set[0] || !strings.Contains(w.Body.String(), `"enabled":false`) {
		t.Fatalf("set %d: %s (%v)", w.Code, w.Body, set)
	}
	for _, body := range []string{`{}`, `{"enabled":"yes"}`, `{"enabled":true,"extra":1}`} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, gatewayWebRequest("/api/settings/device-names", body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	// A save whose outcome is unknown says so.
	h.setRouterNamesSetting = func(context.Context, bool) (api.RouterNamesSetting, error) {
		return api.RouterNamesSetting{}, errors.New("lost")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, gatewayWebRequest("/api/settings/device-names", `{"enabled":true}`))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "status_unknown") {
		t.Fatalf("unknown outcome: %d %s", w.Code, w.Body)
	}
}

func TestWebDefaultReviewFollowsTheDeviceNamesSetting(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		fake := &automaticControlFake{review: nativeAutomaticReview()}
		fake.review.RouterNames = enabled
		h := automaticControlHandler(t, fake)
		h.loadRouterNamesSetting = func(context.Context) (api.RouterNamesSetting, error) {
			return api.RouterNamesSetting{SchemaVersion: 1, Enabled: enabled}, nil
		}
		if w := automaticPost(t, h, "review", `{}`); w.Code != http.StatusOK {
			t.Fatalf("review %d: %s", w.Code, w.Body)
		}
		if len(fake.asked) != 1 || fake.asked[0] != (api.AutomaticReviewParams{RouterNames: enabled}) {
			t.Fatalf("setting %v: asked %+v", enabled, fake.asked)
		}
	}
}

func TestWebDeviceNamesSettingRefusesIncompleteAnswers(t *testing.T) {
	for _, raw := range []string{`{"schema_version":1}`, `{"schema_version":1,"enabled":true,"approval_on":true}`, `{"schema_version":1,"enabled":true,"approval_on":true,"included":false,"x":1}`} {
		var fields map[string]any
		_ = json.Unmarshal([]byte(raw), &fields)
		if len(fields) == 4 {
			if _, ok := fields["included"]; ok {
				continue
			}
		}
		if _, err := decodeRouterNamesSetting([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	if s, err := decodeRouterNamesSetting([]byte(`{"schema_version":1,"enabled":true,"approval_on":true,"included":false}`)); err != nil || !s.Enabled || !s.ApprovalOn {
		t.Fatalf("complete answer: %+v %v", s, err)
	}
}

func TestWebDeviceNamesSettingDecoderRefusesNullsAndRepeats(t *testing.T) {
	for _, raw := range []string{
		`{"schema_version":1,"enabled":null,"approval_on":true,"included":false}`,
		`{"schema_version":1,"enabled":true,"enabled":false,"approval_on":true,"included":false}`,
		`{"schema_version":2,"enabled":true,"approval_on":true,"included":false}`,
		`{"schema_version":1.0000000000000001,"enabled":true,"approval_on":true,"included":false}`,
		`{"schema_version":1,"enabled":true,"approval_on":true,"included":false}{}`,
	} {
		if _, err := decodeRouterNamesSetting([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
