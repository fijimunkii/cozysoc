package main

import (
	"bufio"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var webReadyLinePattern = regexp.MustCompile(`^cozysoc web ready: http://127\.0\.0\.1:43821/#bootstrap=([A-Za-z0-9_-]{43})$`)

// runWebParent serves the given parent input and returns the ready lines it
// printed and whether it stopped the web process.
func runWebParent(t *testing.T, h *webHandler, input io.Reader) (lines []string, stopped bool) {
	t.Helper()
	var (
		out  strings.Builder
		mu   sync.Mutex
		done = make(chan struct{})
	)
	go func() {
		serveWebParent(input, writerFunc(func(p []byte) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			return out.Write(p)
		}), h, func() { stopped = true })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serveWebParent did not return at end of input")
	}
	mu.Lock()
	defer mu.Unlock()
	scanner := bufio.NewScanner(strings.NewReader(out.String()))
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	return lines, stopped
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestWebParentMintsANewOneTimeBootstrap(t *testing.T) {
	h := newWebHandler("127.0.0.1:43821", t.TempDir(), testBootstrapToken, testSessionToken, nil)
	if !h.consumeBootstrap(testBootstrapToken) {
		t.Fatal("initial bootstrap was not accepted")
	}
	lines, stopped := runWebParent(t, h, strings.NewReader("hello\nnew-bootstrap\r\nnew-bootstrap\n"))
	if !stopped {
		t.Fatal("end of parent input did not stop the web process")
	}
	if len(lines) != 2 {
		t.Fatalf("ready lines = %q, want one per request and none for other input", lines)
	}
	var tokens []string
	for _, line := range lines {
		match := webReadyLinePattern.FindStringSubmatch(line)
		if match == nil {
			t.Fatalf("ready line %q does not have the printed format", line)
		}
		tokens = append(tokens, match[1])
	}
	if tokens[0] == tokens[1] || tokens[0] == testBootstrapToken {
		t.Fatalf("bootstrap values were reused: %q", tokens)
	}
	if h.consumeBootstrap(tokens[0]) {
		t.Fatal("a replaced bootstrap value still works")
	}
	if !h.consumeBootstrap(tokens[1]) {
		t.Fatal("the newest bootstrap value did not work")
	}
	if h.consumeBootstrap(tokens[1]) {
		t.Fatal("the new bootstrap value worked twice")
	}
	if h.sessionToken != testSessionToken {
		t.Fatal("a new bootstrap changed the session established browsers hold")
	}
}

func TestWebParentStopsOnEndOfInputOrAnOverlongLine(t *testing.T) {
	h := newWebHandler("127.0.0.1:43821", t.TempDir(), testBootstrapToken, testSessionToken, nil)
	if lines, stopped := runWebParent(t, h, strings.NewReader("")); !stopped || len(lines) != 0 {
		t.Fatalf("empty input: lines %q, stopped %v", lines, stopped)
	}
	long := strings.Repeat("x", maxWebParentLineBytes+1) + "\nnew-bootstrap\n"
	if lines, stopped := runWebParent(t, h, strings.NewReader(long)); !stopped || len(lines) != 0 {
		t.Fatalf("overlong line: lines %q, stopped %v", lines, stopped)
	}
	if !h.consumeBootstrap(testBootstrapToken) {
		t.Fatal("ignored input changed the bootstrap value")
	}
}
