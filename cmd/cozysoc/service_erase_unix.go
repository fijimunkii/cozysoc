//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/statelock"
)

// checkErasable confirms, before anything changes, that stateDir is a Cozy SOC
// state directory this user owns, that the log directory is a real directory,
// and that erasing would not orphan a saved integration credential. A missing
// directory has nothing to delete and passes.
func (e serviceEnv) checkErasable(stateDir, logDir string) error {
	if !filepath.IsAbs(stateDir) {
		return fmt.Errorf("refusing to delete data in %q because it is not an absolute path", stateDir)
	}
	for _, dir := range []string{stateDir, logDir} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect %s: %w", dir, err)
		}
		if !info.IsDir() || !e.ownedByUser(info) {
			return fmt.Errorf("refusing to delete data in %s because it is not a directory owned by this user", dir)
		}
	}
	dir, err := os.Open(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", stateDir, err)
	}
	defer dir.Close()
	return checkStateConfig(dir, stateDir)
}

// checkStateConfig reads config.json inside the open directory without
// following a symlink and requires a valid controller configuration with no
// saved credential.
func checkStateConfig(dir *os.File, stateDir string) error {
	fd, err := unix.Openat(int(dir.Fd()), config.Filename, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("refusing to delete data in %s because it has no %s, so it does not look like a Cozy SOC state directory", stateDir, config.Filename)
	}
	if err != nil {
		return fmt.Errorf("refusing to delete data in %s because its %s cannot be read: %w", stateDir, config.Filename, err)
	}
	file := os.NewFile(uintptr(fd), config.Filename)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to delete data in %s because its %s is not a regular file", stateDir, config.Filename)
	}
	data, err := io.ReadAll(io.LimitReader(file, config.MaxConfigBytes+1))
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Join(stateDir, config.Filename), err)
	}
	holders, err := credentialHolders(data)
	if err != nil {
		return fmt.Errorf("refusing to delete data in %s because its %s is not a valid Cozy SOC configuration (%v)", stateDir, config.Filename, err)
	}
	if len(holders) > 0 {
		sort.Strings(holders)
		return fmt.Errorf("refusing to delete data because %s still has a credential saved in your login keychain, and deleting the configuration would leave it there. Run `cozysoc adguard-disconnect` or `cozysoc opnsense-disconnect` first, then uninstall again", strings.Join(holders, " and "))
	}
	return nil
}

// eraseControllerData deletes the controller's own files from stateDir and the
// service logs. It holds the state-directory lock throughout, so no controller
// is running there or can start, and works only through the directories it
// opened and checked, so a path swapped for a symlink is not followed. It
// returns the names it kept because the controller does not create them.
func (e serviceEnv) eraseControllerData(stateDir, logPath string) ([]string, error) {
	var kept []string
	if _, err := os.Lstat(stateDir); err == nil {
		lock, err := statelock.Acquire(stateDir)
		if errors.Is(err, statelock.ErrHeld) {
			return nil, fmt.Errorf("a controller is still using %s", stateDir)
		}
		if err != nil {
			return nil, err
		}
		defer lock.Release()
		if err := e.sameOwnedDir(lock.Dir(), stateDir); err != nil {
			return nil, err
		}
		// Check again: a credential may have been saved since the first check.
		if err := checkStateConfig(lock.Dir(), stateDir); err != nil {
			return nil, err
		}
		names := append(append([]string{}, controllerStateFiles...), config.Filename)
		stateKept, err := removeIn(lock.Dir(), stateDir, names, controllerTempFile.MatchString)
		if err != nil {
			return nil, err
		}
		kept = append(kept, stateKept...)
		if len(stateKept) == 0 {
			if err := removeEmptyDir(lock.Dir(), stateDir); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect %s: %w", stateDir, err)
	}

	logDir := filepath.Dir(logPath)
	fd, err := unix.Open(logDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return kept, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open the log directory %s: %w", logDir, err)
	}
	dir := os.NewFile(uintptr(fd), logDir)
	defer dir.Close()
	if err := e.sameOwnedDir(dir, logDir); err != nil {
		return nil, err
	}
	if _, err := removeIn(dir, logDir, serviceLogNames(logPath), nil); err != nil {
		return nil, err
	}
	// The log directory may hold other files; leave it then.
	if err := removeEmptyDir(dir, logDir); err != nil && !errors.Is(err, unix.ENOTEMPTY) && !errors.Is(err, unix.EEXIST) {
		return nil, err
	}
	return kept, nil
}

// sameOwnedDir confirms the open directory is still the user-owned directory at
// path, not something swapped in after it was checked.
func (e serviceEnv) sameOwnedDir(dir *os.File, path string) error {
	opened, err := dir.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	if !current.IsDir() || !os.SameFile(opened, current) || !e.ownedByUser(opened) {
		return fmt.Errorf("%s changed while it was being checked, so nothing in it was deleted", path)
	}
	return nil
}

// removeIn unlinks the named regular files, sockets and symlinks inside dir,
// in order, without following symlinks, then any other entry extra accepts.
// It returns the entries it kept: directories and names it does not own.
func removeIn(dir *os.File, path string, names []string, extra func(string) bool) ([]string, error) {
	fd := int(dir.Fd())
	ordered := append([]string{}, names...)
	if extra != nil {
		entries, err := listDir(fd)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", path, err)
		}
		for _, name := range entries {
			if extra(name) {
				// Temporary files go before config.json, which stays last.
				ordered = append([]string{name}, ordered...)
			}
		}
	}
	for _, name := range ordered {
		var st unix.Stat_t
		err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", filepath.Join(path, name), err)
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			continue
		}
		if err := unix.Unlinkat(fd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return nil, fmt.Errorf("delete %s: %w", filepath.Join(path, name), err)
		}
	}
	// Whatever is left was not ours, or is a directory with one of our names.
	kept, err := listDir(fd)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", path, err)
	}
	return kept, nil
}

// listDir lists a directory through a fresh descriptor for it, so repeated
// reads see current entries.
func listDir(fd int) ([]string, error) {
	dup, err := unix.Openat(fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(dup), ".")
	defer file.Close()
	names, err := file.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// removeEmptyDir removes path if it is still the open directory and is empty.
func removeEmptyDir(dir *os.File, path string) error {
	opened, err := dir.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(opened, current) {
		return nil
	}
	return unix.Rmdir(path)
}
