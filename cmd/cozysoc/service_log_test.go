package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readLog(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBoundedLogFileKeepsOnePreviousGeneration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller.log")
	log, err := openBoundedLogFile(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	record := func(letter string) []byte { return []byte(strings.Repeat(letter, 39) + "\n") }
	for _, letter := range []string{"a", "b", "c", "d", "e"} {
		if n, err := log.Write(record(letter)); err != nil || n != 40 {
			t.Fatalf("write %s = %d, %v", letter, n, err)
		}
	}
	// 100 bytes hold two 40-byte records; the third starts a new generation.
	if got, want := readLog(t, path), string(record("e")); got != want {
		t.Fatalf("current generation = %q", got)
	}
	if got, want := readLog(t, path+".1"), string(record("c"))+string(record("d")); got != want {
		t.Fatalf("previous generation = %q", got)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 2 {
		t.Fatalf("log directory holds %d files, %v; want the current and one previous", len(entries), err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.Mode().Perm() != 0o600 || info.Size() > 100 {
			t.Fatalf("%s: mode %v size %d, %v", entry.Name(), info.Mode().Perm(), info.Size(), err)
		}
	}
}

func TestBoundedLogFileCountsExistingContentAndWritesOversizedRecordOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controller.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 90), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := openBoundedLogFile(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	big := bytes.Repeat([]byte("y"), 250)
	if _, err := log.Write(big); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, path+".1"); len(got) != 90 {
		t.Fatalf("content from the previous run was not rotated out: %d bytes", len(got))
	}
	// A record larger than the limit is still written whole, to an empty generation.
	if got := readLog(t, path); got != string(big) {
		t.Fatalf("oversized record was split or dropped: %d bytes", len(got))
	}
	if _, err := log.Write([]byte("z\n")); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, path); got != "z\n" {
		t.Fatalf("generation after an oversized record = %q", got)
	}
}

func TestBoundedLogFileRefusesNonRegularAndRelativePaths(t *testing.T) {
	dir := t.TempDir()
	if _, err := openBoundedLogFile("controller.log", 100); err == nil {
		t.Fatal("accepted a relative log path")
	}
	link := filepath.Join(dir, "controller.log")
	if err := os.Symlink(filepath.Join(dir, "elsewhere"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := openBoundedLogFile(link, 100); err == nil {
		t.Fatal("followed a symlink at the log path")
	}
	if _, err := os.Lstat(filepath.Join(dir, "elsewhere")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink target was created: %v", err)
	}
	if _, err := openBoundedLogFile(dir, 100); err == nil {
		t.Fatal("accepted a directory as the log path")
	}
}

func TestServiceLogsKeepLastCrashAndRecordExit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "controller.log")
	crash := filepath.Join(dir, "controller.crash.log")
	if got := serviceCrashPath(path); got != crash {
		t.Fatalf("crash path = %s", got)
	}
	if err := os.WriteFile(crash, []byte("panic: earlier run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	logs, err := openServiceLogs(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, crash+".1"); got != "panic: earlier run\n" {
		t.Fatalf("previous crash output = %q", got)
	}
	if got := readLog(t, crash); got != "" {
		t.Fatalf("new crash file is not empty: %q", got)
	}
	logs.recordExit(errors.New("open controller storage: disk problem"))
	logs.Close()
	if got := readLog(t, path); !strings.Contains(got, `"msg":"controller_exit"`) || !strings.Contains(got, "open controller storage: disk problem") {
		t.Fatalf("exit reason missing from the log:\n%s", got)
	}
	// A clean run leaves an empty crash file, which must not replace the kept one.
	logs, err = openServiceLogs(path)
	if err != nil {
		t.Fatal(err)
	}
	logs.Close()
	if got := readLog(t, crash+".1"); got != "panic: earlier run\n" {
		t.Fatalf("a clean run overwrote the kept crash output: %q", got)
	}
}
