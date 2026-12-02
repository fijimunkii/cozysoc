package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

const testCSRFToken = "ccccccccccccccccccccccccccccccccccccccccccc"

func newMutationTestHandler(t *testing.T) *webHandler {
	t.Helper()
	const host = "127.0.0.1:43821"
	handler := newWebHandler(host, testUIDir(t), testBootstrapToken, testSessionToken, func(context.Context) (coverageEnvelope, error) {
		return testCoverageEnvelope(), nil
	})
	handler.csrfToken = testCSRFToken
	return handler
}

func TestWebSessionInfoRequiresAuthenticationAndReturnsOnlyCSRF(t *testing.T) {
	handler := newMutationTestHandler(t)
	const target = "http://127.0.0.1:43821/api/session"

	unauthenticated := httptest.NewRecorder()
	handler.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, target, nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated session info status = %d, want 401", unauthenticated.Code)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, authenticatedRequest(http.MethodGet, target, nil))
	if response.Code != http.StatusOK {
		t.Fatalf("session info status = %d body=%s", response.Code, response.Body.String())
	}
	var info webSessionInfo
	if err := json.Unmarshal(response.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.CSRFToken != testCSRFToken {
		t.Fatalf("csrf token = %q, want test token", info.CSRFToken)
	}
	for _, forbidden := range []string{testBootstrapToken, testSessionToken} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("session info exposed forbidden credential %q", forbidden)
		}
	}
}

func TestWebNetworksReadBoundary(t *testing.T) {
	handler := newMutationTestHandler(t)
	calls := 0
	handler.loadNetworks = func(context.Context) (api.NetworkList, error) {
		calls++
		return api.NetworkList{
			Candidates: []api.NetworkInterface{{InterfaceName: "en0", InterfaceIndex: 4, Prefixes: []string{"192.0.2.0/24"}}},
		}, nil
	}
	const target = "http://127.0.0.1:43821/api/networks"

	unauthenticated := httptest.NewRecorder()
	handler.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, target, nil))
	if unauthenticated.Code != http.StatusUnauthorized || calls != 0 {
		t.Fatalf("unauthenticated networks response: status=%d calls=%d", unauthenticated.Code, calls)
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, authenticatedRequest(http.MethodGet, target, nil))
	if response.Code != http.StatusOK || calls != 1 || !strings.Contains(response.Body.String(), `"interface_name":"en0"`) {
		t.Fatalf("networks response: status=%d calls=%d body=%s", response.Code, calls, response.Body.String())
	}
}

