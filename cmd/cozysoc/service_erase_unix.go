//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/statelock"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// errNothingChanged marks a refusal made before anything was deleted. It ends
// the message the user sees.
var errNothingChanged = errors.New("Nothing was changed") //nolint:staticcheck // A sentence shown to the user.

func refuse(format string, args ...any) error {
	return fmt.Errorf("%s. %w", fmt.Sprintf(format, args...), errNothingChanged)
}

// eraseData deletes a stopped controller's data in stateDir and the service
// logs. It runs only when no service is registered, so launchd cannot start a
// controller during it, and it holds the state-directory lock that every
// controller holds while it runs. It makes every check through the directories
// it opened and locked, before it deletes anything.
func (e serviceEnv) eraseData(ctx context.Context, stateDirFlag string, opts eraseOptions, out io.Writer) error {
	leaveKeychain := opts.LeaveKeychain
	if err := e.checkUser(); err != nil {
		return err
	}
	if registered, err := e.registered(ctx); err != nil {
		return err
	} else if registered {
		return refuse("a Cozy SOC service is still registered; run `cozysoc service uninstall` first")
	}
	// Cleaning a path removes "dir/.." without following a symlink at dir, so
	// such a path can name a different directory than the file system would.
	for _, part := range strings.Split(filepath.ToSlash(stateDirFlag), "/") {
		if part == ".." {
			return refuse("%q contains \"..\"; give the state directory's own path", stateDirFlag)
		}
	}
	stateDir, err := resolveStateDir(stateDirFlag)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(stateDir) {
		return refuse("%q is not an absolute path", stateDir)
	}
	// A controller from before the state-directory lock does not hold it.
	if current, probeErr := e.probe(ctx, stateDir); probeErr == nil {
		return refuse("a controller (pid %d) is running for %s; stop it first", current.PID, stateDir)
	}

	state, err := e.openStateDir(stateDir, leaveKeychain)
	if err != nil {
		return err
	}
	defer state.Release()
	// The service log directory is shared by every controller started with the
	// service's log path, so its files are deleted only when asked.
	logDir := filepath.Dir(e.logPath())
	var logs *os.File
	if opts.Logs {
		if logs, err = e.openOwnedDir(logDir, unix.O_NOFOLLOW); err != nil {
			return err
		}
	}
	if logs != nil {
		defer logs.Close()
	}
	// The service log directory is never a state directory, with or without
	// --logs: removing it would break a later `serve --log-file`.
	if stateInfo, err := state.Dir().Stat(); err != nil {
		return refuse("cannot inspect %s: %v", stateDir, err)
	} else if logInfo, err := os.Stat(logDir); err == nil && os.SameFile(stateInfo, logInfo) {
		return refuse("%s is the service log directory, not a state directory", stateDir)
	}

	stateNames, err := stateNamesInOrder(state.Dir())
	if err != nil {
		return refuse("cannot list %s: %v", stateDir, err)
	}
	// finalCheck runs last, after anything that can block: if a service was
	// installed or the command was stopped meanwhile, delete nothing.
	finalCheck := func() error {
		if registered, err := e.registered(ctx); err != nil {
			return refuse("could not confirm that no service is registered: %v", err)
		} else if registered {
			return refuse("a Cozy SOC service was registered while this ran")
		}
		if err := ctx.Err(); err != nil {
			return refuse("interrupted: %v", err)
		}
		return nil
	}
	if !state.hasConfig {
		if err := finalCheck(); err != nil {
			return err
		}
		// Only an empty directory gets here: a deletion that stopped after
		// removing every file. Everything else, logs included, is already gone.
		if err := removeEmptyDir(state.Dir(), stateDir); err != nil {
			return fmt.Errorf("remove the empty state directory %s: %w", stateDir, err)
		}
		fmt.Fprintf(out, "%s held no Cozy SOC data; removed the empty directory.\n", stateDir)
		return nil
	}
	// The log files are shared by every controller started with the service's
	// log path, including one started by hand for another state directory.
	// Each holds a shared lock on its open log files; take them exclusively
	// for the deletion, and refuse if any is in use.
	var held []*os.File
	var keptLogs []string
	deletedLogs := 0
	if logs != nil {
		held, err = lockLogsForDeletion(logs, logDir, serviceLogNames(e.logPath()))
		if err != nil {
			return err
		}
		defer func() {
			for _, file := range held {
				_ = file.Close()
			}
		}()
	}

	// The output and errors must survive the deletion, so neither can be a log
	// file that is about to be deleted.
	streams := []*os.File{os.Stderr}
	if outFile, ok := out.(*os.File); ok {
		streams = append(streams, outFile)
	}
	for _, stream := range streams {
		streamInfo, err := stream.Stat()
		if err != nil {
			continue
		}
		for _, file := range held {
			if logInfo, err := file.Stat(); err == nil && os.SameFile(streamInfo, logInfo) {
				return refuse("this command's output or errors go to %s, which it would delete; send them elsewhere", filepath.Join(logDir, file.Name()))
			}
		}
	}

	// Record that an erase is under way, so a rerun recognises this directory
	// after the database and config.json are gone. This comes before the
	// keychain notice: if the directory cannot be written, no advice to delete
	// keychain items is ever shown. A marker this run created is removed if it
	// then deletes nothing.
	var st unix.Stat_t
	markerExisted := unix.Fstatat(int(state.Dir().Fd()), eraseMarker, &st, unix.AT_SYMLINK_NOFOLLOW) == nil
	markerFD, err := unix.Openat(int(state.Dir().Fd()), eraseMarker, unix.O_WRONLY|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return refuse("cannot mark %s for erasing: %v", stateDir, err)
	}
	_ = unix.Close(markerFD)
	abandon := func(err error) error {
		if !markerExisted {
			_ = unix.Unlinkat(int(state.Dir().Fd()), eraseMarker, 0)
		}
		return err
	}

	// Name the keychain items before deleting config.json, the only record of
	// them, so the notice survives a deletion that stops partway.
	if len(state.orphaned) > 0 {
		if _, err := fmt.Fprintln(out, keychainNotice(state.orphaned)); err != nil {
			return abandon(refuse("could not write the list of keychain items to leave behind: %v", err))
		}
	}

	if err := finalCheck(); err != nil {
		if len(state.orphaned) > 0 {
			err = fmt.Errorf("%w. Ignore the keychain list above: the configuration was kept and still uses those credentials", err)
		}
		return abandon(err)
	}

	// Checks are done. Logs go first and config.json last, so until the end a
	// failure leaves config.json in place and running the command again
	// finishes the deletion.
	partial := func(err error) error {
		retry := "cozysoc service erase-data --state-dir " + shellQuote(stateDir)
		if leaveKeychain {
			retry += " --leave-keychain-items"
		}
		if opts.Logs {
			retry += " --logs"
		}
		err = fmt.Errorf("%w. Deletion stopped partway; run `%s` again", err, retry)
		var cfg unix.Stat_t
		if len(state.orphaned) > 0 && unix.Fstatat(int(state.Dir().Fd()), config.Filename, &cfg, unix.AT_SYMLINK_NOFOLLOW) == nil {
			err = fmt.Errorf("%w. Keep the keychain items listed above until it finishes: config.json is still there and still uses them", err)
		}
		return err
	}
	if logs != nil {
		if deletedLogs, err = removeLockedLogs(logs, logDir, held); err != nil {
			return partial(err)
		}
		// A controller can create or rotate log files while this runs; those
		// are its own, so they stay and are named.
		for _, name := range serviceLogNames(e.logPath()) {
			var st unix.Stat_t
			if err := unix.Fstatat(int(logs.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err == nil {
				keptLogs = append(keptLogs, name)
			}
		}
		// The log directory itself is kept: an install running at the same time
		// may have just prepared it for its controller.
	}
	kept, err := removeIn(state.Dir(), stateDir, stateNames)
	if err != nil {
		return partial(err)
	}
	if len(kept) == 0 {
		if err := removeEmptyDir(state.Dir(), stateDir); err != nil {
			return partial(err)
		}
	}
	reportErasedData(out, stateDir, logDir, deletedLogs > 0, kept)
	if present := presentServiceLogs(logDir, serviceLogNames(e.logPath())); !opts.Logs && len(present) > 0 {
		// The state directory is gone now, so a rerun with --logs cannot reach
		// the logs; name them instead.
		fmt.Fprintf(out, "The service log files in %s were kept; they are shared by any controller run as the service. If they belong to this controller, delete %s there yourself while no controller is running.\n", logDir, strings.Join(present, ", "))
	}
	if len(keptLogs) > 0 {
		fmt.Fprintf(out, "Kept in %s, because they were not the regular log files locked at the start (a running controller may have created or replaced them, or they are links): %s\n", logDir, strings.Join(keptLogs, ", "))
	}
	return nil
}

// registered reports whether launchd has the job loaded or its definition exists.
func (e serviceEnv) registered(ctx context.Context) (bool, error) {
	loaded, _, err := e.job.Query(ctx)
	if err != nil {
		return false, err
	}
	_, statErr := os.Lstat(e.plistPath())
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return false, fmt.Errorf("inspect the service definition: %w", statErr)
	}
	return loaded || statErr == nil, nil
}

// openStateDir locks stateDir and checks it is a Cozy SOC state directory with
// no saved credential. A missing directory is refused, since it usually means
// a mistyped path.
// lockedState is a locked state directory and whether it holds config.json.
type lockedState struct {
	*statelock.Lock
	hasConfig bool
	// orphaned lists the keychain credentials left behind because the user
	// chose --leave-keychain-items.
	orphaned []credentialHolder
}

func (e serviceEnv) openStateDir(stateDir string, leaveKeychain bool) (*lockedState, error) {
	before, err := os.Lstat(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, refuse("%s does not exist; check the path (a quoted ~ is not expanded by the shell)", stateDir)
	}
	if err != nil {
		return nil, refuse("cannot inspect %s: %v", stateDir, err)
	}
	if !before.IsDir() || !e.ownedByUser(before) {
		return nil, refuse("%s is not a directory owned by this user", stateDir)
	}
	lock, err := statelock.AcquireNoFollow(stateDir)
	if errors.Is(err, statelock.ErrHeld) {
		return nil, refuse("another process holds the lock on %s: a controller, perhaps one still starting or stopping, or another erase-data; stop it or let it finish first", stateDir)
	}
	if err != nil {
		return nil, refuse("cannot lock %s: %v", stateDir, err)
	}
	opened, err := lock.Dir().Stat()
	if err != nil || !os.SameFile(before, opened) || !e.ownedByUser(opened) {
		_ = lock.Release()
		return nil, refuse("%s changed while it was being checked", stateDir)
	}
	hasConfig, orphaned, err := checkStateConfig(lock.Dir(), stateDir, leaveKeychain)
	if err != nil {
		_ = lock.Release()
		return nil, err
	}
	return &lockedState{Lock: lock, hasConfig: hasConfig, orphaned: orphaned}, nil
}

// openOwnedDir opens a user-owned real directory and confirms the open
// directory is the one at path. It returns nil for a directory that does not
// exist.
func (e serviceEnv) openOwnedDir(path string, flags int) (*os.File, error) {
	before, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refuse("cannot inspect %s: %v", path, err)
	}
	if !before.IsDir() || !e.ownedByUser(before) {
		return nil, refuse("%s is not a directory owned by this user", path)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|flags, 0)
	if err != nil {
		return nil, refuse("cannot open %s: %v", path, err)
	}
	dir := os.NewFile(uintptr(fd), path)
	opened, err := dir.Stat()
	if err != nil || !os.SameFile(before, opened) {
		_ = dir.Close()
		return nil, refuse("%s changed while it was being checked", path)
	}
	return dir, nil
}

