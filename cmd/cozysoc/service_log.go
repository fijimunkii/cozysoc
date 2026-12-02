package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
)

// serviceLogMaxBytes caps one log generation. One previous generation is kept,
// so the structured log occupies at most about twice this.
const serviceLogMaxBytes = 4 << 20

// boundedLogFile is an append-only log file that keeps the current generation
// and one previous generation (PATH.1), each at most max bytes plus one record.
type boundedLogFile struct {
	mu   sync.Mutex
	path string
	max  int64
	file *os.File
	size int64
}

func openPrivateLog(path string, flag int) (*os.File, int64, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("refusing to log to %s because it is not a regular file", path)
	}
	for attempt := 1; ; attempt++ {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|flag, 0o600)
		if err != nil {
			return nil, 0, fmt.Errorf("open log: %w", err)
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = file.Close()
			return nil, 0, errors.New("log path is not a regular file")
		}
		// A shared lock marks the file as in use, so `service erase-data` leaves
		// it alone while this controller writes it. If an erase holds it, this
		// waits for the erase to finish; the file may then be deleted, so check
		// the path still names it and open the new one if not.
		if err := lockLogShared(file); err != nil {
			_ = file.Close()
			return nil, 0, err
		}
		if current, err := os.Lstat(path); err == nil && os.SameFile(info, current) {
			if info, err = file.Stat(); err != nil {
				_ = file.Close()
				return nil, 0, fmt.Errorf("inspect log: %w", err)
			}
			return file, info.Size(), nil
		}
		_ = file.Close()
		if attempt == 3 {
			return nil, 0, fmt.Errorf("log file %s kept being replaced while it was opened", path)
		}
	}
}

func openBoundedLogFile(path string, max int64) (*boundedLogFile, error) {
	if !filepath.IsAbs(path) || max <= 0 {
		return nil, errors.New("log file must be an absolute path with a positive size limit")
	}
	file, size, err := openPrivateLog(path, os.O_APPEND)
	if err != nil {
		return nil, err
	}
	return &boundedLogFile{path: path, max: max, file: file, size: size}, nil
}

func (l *boundedLogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, os.ErrClosed
	}
	if l.size > 0 && l.size+int64(len(p)) > l.max {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return n, err
}

// rotate keeps the full generation as PATH.1. If that fails, it empties the
// current file instead: staying bounded matters more than keeping old records.
func (l *boundedLogFile) rotate() error {
	if err := os.Rename(l.path, l.path+".1"); err != nil {
		if truncateErr := l.file.Truncate(0); truncateErr != nil {
			return truncateErr
		}
		l.size = 0
		return nil
	}
	file, size, err := openPrivateLog(l.path, os.O_APPEND)
	if err != nil {
		// The old descriptor now names PATH.1; keep writing nowhere rather than past the limit.
		_ = l.file.Close()
		l.file = nil
		return err
	}
	_ = l.file.Close()
	l.file, l.size = file, size
	return nil
}

func (l *boundedLogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// serviceLogs is what `serve --log-file` owns: the bounded structured log and a
// per-run crash file. A service manager can then discard stdout and stderr
// without losing a fatal trace.
type serviceLogs struct{ log *boundedLogFile }

func serviceCrashPath(logPath string) string {
	return strings.TrimSuffix(logPath, ".log") + ".crash.log"
}

func openServiceLogs(path string) (*serviceLogs, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve log file: %w", err)
	}
	log, err := openBoundedLogFile(absolute, serviceLogMaxBytes)
	if err != nil {
		return nil, err
	}
	// Keep the last run that actually crashed; an empty file from a clean run
	// must not overwrite it.
	crashPath := serviceCrashPath(absolute)
	if info, statErr := os.Lstat(crashPath); statErr == nil && info.Mode().IsRegular() && info.Size() > 0 {
		if err := os.Rename(crashPath, crashPath+".1"); err != nil {
			_ = log.Close()
			return nil, fmt.Errorf("keep previous crash output: %w", err)
		}
	}
	crash, _, err := openPrivateLog(crashPath, os.O_TRUNC)
	if err != nil {
		_ = log.Close()
		return nil, err
	}
	// SetCrashOutput duplicates the descriptor, so this handle can close.
	err = debug.SetCrashOutput(crash, debug.CrashOptions{})
	_ = crash.Close()
	if err != nil {
		_ = log.Close()
		return nil, fmt.Errorf("register crash output: %w", err)
	}
	return &serviceLogs{log: log}, nil
}

// recordExit writes why the controller is exiting. Under a service manager the
// process's stderr, where the caller also prints it, is discarded.
func (s *serviceLogs) recordExit(err error) {
	slog.New(slog.NewJSONHandler(s.log, nil)).Error("controller_exit", "error", err.Error())
}

func (s *serviceLogs) Close() {
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	_ = s.log.Close()
}
