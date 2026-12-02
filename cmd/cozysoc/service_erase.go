package main

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// controllerStateFiles are the fixed names a controller creates in its state
// directory, in deletion order. config.json is deleted after them, last, so an
// interrupted deletion still leaves the marker that lets the command run again.
var controllerStateFiles = []string{
	storage.Filename + "-journal", storage.Filename + "-wal", storage.Filename + "-shm", storage.Filename,
	localapi.AuthFilename, localapi.SocketFilename,
}

// controllerTempFile matches os.CreateTemp names from the controller's atomic
// config and session-secret writes: the pattern's * becomes decimal digits.
var controllerTempFile = regexp.MustCompile(`^\.(config|controller-auth)-[0-9]+\.tmp$`)

// serviceLogNames are the files `serve --log-file LOG` writes beside LOG: the
// bounded log, its previous generation, and the crash file with its previous run.
func serviceLogNames(logPath string) []string {
	log := filepath.Base(logPath)
	crash := filepath.Base(serviceCrashPath(logPath))
	return []string{log, log + ".1", crash, crash + ".1"}
}

// credentialHolders returns the capabilities whose configuration still holds a
// keychain reference. Deleting config.json would leave those keychain items.
func credentialHolders(data []byte) ([]string, error) {
	cfg, err := config.Parse(data)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, c := range cfg.Capabilities {
		if raw, ok := c.Values["credential_ref"]; ok && strings.TrimSpace(string(raw)) != "null" {
			ids = append(ids, c.ID)
		}
	}
	return ids, nil
}

func reportErasedData(out io.Writer, def serviceDefinition, kept []string) {
	fmt.Fprintf(out, "Deleted the controller's data and configuration in %s and its logs in %s: device history and labels, network enrollment, saved check settings and results, DNS query records read from AdGuard Home, and audit records.\n", def.StateDir, filepath.Dir(def.LogPath))
	if len(kept) > 0 {
		fmt.Fprintf(out, "Kept in %s, because Cozy SOC did not create them: %s\n", def.StateDir, strings.Join(kept, ", "))
	}
	fmt.Fprintf(out, "Kept: the executable %s. The files were deleted normally; this is not a secure erase of the disk, and backups such as Time Machine may still hold copies.\n", def.Executable)
	fmt.Fprint(out, "Connected AdGuard Home or OPNsense systems were not contacted or changed.\n")
}