// checkStateConfig reads config.json inside the open directory without
// following a symlink or blocking on a special file, and requires a valid
// controller configuration with no saved credential. A directory without one
// passes only if it is empty, as after a deletion that stopped just before
// removing the directory; it reports false then.
func checkStateConfig(dir *os.File, stateDir string, leaveKeychain bool) (bool, []credentialHolder, error) {
	exists := func(name string) (bool, error) {
		var st unix.Stat_t
		err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			return false, nil
		}
		return err == nil, err
	}
	// A volume can resolve a controller name to a file listed under another
	// spelling (case, Unicode normalization). Such a file would pass the checks
	// below but not be deleted by its exact name. Refuse it.
	if listed, err := listDir(int(dir.Fd())); err != nil {
		return false, nil, refuse("cannot list %s: %v", stateDir, err)
	} else if alias, err := aliasedName(dir, listed, append(append([]string{}, controllerStateFiles...), config.Filename, eraseMarker)); err != nil {
		return false, nil, refuse("cannot inspect %s: %v", stateDir, err)
	} else if alias != "" {
		return false, nil, refuse("%s has a file that this volume treats as %s under another spelling, such as different case; rename it back or move it away first", stateDir, alias)
	}
	// A controller always creates cozysoc.db, and an erase that stopped partway
	// leaves its marker; config.json alone is weak evidence, since another
	// tool's file could match the schema.
	marked, err := exists(eraseMarker)
	if err != nil {
		return false, nil, refuse("cannot inspect %s: %v", stateDir, err)
	}
	hasDB, err := exists(storage.Filename)
	if err != nil {
		return false, nil, refuse("cannot inspect %s: %v", stateDir, err)
	}
	fd, err := unix.Openat(int(dir.Fd()), config.Filename, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		if marked {
			return true, nil, nil // Finishing an erase that stopped after config.json.
		}
		names, listErr := listDir(int(dir.Fd()))
		if listErr != nil {
			return false, nil, refuse("cannot list %s: %v", stateDir, listErr)
		}
		if len(names) > 0 {
			return false, nil, refuse("%s has no %s, so it does not look like a Cozy SOC state directory; check the path (the default is ~/Library/Application Support/cozysoc)", stateDir, config.Filename)
		}
		return false, nil, nil
	}
	if err != nil {
		return false, nil, refuse("its %s cannot be read: %v", config.Filename, err)
	}
	file := os.NewFile(uintptr(fd), config.Filename)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false, nil, refuse("%s in %s is not a regular file", config.Filename, stateDir)
	}
	if !hasDB && !marked {
		return false, nil, refuse("%s has a %s but no %s, so it does not look like a Cozy SOC state directory; check the path", stateDir, config.Filename, storage.Filename)
	}
	data, err := io.ReadAll(io.LimitReader(file, config.MaxConfigBytes+1))
	if err != nil {
		return false, nil, refuse("cannot read %s: %v", filepath.Join(stateDir, config.Filename), err)
	}
	holders, err := credentialHolders(data)
	if err != nil {
		return false, nil, refuse("%s in %s is not a valid Cozy SOC configuration (%v)", config.Filename, stateDir, err)
	}
	if len(holders) > 0 && !leaveKeychain {
		var ids []string
		for _, h := range holders {
			ids = append(ids, h.ID)
		}
		return false, nil, refuse("the configuration of %s still refers to a credential in your login keychain, and deleting it would leave that item there. Start a controller for this directory (`cozysoc serve --state-dir %s`), run `cozysoc adguard-disconnect --state-dir %s` or `cozysoc opnsense-disconnect --state-dir %s` in another terminal, stop the controller, then run erase-data again; if a copy of this state directory is still in use, it shares these credentials, so leave them for it instead. If the controller cannot start, or you already removed the item, run erase-data with --leave-keychain-items", strings.Join(ids, " and "), shellQuote(stateDir), shellQuote(stateDir), shellQuote(stateDir))
	}
	return true, holders, nil
}

