package e2e

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Real launchd lifecycle for `cozysoc service`. It registers and removes the
// actual per-user agent, so it runs only when explicitly requested and never
// replaces a registration that already exists on the machine.
const e2eLaunchdEnv = "COZYSOC_E2E_LAUNCHD"

func TestServiceLaunchdLifecycle(t *testing.T) {
	binary := os.Getenv(e2eBinaryEnv)
	if binary == "" || os.Getenv(e2eLaunchdEnv) != "1" {
		t.Skipf("set %s and %s=1 to register a real launchd agent", e2eBinaryEnv, e2eLaunchdEnv)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	definition := filepath.Join(home, "Library", "LaunchAgents", "com.cozysoc.controller.plist")
	if _, err := os.Lstat(definition); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refusing to replace an existing Cozy SOC service registration at %s (%v)", definition, err)
	}
	// Darwin Unix-socket paths are short; the default per-user temp root is not.
	stateDir, err := os.MkdirTemp("/private/tmp", "czsvc-e2e.")
	if err != nil {
		t.Fatal(err)
	}
	service := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, binary, append([]string{"service"}, args...)...).CombinedOutput()
		return string(output), err
	}
	t.Cleanup(func() {
		if output, err := service("uninstall"); err != nil {
			t.Errorf("cleanup uninstall: %v: %s", err, output)
		}
		_ = os.RemoveAll(stateDir)
	})
	mustContain := func(step, output string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(output, want) {
				t.Fatalf("%s output missing %q:\n%s", step, want, output)
			}
		}
	}
	statusPID := func() (int, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, binary, "status", "--state-dir", stateDir).Output()
		var status controllerStatus
		if err != nil || json.Unmarshal(output, &status) != nil || status.PID <= 0 {
			return 0, false
		}
		return status.PID, true
	}

	output, err := service("install", "--state-dir", stateDir)
	if err != nil {
		t.Fatalf("install: %v: %s", err, output)
	}
	first, ok := statusPID()
	if !ok {
		t.Fatalf("controller did not answer after install:\n%s", output)
	}
	mustContain("install", output, fmt.Sprintf("pid %d, the process launchd reports", first), definition, stateDir, "gateway, resolver and HTTPS checks are enabled")
	assertMode(t, definition, 0o600)
	// The service enables the checks, and runs the controller app nested in
	// Cozy SOC.app when the bundle has one, so macOS can grant it Local Network
	// access.
	plist, err := os.ReadFile(definition)
	if err != nil {
		t.Fatal(err)
	}
	mustContain("definition", string(plist), "<string>--experimental-gateway-checks</string>\n    <string>--experimental-resolver-checks</string>\n    <string>--experimental-https-checks</string>\n  </array>")
	located := binary
	if !strings.Contains(binary, "/") {
		// exec finds a bare name on PATH, so the assertions must too.
		if found, err := exec.LookPath(binary); err == nil {
			located = found
		}
	}
	if absolute, err := filepath.Abs(located); err != nil {
		t.Fatal(err)
	} else if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		nested := filepath.Join("Contents", "Helpers", "Cozy SOC Controller.app", "Contents", "MacOS", "cozysoc")
		app := filepath.Join(filepath.Dir(resolved), "Cozy SOC.app")
		if inside, ok := strings.CutSuffix(resolved, string(filepath.Separator)+nested); ok && filepath.Base(inside) == "Cozy SOC.app" {
			app = inside
		}
		if _, err := os.Stat(app); err == nil {
			controller := filepath.Join(app, "Contents", "Helpers", "Cozy SOC Controller.app")
			var escaped strings.Builder
			_ = xml.EscapeText(&escaped, []byte(filepath.Join(app, nested)))
			mustContain("definition", string(plist), "<string>"+escaped.String()+"</string>\n    <string>serve</string>", "<key>AssociatedBundleIdentifiers</key>\n  <array>\n    <string>com.cozysoc.controller</string>")
			mustContain("install", output, "macOS app:  "+controller+" (com.cozysoc.controller), inside "+app)
		} else if !strings.Contains(string(plist), "AssociatedBundleIdentifiers") {
			mustContain("install", output, "No Cozy SOC.app was found")
		} else {
			t.Fatalf("definition names an app bundle that does not exist:\n%s", plist)
		}
	}
	// The controller, not launchd, owns the log: structured records in a private file.
	logPath := filepath.Join(home, "Library", "Logs", "cozysoc", "controller.log")
	assertMode(t, logPath, 0o600)
	if log, err := os.ReadFile(logPath); err != nil || !strings.Contains(string(log), `"msg":"controller_started"`) {
		t.Fatalf("controller log has no start record (%v):\n%s", err, log)
	}
	assertMode(t, filepath.Join(home, "Library", "Logs", "cozysoc", "controller.crash.log"), 0o600)

	output, err = service("status")
	if err != nil {
		t.Fatalf("status: %v: %s", err, output)
	}
	mustContain("status", output, fmt.Sprintf("launchd: loaded, pid %d", first), "the launchd-managed process", "not network coverage")

	// Closing the browser UI must not stop the installed service. Open and close
	// `cozysoc web` twice against the launchd-managed controller and check that
	// the same process keeps answering.
	uiDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte(`<!doctype html><div id="root"></div>`), 0o600); err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		readCoverageThroughWeb(t, binary, stateDir, uiDir)
		if pid, ok := statusPID(); !ok || pid != first {
			output, _ = service("status")
			t.Fatalf("closing web (round %d) changed the controller: pid %d answering=%v, want %d\n%s", round, pid, ok, first, output)
		}
	}

	// A crash right after start is the slow case: launchd waits out its
	// ten-second throttle before starting the replacement.
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	second := 0
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if pid, ok := statusPID(); ok && pid != first {
			second = pid
			break
		}
	}
	if second == 0 {
		output, _ = service("status")
		t.Fatalf("launchd did not restart the killed controller:\n%s", output)
	}
	output, err = service("status")
	if err != nil {
		t.Fatalf("status after restart: %v: %s", err, output)
	}
	mustContain("status after restart", output, fmt.Sprintf("launchd: loaded, pid %d", second), "the launchd-managed process")
	// A web UI opened after launchd's restart reaches the replacement controller.
	readCoverageThroughWeb(t, binary, stateDir, uiDir)
	if pid, ok := statusPID(); !ok || pid != second {
		t.Fatalf("closing web after restart changed the controller: pid %d answering=%v, want %d", pid, ok, second)
	}

	output, err = service("uninstall")
	if err != nil {
		t.Fatalf("uninstall: %v: %s", err, output)
	}
	mustContain("uninstall", output, "Removed the per-user launchd agent", stateDir)
	assertRemoved(t, definition)
	if err := syscall.Kill(second, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("controller pid %d still exists after uninstall: %v", second, err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "config.json")); err != nil {
		t.Fatalf("uninstall removed controller state: %v", err)
	}
	output, err = service("status", "--state-dir", stateDir)
	if err != nil {
		t.Fatalf("status after uninstall: %v: %s", err, output)
	}
	mustContain("status after uninstall", output, "not installed", "launchd: not loaded", "not answering")
}

