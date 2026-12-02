package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/fijimunkii/cozysoc/internal/controller/config"
	"github.com/fijimunkii/cozysoc/internal/controller/localapi"
	"github.com/fijimunkii/cozysoc/internal/controller/secretstore"
	"github.com/fijimunkii/cozysoc/internal/controller/storage"
)

// secretstoreService is the Keychain service name the macOS secret store uses
// (internal/controller/secretstore, macOSKeychainService), shown to the user
// when credentials are left behind.
const secretstoreService = "com.cozysoc.credentials.v1"

// eraseOptions are the choices `service erase-data` takes.
type eraseOptions struct {
	// LeaveKeychain erases even though integration credentials stay in the
	// login keychain; the command names them.
	LeaveKeychain bool
	// Logs also deletes the service log files, which every controller run with
	// the service's log path shares.
	Logs bool
}

// controllerStateFiles are the fixed names a controller creates in its state
// directory, besides config.json, in deletion order. config.json is deleted
// after them so an interrupted deletion leaves the marker until the end.
var controllerStateFiles = []string{
	storage.Filename + "-journal", storage.Filename + "-wal", storage.Filename + "-shm", storage.Filename,
	localapi.AuthFilename, localapi.SocketFilename,
}

// eraseMarker is written into a state directory before erase-data deletes
// anything there and deleted last, so a rerun recognises a directory whose
// database and config.json are already gone.
const eraseMarker = ".cozysoc-erase-in-progress"

// controllerTempFile matches os.CreateTemp names from the controller's atomic
// config and session-secret writes: the pattern's * becomes decimal digits.
var controllerTempFile = regexp.MustCompile(`^\.(config|controller-auth)-[0-9]+\.tmp$`)

// isControllerStateName reports whether name is one a controller creates in its
// state directory.
func isControllerStateName(name string) bool {
	if name == config.Filename || name == eraseMarker || controllerTempFile.MatchString(name) {
		return true
	}
	for _, fixed := range controllerStateFiles {
		if name == fixed {
			return true
		}
	}
	return false
}

// serviceLogNames are the files `serve --log-file LOG` writes beside LOG: the
// bounded log, its previous generation, and the crash file with its previous run.
func serviceLogNames(logPath string) []string {
	log := filepath.Base(logPath)
	crash := filepath.Base(serviceCrashPath(logPath))
	return []string{log, log + ".1", crash, crash + ".1"}
}

// credentialHolder is a capability whose configuration still references a
// keychain credential. Ref is the item's account in the secret store's service.
type credentialHolder struct {
	ID  string
	Ref string
}

// credentialHolders returns the capabilities whose configuration still holds a
// keychain reference. Deleting config.json would leave those keychain items.
func credentialHolders(data []byte) ([]credentialHolder, error) {
	cfg, err := config.Parse(data)
	if err != nil {
		return nil, err
	}
	var holders []credentialHolder
	for _, c := range cfg.Capabilities {
		raw, ok := c.Values["credential_ref"]
		if !ok || strings.TrimSpace(string(raw)) == "null" {
			continue
		}
		var ref string
		// Show only a reference the secret store itself accepts, so the account
		// named to the user is never arbitrary file content.
		if json.Unmarshal(raw, &ref) != nil {
			ref = ""
		} else if parsed, err := secretstore.ParseReference(ref); err != nil {
			ref = ""
		} else {
			ref = parsed.String()
		}
		holders = append(holders, credentialHolder{ID: c.ID, Ref: ref})
	}
	sort.Slice(holders, func(a, b int) bool { return holders[a].ID < holders[b].ID })
	return holders, nil
}

// keychainNotice names the exact keychain items left behind.
func keychainNotice(holders []credentialHolder) string {
	var items []string
	for _, h := range holders {
		if h.Ref == "" {
			items = append(items, fmt.Sprintf("%s (its reference could not be read; find it by its %s entries)", h.ID, secretstoreService))
		} else {
			items = append(items, fmt.Sprintf("%s: account %s", h.ID, h.Ref))
		}
	}
	return fmt.Sprintf("Left in your login keychain, as asked, if they are still there: credentials under the name %s, for %s. In Keychain Access, delete only these accounts; other Cozy SOC installations may use the same name. If a copy of this state directory is still in use, it uses these same accounts, so keep them for it.", secretstoreService, strings.Join(items, "; "))
}

func reportErasedData(out io.Writer, stateDir, logDir string, deletedLogs bool, kept []string) {
	fmt.Fprintf(out, "Deleted the controller's data and configuration in %s: device history and labels, network enrollment, saved check settings and results, DNS query records read from AdGuard Home, and audit records.\n", stateDir)
	if deletedLogs {
		fmt.Fprintf(out, "Deleted its service log files in %s.\n", logDir)
	}
	if len(kept) > 0 {
		fmt.Fprintf(out, "Kept in %s, because Cozy SOC did not create them: %s\n", stateDir, strings.Join(kept, ", "))
	}
	fmt.Fprint(out, "The files were deleted normally; this is not a secure erase of the disk, and backups such as Time Machine may still hold copies. The cozysoc executable was not touched.\n")
	fmt.Fprint(out, "Connected AdGuard Home or OPNsense systems were not contacted or changed.\n")
}