// lockLogsForDeletion takes an exclusive lock on each existing regular log file
// in dir, refusing if a running controller holds one. The returned files keep
// the locks until closed.
func lockLogsForDeletion(dir *os.File, path string, names []string) ([]*os.File, error) {
	var held []*os.File
	release := func() {
		for _, file := range held {
			_ = file.Close()
		}
	}
	listed, err := listDir(int(dir.Fd()))
	if err != nil {
		return nil, refuse("cannot list %s: %v", path, err)
	}
	if alias, err := aliasedName(dir, listed, names); err != nil {
		return nil, refuse("cannot inspect %s: %v", path, err)
	} else if alias != "" {
		return nil, refuse("%s has a file that this volume treats as %s under another spelling, such as different case, and may not be a Cozy SOC log; rename it or move it away first", path, alias)
	}
	present := make(map[string]bool, len(listed))
	for _, name := range listed {
		present[name] = true
	}
	for _, name := range names {
		if !present[name] {
			continue
		}
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) {
			continue // Missing, or a symlink, which no controller logs to: left alone.
		}
		if err != nil {
			release()
			return nil, refuse("cannot open %s: %v", filepath.Join(path, name), err)
		}
		file := os.NewFile(uintptr(fd), name)
		if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
			_ = file.Close()
			continue // Not a log file a controller writes: left alone.
		}
		held = append(held, file)
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
			release()
			return nil, refuse("%s is in use by a running controller; stop it first", filepath.Join(path, name))
		} else if err != nil {
			release()
			return nil, refuse("cannot lock %s: %v", filepath.Join(path, name), err)
		}
	}
	return held, nil
}

