package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// The routes' real path: the web process calls the controller's native list
// methods over its socket. Those methods take an empty parameter object and
// refuse a request that carries no parameters at all, so a loader that a fake
// stands in for proves nothing about the route against a real controller.
func TestWebSavedSelectionsReadTheRealNativeMethods(t *testing.T) {
	h, _, _ := httpsReviewHandler(t)
	resolverID := saveResolver(t, h)
	httpsID := saveHTTPS(t, h)
	// t.TempDir carries the test's name, which with the default macOS temporary
	// directory makes the socket path longer than a Unix socket address allows.
	dir, err := os.MkdirTemp("", "cz-sel-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server, err := localapi.NewServer(dir, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx) }()
	defer func() { cancel(); _ = server.Close(); <-done }()
	web := newWebHandler("127.0.0.1:9000", t.TempDir(), "bootstrap", "session", nil)
	configureWebResolverCheck(web, dir)
	configureWebHTTPSCheck(web, dir)
	for _, route := range []struct{ path, selection string }{
		{"/api/network-quality/resolver/selections", resolverID},
		{"/api/network-quality/https/selections", httpsID},
	} {
		t.Run(route.path, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9000"+route.path, nil)
			r.AddCookie(&http.Cookie{Name: webSessionCookie, Value: "session"})
			w := httptest.NewRecorder()
			web.ServeHTTP(w, r)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), route.selection) {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}
