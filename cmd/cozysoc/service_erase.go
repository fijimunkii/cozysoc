package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fijimunkii/cozysoc/internal/controller/capability"
	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// isControllerStateEntry reports whether a controller creates this name in its
// state directory. `uninstall --delete-data` removes only these, so a state
// directory that was pointed at a folder holding other files keeps them.
func isControllerStateEntry(name string) bool {
	switch name {
	case config.Filename, localapi.AuthFilename, localapi.SocketFilename,
		storage.Filename, storage.Filename + "-wal", storage.Filename + "-shm", storage.Filename + "-journal":
		return true
	}
	for _, prefix := range []string{".config-", ".controller-auth-"} {
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".tmp") {
			return true
		}
	}
	return false
}

// serviceLogFiles are the files `serve --log-file LOG` writes: the bounded log,
// its previous generation, and the crash file with its previous run.
func serviceLogFiles(logPath string) []string {
	crash := serviceCrashPath(logPath)
	return []string{logPath, logPath + ".1", crash, crash + ".1"}
}

// checkErasable confirms, before anything changes, that stateDir is a Cozy SOC
// state directory this user owns and that erasing it would not orphan a saved
// integration credential in the login keychain.
func (e serviceEnv) checkErasable(stateDir string) error {
	if !filepath.IsAbs(stateDir) {
		return fmt.Errorf("refusing to delete data in %q because it is not an absolute path", stateDir)
	}
	info, err := os.Lstat(stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect the state directory: %w", err)
	}
	if !info.IsDir() || !e.ownedByUser(info) {
		return fmt.Errorf("refusing to delete data in %s because it is not a directory owned by this user", stateDir)
	}
	configPath := filepath.Join(stateDir, config.Filename)
	configInfo, err := os.Lstat(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("refusing to delete data in %s because it has no %s, so it does not look like a Cozy SOC state directory", stateDir, config.Filename)
	}
	if err != nil || !configInfo.Mode().IsRegular() || configInfo.Size() > config.MaxConfigBytes {
		return fmt.Errorf("refusing to delete data in %s because its %s cannot be checked for saved credentials", stateDir, config.Filename)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", configPath, err)
	}
	var cfg struct {
		Capabilities []capability.Configuration `json:"capabilities"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("refusing to delete data in %s because its %s cannot be checked for saved credentials", stateDir, config.Filename)
	}
	var connected []string
	for _, c := range cfg.Capabilities {
		if raw, ok := c.Values["credential_ref"]; ok && strings.TrimSpace(string(raw)) != "null" {
			connected = append(connected, c.ID)
		}
	}
	if len(connected) > 0 {
		sort.Strings(connected)
		return fmt.Errorf("refusing to delete data because %s still has a credential saved in your login keychain, and deleting the configuration would leave it there. Run `cozysoc adguard-disconnect` or `cozysoc opnsense-disconnect` first, then uninstall again", strings.Join(connected, " and "))
	}
	return nil
}

// eraseControllerData removes the controller's own files from stateDir and the
// service logs. It removes the directory only when nothing else is left in it.
// It returns the names it kept because the controller does not create them.
func eraseControllerData(stateDir, logPath string) (kept []string, err error) {
	entries, err := os.ReadDir(stateDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("list the state directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !isControllerStateEntry(name) || entry.IsDir() {
			kept = append(kept, name)
			continue
		}
		// os.Remove deletes a symlink itself, never its target.
		if err := os.Remove(filepath.Join(stateDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("delete %s: %w", filepath.Join(stateDir, name), err)
		}
	}
	if len(kept) == 0 {
		if err := os.Remove(stateDir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("remove the empty state directory: %w", err)
		}
	}
	for _, path := range serviceLogFiles(logPath) {
		info, statErr := os.Lstat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil || !info.Mode().IsRegular() {
			kept = append(kept, path)
			continue
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("delete %s: %w", path, err)
		}
	}
	// Leaves the log directory in place if anything else is in it.
	_ = os.Remove(filepath.Dir(logPath))
	return kept, nil
}

func reportErasedData(out io.Writer, def serviceDefinition, kept []string) {
	fmt.Fprintf(out, "Deleted the controller's data and configuration in %s and its logs in %s: device history, labels, network enrollment, saved check settings, check history and audit records.\n", def.StateDir, filepath.Dir(def.LogPath))
	if len(kept) > 0 {
		fmt.Fprintf(out, "Kept, because Cozy SOC did not create them: %s\n", strings.Join(kept, ", "))
	}
	fmt.Fprintf(out, "Kept: the executable %s. The files were deleted normally; this is not a secure erase of the disk, and backups such as Time Machine may still hold copies.\n", def.Executable)
	fmt.Fprint(out, "Connected AdGuard Home or OPNsense systems were not contacted or changed.\n")
}