// removeLockedLogs unlinks only the log files this command opened and locked,
// and only while their names still refer to those files. A log a controller
// created after the lock scan belongs to that controller and is left alone.
func removeLockedLogs(dir *os.File, path string, held []*os.File) (int, error) {
	deleted := 0
	for _, file := range held {
		name := file.Name()
		locked, err := file.Stat()
		if err != nil {
			return deleted, fmt.Errorf("inspect %s: %w", filepath.Join(path, name), err)
		}
		// Look the name up in the pinned directory, without following links.
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ELOOP) {
			continue
		}
		if err != nil {
			return deleted, fmt.Errorf("inspect %s: %w", filepath.Join(path, name), err)
		}
		named := os.NewFile(uintptr(fd), name)
		current, err := named.Stat()
		_ = named.Close()
		if err != nil {
			return deleted, fmt.Errorf("inspect %s: %w", filepath.Join(path, name), err)
		}
		if !os.SameFile(locked, current) {
			continue // Replaced since the lock scan: someone else's file.
		}
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); errors.Is(err, unix.ENOENT) {
			continue
		} else if err != nil {
			return deleted, fmt.Errorf("delete %s: %w", filepath.Join(path, name), err)
		}
		deleted++
	}
	return deleted, nil
}

// presentServiceLogs returns the service log files dir lists under their
// exact names.
func presentServiceLogs(dir string, names []string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var present []string
	for _, name := range names {
		for _, entry := range entries {
			if entry.Name() == name {
				present = append(present, name)
			}
		}
	}
	return present
}

