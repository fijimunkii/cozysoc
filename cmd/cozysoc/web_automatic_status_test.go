package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

func automaticStatusFixture() api.AutomaticStatus {
	at := time.Date(2026, 12, 3, 21, 54, 9, 665314000, time.UTC)
	return api.AutomaticStatus{SchemaVersion: 1, State: "on", AuthorizationID: "automatic-checks.0123", ScopeID: "scope.home",
		Gateway: "192.168.1.1", LastCycleAt: &at, LastCycle: map[string]string{"gateway": "ran", "resolver": "not-included"}}
}

func TestWebAutomaticStatusBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, method, suffix, body, host, origin string
		auth                                     bool
		want                                     int
	}{
		{"read", "GET", "", "", "", "", true, 200},
		{"no session", "GET", "", "", "", "", false, 401},
		{"post", "POST", "", "", "", "", true, 405},
		{"query", "GET", "?state=off", "", "", "", true, 400},
		{"empty query", "GET", "?", "", "", "", true, 400},
		{"body", "GET", "", "{}", "", "", true, 400},
		{"host", "GET", "", "", "evil.test", "", true, 403},
		{"origin", "GET", "", "", "", "https://evil.test", true, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			h := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
			h.loadAutomaticStatus = func(ctx context.Context) (api.AutomaticStatus, error) {
				calls++
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > webRequestTimeout {
					t.Error("unbounded read")
				}
				return automaticStatusFixture(), nil
			}
			r := httptest.NewRequest(tc.method, "http://127.0.0.1:9000/api/network-quality/automatic"+tc.suffix, strings.NewReader(tc.body))
			if tc.auth {
				r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
			}
			if tc.host != "" {
				r.Host = tc.host
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if (calls == 1) != (tc.want == 200) {
				t.Fatalf("invalid request reached loader: %d calls", calls)
			}
			if tc.want == 200 {
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("status may be cached")
				}
				body := w.Body.String()
				for _, forbidden := range []string{"automatic-checks.0123", "scope.home", "authorization_id", "scope_id", "selection"} {
					if strings.Contains(body, forbidden) {
						t.Fatalf("leaked %s: %s", forbidden, body)
					}
				}
				if body != `{"state":"on","gateway":"192.168.1.1","resolver_included":false,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"not-included"}}`+"\n" {
					t.Fatalf("unexpected body %s", body)
				}
			}
		})
	}
}

func TestWebAutomaticStatusUnavailableNeverLeaksErrors(t *testing.T) {
	for _, mode := range []string{"missing", "error", "invalid", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			h := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
			if mode != "missing" {
				h.loadAutomaticStatus = func(context.Context) (api.AutomaticStatus, error) {
					if mode == "error" {
						return api.AutomaticStatus{}, errors.New("private-path secret")
					}
					return api.AutomaticStatus{}, nil
				}
			}
			r := httptest.NewRequest("GET", "http://127.0.0.1:9000/api/network-quality/automatic", nil)
			r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
			if mode == "canceled" {
				ctx, cancel := context.WithCancel(r.Context())
				cancel()
				r = r.WithContext(ctx)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 503 || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "secret") {
				t.Fatalf("unsafe error: %s", w.Body.String())
			}
		})
	}
}