func TestWebNetworkEnrollRequiresSessionOriginAndCSRF(t *testing.T) {
	handler := newMutationTestHandler(t)
	calls := 0
	var got api.NetworkEnrollParams
	handler.enrollNetwork = func(_ context.Context, params api.NetworkEnrollParams) (api.NetworkEnrollResult, error) {
		calls++
		got = params
		return api.NetworkEnrollResult{
			ScopeID:    "scope.home",
			EnrolledAt: time.Date(2026, 9, 10, 2, 0, 0, 0, time.UTC),
			Interface:  api.NetworkInterface{InterfaceName: "en0", InterfaceIndex: 4, Prefixes: []string{"192.0.2.0/24"}},
			Changed:    true,
		}, nil
	}
	const target = "http://127.0.0.1:43821/api/networks/enroll"

	makeRequest := func(authenticated bool, origin, csrf string) *http.Request {
		var request *http.Request
		body := strings.NewReader(`{"interface_name":"en0","expected":{"interface_name":"en0","interface_index":4,"prefixes":["192.0.2.0/24"]}}`)
		if authenticated {
			request = authenticatedRequest(http.MethodPost, target, body)
		} else {
			request = httptest.NewRequest(http.MethodPost, target, body)
		}
		request.Header.Set("Content-Type", "application/json")
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		if csrf != "" {
			request.Header.Set(webCSRFHeader, csrf)
		}
		return request
	}

	tests := []struct {
		name          string
		authenticated bool
		origin        string
		csrf          string
		want          int
	}{
		{name: "no session", origin: "http://127.0.0.1:43821", csrf: testCSRFToken, want: http.StatusUnauthorized},
		{name: "no origin", authenticated: true, csrf: testCSRFToken, want: http.StatusForbidden},
		{name: "wrong origin", authenticated: true, origin: "https://attacker.invalid", csrf: testCSRFToken, want: http.StatusForbidden},
		{name: "no csrf", authenticated: true, origin: "http://127.0.0.1:43821", want: http.StatusForbidden},
		{name: "wrong csrf", authenticated: true, origin: "http://127.0.0.1:43821", csrf: strings.Repeat("x", len(testCSRFToken)), want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, makeRequest(tt.authenticated, tt.origin, tt.csrf))
			if response.Code != tt.want {
				t.Fatalf("status = %d, want %d, body=%s", response.Code, tt.want, response.Body.String())
			}
		})
	}
	if calls != 0 {
		t.Fatalf("rejected enrollment reached controller %d times", calls)
	}
	missingReview := authenticatedRequest(http.MethodPost, target, strings.NewReader(`{"interface_name":"en0"}`))
	missingReview.Header.Set("Content-Type", "application/json")
	missingReview.Header.Set("Origin", "http://127.0.0.1:43821")
	missingReview.Header.Set(webCSRFHeader, testCSRFToken)
	missingResponse := httptest.NewRecorder()
	handler.ServeHTTP(missingResponse, missingReview)
	if missingResponse.Code != http.StatusBadRequest || calls != 0 {
		t.Fatalf("unreviewed enrollment status=%d calls=%d", missingResponse.Code, calls)
	}

	valid := httptest.NewRecorder()
	handler.ServeHTTP(valid, makeRequest(true, "http://127.0.0.1:43821", testCSRFToken))
	if valid.Code != http.StatusOK || calls != 1 || got.InterfaceName != "en0" || got.Expected == nil || got.Expected.InterfaceIndex != 4 {
		t.Fatalf("valid enrollment response: status=%d calls=%d params=%+v body=%s", valid.Code, calls, got, valid.Body.String())
	}
}

func TestWebNetworkRetireRequiresSessionAndReviewedScope(t *testing.T) {
	handler := newMutationTestHandler(t)
	calls := 0
	handler.retireNetwork = func(_ context.Context, params api.NetworkRetireParams) (api.NetworkRetireResult, error) {
		calls++
		return api.NetworkRetireResult{ScopeID: params.ScopeID, Changed: true}, nil
	}
	const target = "http://127.0.0.1:43821/api/networks/retire"
	request := func(body string) *http.Request {
		r := authenticatedRequest(http.MethodPost, target, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:43821")
		r.Header.Set(webCSRFHeader, testCSRFToken)
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	for _, body := range []string{`{}`, `{"scope_id":"scope.home","extra":true}`, `{"scope_id":"scope.home"}{}`} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request(body))
		if response.Code != http.StatusBadRequest || calls != 0 {
			t.Fatalf("invalid body %q: status=%d calls=%d", body, response.Code, calls)
		}
	}
	noCSRF := request(`{"scope_id":"scope.home"}`)
	noCSRF.Header.Del(webCSRFHeader)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, noCSRF)
	if response.Code != http.StatusForbidden || calls != 0 {
		t.Fatalf("missing CSRF status=%d calls=%d", response.Code, calls)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request(`{"scope_id":"scope.home"}`))
	if response.Code != http.StatusOK || calls != 1 || !strings.Contains(response.Body.String(), `"scope_id":"scope.home"`) {
		t.Fatalf("retirement status=%d calls=%d body=%s", response.Code, calls, response.Body.String())
	}
}

