//go:build linux || darwin

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type processWebPauses struct {
	RecordedSince time.Time `json:"recorded_since"`
	GapCount      uint64    `json:"gap_count"`
	LastPause     *struct {
		StartedAt time.Time `json:"started_at"`
		EndedAt   time.Time `json:"ended_at"`
		GapCount  uint64    `json:"gap_count"`
		PausedMS  int64     `json:"paused_ms"`
		Truncated bool      `json:"truncated"`
	} `json:"last_pause"`
}

type processHealthGaps struct {
	GapCount uint64 `json:"gap_count"`
}

// controllerStopDuration is how long the controller is kept stopped after the
// stop was confirmed. It is longer than the six seconds without a health tick
// that the controller records as a gap.
const controllerStopDuration = 7 * time.Second

// The controller is stopped with SIGSTOP for longer than its gap threshold and
// continued. Both clocks the controller measures gaps with on these platforms
// advance while a process is stopped, so the stop is a known positive gap. The
// pause must then be readable through the real socket and the web route. This
// is a stopped process, not a host sleep: no sleep/resume cycle is exercised.
//
// The host may be loaded, so the test does not assume when a signal takes
// effect, that the stop is the only gap, or that its own wall clock and the
// controller's time labels agree closely. The evidence is the count and the
// measured length: the stop is timed from the first read the web route could
// not answer to the reading taken before SIGCONT, and the test waits for a
// record with more gaps than before whose latest pause holds at least that
// long. Gaps a loaded host adds are grouped into the same pause.
func TestWebProcessReportsControllerPause(t *testing.T) {
	binary := os.Getenv(e2eBinaryEnv)
	if binary == "" {
		t.Skipf("set %s to a built cozysoc binary to run process E2E", e2eBinaryEnv)
	}
	uiDir := os.Getenv(e2eUIDirEnv)
	if uiDir == "" {
		t.Skipf("set %s to a built UI directory to run web process E2E", e2eUIDirEnv)
	}
	absoluteBinary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	absoluteUI, err := filepath.Abs(uiDir)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(shortProcessTempDir(t), "state")

	controller := startController(t, absoluteBinary, stateDir)
	waitForReady(t, absoluteBinary, stateDir, controller)
	controllerSecret := readSecret(t, stateDir)
	web := startWeb(t, absoluteBinary, stateDir, absoluteUI)
	rootURL, origin, bootstrap := parseWebReadyURL(t, waitForWebReady(t, web))
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Longer than the web process waits for the controller, so that a read
	// made while the controller is stopped is answered by the web process.
	client := &http.Client{Timeout: 10 * time.Second, Jar: jar}
	sessionRequest, err := http.NewRequest(http.MethodPost, rootURL+"api/session", strings.NewReader(`{"bootstrap":"`+bootstrap+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	sessionRequest.Header.Set("Content-Type", "application/json")
	sessionRequest.Header.Set("Origin", origin)
	sessionResponse, err := client.Do(sessionRequest)
	if err != nil {
		t.Fatalf("establish web session: %v\n%s", err, web.logs())
	}
	_, _ = io.Copy(io.Discard, sessionResponse.Body)
	_ = sessionResponse.Body.Close()
	if sessionResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("web session status = %d, want 204", sessionResponse.StatusCode)
	}
	parsedRoot, err := url.Parse(rootURL)
	if err != nil {
		t.Fatal(err)
	}
	cookies := jar.Cookies(parsedRoot)
	if len(cookies) != 1 || cookies[0].Value == "" {
		t.Fatalf("unexpected browser session cookies: %+v", cookies)
	}
	webSession := cookies[0].Value

	// A read that gets no HTTP answer at all reports status 0 and the error as
	// its body. Each polling loop retries it within its own deadline, as it
	// does a 503; it never counts as the controller being stopped.
	readPauses := func() (int, []byte) {
		t.Helper()
		response, err := client.Get(rootURL + "api/controller/pauses")
		if err != nil {
			t.Logf("read web controller pauses: %v", err)
			return 0, []byte(err.Error())
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("controller pauses Cache-Control = %q", response.Header.Get("Cache-Control"))
		}
		for _, forbidden := range []string{controllerSecret, bootstrap, webSession, `"state"`, `"last_tick_at"`, `"last_gap_at"`, `"pid"`} {
			if strings.Contains(string(body), forbidden) {
				t.Fatalf("web controller pauses exposed forbidden detail %q: %s", forbidden, body)
			}
		}
		return response.StatusCode, body
	}
	decodePauses := func(body []byte) processWebPauses {
		t.Helper()
		var pauses processWebPauses
		if err := json.Unmarshal(body, &pauses); err != nil {
			t.Fatalf("decode web controller pauses: %v: %s", err, body)
		}
		if pauses.RecordedSince.IsZero() || (pauses.GapCount == 0) != (pauses.LastPause == nil) {
			t.Fatalf("inconsistent web controller pauses: %s", body)
		}
		if pause := pauses.LastPause; pause != nil && (!pause.StartedAt.Before(pause.EndedAt) || pause.StartedAt.Before(pauses.RecordedSince) ||
			pause.GapCount < 1 || pause.GapCount > pauses.GapCount || pause.PausedMS <= 0 ||
			time.Duration(pause.PausedMS)*time.Millisecond > pause.EndedAt.Sub(pause.StartedAt)+time.Millisecond) {
			t.Fatalf("impossible pause bounds: %s", body)
		}
		return pauses
	}

	unanswered := func(status int, body []byte) bool {
		t.Helper()
		if status != http.StatusServiceUnavailable {
			return false
		}
		// The route must not answer with a record while it cannot read one.
		if strings.Contains(string(body), "gap_count") || strings.Contains(string(body), "recorded_since") {
			t.Fatalf("unavailable controller pauses carried a record: %s", body)
		}
		return true
	}

	// The record before the stop. A gap is possible before it on a loaded host,
	// and so is a read the controller does not answer in time, so the first
	// readable record is waited for and nothing is assumed about its count.
	var before processWebPauses
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		status, body := readPauses()
		if status == http.StatusOK {
			before = decodePauses(body)
			break
		}
		if (status != 0 && !unanswered(status, body)) || time.Now().After(deadline) {
			t.Fatalf("no readable pause record before the stop: status=%d body=%s\n%s\n%s", status, body, controller.logs(), web.logs())
		}
	}

	if err := controller.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatalf("stop controller: %v", err)
	}
	continued := false
	t.Cleanup(func() {
		if !continued {
			_ = controller.cmd.Process.Signal(syscall.SIGCONT)
		}
	})
	// The stop is confirmed by its effect, not by waiting: the web route
	// answers 503 once the controller no longer answers the socket. A read the
	// controller still answered is a later record from before the stop.
	var stopConfirmed time.Time
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		status, body := readPauses()
		if status == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("the web route gave no answer after SIGSTOP: %s\n%s", body, web.logs())
			}
			continue
		}
		if unanswered(status, body) {
			stopConfirmed = time.Now()
			break
		}
		if status != http.StatusOK || time.Now().After(deadline) {
			t.Fatalf("the controller still answered after SIGSTOP: status=%d body=%s", status, body)
		}
		before = decodePauses(body)
	}
	time.Sleep(controllerStopDuration)
	// Read before the signal: the controller cannot have run again earlier.
	continueSent := time.Now()
	if err := controller.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatalf("continue controller: %v", err)
	}
	continued = true
	// The controller was stopped for at least this long, on this process's
	// monotonic clock. The gap it records is longer: it runs from the last
	// tick before the stop to the first tick or health read after it.
	stopped := continueSent.Sub(stopConfirmed)
	if stopped < controllerStopDuration {
		t.Fatalf("the stop was timed as %s", stopped)
	}

	// Once the controller runs again, its ticker's next tick or a health read,
	// whichever comes first, records the gap; the test does not assume which.
	// A health read records it if the ticker has not, so no record read after
	// the stop may lack it: the controller was stopped for longer than the gap
	// threshold. This is the read a page makes as the computer wakes.
	var after processWebPauses
	var body []byte
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		var status int
		status, body = readPauses()
		if status == http.StatusOK {
			after = decodePauses(body)
			if after.GapCount <= before.GapCount {
				t.Fatalf("a record read after the stop counts no new gap (%d before): %s", before.GapCount, body)
			}
			if after.LastPause != nil && after.LastPause.PausedMS >= stopped.Milliseconds() {
				break
			}
		} else if status != 0 && !unanswered(status, body) {
			t.Fatalf("controller pauses HTTP status = %d body=%s", status, body)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no pause of at least %s was reported after the stop (%d gaps before it): status=%d body=%s\n%s",
				stopped, before.GapCount, status, body, controller.logs())
		}
	}
	t.Logf("a stop of at least %s after %d earlier gaps was reported as %s", stopped, before.GapCount, strings.TrimSpace(string(body)))

	// The native read counts at least as many gaps; more can follow on a loaded
	// host. Like the web reads it is retried, within the same bound, when the
	// controller does not answer in time.
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		health, output, err := tryCLIHealthGaps(absoluteBinary, stateDir)
		if err == nil {
			if health.GapCount < after.GapCount {
				t.Fatalf("native health after the stop: %+v, web: %s", health, body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native health after the stop: %v: %s\n%s", err, output, controller.logs())
		}
	}
}

// tryCLIHealthGaps runs the native health command once, with the same
// three-second bound as runCLIJSON, and reports a failure instead of ending
// the test.
func tryCLIHealthGaps(binary, stateDir string) (processHealthGaps, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, binary, "health", "--state-dir", stateDir).CombinedOutput()
	var health processHealthGaps
	if err == nil {
		err = json.Unmarshal(output, &health)
	}
	return health, output, err
}