// aliasedName returns the first of names that resolves to a file in dir
// although dir does not list that exact name: the volume maps it to an entry
// spelled differently, as case-insensitive or normalizing volumes do.
func aliasedName(dir *os.File, listed, names []string) (string, error) {
	present := make(map[string]bool, len(listed))
	for _, name := range listed {
		present[name] = true
	}
	for _, name := range names {
		if present[name] {
			continue
		}
		var st unix.Stat_t
		err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return "", err
		}
		return name, nil
	}
	return "", nil
}

// stateNamesInOrder lists what to delete: temporary files, then the fixed
// names, with config.json last.
func stateNamesInOrder(dir *os.File) ([]string, error) {
	entries, err := listDir(int(dir.Fd()))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range entries {
		if controllerTempFile.MatchString(name) {
			names = append(names, name)
		}
	}
	names = append(names, controllerStateFiles...)
	return append(names, config.Filename, eraseMarker), nil
}

// removeIn unlinks the named entries inside dir, in order, without following
// symlinks, and skips directories. It returns what is left in dir.
func removeIn(dir *os.File, path string, names []string) ([]string, error) {
	fd := int(dir.Fd())
	// Delete only entries whose exact name is in the directory: on a
	// case-insensitive volume, "controller.sock" would otherwise also resolve
	// to someone else's "Controller.sock".
	listed, err := listDir(fd)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", path, err)
	}
	present := make(map[string]bool, len(listed))
	for _, name := range listed {
		present[name] = true
	}
	for _, name := range names {
		if !present[name] {
			continue
		}
		var st unix.Stat_t
		err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", filepath.Join(path, name), err)
		}
		// Each name is deleted only as the kind of file a controller creates:
		// a socket for controller.sock, a regular file otherwise.
		want := uint32(unix.S_IFREG)
		if name == localapi.SocketFilename {
			want = unix.S_IFSOCK
		}
		if uint32(st.Mode)&unix.S_IFMT != want {
			continue
		}
		if err := unix.Unlinkat(fd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return nil, fmt.Errorf("delete %s: %w", filepath.Join(path, name), err)
		}
	}
	left, err := listDir(fd)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", path, err)
	}
	return left, nil
}

// listDir lists a directory through a fresh descriptor, so each call sees
// current entries.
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

// removeEmptyDir removes path if it is still the open directory. rmdir removes
// only an empty directory, so at worst a different empty directory moved to
// the same path in the instant after the check is removed.
func removeEmptyDir(dir *os.File, path string) error {
	opened, err := dir.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	if !os.SameFile(opened, current) {
		return fmt.Errorf("%s was replaced by another directory during deletion, so it was not removed; check what is there now before running erase-data again", path)
	}
	return unix.Rmdir(path)
}
