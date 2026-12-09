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
	"github.com/fijimunkii/cozysoc/internal/controller/attachment"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

const testAutomaticToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func nativeAutomaticReview() api.AutomaticReview {
	return api.AutomaticReview{SchemaVersion: 1, Token: testAutomaticToken, ExpiresAt: time.Now().Add(55 * time.Second).UTC(),
		ScopeID: "scope.home", InterfaceName: "en0", Prefixes: []string{"192.168.1.0/24", "fe80::/64"}, Gateway: "192.168.1.1",
		IntervalSeconds: 900, Disclosure: []string{"private controller prose"}}
}

type automaticControlFake struct {
	review     api.AutomaticReview
	reviewErr  error
	reviews    int
	confirmed  []string
	confirmErr error
	revokes    int
	revokeErr  error
	status     api.AutomaticStatus
	current    *api.AutomaticStatus
	asked      []api.AutomaticReviewParams
}

func automaticControlHandler(t *testing.T, fake *automaticControlFake) *webHandler {
	t.Helper()
	h := newMutationTestHandler(t)
	h.loadAutomaticReview = func(ctx context.Context, params api.AutomaticReviewParams) (api.AutomaticReview, error) {
		fake.reviews++
		fake.asked = append(fake.asked, params)
		return fake.review, fake.reviewErr
	}
	h.loadAutomaticStatus = func(context.Context) (api.AutomaticStatus, error) {
		if fake.current != nil {
			return *fake.current, nil
		}
		return api.AutomaticStatus{SchemaVersion: 1, State: "off"}, nil
	}
	h.confirmAutomatic = func(ctx context.Context, token string) (api.AutomaticStatus, error) {
		fake.confirmed = append(fake.confirmed, token)
		return fake.status, fake.confirmErr
	}
	h.revokeAutomatic = func(ctx context.Context) (api.AutomaticStatus, error) {
		fake.revokes++
		return fake.status, fake.revokeErr
	}
	return h
}

func automaticPost(t *testing.T, h *webHandler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, gatewayWebRequest("/api/network-quality/automatic/"+path, body))
	return w
}