func TestWebAutomaticStatusProjectsEveryState(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*api.AutomaticStatus)
		want string
	}{
		"off": {func(s *api.AutomaticStatus) { *s = api.AutomaticStatus{SchemaVersion: 1, State: "off"} }, `{"state":"off","resolver_included":false}`},
		"no controller support": {func(s *api.AutomaticStatus) {
			*s = api.AutomaticStatus{SchemaVersion: 1, State: "off", Reason: "unavailable"}
		}, `{"state":"off","reason":"unavailable","resolver_included":false}`},
		"not attached": {func(s *api.AutomaticStatus) { s.State, s.Reason = "paused", "not-attached" },
			`{"state":"paused","reason":"not-attached","gateway":"192.168.1.1","resolver_included":false,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"not-included"}}`},
		"unreadable storage": {func(s *api.AutomaticStatus) {
			*s = api.AutomaticStatus{SchemaVersion: 1, State: "paused", Reason: "storage-unavailable"}
		}, `{"state":"paused","reason":"storage-unavailable","resolver_included":false}`},
		"stop not saved": {func(s *api.AutomaticStatus) {
			s.State, s.Reason = "stopped", "turning off did not finish; turn off again"
		},
			`{"state":"stopped","reason":"stop-incomplete","gateway":"192.168.1.1","resolver_included":false,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"not-included"}}`},
		"resolver included, no cycle yet": {func(s *api.AutomaticStatus) {
			s.ResolverSelectionID, s.LastCycleAt, s.LastCycle = "selection.0123456789abcdef0123456789abcdef", nil, nil
		}, `{"state":"on","gateway":"192.168.1.1","resolver_included":true}`},
		"storage paused with an authorization": {func(s *api.AutomaticStatus) { s.State, s.Reason = "paused", "storage-unavailable" },
			`{"state":"paused","reason":"storage-unavailable","gateway":"192.168.1.1","resolver_included":false,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"not-included"}}`},
		"clock paused": {func(s *api.AutomaticStatus) { s.State, s.Reason = "paused", "clock-unavailable" },
			`{"state":"paused","reason":"clock-unavailable","gateway":"192.168.1.1","resolver_included":false,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"not-included"}}`},
		"gateway disabled": {func(s *api.AutomaticStatus) { s.LastCycle["gateway"] = "disabled" },
			`{"state":"on","gateway":"192.168.1.1","resolver_included":false,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"disabled","resolver":"not-included"}}`},
		"resolver ran": {func(s *api.AutomaticStatus) {
			s.ResolverSelectionID, s.LastCycle = "selection.0123456789abcdef0123456789abcdef", map[string]string{"gateway": "ran", "resolver": "ran"}
		}, `{"state":"on","gateway":"192.168.1.1","resolver_included":true,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"ran"}}`},
		"resolver disabled": {func(s *api.AutomaticStatus) {
			s.ResolverSelectionID, s.LastCycle = "selection.0123456789abcdef0123456789abcdef", map[string]string{"gateway": "ran", "resolver": "disabled"}
		}, `{"state":"on","gateway":"192.168.1.1","resolver_included":true,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"ran","resolver":"disabled"}}`},
		"resolver skipped": {func(s *api.AutomaticStatus) {
			s.ResolverSelectionID, s.LastCycle = "selection.0123456789abcdef0123456789abcdef", map[string]string{"gateway": "skipped", "resolver": "skipped"}
		}, `{"state":"on","gateway":"192.168.1.1","resolver_included":true,"last_cycle_at":"2026-12-03T21:54:09.665314Z","last_cycle":{"gateway":"skipped","resolver":"skipped"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			s := automaticStatusFixture()
			tc.edit(&s)
			out, err := projectWebAutomaticStatus(s)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(out)
			if string(raw) != tc.want {
				t.Fatalf("got %s", raw)
			}
		})
	}
}

func TestWebAutomaticStatusRejectsContradictions(t *testing.T) {
	for name, edit := range map[string]func(*api.AutomaticStatus){
		"schema":                 func(s *api.AutomaticStatus) { s.SchemaVersion = 2 },
		"unknown state":          func(s *api.AutomaticStatus) { s.State = "healthy" },
		"reason while on":        func(s *api.AutomaticStatus) { s.Reason = "not-attached" },
		"unknown pause":          func(s *api.AutomaticStatus) { s.State, s.Reason = "paused", "<script>" },
		"pause without reason":   func(s *api.AutomaticStatus) { s.State = "paused" },
		"stopped without reason": func(s *api.AutomaticStatus) { s.State = "stopped" },
		"off with details":       func(s *api.AutomaticStatus) { s.State = "off" },
		"off with odd reason": func(s *api.AutomaticStatus) {
			*s = api.AutomaticStatus{SchemaVersion: 1, State: "off", Reason: "private"}
		},
		"no authorization":        func(s *api.AutomaticStatus) { s.AuthorizationID = "" },
		"no scope":                func(s *api.AutomaticStatus) { s.ScopeID = "" },
		"public gateway":          func(s *api.AutomaticStatus) { s.Gateway = "8.8.8.8" },
		"hostile gateway":         func(s *api.AutomaticStatus) { s.Gateway = "<img>" },
		"bad selection":           func(s *api.AutomaticStatus) { s.ResolverSelectionID = "Not Valid" },
		"time without cycle":      func(s *api.AutomaticStatus) { s.LastCycle = nil },
		"cycle without time":      func(s *api.AutomaticStatus) { s.LastCycleAt = nil },
		"extra layer":             func(s *api.AutomaticStatus) { s.LastCycle["https"] = "ran" },
		"missing layer":           func(s *api.AutomaticStatus) { delete(s.LastCycle, "resolver") },
		"unknown result":          func(s *api.AutomaticStatus) { s.LastCycle["gateway"] = "healthy" },
		"resolver ran unapproved": func(s *api.AutomaticStatus) { s.LastCycle["resolver"] = "ran" },
		"approved resolver not included": func(s *api.AutomaticStatus) {
			s.ResolverSelectionID = "selection.0123456789abcdef0123456789abcdef"
		},
		"zero time": func(s *api.AutomaticStatus) { s.LastCycleAt = &time.Time{} },
		"unreadable storage with details": func(s *api.AutomaticStatus) {
			*s = api.AutomaticStatus{SchemaVersion: 1, State: "paused", Reason: "storage-unavailable", ScopeID: "scope.home"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := automaticStatusFixture()
			edit(&s)
			if _, err := projectWebAutomaticStatus(s); err == nil {
				t.Fatal("accepted invalid status")
			}
		})
	}
}

// The route's real path: the web process calls the controller's native method
// over its socket. The native method takes an empty parameter object.
func TestWebAutomaticStatusReadsTheRealNativeMethod(t *testing.T) {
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
	web := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
	configureWebAutomaticStatus(web, dir)
	r := httptest.NewRequest("GET", "http://127.0.0.1:9000/api/network-quality/automatic", nil)
	r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
	w := httptest.NewRecorder()
	web.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != `{"state":"off","reason":"unavailable","resolver_included":false}`+"\n" {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// The last cycle belongs to the authorization that ran it. After checks are
// turned off and approved again with a different DNS choice, the new status
// carries no cycle until its own first one, and the browser can read it.
func TestStatusReportsOnlyTheCurrentAuthorizationsCycle(t *testing.T) {
	a := newAutomaticChecks(automaticDeps{})
	a.lastAt, a.last, a.lastAuth = time.Date(2026, 12, 3, 21, 54, 9, 0, time.UTC), map[string]string{"gateway": "ran", "resolver": "ran"}, "automatic-checks.old"
	current := storage.AutomaticAuthorization{ID: "automatic-checks.new", ScopeID: "scope.home", Gateway: netip.MustParseAddr("192.168.1.1")}
	status := projectAutomaticStatus(a.statusLocked(current, true))
	if status.LastCycleAt != nil || status.LastCycle != nil {
		t.Fatalf("reported an earlier authorization's cycle: %+v", status)
	}
	if _, err := projectWebAutomaticStatus(status); err != nil {
		t.Fatalf("browser rejected the status: %v", err)
	}
	a.lastAuth = current.ID
	a.last = map[string]string{"gateway": "ran", "resolver": "not-included"}
	status = projectAutomaticStatus(a.statusLocked(current, true))
	if status.LastCycle["gateway"] != "ran" || status.LastCycleAt == nil {
		t.Fatalf("lost the current authorization's cycle: %+v", status)
	}
	if _, err := projectWebAutomaticStatus(status); err != nil {
		t.Fatalf("browser rejected the status: %v", err)
	}
}