func TestWebDeviceWatchMutationsAreTypedAndBodyless(t *testing.T) {
	handler := newMutationTestHandler(t)
	enableCalls := 0
	disableCalls := 0
	handler.enableDeviceWatch = func(context.Context) (api.DeviceWatchControlResult, error) {
		enableCalls++
		return api.DeviceWatchControlResult{ScopeID: "scope.home", Changed: true, Active: true, State: capability.InstanceState{Desired: capability.DesiredEnabled}}, nil
	}
	handler.disableDeviceWatch = func(context.Context) (api.DeviceWatchControlResult, error) {
		disableCalls++
		return api.DeviceWatchControlResult{ScopeID: "scope.home", Changed: true, Active: false, State: capability.InstanceState{Desired: capability.DesiredDisabled}}, nil
	}

	for _, tc := range []struct {
		path       string
		wantActive string
	}{
		{path: "/api/device-watch/enable", wantActive: `"active":true`},
		{path: "/api/device-watch/disable", wantActive: `"active":false`},
	} {
		request := authenticatedRequest(http.MethodPost, "http://127.0.0.1:43821"+tc.path, nil)
		request.Header.Set("Origin", "http://127.0.0.1:43821")
		request.Header.Set(webCSRFHeader, testCSRFToken)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tc.wantActive) {
			t.Fatalf("%s response: status=%d body=%s", tc.path, response.Code, response.Body.String())
		}
	}
	if enableCalls != 1 || disableCalls != 1 {
		t.Fatalf("control calls enable=%d disable=%d", enableCalls, disableCalls)
	}

	bodyRequest := authenticatedRequest(http.MethodPost, "http://127.0.0.1:43821/api/device-watch/enable", strings.NewReader("unexpected"))
	bodyRequest.Header.Set("Origin", "http://127.0.0.1:43821")
	bodyRequest.Header.Set(webCSRFHeader, testCSRFToken)
	bodyResponse := httptest.NewRecorder()
	handler.ServeHTTP(bodyResponse, bodyRequest)
	if bodyResponse.Code != http.StatusBadRequest || enableCalls != 1 {
		t.Fatalf("bodyful control status=%d enableCalls=%d", bodyResponse.Code, enableCalls)
	}
}

