//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/fijimunkii/cozysoc/internal/controller/statelock"
)

const plainStateConfig = `{"schema_version":2,"log_level":"info"}`

// writeStateFixture fills the fixture's state directory with the files a
// controller creates, plus any extra names, and adds the other log files.
func (f *serviceFixture) writeStateFixture(t *testing.T, configJSON string, extra ...string) []string {
	t.Helper()
	if err := os.MkdirAll(f.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	names := []string{"config.json", "cozysoc.db", "cozysoc.db-wal", "cozysoc.db-shm", "cozysoc.db-journal", "controller.auth", ".config-123.tmp", ".controller-auth-9.tmp"}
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
	log := f.env.logPath()
	for _, path := range []string{log + ".1", serviceCrashPath(log), serviceCrashPath(log) + ".1"} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

func (f *serviceFixture) uninstallDeleting(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := f.env.uninstall(context.Background(), true, &out)
	return out.String(), err
}

func TestServiceUninstallDeleteDataRemovesControllerFilesAndLogs(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	f.writeStateFixture(t, plainStateConfig)
	out, err := f.uninstallDeleting(t)
	if err != nil {
		t.Fatalf("uninstall --delete-data: %v\n%s", err, out)
	}
	if _, err := os.Lstat(f.env.plistPath()); !errors.Is(err, os.ErrNotExist) || f.job.loaded {
		t.Fatalf("registration remains: %v loaded=%v", err, f.job.loaded)
	}
	for _, path := range []string{f.stateDir, filepath.Dir(f.env.logPath())} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s survived --delete-data: %v", path, err)
		}
	}
	if _, err := os.Stat(f.executable); err != nil {
		t.Fatalf("--delete-data removed the executable: %v", err)
	}
	for _, want := range []string{"Deleted the controller's data", f.stateDir, "AdGuard Home", "not a secure erase", "not contacted or changed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestServiceUninstallDeleteDataKeepsWhatTheControllerDidNotCreate(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	f.writeStateFixture(t, plainStateConfig, "notes.txt", ".config-editor.tmp")
	if err := os.Mkdir(filepath.Join(f.stateDir, "cozysoc.db-wal.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(f.env.logPath()), "other.log")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := f.uninstallDeleting(t)
	if err != nil {
		t.Fatalf("uninstall --delete-data: %v\n%s", err, out)
	}
	entries, err := os.ReadDir(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	sort.Strings(left)
	if want := []string{".config-editor.tmp", "cozysoc.db-wal.d", "notes.txt"}; fmt.Sprint(left) != fmt.Sprint(want) {
		t.Fatalf("state directory kept %q, want %q", left, want)
	}
	for _, name := range left {
		if !strings.Contains(out, name) {
			t.Fatalf("output does not report keeping %s:\n%s", name, out)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("--delete-data removed another file in the log directory: %v", err)
	}
	if _, err := os.Lstat(f.env.logPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("controller log survived: %v", err)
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
		{name: "another application's configuration", want: "not a valid Cozy SOC configuration", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, `{"theme":"dark"}`)
		}},
		{name: "unreadable configuration", want: "not a valid Cozy SOC configuration", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, `{not json`)
		}},
		{name: "configuration is a symlink", want: "cannot be read", setup: func(t *testing.T, f *serviceFixture) {
			target := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(target, []byte(plainStateConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			f.writeStateFixture(t, plainStateConfig)
			path := filepath.Join(f.stateDir, "config.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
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
		{name: "symlinked log directory", want: "not a directory owned by this user", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, plainStateConfig)
			logDir := filepath.Dir(f.env.logPath())
			moved := filepath.Join(t.TempDir(), "logs")
			if err := os.Rename(logDir, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, logDir); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "edited log path", want: "where install puts it", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, plainStateConfig)
			def := serviceDefinition{Executable: f.executable, StateDir: f.stateDir, LogPath: filepath.Join(f.home, "Documents", "notes.log")}
			plist, err := renderServicePlist(def)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.env.plistPath(), plist, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "controller launchd does not manage", want: "launchd does not report it", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, plainStateConfig)
			f.foreignPID = 777
		}},
		{name: "launchd reports no pid", want: "launchd does not report it", setup: func(t *testing.T, f *serviceFixture) {
			f.writeStateFixture(t, plainStateConfig)
			f.job.reportNoPID = true
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newServiceFixture(t)
			f.install(t)
			test.setup(t, f)
			root := filepath.Dir(f.stateDir)
			before := snapshotTree(t, root)
			f.job.calls = nil
			out, err := f.uninstallDeleting(t)
			if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "Nothing was changed") || out != "" {
				t.Fatalf("uninstall --delete-data = %v:\n%s", err, out)
			}
			if len(f.job.calls) != 0 || !f.job.loaded {
				t.Fatalf("launchd changed: calls %q loaded=%v", f.job.calls, f.job.loaded)
			}
			if after := snapshotTree(t, root); after != before {
				t.Fatalf("files changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

func TestServiceUninstallDeleteDataWaitsForTheStateLockAndCanRunAgain(t *testing.T) {
	f := newServiceFixture(t)
	f.install(t)
	f.writeStateFixture(t, plainStateConfig)
	// A controller that does not answer, e.g. one still starting, holds the lock.
	holder, err := statelock.Acquire(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, f.stateDir)
	out, err := f.uninstallDeleting(t)
	if err == nil || !strings.Contains(err.Error(), "still using") || !strings.Contains(err.Error(), "run `cozysoc service uninstall --delete-data` again") || out != "" {
		t.Fatalf("uninstall --delete-data with the lock held = %v:\n%s", err, out)
	}
	if after := snapshotTree(t, f.stateDir); after != before {
		t.Fatalf("data changed while the lock was held:\nbefore %s\nafter  %s", before, after)
	}
	if _, err := os.Lstat(f.env.plistPath()); err != nil {
		t.Fatalf("definition removed although the data was kept: %v", err)
	}
	if err := holder.Release(); err != nil {
		t.Fatal(err)
	}
	if out, err := f.uninstallDeleting(t); err != nil || !strings.Contains(out, "Deleted the controller's data") {
		t.Fatalf("second uninstall --delete-data = %v:\n%s", err, out)
	}
	if _, err := os.Lstat(f.stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state directory survived the retry: %v", err)
	}
}

func TestServiceUninstallDeleteDataNeedsARegistration(t *testing.T) {
	f := newServiceFixture(t)
	out, err := f.uninstallDeleting(t)
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") || len(f.job.calls) != 0 || out != "" {
		t.Fatalf("uninstall --delete-data without a registration = %v, calls %q:\n%s", err, f.job.calls, out)
	}
}

// snapshotTree records every path under root with its type and content or
// symlink target, without following symlinks.
func snapshotTree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		line := path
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
