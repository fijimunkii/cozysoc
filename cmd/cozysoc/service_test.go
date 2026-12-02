package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// fakeLaunchd models the launchd behavior the command relies on: bootstrap
// loads and starts the job, bootout unloads it, and the controller answers only
// while the job runs.
type fakeLaunchd struct {
	loaded       bool
	pid          int
	nextPID      int
	bootstrapErr error
	stuck        bool
	reportNoPID  bool
	calls        []string
}

func (f *fakeLaunchd) Query(context.Context) (bool, int, error) {
	if f.reportNoPID {
		return f.loaded, 0, nil
	}
	return f.loaded, f.pid, nil
}

func (f *fakeLaunchd) Bootstrap(_ context.Context, plist string) error {
	f.calls = append(f.calls, "bootstrap "+plist)
	if f.bootstrapErr != nil {
		return f.bootstrapErr
	}
	f.loaded, f.pid = true, f.nextPID
	return nil
}

func (f *fakeLaunchd) Bootout(context.Context) error {
	f.calls = append(f.calls, "bootout")
	if !f.stuck {
		f.loaded, f.pid = false, 0
	}
	return nil
}

type serviceFixture struct {
	env        serviceEnv
	job        *fakeLaunchd
	home       string
	executable string
	stateDir   string
	foreignPID int
	silent     bool
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	root := t.TempDir()
	f := &serviceFixture{job: &fakeLaunchd{nextPID: 4242}, home: filepath.Join(root, "home"), stateDir: filepath.Join(root, "state")}
	bin := filepath.Join(root, "bundle")
	for _, dir := range []string{f.home, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	resolved, err := filepath.EvalSymlinks(bin)
	if err != nil {
		t.Fatal(err)
	}
	f.executable = filepath.Join(resolved, "cozysoc")
	if err := os.WriteFile(f.executable, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.env = serviceEnv{
		euid:        501,
		home:        f.home,
		tempDir:     filepath.Join(root, "tmp"),
		executable:  func() (string, error) { return f.executable, nil },
		ownedByUser: func(os.FileInfo) bool { return true },
		job:         f.job,
		probe: func(_ context.Context, stateDir string) (api.Status, error) {
			switch {
			case stateDir != f.stateDir || f.silent:
				return api.Status{}, errors.New("no controller")
			case f.foreignPID != 0:
				return api.Status{PID: f.foreignPID, Transport: "unix"}, nil
			case f.job.pid != 0:
				return api.Status{PID: f.job.pid, Transport: "unix", ControllerVersion: "dev", UptimeMS: 61000}, nil
			default:
				return api.Status{}, errors.New("no controller")
			}
		},
		readyTimeout: 40 * time.Millisecond,
		stopTimeout:  40 * time.Millisecond,
		pollInterval: time.Millisecond,
	}
	return f
}

func (f *serviceFixture) install(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := f.env.install(context.Background(), f.stateDir, &out); err != nil {
		t.Fatalf("install: %v", err)
	}
	return out.String()
}

func TestServicePlistRoundTripsAndEscapes(t *testing.T) {
	def := serviceDefinition{Executable: "/Users/a&b/<bin>/cozysoc", StateDir: "/Users/a&b/state dir", LogPath: "/Users/a&b/Library/Logs/cozysoc/controller.log"}
	plist, err := renderServicePlist(def)
	if err != nil {
		t.Fatal(err)
	}
	text := string(plist)
	for _, want := range []string{
		"<key>Label</key><string>com.cozysoc.controller</string>",
		"<string>/Users/a&amp;b/&lt;bin&gt;/cozysoc</string>\n    <string>serve</string>\n    <string>--state-dir</string>\n    <string>/Users/a&amp;b/state dir</string>\n    <string>--log-file</string>\n    <string>/Users/a&amp;b/Library/Logs/cozysoc/controller.log</string>",
		"<key>StandardOutPath</key><string>/dev/null</string>", "<key>StandardErrorPath</key><string>/dev/null</string>",
		"<key>RunAtLoad</key><true/>", "<key>KeepAlive</key><true/>",
		"<key>ThrottleInterval</key><integer>10</integer>", "<key>Umask</key><integer>63</integer>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("plist missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "<string>") != 9 {
		t.Fatalf("plist carries unexpected string values:\n%s", text)
	}
	parsed, err := parseServicePlist(plist)
	if err != nil || parsed != def {
		t.Fatalf("round trip = %+v, %v", parsed, err)
	}
}

func TestServicePlistRejectsUnsafePathsAndEditedDefinitions(t *testing.T) {
	good := serviceDefinition{Executable: "/opt/cozysoc/cozysoc", StateDir: "/Users/u/state", LogPath: "/Users/u/Library/Logs/cozysoc/controller.log"}
	for name, mutate := range map[string]func(*serviceDefinition){
		"relative executable": func(d *serviceDefinition) { d.Executable = "cozysoc" },
		"newline":             func(d *serviceDefinition) { d.StateDir = "/Users/u/state\n<string>x</string>" },
		"unclean":             func(d *serviceDefinition) { d.StateDir = "/Users/u/../state" },
		"invalid utf-8":       func(d *serviceDefinition) { d.LogPath = "/Users/u/\xff" },
	} {
		def := good
		mutate(&def)
		if _, err := renderServicePlist(def); err == nil {
			t.Fatalf("%s: rendered an unsafe definition", name)
		}
	}
	plist, err := renderServicePlist(good)
	if err != nil {
		t.Fatal(err)
	}
	for name, edited := range map[string]string{
		"other subcommand": strings.Replace(string(plist), "<string>serve</string>", "<string>dev</string>", 1),
		"extra argument":   strings.Replace(string(plist), "<string>serve</string>", "<string>serve</string>\n    <string>--experimental-gateway-checks</string>", 1),
		"other label":      strings.Replace(string(plist), serviceLabel, "com.example.other", 1),
		"extra key":        strings.Replace(string(plist), "<key>RunAtLoad</key>", "<key>EnvironmentVariables</key><dict/>\n  <key>RunAtLoad</key>", 1),
		"no log file":      strings.Replace(string(plist), "\n    <string>--log-file</string>\n    <string>/Users/u/Library/Logs/cozysoc/controller.log</string>", "", 1),
		"captured stderr":  strings.Replace(string(plist), "<key>StandardErrorPath</key><string>/dev/null</string>", "<key>StandardErrorPath</key><string>/Users/u/err.log</string>", 1),
		"not xml":          "bplist00",
	} {
		if _, err := parseServicePlist([]byte(edited)); err == nil {
			t.Fatalf("%s: accepted an edited definition", name)
		}
	}
}

func TestServiceInstallRegistersFixedDefinitionAndConfirmsController(t *testing.T) {
	f := newServiceFixture(t)
	out := f.install(t)
	plistPath := filepath.Join(f.home, "Library", "LaunchAgents", "com.cozysoc.controller.plist")
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	def, err := parseServicePlist(data)
	want := serviceDefinition{Executable: f.executable, StateDir: f.stateDir, LogPath: filepath.Join(f.home, "Library", "Logs", "cozysoc", "controller.log")}
	if err != nil || def != want {
		t.Fatalf("definition = %+v, %v; want %+v", def, err, want)
	}
	for path, mode := range map[string]os.FileMode{plistPath: 0o600, want.LogPath: 0o600, filepath.Dir(want.LogPath): 0o700} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s mode = %v, %v; want %v", path, info.Mode().Perm(), err, mode)
		}
	}
	if len(f.job.calls) != 1 || f.job.calls[0] != "bootstrap "+plistPath {
		t.Fatalf("launchd calls = %q", f.job.calls)
	}
	for _, want := range []string{"pid 4242, the process launchd reports", "unsigned developer path", "at most 4 MiB, plus one previous file", "controller.crash.log", "not network coverage", "does not run before login"} {
		if !strings.Contains(out, want) {
			t.Fatalf("install output missing %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("install created or touched the state directory: %v", err)
	}
}

func TestServiceInstallReplacesExistingRegistration(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	f.job.calls, f.job.nextPID = nil, 5151
	out := f.install(t)
	if got := strings.Join(f.job.calls, ","); !strings.HasPrefix(got, "bootout,bootstrap ") || len(f.job.calls) != 2 {
		t.Fatalf("reinstall launchd calls = %q", got)
	}
	if !strings.Contains(out, "pid 5151") {
		t.Fatalf("reinstall output:\n%s", out)
	}
}

func TestServiceInstallAcceptsMissingLaunchdPIDWithoutClaimingAMatch(t *testing.T) {
	f := newServiceFixture(t)
	f.job.reportNoPID = true
	out := f.install(t)
	if !strings.Contains(out, "launchd did not report a pid") || strings.Contains(out, "the process launchd reports") {
		t.Fatalf("install output:\n%s", out)
	}
}

func TestServiceInstallFailsClosed(t *testing.T) {
	plistExists := func(f *serviceFixture) bool {
		_, err := os.Lstat(f.env.plistPath())
		return err == nil
	}
	tests := map[string]struct {
		prepare    func(t *testing.T, f *serviceFixture)
		want       string
		registered bool
	}{
		"root": {prepare: func(_ *testing.T, f *serviceFixture) { f.env.euid = 0 }, want: "as root"},
		"launchd refuses": {prepare: func(_ *testing.T, f *serviceFixture) {
			f.job.bootstrapErr = errors.New("launchctl bootstrap exited 5 (Bootstrap failed: 5: Input/output error)")
		}, want: "nothing is registered"},
		"foreign controller": {prepare: func(_ *testing.T, f *serviceFixture) { f.foreignPID = 77 }, want: "not managed by launchd"},
		"other-writable executable": {prepare: func(t *testing.T, f *serviceFixture) {
			if err := os.Chmod(f.executable, 0o722); err != nil {
				t.Fatal(err)
			}
		}, want: "can replace"},
		"executable owned by another user": {prepare: func(_ *testing.T, f *serviceFixture) {
			f.env.ownedByUser = func(os.FileInfo) bool { return false }
		}, want: "can replace"},
		"not executable": {prepare: func(t *testing.T, f *serviceFixture) {
			if err := os.Chmod(f.executable, 0o600); err != nil {
				t.Fatal(err)
			}
		}, want: "not a regular executable"},
		"temporary executable": {prepare: func(_ *testing.T, f *serviceFixture) { f.env.tempDir = filepath.Dir(f.executable) }, want: "temporary executable"},
		"definition path is a symlink": {prepare: func(t *testing.T, f *serviceFixture) {
			if err := os.MkdirAll(filepath.Dir(f.env.plistPath()), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(f.home, "elsewhere"), f.env.plistPath()); err != nil {
				t.Fatal(err)
			}
		}, want: "not a regular file", registered: true},
		"controller never answers": {prepare: func(_ *testing.T, f *serviceFixture) { f.silent = true }, want: "did not answer", registered: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := newServiceFixture(t)
			tc.prepare(t, f)
			var out bytes.Buffer
			err := f.env.install(context.Background(), f.stateDir, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("install error = %v; want %q", err, tc.want)
			}
			if out.Len() != 0 {
				t.Fatalf("failed install reported success text:\n%s", out.String())
			}
			if plistExists(f) != tc.registered {
				t.Fatalf("definition present = %v; want %v", plistExists(f), tc.registered)
			}
			if name != "controller never answers" && f.job.loaded {
				t.Fatal("failed install left a loaded job")
			}
		})
	}
}

func TestServiceUninstallRemovesOnlyTheRegistration(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	if err := os.MkdirAll(f.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(f.stateDir, "config.json")
	if err := os.WriteFile(kept, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := f.env.uninstall(context.Background(), false, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(f.env.plistPath()); !errors.Is(err, os.ErrNotExist) || f.job.loaded {
		t.Fatalf("registration remains: %v loaded=%v", err, f.job.loaded)
	}
	for _, path := range []string{kept, f.executable, f.env.logPath()} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("uninstall removed %s: %v", path, err)
		}
	}
	for _, want := range []string{f.stateDir, f.executable, "login keychain", "not contacted or changed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("uninstall output missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	f.job.calls = nil
	if err := f.env.uninstall(context.Background(), false, &out); err != nil || !strings.Contains(out.String(), "Nothing was changed") || len(f.job.calls) != 0 {
		t.Fatalf("second uninstall = %v, calls %q:\n%s", err, f.job.calls, out.String())
	}
}

func TestServiceUninstallKeepsDefinitionUntilLaunchdConfirmsStop(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	f.job.stuck = true
	var out bytes.Buffer
	err := f.env.uninstall(context.Background(), false, &out)
	if err == nil || !strings.Contains(err.Error(), "still registered") || out.Len() != 0 {
		t.Fatalf("uninstall = %v:\n%s", err, out.String())
	}
	if _, err := os.Lstat(f.env.plistPath()); err != nil {
		t.Fatalf("definition removed before the controller stopped: %v", err)
	}
}

func TestServiceStatusSeparatesRegistrationFromTheAnsweringProcess(t *testing.T) {
	status := func(f *serviceFixture, stateDir string) string {
		var out bytes.Buffer
		if err := f.env.status(context.Background(), stateDir, &out); err != nil {
			t.Fatalf("status: %v", err)
		}
		return out.String()
	}
	f := newServiceFixture(t)
	if out := status(f, f.stateDir); !strings.Contains(out, "not installed") || !strings.Contains(out, "launchd: not loaded") || !strings.Contains(out, "not answering") {
		t.Fatalf("empty status:\n%s", out)
	}
	f.install(t)
	// With a definition present, status reads the state directory from it.
	if out := status(f, ""); !strings.Contains(out, "launchd: loaded, pid 4242") || !strings.Contains(out, "the launchd-managed process") || !strings.Contains(out, "up 1m1s") || !strings.Contains(out, "not network coverage") {
		t.Fatalf("installed status:\n%s", out)
	}
	f.foreignPID = 77
	if out := status(f, ""); !strings.Contains(out, "pid 77, which is NOT confirmed") {
		t.Fatalf("foreign status:\n%s", out)
	}
	f.foreignPID = 0
	if err := os.Remove(f.executable); err != nil {
		t.Fatal(err)
	}
	if out := status(f, ""); !strings.Contains(out, "executable is missing") {
		t.Fatalf("missing executable status:\n%s", out)
	}
	if err := os.WriteFile(f.env.plistPath(), []byte("<plist/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := status(f, f.stateDir); !strings.Contains(out, "not the definition this command writes") {
		t.Fatalf("edited definition status:\n%s", out)
	}
}

func TestServiceCommandRejectsUnknownUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"start"}, {"uninstall", "--state-dir", "/x"}, {"install", "extra"}} {
		if err := runServiceCommand(context.Background(), args, os.Stdout, os.Stderr); err == nil {
			t.Fatalf("service %q was accepted", args)
		}
	}
}

// writeStateFixture fills the fixture's state directory with the files a
// controller creates, plus any extra names, and adds a crash log beside the log.
func (f *serviceFixture) writeStateFixture(t *testing.T, configJSON string, extra ...string) []string {
	t.Helper()
	if err := os.MkdirAll(f.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"config.json", "cozysoc.db", "cozysoc.db-wal", "cozysoc.db-shm", "controller.auth", ".config-123.tmp"}
	var paths []string
	for _, name := range append(names, extra...) {
		content := "x"
		if name == "config.json" {
			content = configJSON
		}
		path := filepath.Join(f.stateDir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	for _, path := range []string{serviceCrashPath(f.env.logPath()), f.env.logPath() + ".1"} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

const plainStateConfig = `{"schema_version":2,"log_level":"info"}`

func TestServiceUninstallDeleteDataRemovesControllerFilesAndLogs(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	f.writeStateFixture(t, plainStateConfig)
	var out bytes.Buffer
	if err := f.env.uninstall(context.Background(), true, &out); err != nil {
		t.Fatalf("uninstall --delete-data: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(f.env.plistPath()); !errors.Is(err, os.ErrNotExist) || f.job.loaded {
		t.Fatalf("registration remains: %v loaded=%v", err, f.job.loaded)
	}
	for _, path := range append([]string{f.stateDir, filepath.Dir(f.env.logPath())}, serviceLogFiles(f.env.logPath())...) {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived --delete-data: %v", path, err)
		}
	}
	if _, err := os.Stat(f.executable); err != nil {
		t.Fatalf("--delete-data removed the executable: %v", err)
	}
	for _, want := range []string{"Deleted the controller's data", f.stateDir, "not a secure erase", "not contacted or changed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestServiceUninstallDeleteDataKeepsFilesTheControllerDidNotCreate(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	paths := f.writeStateFixture(t, plainStateConfig, "notes.txt")
	if err := os.Mkdir(filepath.Join(f.stateDir, "cozysoc.db-wal.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := f.env.uninstall(context.Background(), true, &out); err != nil {
		t.Fatalf("uninstall --delete-data: %v\n%s", err, out.String())
	}
	for _, path := range paths[:len(paths)-1] {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived --delete-data: %v", path, err)
		}
	}
	for _, kept := range []string{"notes.txt", "cozysoc.db-wal.d"} {
		if _, err := os.Lstat(filepath.Join(f.stateDir, kept)); err != nil {
			t.Fatalf("--delete-data removed %s: %v", kept, err)
		}
		if !strings.Contains(out.String(), kept) {
			t.Fatalf("output does not report keeping %s:\n%s", kept, out.String())
		}
	}
}

func TestServiceUninstallDeleteDataRefusesBeforeChangingAnything(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, f *serviceFixture)
		want  string
	}{
		{name: "saved credential", want: "adguard-disconnect", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"ref-1"}}]}`)
		}},
		{name: "unreadable configuration", want: "cannot be checked", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, `{not json`)
		}},
		{name: "not a state directory", want: "does not look like a Cozy SOC state directory", setup: func(t *testing.T, f *serviceFixture) {
			if err := os.MkdirAll(f.stateDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.stateDir, "cozysoc.db"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "symlinked state directory", want: "not a directory owned by this user", setup: func(t *testing.T, f *serviceFixture) {
			target := t.TempDir()
			if err := os.WriteFile(filepath.Join(target, "config.json"), []byte(plainStateConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, f.stateDir); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "controller launchd does not manage", want: "launchd does not manage", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, plainStateConfig)
			f.foreignPID = 777
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.install(t)
			test.setup(t, f)
			before := snapshotTree(t, filepath.Dir(f.stateDir))
			f.job.calls = nil
			var out bytes.Buffer
			err := f.env.uninstall(context.Background(), true, &out)
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "Nothing was changed") || out.Len() != 0 {
				t.Fatalf("uninstall --delete-data = %v:\n%s", err, out.String())
			}
			if len(f.job.calls) != 0 || !f.job.loaded {
				t.Fatalf("launchd changed: calls %q loaded=%v", f.job.calls, f.job.loaded)
			}
			if after := snapshotTree(t, filepath.Dir(f.stateDir)); after != before {
				t.Fatalf("files changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

func TestServiceUninstallDeleteDataNeedsARegistration(t *testing.T) {
	f := newServiceFixture(t)
	var out bytes.Buffer
	err := f.env.uninstall(context.Background(), true, &out)
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") || len(f.job.calls) != 0 {
		t.Fatalf("uninstall --delete-data without a registration = %v, calls %q", err, f.job.calls)
	}
}

// snapshotTree lists every path under root, without following symlinks.
func snapshotTree(t *testing.T, root string) string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(paths, "\n")
}
