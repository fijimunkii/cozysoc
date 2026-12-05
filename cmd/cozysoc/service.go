package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// The alpha registers one per-user launchd agent that runs the fixed
// `serve --state-dir DIR --log-file LOG` subcommand of this executable, with the
// gateway, resolver and HTTPS checks enabled. It is a CLI-only path: nothing
// here is reachable from the web process or the controller API, and no caller
// can supply another program, label or argument list.
const (
	serviceLabel        = "com.cozysoc.controller"
	serviceReadyTimeout = 20 * time.Second
	serviceStopTimeout  = 30 * time.Second
	servicePollInterval = 200 * time.Millisecond
)

var errServiceUnsupported = errors.New("service registration is implemented only as a per-user launchd agent on macOS")

const serviceUsage = `usage:
  cozysoc service install [--state-dir PATH]
  cozysoc service status [--state-dir PATH]
  cozysoc service uninstall
  cozysoc service erase-data --state-dir PATH [--logs] [--leave-keychain-items]`

// launchdJob is the whole launchd surface this command uses, for one fixed label
// in the calling user's GUI domain.
type launchdJob interface {
	// Query reports whether the job is loaded and the PID launchd reports for it
	// (0 when launchd reports none).
	Query(ctx context.Context) (loaded bool, pid int, err error)
	Bootstrap(ctx context.Context, plistPath string) error
	// Bootout requests unload. Callers confirm the result with Query.
	Bootout(ctx context.Context) error
}

type serviceEnv struct {
	euid        int
	home        string
	tempDir     string
	executable  func() (string, error)
	ownedByUser func(os.FileInfo) bool
	ownedByRoot func(os.FileInfo) bool
	// othersMayWrite reports an access control entry that lets another
	// account change the path, which the mode bits do not show.
	othersMayWrite func(path string) (bool, error)
	// ignoresOwnership reports a volume mounted to ignore ownership, where
	// every account counts as the owner.
	ignoresOwnership func(path string) (bool, error)
	job              launchdJob
	probe            func(ctx context.Context, stateDir string) (api.Status, error)
	// registerApp tells LaunchServices about the controller app, which macOS
	// needs before it can attribute the agent's local network traffic to it.
	registerApp  func(ctx context.Context, bundle string) error
	readyTimeout time.Duration
	stopTimeout  time.Duration
	pollInterval time.Duration
}

type serviceDefinition struct {
	Executable string
	StateDir   string
	LogPath    string
	// ActiveChecks passes serviceCheckFlags. Definitions written before the
	// service enabled the checks lack them and are still recognized.
	ActiveChecks bool
	// AppBundle names Cozy SOC.app as the code responsible for the agent, so
	// macOS can grant it Local Network access.
	AppBundle bool
}

// serviceCheckFlags enable the gateway, resolver and HTTPS checks in the
// installed controller. They make the checks available; each run still needs
// its own approval in the browser or Terminal.
var serviceCheckFlags = []string{"--experimental-gateway-checks", "--experimental-resolver-checks", "--experimental-https-checks"}

func (d serviceDefinition) arguments() []string {
	args := []string{d.Executable, "serve", "--state-dir", d.StateDir, "--log-file", d.LogPath}
	if d.ActiveChecks {
		args = append(args, serviceCheckFlags...)
	}
	return args
}

