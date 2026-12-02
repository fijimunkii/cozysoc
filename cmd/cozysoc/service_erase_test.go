//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/statelock"
)

const plainStateConfig = `{"schema_version":2,"log_level":"info"}`

// newUninstalledFixture installs and uninstalls, leaving the logs install
// created, and fills the state directory with the files a controller creates.
func newUninstalledFixture(t *testing.T, configJSON string, extra ...string) *serviceFixture {
	t.Helper()
	f := newServiceFixture(t)
	f.install(t)
	var out bytes.Buffer
	if err := f.env.uninstall(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"config.json", "cozysoc.db", "cozysoc.db-wal", "cozysoc.db-shm", "cozysoc.db-journal", "controller.auth", ".config-123.tmp", ".controller-auth-9.tmp"}
	for _, name := range append(names, extra...) {
		content := "x"
		if name == "config.json" {
			content = configJSON
		}
		if err := os.WriteFile(filepath.Join(f.stateDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	log := f.env.logPath()
	for _, path := range []string{log + ".1", serviceCrashPath(log), serviceCrashPath(log) + ".1"} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.job.calls = nil
	return f
}

func (f *serviceFixture) erase(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{Logs: true}, &out)
	return out.String(), err
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func TestServiceUninstallPointsToEraseData(t *testing.T) {
	f := newServiceFixture(t)
	f.stateDir = filepath.Join(filepath.Dir(f.stateDir), "Application Support", "cozysoc")
	f.install(t)
	var out bytes.Buffer
	if err := f.env.uninstall(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if want := "cozysoc service erase-data --state-dir '" + f.stateDir + "'"; !strings.Contains(out.String(), want) {
		t.Fatalf("uninstall output missing %q:\n%s", want, out.String())
	}

	// The running job does not answer for the directory the definition names,
	// so the definition may be stale: do not name a directory to erase.
	f.install(t)
	f.silent = true
	out.Reset()
	if err := f.env.uninstall(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "--state-dir '") || !strings.Contains(out.String(), "could not confirm") ||
		strings.Contains(out.String(), "Controller data and configuration: ") || !strings.Contains(out.String(), "check that it is the directory you used") {
		t.Fatalf("uninstall presented an unconfirmed directory as the data location:\n%s", out.String())
	}
}

func TestServiceEraseDataNeedsAnExplicitStateDirectory(t *testing.T) {
	for _, args := range [][]string{{"erase-data"}, {"erase-data", "--state-dir", ""}} {
		err := runServiceCommand(context.Background(), args, os.Stdout, os.Stderr)
		if err == nil || !strings.Contains(err.Error(), "never assumes the default directory") {
			t.Fatalf("service %q = %v", args, err)
		}
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/a/state":                       "/Users/a/state",
		"/Users/a/Library/Application Support": "'/Users/a/Library/Application Support'",
		"/tmp/it's":                            `'/tmp/it'\''s'`,
	} {
		if got := shellQuote(in); got != want {
			t.Fatalf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestServiceEraseDataRemovesControllerFilesAndLogs(t *testing.T) {
	f := newUninstalledFixture(t, plainStateConfig)
	out, err := f.erase(t)
	if err != nil {
		t.Fatalf("erase-data: %v\n%s", err, out)
	}
	if _, err := os.Lstat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state directory survived erase-data: %v", err)
	}
	// The log directory stays, empty, for any install running at the same time.
	if left := listNames(t, filepath.Dir(f.env.logPath())); len(left) != 0 {
		t.Fatalf("log files survived erase-data: %q", left)
	}
	if _, err := os.Stat(f.executable); err != nil || len(f.job.calls) != 0 {
		t.Fatalf("erase-data touched the executable (%v) or launchd (%q)", err, f.job.calls)
	}
	for _, want := range []string{"Deleted the controller's data", f.stateDir, "AdGuard Home", "not a secure erase", "not contacted or changed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestServiceEraseDataCanLeaveKeychainItemsWhenAsked(t *testing.T) {
	f := newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"opnsense","ownership":"external","desired":"enabled","values":{"credential_ref":"opnsense/0a1b2c"}}]}`)
	var out bytes.Buffer
	if err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{LeaveKeychain: true, Logs: true}, &out); err != nil {
		t.Fatalf("erase-data --leave-keychain-items: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state directory survived: %v", err)
	}
	for _, want := range []string{"Left in your login keychain", "opnsense: account opnsense/0a1b2c", "com.cozysoc.credentials.v1", "delete only these accounts"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestServiceEraseDataStopsIfTheKeychainNoticeCannotBeWritten(t *testing.T) {
	f := newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"adguard/0a1b2c"}}]}`)
	before := snapshotTree(t, filepath.Dir(f.stateDir))
	err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{LeaveKeychain: true, Logs: true}, failingWriter{})
	if err == nil || !errors.Is(err, errNothingChanged) {
		t.Fatalf("erase-data with an unwritable notice = %v", err)
	}
	if after := snapshotTree(t, filepath.Dir(f.stateDir)); after != before {
		t.Fatal("erase-data deleted data although the keychain notice was lost")
	}
}

// registeringWriter registers a service while the keychain notice is written,
// as a reinstall in another terminal could while a full pipe blocks the write.
type registeringWriter struct{ f *serviceFixture }

func (w registeringWriter) Write(p []byte) (int, error) {
	w.f.job.loaded = true
	return len(p), nil
}

func TestServiceEraseDataStopsIfAServiceRegistersDuringTheNotice(t *testing.T) {
	f := newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"adguard/0a1b2c"}}]}`)
	before := snapshotTree(t, filepath.Dir(f.stateDir))
	err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{LeaveKeychain: true, Logs: true}, registeringWriter{f})
	if err == nil || !strings.Contains(err.Error(), "registered while this ran") || !errors.Is(err, errNothingChanged) || !strings.Contains(err.Error(), "Ignore the keychain list above") {
		t.Fatalf("erase-data with a registration during the notice = %v", err)
	}
	if after := snapshotTree(t, filepath.Dir(f.stateDir)); after != before {
		t.Fatal("erase-data deleted data after a service registered")
	}
}

// loggingWriter creates the service log while the keychain notice is written,
// as a controller started by hand with the same --log-file could.
type loggingWriter struct{ path string }

func (w loggingWriter) Write(p []byte) (int, error) {
	if err := os.WriteFile(w.path, []byte("new controller"), 0o600); err != nil {
		return 0, err
	}
	return len(p), nil
}

func TestServiceEraseDataKeepsALogCreatedAfterItsLockScan(t *testing.T) {
	f := newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"adguard/0a1b2c"}}]}`)
	logDir := filepath.Dir(f.env.logPath())
	for _, name := range listNames(t, logDir) {
		if err := os.Remove(filepath.Join(logDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{LeaveKeychain: true, Logs: true}, io.MultiWriter(loggingWriter{f.env.logPath()}, &out)); err != nil {
		t.Fatalf("erase-data: %v", err)
	}
	if !strings.Contains(out.String(), "Kept in "+logDir) || !strings.Contains(out.String(), "controller.log") {
		t.Fatalf("output does not name the log it kept:\n%s", out.String())
	}
	if data, err := os.ReadFile(f.env.logPath()); err != nil || string(data) != "new controller" {
		t.Fatalf("erase-data deleted a log created after its lock scan: %q, %v", data, err)
	}
}

func TestServiceEraseDataRefusesToWriteIntoALogItWouldDelete(t *testing.T) {
	f := newUninstalledFixture(t, plainStateConfig)
	out, err := os.OpenFile(f.env.logPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	before := snapshotTree(t, filepath.Dir(f.stateDir))
	if err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{Logs: true}, out); err == nil || !strings.Contains(err.Error(), "which it would delete") {
		t.Fatalf("erase-data writing into its own log = %v", err)
	}
	if after := snapshotTree(t, filepath.Dir(f.stateDir)); after != before {
		t.Fatal("erase-data changed files")
	}
}

func TestServiceEraseDataKeepsTheKeychainAdviceAccurateWhenItStopsPartway(t *testing.T) {
	f := newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"adguard/0a1b2c"}}]}`)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	// A read-only log directory makes the first deletion, a log file, fail.
	logDir := filepath.Dir(f.env.logPath())
	if err := os.Chmod(logDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logDir, 0o700) })
	var out bytes.Buffer
	err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{LeaveKeychain: true, Logs: true}, &out)
	if err == nil || !strings.Contains(err.Error(), "Deletion stopped partway") || !strings.Contains(err.Error(), "Keep the keychain items listed above") || !strings.Contains(err.Error(), "--leave-keychain-items --logs") {
		t.Fatalf("erase-data stopping partway = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.stateDir, "config.json")); statErr != nil {
		t.Fatalf("config.json should remain after the early failure: %v", statErr)
	}
}

func TestServiceEraseDataRefusesWhenErrorsGoToALogItWouldDelete(t *testing.T) {
	f := newUninstalledFixture(t, plainStateConfig)
	log, err := os.OpenFile(f.env.logPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	saved := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = saved }()
	var out bytes.Buffer
	if err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{Logs: true}, &out); err == nil || !strings.Contains(err.Error(), "output or errors go to") {
		t.Fatalf("erase-data with errors going to its own log = %v", err)
	}
}

func TestServiceEraseDataKeepsSharedLogsUnlessAsked(t *testing.T) {
	f := newUninstalledFixture(t, plainStateConfig)
	logs := snapshotTree(t, filepath.Dir(f.env.logPath()))
	var out bytes.Buffer
	if err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{}, &out); err != nil {
		t.Fatalf("erase-data without --logs: %v\n%s", err, out.String())
	}
	if _, err := os.Lstat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state directory survived: %v", err)
	}
	if snapshotTree(t, filepath.Dir(f.env.logPath())) != logs {
		t.Fatal("erase-data without --logs changed the shared service logs")
	}
	if !strings.Contains(out.String(), "were kept") || !strings.Contains(out.String(), "delete controller.log, controller.log.1, controller.crash.log, controller.crash.log.1 there yourself") || strings.Contains(out.String(), "--logs") || strings.Contains(out.String(), "Deleted its service log files") {
		t.Fatalf("output does not say the logs were kept:\n%s", out.String())
	}
}

func TestServiceEraseDataShowsNoKeychainAdviceIfItCannotStart(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	f := newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"adguard/0a1b2c"}}]}`)
	if err := os.Chmod(f.stateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.stateDir, 0o700) })
	var out bytes.Buffer
	err := f.env.eraseData(context.Background(), f.stateDir, eraseOptions{LeaveKeychain: true, Logs: true}, &out)
	if err == nil || !errors.Is(err, errNothingChanged) || out.Len() != 0 {
		t.Fatalf("erase-data on a read-only state directory = %v, output:\n%s", err, out.String())
	}
}

