package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	mustContain("install", output, fmt.Sprintf("pid %d, the process launchd reports", first), definition, stateDir)
	assertMode(t, definition, 0o600)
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