// readCoverageThroughWeb starts `cozysoc web`, opens a browser session with its
// one-time bootstrap token, reads coverage through it and stops it with an
// interrupt, as closing the UI does.
func readCoverageThroughWeb(t *testing.T, binary, stateDir, uiDir string) {
	t.Helper()
	web := startWeb(t, binary, stateDir, uiDir)
	rootURL, origin, bootstrap := parseWebReadyURL(t, waitForWebReady(t, web))
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second, Jar: jar}
	request, err := http.NewRequest(http.MethodPost, rootURL+"api/session", strings.NewReader(`{"bootstrap":"`+bootstrap+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", origin)
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("establish web session: %v\n%s", err, web.logs())
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("web session status = %d, want 204\n%s", response.StatusCode, web.logs())
	}
	response, err = client.Get(rootURL + "api/coverage")
	if err != nil {
		t.Fatalf("read coverage through web: %v\n%s", err, web.logs())
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	var coverage processCoverageEnvelope
	if response.StatusCode != http.StatusOK || json.Unmarshal(body, &coverage) != nil || coverage.AsOf.IsZero() || len(coverage.Reports) == 0 {
		t.Fatalf("web coverage status=%d body=%s\n%s", response.StatusCode, body, web.logs())
	}
	stopWithInterrupt(t, web)
}