func automaticReviewID(t *testing.T, h *webHandler) string {
	t.Helper()
	w := automaticPost(t, h, "review", `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("review %d: %s", w.Code, w.Body.String())
	}
	var review webAutomaticReview
	if err := json.Unmarshal(w.Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	return review.ReviewID
}

func TestWebAutomaticReviewKeepsTheTokenInTheWebProcess(t *testing.T) {
	fake := &automaticControlFake{review: nativeAutomaticReview()}
	h := automaticControlHandler(t, fake)
	w := automaticPost(t, h, "review", `{}`)
	body := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("review %d: %s", w.Code, body)
	}
	for _, forbidden := range []string{testAutomaticToken, "scope.home", "scope_id", "token", "prose", "disclosure"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("review leaked %s: %s", forbidden, body)
		}
	}
	var review webAutomaticReview
	if json.Unmarshal(w.Body.Bytes(), &review) != nil || review.Gateway != "192.168.1.1" || review.IntervalMinutes != 15 ||
		review.InterfaceName != "en0" || len(review.Prefixes) != 2 || !webGatewayReviewIDPattern.MatchString(review.ReviewID) {
		t.Fatalf("review = %+v", review)
	}
	// A second review while one is pending is refused without asking the controller.
	if w := automaticPost(t, h, "review", `{}`); w.Code != http.StatusConflict || fake.reviews != 1 {
		t.Fatalf("second review %d after %d controller reviews", w.Code, fake.reviews)
	}
}

func TestWebAutomaticApprovalUsesTheReviewOnce(t *testing.T) {
	fake := &automaticControlFake{review: nativeAutomaticReview(), status: automaticStatusFixture()}
	h := automaticControlHandler(t, fake)
	id := automaticReviewID(t, h)
	w := automaticPost(t, h, "confirm", `{"review_id":"`+id+`","approve":true}`)
	if w.Code != http.StatusOK || len(fake.confirmed) != 1 || fake.confirmed[0] != testAutomaticToken {
		t.Fatalf("confirm %d: %s (%v)", w.Code, w.Body.String(), fake.confirmed)
	}
	var decision webAutomaticDecision
	if json.Unmarshal(w.Body.Bytes(), &decision) != nil || decision.Outcome != "approved" || decision.Status == nil || decision.Status.State != "on" {
		t.Fatalf("decision = %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "automatic-checks.0123") {
		t.Fatal("decision leaked the authorization ID")
	}
	if w := automaticPost(t, h, "confirm", `{"review_id":"`+id+`","approve":true}`); w.Code != http.StatusConflict || len(fake.confirmed) != 1 {
		t.Fatalf("replayed review %d, %d confirms", w.Code, len(fake.confirmed))
	}
}

func TestWebAutomaticDeclineAndBadDecisionsSendNothing(t *testing.T) {
	fake := &automaticControlFake{review: nativeAutomaticReview(), status: automaticStatusFixture()}
	h := automaticControlHandler(t, fake)
	id := automaticReviewID(t, h)
	for _, body := range []string{`{"review_id":"` + id + `"}`, `{"review_id":"short","approve":true}`, `{"review_id":"` + id + `","approve":true,"token":"x"}`, `{}`} {
		if w := automaticPost(t, h, "confirm", body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	other := strings.Repeat("A", 43)
	if w := automaticPost(t, h, "confirm", `{"review_id":"`+other+`","approve":true}`); w.Code != http.StatusConflict {
		t.Fatalf("unknown review: %d", w.Code)
	}
	w := automaticPost(t, h, "confirm", `{"review_id":"`+id+`","approve":false}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"declined"`) || len(fake.confirmed) != 0 {
		t.Fatalf("decline %d: %s (%d confirms)", w.Code, w.Body.String(), len(fake.confirmed))
	}
}

func TestWebAutomaticReviewRejectsWhatTheControllerCouldNotIssue(t *testing.T) {
	for name, edit := range map[string]func(*api.AutomaticReview){
		"schema":          func(r *api.AutomaticReview) { r.SchemaVersion = 2 },
		"short token":     func(r *api.AutomaticReview) { r.Token = "abc" },
		"no scope":        func(r *api.AutomaticReview) { r.ScopeID = "" },
		"resolver":        func(r *api.AutomaticReview) { r.Resolver = &api.AutomaticResolverDisclosure{} },
		"interval":        func(r *api.AutomaticReview) { r.IntervalSeconds = 60 },
		"interface":       func(r *api.AutomaticReview) { r.InterfaceName = "<img>" },
		"expired":         func(r *api.AutomaticReview) { r.ExpiresAt = time.Now().Add(-time.Second) },
		"long-lived":      func(r *api.AutomaticReview) { r.ExpiresAt = time.Now().Add(time.Hour) },
		"public gateway":  func(r *api.AutomaticReview) { r.Gateway = "8.8.8.8" },
		"outside prefix":  func(r *api.AutomaticReview) { r.Gateway = "10.0.0.1" },
		"no prefixes":     func(r *api.AutomaticReview) { r.Prefixes = nil },
		"unmasked prefix": func(r *api.AutomaticReview) { r.Prefixes = []string{"192.168.1.1/24"} },
	} {
		t.Run(name, func(t *testing.T) {
			r := nativeAutomaticReview()
			edit(&r)
			if _, err := projectWebAutomaticReview(r, api.AutomaticReviewParams{}, time.Now()); err == nil {
				t.Fatal("accepted an invalid review")
			}
			h := automaticControlHandler(t, &automaticControlFake{review: r})
			if w := automaticPost(t, h, "review", `{}`); w.Code != http.StatusServiceUnavailable || h.automaticReview != nil {
				t.Fatalf("review %d kept=%v", w.Code, h.automaticReview != nil)
			}
		})
	}
}

func TestWebAutomaticErrorsMapToFixedCodes(t *testing.T) {
	native := func(code string) error {
		return &localapi.ResponseError{Code: code, Message: "private controller message"}
	}
	for _, tc := range []struct {
		name, path string
		fake       automaticControlFake
		want       int
		code       string
	}{
		{"not attached", "review", automaticControlFake{reviewErr: native(localapi.AutomaticNotAttached)}, 412, "not_attached"},
		{"already on", "review", automaticControlFake{reviewErr: native(localapi.AutomaticAlreadyOn)}, 409, "already_on"},
		{"unsupported", "review", automaticControlFake{reviewErr: native(localapi.AutomaticUnsupported)}, 503, "unsupported"},
		{"review failure", "review", automaticControlFake{reviewErr: errors.New("private")}, 503, "unavailable"},
		{"expired at controller", "confirm", automaticControlFake{confirmErr: native(localapi.AutomaticReviewExpired)}, 409, "review_expired"},
		{"changed", "confirm", automaticControlFake{confirmErr: native(localapi.AutomaticReviewChanged)}, 409, "review_changed"},
		{"already on", "confirm", automaticControlFake{confirmErr: native(localapi.AutomaticAlreadyOn)}, 409, "not_approved"},
		// Storage reports an insert it could not confirm the same way as a
		// refused one, so the approval may have been saved.
		{"inactive", "confirm", automaticControlFake{confirmErr: native(localapi.AutomaticInactive)}, 503, "status_unknown"},
		{"confirm unknown", "confirm", automaticControlFake{confirmErr: errors.New("private")}, 503, "status_unknown"},
		{"confirm bad status", "confirm", automaticControlFake{status: api.AutomaticStatus{SchemaVersion: 9}}, 503, "status_unknown"},
		{"not on", "off", automaticControlFake{revokeErr: native(localapi.AutomaticNotOn)}, 409, "not_on"},
		{"stop incomplete", "off", automaticControlFake{revokeErr: native(localapi.AutomaticStopIncomplete)}, 503, "stop_incomplete"},
		{"off unknown", "off", automaticControlFake{revokeErr: errors.New("private")}, 503, "status_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := tc.fake
			if tc.path == "confirm" {
				fake.review = nativeAutomaticReview()
			}
			h := automaticControlHandler(t, &fake)
			body := `{}`
			if tc.path == "confirm" {
				body = `{"review_id":"` + automaticReviewID(t, h) + `","approve":true}`
			}
			w := automaticPost(t, h, tc.path, body)
			if w.Code != tc.want || !strings.Contains(w.Body.String(), `"`+tc.code+`"`) || strings.Contains(w.Body.String(), "private") {
				t.Fatalf("%d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestWebAutomaticOffReturnsTheNewStatus(t *testing.T) {
	fake := &automaticControlFake{status: api.AutomaticStatus{SchemaVersion: 1, State: "off"}}
	h := automaticControlHandler(t, fake)
	w := automaticPost(t, h, "off", `{}`)
	if w.Code != http.StatusOK || w.Body.String() != `{"state":"off","resolver_included":false}`+"\n" || fake.revokes != 1 {
		t.Fatalf("off %d: %s", w.Code, w.Body.String())
	}
}

func TestWebAutomaticControlRequiresAMutationRequest(t *testing.T) {
	for _, path := range []string{"review", "confirm", "off"} {
		fake := &automaticControlFake{review: nativeAutomaticReview(), status: automaticStatusFixture()}
		h := automaticControlHandler(t, fake)
		for name, edit := range map[string]func(*http.Request){
			"no CSRF":      func(r *http.Request) { r.Header.Del(webCSRFHeader) },
			"cross origin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.test") },
			"GET":          func(r *http.Request) { r.Method = http.MethodGet },
			"query":        func(r *http.Request) { r.URL.RawQuery = "x=1" },
			"no JSON":      func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		} {
			r := gatewayWebRequest("/api/network-quality/automatic/"+path, `{}`)
			edit(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code < 400 {
				t.Fatalf("%s %s: %d", path, name, w.Code)
			}
		}
		if fake.reviews != 0 || len(fake.confirmed) != 0 || fake.revokes != 0 {
			t.Fatalf("%s: a refused request reached the controller", path)
		}
	}
}

// The routes' real path: the web process calls the controller's native
// methods over its socket, and the controller's error codes reach the browser.
// A controller without automatic checks refuses each one as unsupported.
func TestWebAutomaticControlReachesTheRealNativeMethods(t *testing.T) {
	h, _, _ := qualityFixture(t)
	dir := t.TempDir()
	server, err := localapi.NewServer(dir, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx) }()
	defer func() { cancel(); _ = server.Close(); <-done }()
	web := newMutationTestHandler(t)
	configureWebAutomaticControl(web, dir)
	for _, path := range []string{"review", "off"} {
		w := automaticPost(t, web, path, `{}`)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"unsupported"`) {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	native, err := localapi.NewClient(dir).CallWithParams(ctx, api.MethodAutomaticRevoke, struct{}{})
	var response *localapi.ResponseError
	if !errors.As(err, &response) || response.Code != localapi.AutomaticUnsupported {
		t.Fatalf("native revoke = %s, %v", native, err)
	}
}

func TestWebAutomaticExpiredReviewNeverReachesTheController(t *testing.T) {
	fake := &automaticControlFake{review: nativeAutomaticReview(), status: automaticStatusFixture()}
	h := automaticControlHandler(t, fake)
	id := automaticReviewID(t, h)
	h.automaticReviewMu.Lock()
	h.automaticReview.expiresAt = time.Now().Add(-time.Millisecond)
	h.automaticReviewMu.Unlock()
	if w := automaticPost(t, h, "confirm", `{"review_id":"`+id+`","approve":true}`); w.Code != http.StatusConflict || len(fake.confirmed) != 0 {
		t.Fatalf("expired review %d, %d confirms", w.Code, len(fake.confirmed))
	}
	// An expired review no longer blocks a new one.
	h.automaticReviewMu.Lock()
	h.automaticReview = &webAutomaticReviewState{id: id, token: testAutomaticToken, expiresAt: time.Now().Add(-time.Millisecond)}
	h.automaticReviewMu.Unlock()
	if automaticReviewID(t, h) == id {
		t.Fatal("reused the expired review ID")
	}
}

func TestAutomaticErrorsCarryStableCodes(t *testing.T) {
	for err, code := range map[error]string{
		errAutomaticActive:                localapi.AutomaticAlreadyOn,
		errAutomaticReview:                localapi.AutomaticReviewExpired,
		errAutomaticChanged:               localapi.AutomaticReviewChanged,
		errAutomaticNotActive:             localapi.AutomaticNotOn,
		errAutomaticStopped:               localapi.AutomaticStopIncomplete,
		errAutomaticUnsaved:               localapi.AutomaticStopIncomplete,
		attachment.ErrMismatch:            localapi.AutomaticNotAttached,
		storage.ErrAutomaticAuthorization: localapi.AutomaticInactive,
		errors.New("private"):             "",
	} {
		var public localapi.PublicError
		if !errors.As(publicAutomaticError(err), &public) || public.Code != code || strings.Contains(public.Message, "private") {
			t.Errorf("%v -> %+v, want code %q", err, public, code)
		}
	}
}
