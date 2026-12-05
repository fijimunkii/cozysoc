package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
)

// launchdHome is a short home directory, so the default state directory's
// socket path stays within the Unix socket limit.
func launchdHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cz-h-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", resolved)
	return resolved
}

type serveRun struct {
	cancel context.CancelFunc
	done   chan error
	client *localapi.Client
}

func startServe(t *testing.T, stateDir string, args ...string) *serveRun {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = output.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	run := &serveRun{cancel: cancel, done: make(chan error, 1), client: localapi.NewClient(stateDir)}
	go func() { run.done <- runServe(ctx, args, output, output) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-run.done:
		case <-time.After(15 * time.Second):
			t.Error("controller did not stop")
		}
	})
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := run.client.Call(context.Background(), api.MethodStatus); err == nil {
			return run
		}
		select {
		case err := <-run.done:
			run.done <- err
			t.Fatalf("controller exited before answering: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("controller did not answer")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r *serveRun) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.done:
		r.done <- err
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("controller did not stop")
		return nil
	}
}

func TestServeLaunchdUsesDefaultPathsKeepsStoredOptInsAndRestarts(t *testing.T) {
	if runtime.GOOS != "darwin" {
		if err := runServe(context.Background(), []string{"--launchd"}, os.Stderr, os.Stderr); err == nil || !strings.Contains(err.Error(), "--launchd") {
			t.Fatalf("--launchd accepted off macOS: %v", err)
		}
		return
	}
	home := launchdHome(t)
	stateDir := filepath.Join(home, "Library", "Application Support", "cozysoc")
	logPath := filepath.Join(home, "Library", "Logs", "cozysoc", "controller.log")

	// A developer definition's flags, under launchd mode with no paths.
	first := startServe(t, stateDir, "--launchd", "--experimental-gateway-checks", "--experimental-resolver-checks", "--experimental-https-checks")
	for path, mode := range map[string]os.FileMode{logPath: 0o600, filepath.Dir(logPath): 0o700 | os.ModeDir} {
		info, err := os.Stat(path)
		if err != nil || info.Mode() != mode {
			t.Fatalf("%s: %v %v; want mode %v", path, info.Mode(), err, mode)
		}
	}
	raw, err := first.client.CallControllerSettings(context.Background(), api.MethodControllerRestart, struct{}{})
	var restart api.ControllerRestartResult
	if err != nil || json.Unmarshal(raw, &restart) != nil || restart.Outcome != api.ControllerRestartStopping {
		t.Fatalf("restart: %s %v", raw, err)
	}
	if err := first.wait(t); err != nil {
		t.Fatalf("a requested restart is a clean exit: %v", err)
	}
	logs, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"msg":"controller_started"`, `"msg":"check_opt_ins_loaded","available":3,"from_flags":3,"stored_from_flags":3`,
		`"msg":"controller_restart_starting","reason":"requested"`, `"msg":"controller_stopping","reason":"requested"`} {
		if !strings.Contains(string(logs), want) {
			t.Fatalf("log missing %s:\n%s", want, logs)
		}
	}
	if strings.Contains(string(logs), "executable_watch_unavailable") {
		t.Fatalf("the executable watch did not start:\n%s", logs)
	}

	// The fixed definition: no paths, no flags. The stored opt-ins hold.
	second := startServe(t, stateDir, "--launchd")
	raw, err = second.client.CallControllerSettings(context.Background(), api.MethodControllerCheckOptIns, struct{}{})
	var view api.CheckOptInsView
	if err != nil || json.Unmarshal(raw, &view) != nil || !validCheckOptInsView(view) {
		t.Fatalf("opt-ins: %s %v", raw, err)
	}
	for _, check := range view.Checks {
		if !check.ActiveThisRun || check.FlagThisRun || !check.Stored || check.Source != api.CheckOptInSourceFlag {
			t.Fatalf("%s after the flags were dropped: %+v", check.Check, check)
		}
	}

	// The CLI shows and changes them, and restarts the controller.
	cli := func(args ...string) string {
		t.Helper()
		out, err := os.CreateTemp(t.TempDir(), "cli")
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		if err := run(context.Background(), append([]string{"controller"}, args...), out, out); err != nil {
			t.Fatalf("controller %q: %v", args, err)
		}
		data, _ := os.ReadFile(out.Name())
		return string(data)
	}
	if out := cli("checks"); !strings.Contains(out, "Gateway check: saved on, saved from a --experimental-gateway-checks flag; this run: available\n") {
		t.Fatalf("checks:\n%s", out)
	}
	if out := cli("checks", "set", "gateway", "off"); !strings.Contains(out, "Gateway check: saved as off.") || !strings.Contains(out, "takes effect when the controller next starts") {
		t.Fatalf("checks set:\n%s", out)
	}
	if out := cli("restart"); !strings.Contains(out, "The controller is stopping cleanly.") {
		t.Fatalf("restart:\n%s", out)
	}
	if err := second.wait(t); err != nil {
		t.Fatal(err)
	}
	third := startServe(t, stateDir, "--launchd")
	raw, err = third.client.CallControllerSettings(context.Background(), api.MethodControllerCheckOptIns, struct{}{})
	if err != nil || json.Unmarshal(raw, &view) != nil || view.Checks[0].ActiveThisRun || !view.Checks[1].ActiveThisRun {
		t.Fatalf("after turning the gateway check off: %s %v", raw, err)
	}
	if err := run(context.Background(), []string{"controller", "checks", "set", "dns", "on"}, os.Stderr, os.Stderr); err == nil {
		t.Fatal("an unknown check was accepted")
	}
}

func TestServeWithoutLaunchdKeepsLoggingToStderr(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses the macOS default state directory")
	}
	home := launchdHome(t)
	run := startServe(t, filepath.Join(home, "Library", "Application Support", "cozysoc"))
	run.cancel()
	if err := run.wait(t); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "Logs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a run outside launchd created the service log: %v", err)
	}
}