func TestWebMutationMapsTypedControllerErrors(t *testing.T) {
	for _, tc := range []struct {
		code    string
		want    int
		webCode string
	}{
		{code: "invalid_request", want: http.StatusBadRequest, webCode: "invalid_request"},
		{code: "precondition_failed", want: http.StatusPreconditionFailed, webCode: "precondition_failed"},
		{code: "conflict", want: http.StatusConflict, webCode: "conflict"},
		{code: "not_found", want: http.StatusNotFound, webCode: "not_found"},
		{code: "method_not_found", want: http.StatusNotImplemented, webCode: "unsupported_operation"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			handler := newMutationTestHandler(t)
			handler.enableDeviceWatch = func(context.Context) (api.DeviceWatchControlResult, error) {
				return api.DeviceWatchControlResult{}, fmtControllerError(tc.code)
			}
			request := authenticatedRequest(http.MethodPost, "http://127.0.0.1:43821/api/device-watch/enable", nil)
			request.Header.Set("Origin", "http://127.0.0.1:43821")
			request.Header.Set(webCSRFHeader, testCSRFToken)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want || !strings.Contains(response.Body.String(), `"error":"`+tc.webCode+`"`) {
				t.Fatalf("status=%d want=%d body=%s", response.Code, tc.want, response.Body.String())
			}
		})
	}

	handler := newMutationTestHandler(t)
	handler.enableDeviceWatch = func(context.Context) (api.DeviceWatchControlResult, error) {
		return api.DeviceWatchControlResult{}, errors.New("transport offline")
	}
	request := authenticatedRequest(http.MethodPost, "http://127.0.0.1:43821/api/device-watch/enable", nil)
	request.Header.Set("Origin", "http://127.0.0.1:43821")
	request.Header.Set(webCSRFHeader, testCSRFToken)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"error":"controller_unavailable"`) {
		t.Fatalf("transport error response: status=%d body=%s", response.Code, response.Body.String())
	}
}

func fmtControllerError(code string) error {
	return &localapi.ResponseError{Code: code, Message: "test controller message"}
}

func TestWebMutationRefusesDuplicateSecurityHeaders(t *testing.T) {
	handler := newMutationTestHandler(t)
	for _, test := range []struct {
		name  string
		setup func(*http.Request)
	}{
		{name: "second origin", setup: func(r *http.Request) { r.Header.Add("Origin", "http://evil.example") }},
		{name: "second matching origin", setup: func(r *http.Request) { r.Header.Add("Origin", "http://"+handler.expectedHost) }},
		{name: "second csrf value", setup: func(r *http.Request) { r.Header.Add(webCSRFHeader, "wrong") }},
		{name: "second matching csrf value", setup: func(r *http.Request) { r.Header.Add(webCSRFHeader, testCSRFToken) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := authenticatedRequest(http.MethodPost, "http://"+handler.expectedHost+"/api/device-watch/enable", nil)
			r.Header.Set("Origin", "http://"+handler.expectedHost)
			r.Header.Set(webCSRFHeader, testCSRFToken)
			test.setup(r)
			w := httptest.NewRecorder()
			if handler.authorizeMutation(w, r) || w.Code != http.StatusForbidden {
				t.Fatalf("authorizeMutation with %s = allowed, status %d", test.name, w.Code)
			}
		})
	}
	// The same request with one of each is allowed.
	r := authenticatedRequest(http.MethodPost, "http://"+handler.expectedHost+"/api/device-watch/enable", nil)
	r.Header.Set("Origin", "http://"+handler.expectedHost)
	r.Header.Set(webCSRFHeader, testCSRFToken)
	if !handler.authorizeMutation(httptest.NewRecorder(), r) {
		t.Fatal("a request with one origin and one CSRF value was refused")
	}
}

func TestWebSessionAndReadsRefuseDuplicateOrigins(t *testing.T) {
	handler := newMutationTestHandler(t)
	read := authenticatedRequest(http.MethodGet, "http://"+handler.expectedHost+"/api/status", nil)
	read.Header.Add("Origin", "http://"+handler.expectedHost)
	read.Header.Add("Origin", "http://evil.example")
	if handler.requestAuthorityAllowed(read) {
		t.Fatal("a read with two Origin headers was allowed")
	}
	session := httptest.NewRequest(http.MethodPost, "http://"+handler.expectedHost+"/api/session", strings.NewReader(`{"bootstrap":"`+testBootstrapToken+`"}`))
	session.Header.Set("Content-Type", "application/json")
	session.Header.Add("Origin", "http://"+handler.expectedHost)
	session.Header.Add("Origin", "http://"+handler.expectedHost)
	w := httptest.NewRecorder()
	handler.handleSession(w, session)
	if w.Code != http.StatusForbidden {
		t.Fatalf("session bootstrap with two Origin headers = %d, want 403", w.Code)
	}
}

func TestWebRefusesDuplicateSessionCookiesAndContentTypes(t *testing.T) {
	handler := newMutationTestHandler(t)
	for _, second := range []string{testSessionToken, "stale"} {
		r := authenticatedRequest(http.MethodGet, "http://"+handler.expectedHost+"/api/status", nil)
		r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: second})
		if handler.authenticated(r) {
			t.Fatalf("a request with two session cookies (second %q) authenticated", second)
		}
	}
	// A malformed second entry, which Go's cookie parser drops, still counts.
	r := authenticatedRequest(http.MethodGet, "http://"+handler.expectedHost+"/api/status", nil)
	r.Header.Set("Cookie", r.Header.Get("Cookie")+`; cozysoc_session="unterminated`)
	if handler.authenticated(r) {
		t.Fatal("a request with a valid and a malformed session cookie authenticated")
	}
	// The same, with the malformed entry in a second Cookie header.
	r = authenticatedRequest(http.MethodGet, "http://"+handler.expectedHost+"/api/status", nil)
	r.Header.Add("Cookie", `cozysoc_session="unterminated`)
	if handler.authenticated(r) {
		t.Fatal("a malformed session cookie in a second Cookie header was not counted")
	}
	if !handler.authenticated(authenticatedRequest(http.MethodGet, "http://"+handler.expectedHost+"/api/status", nil)) {
		t.Fatal("a request with one session cookie did not authenticate")
	}
	for _, test := range []struct {
		values []string
		want   bool
	}{
		{values: []string{"application/json"}, want: true},
		{values: []string{"application/json; charset=utf-8"}, want: true},
		{values: []string{"application/json", "text/plain"}},
		{values: []string{"application/json, text/plain"}},
		{values: []string{"application/json-patch+json"}},
		{values: nil},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		for _, value := range test.values {
			r.Header.Add("Content-Type", value)
		}
		if got := isJSONRequest(r); got != test.want {
			t.Fatalf("isJSONRequest(%q) = %v, want %v", test.values, got, test.want)
		}
	}
}