func runServiceCommand(ctx context.Context, args []string, stdout, stderr *os.File) error {
	if len(args) == 0 {
		return errors.New(serviceUsage)
	}
	fs := flag.NewFlagSet("service "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := ""
	var erase eraseOptions
	switch args[0] {
	case "install", "status":
		fs.StringVar(&stateDir, "state-dir", "", "controller state directory")
	case "erase-data":
		fs.StringVar(&stateDir, "state-dir", "", "controller state directory")
		fs.BoolVar(&erase.LeaveKeychain, "leave-keychain-items", false, "erase even though integration credentials stay in the login keychain")
		fs.BoolVar(&erase.Logs, "logs", false, "also delete the service log files, shared by every controller run as the service")
	case "uninstall":
	default:
		return errors.New(serviceUsage)
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("service %s takes flags only", args[0])
	}
	if args[0] == "erase-data" && stateDir == "" {
		// Never fall back to the default directory for a deletion, for example
		// when a script passes an unset variable.
		return errors.New("service erase-data needs --state-dir PATH; it never assumes the default directory")
	}
	env, err := newServiceEnv()
	if err != nil {
		return err
	}
	switch args[0] {
	case "install":
		return env.install(ctx, stateDir, stdout)
	case "status":
		return env.status(ctx, stateDir, stdout)
	case "erase-data":
		return env.eraseData(ctx, stateDir, erase, stdout)
	default:
		return env.uninstall(ctx, stdout)
	}
}

func (e serviceEnv) plistPath() string {
	return filepath.Join(e.home, "Library", "LaunchAgents", serviceLabel+".plist")
}

func (e serviceEnv) logPath() string {
	return serviceLogPath(e.home)
}

// serviceLogPath is the service's log file in a home directory. `service
// install` names it, and `serve --launchd` uses it when given no --log-file.
func serviceLogPath(home string) string {
	return filepath.Join(home, "Library", "Logs", "cozysoc", "controller.log")
}

func (e serviceEnv) checkUser() error {
	if e.euid == 0 {
		return errors.New("refusing to register a per-user service as root; run this command as the logged-in user without sudo")
	}
	if !filepath.IsAbs(e.home) {
		return errors.New("the user home directory could not be resolved; nothing was registered")
	}
	return nil
}

// resolveExecutable returns the stable on-disk path launchd will run. The
// definition points at this executable in place; nothing is copied.
func (e serviceEnv) resolveExecutable() (string, error) {
	raw, err := e.executable()
	if err != nil {
		return "", fmt.Errorf("resolve the cozysoc executable: %w", err)
	}
	path, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "", fmt.Errorf("resolve the cozysoc executable: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("inspect the cozysoc executable: %w", err)
	}
	if !filepath.IsAbs(path) || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", errors.New("the cozysoc executable is not a regular executable file")
	}
	if info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
		return "", errors.New("refusing to register an executable that another user or group can replace; it must be owned by you and not group- or world-writable")
	}
	if err := e.refuseOthersWrite(path); err != nil {
		return "", err
	}
	if temp, tempErr := filepath.EvalSymlinks(e.tempDir); tempErr == nil && temp != "" && pathWithin(path, temp) {
		return "", errors.New("refusing to register a temporary executable (for example from `go run`); build or unpack cozysoc to a stable location first")
	}
	return path, nil
}

func pathWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validServicePath(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !utf8.ValidString(path) {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func renderServicePlist(def serviceDefinition) ([]byte, error) {
	for _, path := range []string{def.Executable, def.StateDir, def.LogPath} {
		if !validServicePath(path) {
			return nil, errors.New("service paths must be clean absolute paths without control characters")
		}
	}
	if def.AppBundle {
		if _, ok := enclosingServiceApp(def.Executable); !ok {
			return nil, errors.New("a service that names the Cozy SOC controller app must run the controller inside Cozy SOC.app")
		}
	}
	text := func(value string) string {
		var out bytes.Buffer
		_ = xml.EscapeText(&out, []byte(value))
		return out.String()
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
`, serviceLabel)
	for _, arg := range def.arguments() {
		fmt.Fprintf(&out, "    <string>%s</string>\n", text(arg))
	}
	out.WriteString("  </array>\n")
	if def.AppBundle {
		fmt.Fprintf(&out, "  <key>AssociatedBundleIdentifiers</key>\n  <array>\n    <string>%s</string>\n  </array>\n", serviceBundleID)
	}
	out.WriteString(`  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
  <key>Umask</key><integer>63</integer>
  <key>StandardOutPath</key><string>/dev/null</string>
  <key>StandardErrorPath</key><string>/dev/null</string>
</dict>
</plist>
`)
	return out.Bytes(), nil
}

// parseServicePlist accepts only the exact shape renderServicePlist writes. A
// definition edited to run anything else is reported as unrecognized, not
// described as a Cozy SOC service.
func parseServicePlist(data []byte) (serviceDefinition, error) {
	unrecognized := errors.New("not a recognized Cozy SOC service definition")
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var (
		depth      int
		key        string
		label      string
		arguments  []string
		associated []string
		text       strings.Builder
	)
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return serviceDefinition{}, unrecognized
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			text.Reset()
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			value := text.String()
			switch {
			case depth == 3 && t.Name.Local == "key":
				key = value
			case depth == 3 && t.Name.Local == "string":
				if key == "Label" {
					label = value
				}
			case depth == 4 && t.Name.Local == "string" && key == "ProgramArguments":
				arguments = append(arguments, value)
			case depth == 4 && t.Name.Local == "string" && key == "AssociatedBundleIdentifiers":
				associated = append(associated, value)
			}
			text.Reset()
			depth--
		}
	}
	if label != serviceLabel || len(arguments) < 6 || arguments[1] != "serve" || arguments[2] != "--state-dir" || arguments[4] != "--log-file" {
		return serviceDefinition{}, unrecognized
	}
	def := serviceDefinition{Executable: arguments[0], StateDir: arguments[3], LogPath: arguments[5], ActiveChecks: len(arguments) > 6, AppBundle: associated != nil}
	// Rendering the parsed values must reproduce the file exactly, which also
	// pins the check flags and the bundle identifier.
	if expected, err := renderServicePlist(def); err != nil || !bytes.Equal(expected, data) {
		return serviceDefinition{}, unrecognized
	}
	return def, nil
}

func (e serviceEnv) poll(ctx context.Context, timeout time.Duration, done func() (bool, error)) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		ok, err := done()
		if ok || err != nil {
			return ok, err
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(e.pollInterval):
		}
	}
}

// unload asks launchd to stop and forget the job and returns only once launchd
// no longer reports it.
func (e serviceEnv) unload(ctx context.Context) error {
	if err := e.job.Bootout(ctx); err != nil {
		return err
	}
	gone, err := e.poll(ctx, e.stopTimeout, func() (bool, error) {
		loaded, _, queryErr := e.job.Query(ctx)
		return !loaded, queryErr
	})
	if err != nil {
		return err
	}
	if !gone {
		return fmt.Errorf("launchd did not confirm that the controller stopped within %s; the service is still registered, so run the command again", e.stopTimeout)
	}
	return nil
}

func (e serviceEnv) writeDefinition(def serviceDefinition, plist []byte) error {
	path := e.plistPath()
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace %s because it is not a regular file", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create the LaunchAgents directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(def.LogPath), 0o700); err != nil {
		return fmt.Errorf("create the log directory: %w", err)
	}
	// Fail at install, not silently at first start, if the log cannot be written.
	log, err := os.OpenFile(def.LogPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("prepare the controller log: %w", err)
	}
	if err := log.Close(); err != nil {
		return fmt.Errorf("prepare the controller log: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "."+serviceLabel+".*")
	if err != nil {
		return fmt.Errorf("write the service definition: %w", err)
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(plist); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write the service definition: %w", err)
	}
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write the service definition: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("write the service definition: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return fmt.Errorf("write the service definition: %w", err)
	}
	return nil
}

func (e serviceEnv) install(ctx context.Context, stateDirFlag string, out io.Writer) error {
	if err := e.checkUser(); err != nil {
		return err
	}
	executable, err := e.resolveExecutable()
	if err != nil {
		return err
	}
	app, err := e.findServiceApp(executable)
	if err != nil {
		return err
	}
	stateDir, err := resolveStateDir(stateDirFlag)
	if err != nil {
		return err
	}
	def := serviceDefinition{Executable: executable, StateDir: stateDir, LogPath: e.logPath(), ActiveChecks: true}
	if app.Bundle != "" {
		def.Executable, def.AppBundle = app.Executable, true
	}
	plist, err := renderServicePlist(def)
	if err != nil {
		return err
	}
	loaded, _, err := e.job.Query(ctx)
	if err != nil {
		return err
	}
	if loaded {
		// Reinstall: replace the registration instead of running two definitions.
		if err := e.unload(ctx); err != nil {
			return err
		}
	} else if running, probeErr := e.probe(ctx, stateDir); probeErr == nil {
		return fmt.Errorf("a controller (pid %d) is already running for %s and is not managed by launchd; stop it first. Nothing was registered", running.PID, stateDir)
	}
	if err := e.writeDefinition(def, plist); err != nil {
		return err
	}
	// Before launchd starts the controller, so its first local network
	// operation can already be attributed to the controller app. The outer
	// app goes first: an earlier build gave it the controller's bundle
	// identifier, and registering it again replaces that stale record, so
	// only the controller app claims com.cozysoc.controller.
	var registerErr error
	if app.Bundle != "" {
		for _, bundle := range []string{app.Bundle, app.Controller} {
			if err := e.registerApp(ctx, bundle); err != nil && registerErr == nil {
				registerErr = err
			}
		}
	}
	if err := e.job.Bootstrap(ctx, e.plistPath()); err != nil {
		_ = os.Remove(e.plistPath())
		return fmt.Errorf("launchd refused the registration, so the definition was removed and nothing is registered with launchd: %w. If Cozy SOC is turned off under Login Items in System Settings, allow it there and run the command again", err)
	}
	var (
		status    api.Status
		launchPID int
	)
	ready, err := e.poll(ctx, e.readyTimeout, func() (bool, error) {
		jobLoaded, pid, queryErr := e.job.Query(ctx)
		if queryErr != nil || !jobLoaded {
			return false, queryErr
		}
		current, probeErr := e.probe(ctx, stateDir)
		if probeErr != nil || (pid != 0 && pid != current.PID) {
			return false, nil
		}
		status, launchPID = current, pid
		return true, nil
	})
	if err != nil {
		return err
	}
	if !ready {
		return fmt.Errorf("the service is registered, but the controller did not answer within %s. launchd keeps retrying; read %s, check `cozysoc service status`, or remove it with `cozysoc service uninstall`", e.readyTimeout, def.LogPath)
	}
	fmt.Fprintf(out, "Registered the per-user launchd agent %s (unsigned developer path).\n", serviceLabel)
	fmt.Fprintf(out, "  Definition: %s\n  Runs:       %s serve --state-dir %s\n  Log:        %s (at most %d MiB, plus one previous file)\n  Crash log:  %s\n", e.plistPath(), def.Executable, def.StateDir, def.LogPath, serviceLogMaxBytes>>20, serviceCrashPath(def.LogPath))
	fmt.Fprint(out, "  Checks:     gateway, resolver and HTTPS checks are enabled; each run still needs your approval\n")
	if app.Bundle != "" {
		fmt.Fprintf(out, "  macOS app:  %s (%s), inside %s\n", app.Controller, serviceBundleID, app.Bundle)
	}
	if launchPID == status.PID {
		fmt.Fprintf(out, "Controller is answering as pid %d, the process launchd reports for this agent.\n", status.PID)
	} else {
		fmt.Fprintf(out, "Controller is answering as pid %d. launchd did not report a pid to compare it with.\n", status.PID)
	}
	writeLocalNetworkNotice(out, app, registerErr)
	fmt.Fprint(out, "launchd starts it when you log in and restarts it if it exits. It does not run before login or while this Mac sleeps.\n")
	fmt.Fprint(out, "Moving or deleting the executable breaks the service; run `cozysoc service install` again from the new location.\n")
	fmt.Fprint(out, "A running service is not network coverage. Enrollment and Device Watch are separate steps; see `cozysoc coverage`.\n")
	return nil
}

// writeLocalNetworkNotice says whether macOS can let the service reach the
// local network, which the gateway check and checks of a local resolver need.
func writeLocalNetworkNotice(out io.Writer, app serviceApp, registerErr error) {
	switch {
	case app.Bundle == "":
		fmt.Fprintf(out, "No %s was found next to this executable. On macOS 15 and later, macOS can then block the service's traffic to your local network, so gateway checks, and resolver or HTTPS checks of local addresses other than the Mac's configured DNS server, fail with \"no route to host\". Install from a developer bundle built on macOS by scripts/build-dev-bundle.sh.\n", serviceAppName)
	case registerErr != nil:
		fmt.Fprintf(out, "LaunchServices did not register the app (%v), so macOS may block the service's traffic to your local network. Run the install again; if it keeps failing, open the app's folder in Finder once.\n", registerErr)
	default:
		fmt.Fprint(out, "On macOS 15 and later, if macOS has no saved Local Network choice for this Cozy SOC app, the first check that reaches a device on your local network other than the Mac's configured DNS server makes macOS ask whether Cozy SOC may find and connect to devices on it. Choose Allow, then run the check again; the attempt that raised the prompt fails. If you chose Don't Allow before, macOS does not ask again: turn Cozy SOC on in System Settings > Privacy & Security > Local Network, where you can also change it later. macOS remembers the choice by code signature, so an ad-hoc signed build may need to be allowed again after you install a new one.\n")
	}
}

// uninstall removes only the registration. `service erase-data` deletes the
// data separately, once nothing is registered.
func (e serviceEnv) uninstall(ctx context.Context, out io.Writer) error {
	if err := e.checkUser(); err != nil {
		return err
	}
	loaded, launchPID, err := e.job.Query(ctx)
	if err != nil {
		return err
	}
	path := e.plistPath()
	info, statErr := os.Lstat(path)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect the service definition: %w", statErr)
	}
	present := statErr == nil
	if !loaded && !present {
		fmt.Fprintln(out, "No Cozy SOC service is registered for this user. Nothing was changed.")
		return nil
	}
	if present && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to remove %s because it is not a regular file", path)
	}
	var def serviceDefinition
	recognized := false
	if present {
		if data, readErr := os.ReadFile(path); readErr == nil {
			def, err = parseServicePlist(data)
			recognized = err == nil
		}
	}
	// Name the state directory in the erase hint only when the controller
	// answering there is the process launchd reports. A definition alone may be
	// out of date, for example after an interrupted uninstall or a restore.
	confirmed := false
	eraseDir := def.StateDir
	if recognized && loaded && launchPID != 0 {
		// erase-data refuses a symlink, so resolve it now, while the controller
		// that answered is still running there.
		if resolved, err := filepath.EvalSymlinks(def.StateDir); err == nil {
			eraseDir = resolved
		}
		if current, probeErr := e.probe(ctx, eraseDir); probeErr == nil && current.PID == launchPID {
			confirmed = true
		}
		// erase-data refuses the service log directory as a state directory.
		if stateInfo, err := os.Stat(eraseDir); err == nil {
			if logInfo, err := os.Stat(filepath.Dir(e.logPath())); err == nil && os.SameFile(stateInfo, logInfo) {
				confirmed = false
			}
		}
	}
	if loaded {
		if err := e.unload(ctx); err != nil {
			return err
		}
	}
	if present {
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove the service definition: %w", err)
		}
	}
	fmt.Fprintf(out, "Removed the per-user launchd agent %s and its definition. The controller it ran has stopped.\n", serviceLabel)
	fmt.Fprint(out, "Kept, because uninstall removes only the service registration:\n")
	if confirmed {
		fmt.Fprintf(out, "  Controller data and configuration: %s\n  Executable: %s\n", def.StateDir, def.Executable)
	} else if recognized {
		fmt.Fprintf(out, "  Controller data and configuration in the state directory the service used. Its definition named %s, but no running controller confirmed it, so check that it is the directory you used\n  Executable: %s\n", def.StateDir, def.Executable)
	} else {
		fmt.Fprint(out, "  Controller data and configuration in the state directory the service used\n  The cozysoc executable\n")
	}
	fmt.Fprintf(out, "  Logs: %s\n  Any integration credentials saved in your login keychain\n", filepath.Dir(e.logPath()))
	fmt.Fprint(out, "Connected AdGuard Home or OPNsense systems were not contacted or changed.\n")
	fmt.Fprintf(out, "Adding --logs to erase-data also deletes the service logs in %s. They hold the history of every state directory the service has run with, not only this one.\n", filepath.Dir(e.logPath()))
	if confirmed {
		fmt.Fprintf(out, "To delete the controller's data too, run: cozysoc service erase-data --state-dir %s\n", shellQuote(eraseDir))
	} else {
		fmt.Fprint(out, "To delete the controller's data too, run `cozysoc service erase-data --state-dir STATE_DIR` with the state directory the service used; this command could not confirm which one that was.\n")
	}
	return nil
}

// shellQuote quotes a path for pasting into a POSIX shell.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (e serviceEnv) status(ctx context.Context, stateDirFlag string, out io.Writer) error {
	if err := e.checkUser(); err != nil {
		return err
	}
	stateDir, err := resolveStateDir(stateDirFlag)
	if err != nil {
		return err
	}
	path := e.plistPath()
	data, readErr := os.ReadFile(path)
	switch {
	case errors.Is(readErr, os.ErrNotExist):
		fmt.Fprintf(out, "Definition: not installed (%s)\n", path)
	case readErr != nil:
		return fmt.Errorf("read the service definition: %w", readErr)
	default:
		def, parseErr := parseServicePlist(data)
		if parseErr != nil {
			fmt.Fprintf(out, "Definition: %s exists but is not the definition this command writes; reinstall to replace it\n", path)
			break
		}
		if stateDirFlag == "" {
			stateDir = def.StateDir
		}
		fmt.Fprintf(out, "Definition: %s\n  Runs: %s serve --state-dir %s\n  Log:  %s\n  Crash log: %s\n", path, def.Executable, def.StateDir, def.LogPath, serviceCrashPath(def.LogPath))
		if def.ActiveChecks {
			fmt.Fprint(out, "  Checks: gateway, resolver and HTTPS checks enabled\n")
		} else {
			fmt.Fprint(out, "  Checks: not enabled by this older definition; run `cozysoc service install` again to enable them\n")
		}
		if def.AppBundle {
			fmt.Fprintf(out, "  macOS app: %s; Local Network access is granted in System Settings > Privacy & Security > Local Network\n", filepath.Dir(filepath.Dir(filepath.Dir(def.Executable))))
		} else {
			fmt.Fprintf(out, "  macOS app: none, so macOS 15 and later can block the service's traffic to your local network; reinstall from a bundle that has %s\n", serviceAppName)
		}
		if info, statErr := os.Stat(def.Executable); statErr != nil || !info.Mode().IsRegular() {
			fmt.Fprint(out, "  The executable is missing, so launchd cannot start the controller; reinstall from its current location\n")
		}
	}
	loaded, launchPID, err := e.job.Query(ctx)
	if err != nil {
		return err
	}
	switch {
	case !loaded:
		fmt.Fprint(out, "launchd: not loaded\n")
	case launchPID == 0:
		fmt.Fprint(out, "launchd: loaded, no running process reported\n")
	default:
		fmt.Fprintf(out, "launchd: loaded, pid %d\n", launchPID)
	}
	current, probeErr := e.probe(ctx, stateDir)
	switch {
	case probeErr != nil:
		fmt.Fprintf(out, "Controller API (%s): not answering\n", stateDir)
	case loaded && launchPID == current.PID:
		fmt.Fprintf(out, "Controller API (%s): answering as pid %d, the launchd-managed process; version %s, up %s\n", stateDir, current.PID, current.ControllerVersion, (time.Duration(current.UptimeMS) * time.Millisecond).Round(time.Second))
	default:
		fmt.Fprintf(out, "Controller API (%s): answering as pid %d, which is NOT confirmed as the launchd-managed process\n", stateDir, current.PID)
	}
	fmt.Fprint(out, "This reports service lifetime only. It is not network coverage; see `cozysoc coverage`.\n")
	return nil
}