func TestServiceEraseDataKeepsANonSocketAtTheSocketName(t *testing.T) {
	f := newUninstalledFixture(t, plainStateConfig)
	if err := os.WriteFile(filepath.Join(f.stateDir, "controller.sock"), []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := f.erase(t)
	if err != nil {
		t.Fatalf("erase-data: %v\n%s", err, out)
	}
	if left := listNames(t, f.stateDir); fmt.Sprint(left) != "[controller.sock]" {
		t.Fatalf("state directory kept %q, want the non-socket controller.sock", left)
	}
}

func TestServiceEraseDataKeepsWhatTheControllerDidNotCreate(t *testing.T) {
	f := newUninstalledFixture(t, plainStateConfig, "notes.txt", ".config-editor.tmp")
	if err := os.Mkdir(filepath.Join(f.stateDir, "cozysoc.db-wal.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(f.env.logPath()), "other.log")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := f.erase(t)
	if err != nil {
		t.Fatalf("erase-data: %v\n%s", err, out)
	}
	left := listNames(t, f.stateDir)
	if want := []string{".config-editor.tmp", "cozysoc.db-wal.d", "notes.txt"}; fmt.Sprint(left) != fmt.Sprint(want) {
		t.Fatalf("state directory kept %q, want %q", left, want)
	}
	for _, name := range left {
		if !strings.Contains(out, name) {
			t.Fatalf("output does not report keeping %s:\n%s", name, out)
		}
	}
	if fmt.Sprint(listNames(t, filepath.Dir(f.env.logPath()))) != "[other.log]" {
		t.Fatalf("log directory = %q", listNames(t, filepath.Dir(f.env.logPath())))
	}
}

func TestServiceEraseDataFinishesAPartialDeletion(t *testing.T) {
	// Stopped before config.json: the logs and database are gone already.
	f := newUninstalledFixture(t, plainStateConfig)
	logDir := filepath.Dir(f.env.logPath())
	for _, name := range listNames(t, logDir) {
		if err := os.Remove(filepath.Join(logDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(f.stateDir, "cozysoc.db")); err != nil {
		t.Fatal(err)
	}
	// The interrupted run left its marker; Finder left .DS_Store.
	for _, name := range []string{eraseMarker, ".DS_Store"} {
		if err := os.WriteFile(filepath.Join(f.stateDir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := f.erase(t); err != nil || !strings.Contains(out, "Deleted the controller's data") || !strings.Contains(out, ".DS_Store") {
		t.Fatalf("erase-data with config.json left = %v:\n%s", err, out)
	}
	if left := listNames(t, f.stateDir); fmt.Sprint(left) != "[.DS_Store]" {
		t.Fatalf("state directory kept %q, want only .DS_Store", left)
	}

	// Stopped after every file, before removing the directory itself.
	g := newUninstalledFixture(t, plainStateConfig)
	for _, name := range listNames(t, g.stateDir) {
		if err := os.Remove(filepath.Join(g.stateDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	logs := snapshotTree(t, filepath.Dir(g.env.logPath()))
	out, err := g.erase(t)
	if err != nil || !strings.Contains(out, "held no Cozy SOC data") {
		t.Fatalf("erase-data on an empty state directory = %v:\n%s", err, out)
	}
	if _, err := os.Lstat(g.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty state directory survived: %v", err)
	}
	if snapshotTree(t, filepath.Dir(g.env.logPath())) != logs {
		t.Fatal("erasing an empty state directory touched the logs")
	}
}

func TestServiceEraseDataRefusesBeforeChangingAnything(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T) *serviceFixture
		want  string
		ctx   func() context.Context
		opts  *eraseOptions
		// caseFolding marks cases that only arise on a case-insensitive volume.
		caseFolding bool
	}{
		{name: "interrupted before deleting", want: "interrupted", setup: func(t *testing.T) *serviceFixture {
			return newUninstalledFixture(t, plainStateConfig)
		}, ctx: func() context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}},
		{name: "service still registered", want: "still registered", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			f.install(t)
			f.job.calls = nil
			return f
		}},
		{name: "saved credential", want: "adguard-disconnect", setup: func(t *testing.T) *serviceFixture {
			return newUninstalledFixture(t, `{"schema_version":2,"log_level":"info","capabilities":[{"id":"adguard-home","ownership":"external","desired":"enabled","values":{"credential_ref":"ref-1"}}]}`)
		}},
		{name: "another application's configuration", want: "not a valid Cozy SOC configuration", setup: func(t *testing.T) *serviceFixture {
			return newUninstalledFixture(t, `{"theme":"dark"}`)
		}},
		{name: "configuration is a symlink", want: "cannot be read", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			target := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(target, []byte(plainStateConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(f.stateDir, "config.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "configuration is a named pipe", want: "not a regular file", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			path := filepath.Join(f.stateDir, "config.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "controller files without a configuration", want: "does not look like a Cozy SOC state directory", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			if err := os.Remove(filepath.Join(f.stateDir, "config.json")); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "case-folded controller file without a configuration", caseFolding: true, want: "under another spelling", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			for _, name := range listNames(t, f.stateDir) {
				if err := os.Remove(filepath.Join(f.stateDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(f.stateDir, "COZYSOC.DB"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "directory with a matching config.json but no database", want: "has a config.json but no cozysoc.db", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			parent := filepath.Join(t.TempDir(), "router-tools")
			if err := os.MkdirAll(filepath.Join(parent, "state"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(parent, "config.json"), []byte(plainStateConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			f.stateDir = parent
			return f
		}},
		{name: "folder holding only a matching config.json", want: "has a config.json but no cozysoc.db", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			other := filepath.Join(t.TempDir(), "other-tool")
			if err := os.Mkdir(other, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(other, "config.json"), []byte(`{"schema_version":1,"log_level":"info"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			f.stateDir = other
			return f
		}},
		{name: "parent of the state directory", want: "has no config.json", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			f.stateDir = filepath.Dir(f.stateDir)
			return f
		}},
		{name: "log in use by a controller started by hand", want: "in use by a running controller", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			log, _, err := openPrivateLog(f.env.logPath(), os.O_APPEND)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = log.Close() })
			return f
		}},
		{name: "path through a parent reference", want: "contains", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			f.stateDir = filepath.Join(f.stateDir, "..") + "/../" + filepath.Base(filepath.Dir(f.stateDir)) + "/state"
			return f
		}},
		{name: "missing state directory", want: "does not exist", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			if err := os.RemoveAll(f.stateDir); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "empty log directory given as the state directory", want: "is the service log directory", opts: &eraseOptions{}, setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			logDir := filepath.Dir(f.env.logPath())
			for _, name := range listNames(t, logDir) {
				if err := os.Remove(filepath.Join(logDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			f.stateDir = logDir
			return f
		}},
		{name: "state directory is the log directory", want: "is the service log directory", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			logDir := filepath.Dir(f.env.logPath())
			for _, name := range listNames(t, logDir) {
				if err := os.Remove(filepath.Join(logDir, name)); err != nil {
					t.Fatal(err)
				}
			}
			f.stateDir = logDir
			return f
		}},
		{name: "configuration renamed only in case", caseFolding: true, want: "treats as config.json under another spelling", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			if err := os.Rename(filepath.Join(f.stateDir, "config.json"), filepath.Join(f.stateDir, "x")); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(filepath.Join(f.stateDir, "x"), filepath.Join(f.stateDir, "Config.json")); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "another file whose name differs from a log only in case", caseFolding: true, want: "treats as controller.log under another spelling", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			logDir := filepath.Dir(f.env.logPath())
			if err := os.Remove(f.env.logPath()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(logDir, "Controller.log"), []byte("transcript"), 0o600); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "symlinked state directory", want: "not a directory owned by this user", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			moved := filepath.Join(t.TempDir(), "state")
			if err := os.Rename(f.stateDir, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, f.stateDir); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "symlinked log directory", want: "not a directory owned by this user", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			logDir := filepath.Dir(f.env.logPath())
			moved := filepath.Join(t.TempDir(), "logs")
			if err := os.Rename(logDir, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, logDir); err != nil {
				t.Fatal(err)
			}
			return f
		}},
		{name: "controller answering", want: "is running for", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			f.foreignPID = 777
			return f
		}},
		{name: "controller holding the lock without answering", want: "holds the lock", setup: func(t *testing.T) *serviceFixture {
			f := newUninstalledFixture(t, plainStateConfig)
			lock, err := statelock.Acquire(f.stateDir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = lock.Release() })
			return f
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.caseFolding && !caseInsensitiveVolume(t) {
				t.Skip("the temporary volume is case-sensitive")
			}
			f := test.setup(t)
			root := filepath.Dir(f.stateDir)
			before := snapshotTree(t, root)
			ctx := context.Background()
			if test.ctx != nil {
				ctx = test.ctx()
			}
			var buf bytes.Buffer
			opts := eraseOptions{Logs: true}
			if test.opts != nil {
				opts = *test.opts
			}
			err := f.env.eraseData(ctx, f.stateDir, opts, &buf)
			out := buf.String()
			if err == nil || !strings.Contains(err.Error(), test.want) || !errors.Is(err, errNothingChanged) || out != "" {
				t.Fatalf("erase-data = %v:\n%s", err, out)
			}
			if len(f.job.calls) != 0 {
				t.Fatalf("launchd changed: calls %q", f.job.calls)
			}
			if after := snapshotTree(t, root); after != before {
				t.Fatalf("files changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// snapshotTree records every path under root with its type and content or
// symlink target, without following symlinks or opening special files.
func snapshotTree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		line := path + " " + entry.Type().String()
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			line += " -> " + target
		case entry.Type().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			line += " = " + string(data)
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

func TestServiceLogOpenWaitsForEraseAndReopensADeletedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller.log")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An erase holds the file exclusively, then deletes it and lets go.
	eraser, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(eraser.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	opened := make(chan *os.File, 1)
	go func() {
		file, _, err := openPrivateLog(path, os.O_APPEND)
		if err != nil {
			t.Error(err)
		}
		opened <- file
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case <-opened:
		t.Fatal("the log opened while an erase held it")
	default:
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_ = eraser.Close()
	file := <-opened
	if file == nil {
		t.Fatal("no log file")
	}
	defer file.Close()
	held, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(held, current) {
		t.Fatalf("the controller kept the deleted log open instead of the file at its path (%v)", err)
	}
}

func TestServiceLogOpenGivesUpOnAStalledErase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller.log")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	eraser, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer eraser.Close()
	if err := syscall.Flock(int(eraser.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	saved := logLockWait
	logLockWait = 200 * time.Millisecond
	defer func() { logLockWait = saved }()
	if file, _, err := openPrivateLog(path, os.O_APPEND); err == nil || !strings.Contains(err.Error(), "erase-data") {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("openPrivateLog under a stalled erase = %v", err)
	}
}

// caseInsensitiveVolume reports whether the temporary directory's volume treats
// names differing only in case as one, as default APFS does.
func caseInsensitiveVolume(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "PROBE"))
	return err == nil
}
