package main

import (
	"bytes"
	"debug/macho"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// macOS gives a per-user launchd agent Local Network access only through an
// app that LaunchServices knows (Apple TN3179), and it keys that access on the
// app's code signature and main executable. Without one, sends to the gateway
// or a local resolver fail with EHOSTUNREACH and no prompt appears. The
// controller must therefore be the main executable of its own app,
// com.cozysoc.controller, the identity that holds the Local Network grant. A
// controller that is only an extra executable in an app whose main executable
// is something else is denied.
//
// The developer bundle's Cozy SOC.app (com.cozysoc.app) runs the menu-bar app
// as its main executable and nests that controller app as a helper:
//
//	Cozy SOC.app/Contents/MacOS/Cozy SOC
//	Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc
//
// The service runs the nested cozysoc. Signing the bundle rewrites that copy's
// code signature, so install matches it to the top-level cozysoc by their
// Mach-O LC_UUID, the build identity Local Network privacy itself keys on.
const (
	serviceAppName = "Cozy SOC.app"
	// serviceAppBundleID is the outer app's, whose main executable is the
	// menu-bar app from macos/CozySOCApp.
	serviceAppBundleID     = "com.cozysoc.app"
	serviceAppMainExecName = "Cozy SOC"
	// serviceControllerAppName is the helper app whose main executable is the
	// controller. Its bundle identifier, serviceBundleID, is the one launchd's
	// AssociatedBundleIdentifiers names and macOS records the Local Network
	// grant for.
	serviceControllerAppName = "Cozy SOC Controller.app"
	serviceBundleID          = "com.cozysoc.controller"
	serviceAppExecName       = "cozysoc"
)

// serviceControllerAppPath is the helper app's path inside Cozy SOC.app.
// Contents/Helpers is where Apple's "Placing content in a bundle" puts a
// helper app.
var serviceControllerAppPath = filepath.Join("Contents", "Helpers", serviceControllerAppName)

// serviceControllerExecPath is the controller's path inside Cozy SOC.app.
var serviceControllerExecPath = filepath.Join(serviceControllerAppPath, "Contents", "MacOS", serviceAppExecName)

// The Info.plists scripts/make-macos-app.sh renders into the bundle: one for
// the controller app, one for the outer menu-bar app. The script and
// renderInfoPlist replace each placeholder, which occurs exactly once, with the
// same validated value: digits and dots only, so neither needs escaping and
// both produce the same bytes.
var (
	//go:embed macos/Controller-Info.plist.template
	controllerInfoPlistTemplate []byte
	//go:embed macos/App-Info.plist.template
	menuAppInfoPlistTemplate []byte
)

const (
	infoPlistVersionPlaceholder = "@COZYSOC_VERSION@"
	infoPlistBuildPlaceholder   = "@COZYSOC_BUILD_NUMBER@"
	// Unstamped builds carry these, so they never look like a release.
	unstampedInfoPlistVersion = "0.0.0"
	unstampedInfoPlistBuild   = "0"
)

// renderInfoPlist fills a template with a version and build number. Empty
// values mean an unstamped build.
func renderInfoPlist(template []byte, releaseVersion, build string) ([]byte, error) {
	if releaseVersion == "" {
		releaseVersion = unstampedInfoPlistVersion
	} else if !releaseVersionPattern.MatchString(releaseVersion) {
		return nil, errors.New("the app version must be MAJOR.MINOR.PATCH")
	}
	if build == "" {
		build = unstampedInfoPlistBuild
	} else if !buildNumberPattern.MatchString(build) {
		return nil, errors.New("the app build number must be a positive integer")
	}
	if bytes.Count(template, []byte(infoPlistVersionPlaceholder)) != 1 || bytes.Count(template, []byte(infoPlistBuildPlaceholder)) != 1 {
		return nil, errors.New("the embedded Info.plist template is malformed")
	}
	out := bytes.Replace(template, []byte(infoPlistVersionPlaceholder), []byte(releaseVersion), 1)
	return bytes.Replace(out, []byte(infoPlistBuildPlaceholder), []byte(build), 1), nil
}

// controllerInfoPlist and menuAppInfoPlist are the exact Info.plists a bundle
// holding this build carries: each template filled with this executable's own
// stamped version and build number. Install accepts only these bytes, so the
// bundle identifiers are the ones this build declares, and both apps' version
// is this build's.
func controllerInfoPlist() ([]byte, error) {
	return renderInfoPlist(controllerInfoPlistTemplate, stampedVersion(), stampedBuildNumber())
}

func menuAppInfoPlist() ([]byte, error) {
	return renderInfoPlist(menuAppInfoPlistTemplate, stampedVersion(), stampedBuildNumber())
}

// serviceApp is a bundle install has checked. The zero value means there is
// none.
type serviceApp struct {
	// Bundle is Cozy SOC.app.
	Bundle string
	// Controller is the Cozy SOC Controller.app inside it, which install
	// registers with LaunchServices.
	Controller string
	// Executable is the controller app's main executable, which the service
	// runs.
	Executable string
}

// enclosingServiceApp returns the Cozy SOC.app whose nested controller is
// executable, if it is one.
func enclosingServiceApp(executable string) (string, bool) {
	bundle := executable
	for range 6 { // cozysoc, MacOS, Contents, Cozy SOC Controller.app, Helpers, Contents
		bundle = filepath.Dir(bundle)
	}
	if filepath.Base(bundle) != serviceAppName || filepath.Join(bundle, serviceControllerExecPath) != executable {
		return "", false
	}
	return bundle, true
}

// insideAppBundle returns the innermost directory above executable whose name
// ends in ".app", compared without regard to case as macOS volumes usually do.
func insideAppBundle(executable string) (string, bool) {
	for dir := filepath.Dir(executable); ; dir = filepath.Dir(dir) {
		name := filepath.Base(dir)
		if len(name) > len(".app") && strings.EqualFold(name[len(name)-len(".app"):], ".app") {
			return dir, true
		}
		if parent := filepath.Dir(dir); parent == dir {
			return "", false
		}
	}
}

// findServiceApp returns the app the service should run for the resolved
// executable: the bundle whose nested controller it is, or the Cozy SOC.app
// beside it. It returns the zero value when there is no such bundle, and an
// error when a bundle is present but is not one install can trust to be this
// build.
func (e serviceEnv) findServiceApp(executable string) (serviceApp, error) {
	if bundle, ok := enclosingServiceApp(executable); ok {
		if err := e.checkAncestors(filepath.Dir(bundle)); err != nil {
			return serviceApp{}, err
		}
		return e.checkAppBundle(bundle)
	}
	// Any other executable inside an app bundle, such as the cozysoc an
	// earlier layout put in Cozy SOC.app/Contents/MacOS beside the menu-bar
	// app, would run as a service macOS denies Local Network access, so
	// install refuses it instead of registering a service without an app.
	if app, ok := insideAppBundle(executable); ok {
		return serviceApp{}, fmt.Errorf("refusing to register %s: it is inside %s but is not the controller at %s in a Cozy SOC.app, so macOS would deny the service Local Network access. Rebuild the bundle with scripts/build-dev-bundle.sh and run install from the new bundle's cozysoc; nothing was registered", executable, app, serviceControllerExecPath)
	}
	dir := filepath.Dir(executable)
	if err := e.checkAncestors(dir); err != nil {
		return serviceApp{}, err
	}
	bundle := filepath.Join(dir, serviceAppName)
	if _, err := os.Lstat(bundle); errors.Is(err, os.ErrNotExist) {
		return serviceApp{}, nil
	} else if err != nil {
		return serviceApp{}, fmt.Errorf("inspect %s: %w", bundle, err)
	}
	app, err := e.checkAppBundle(bundle)
	if err != nil {
		return serviceApp{}, err
	}
	outer, outerErr := machoUUID(executable)
	inner, innerErr := machoUUID(app.Executable)
	if outerErr != nil || innerErr != nil || outer != inner {
		return serviceApp{}, fmt.Errorf("%s holds a different build from %s. Rebuild the bundle, or run install from the controller inside the app; nothing was registered", bundle, executable)
	}
	return app, nil
}

// checkAppBundle requires Cozy SOC.app and its nested controller app to be
// real directories that only the user can change, each app's main executable
// to be a regular executable file only the user can change, and each
// Info.plist to be the one this build ships.
func (e serviceEnv) checkAppBundle(bundle string) (serviceApp, error) {
	refuse := func(what string) (serviceApp, error) {
		return serviceApp{}, fmt.Errorf("refusing to register %s: %s. Rebuild the bundle; nothing was registered", bundle, what)
	}
	controller := filepath.Join(bundle, serviceControllerAppPath)
	for _, dir := range []string{
		bundle, filepath.Join(bundle, "Contents"), filepath.Join(bundle, "Contents", "MacOS"), filepath.Join(bundle, "Contents", "Helpers"),
		controller, filepath.Join(controller, "Contents"), filepath.Join(controller, "Contents", "MacOS"),
	} {
		info, err := os.Lstat(dir)
		if err != nil {
			return refuse("it is incomplete")
		}
		if !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
			return refuse("its directories must be real directories owned by you and not group- or world-writable")
		}
		if err := e.refuseOthersWrite(dir); err != nil {
			return serviceApp{}, err
		}
	}
	executables := []struct{ path, missing, what string }{
		{filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName), "it has no main executable (Contents/MacOS/" + serviceAppMainExecName + ")", "its main executable"},
		{filepath.Join(bundle, serviceControllerExecPath), "it has no controller (" + serviceControllerExecPath + ")", "its controller executable"},
	}
	for _, item := range executables {
		info, err := os.Lstat(item.path)
		if err != nil {
			return refuse(item.missing)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
			return refuse(item.what + " must be a regular executable file owned by you and not group- or world-writable")
		}
		if err := e.refuseOthersWrite(item.path); err != nil {
			return serviceApp{}, err
		}
	}
	plists := []struct {
		path, what string
		render     func() ([]byte, error)
	}{
		{filepath.Join(bundle, "Contents", "Info.plist"), "its Info.plist", menuAppInfoPlist},
		{filepath.Join(controller, "Contents", "Info.plist"), "its controller's Info.plist", controllerInfoPlist},
	}
	for _, plist := range plists {
		info, err := os.Lstat(plist.path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
			return refuse(plist.what + " must be a regular file owned by you and not group- or world-writable")
		}
		if err := e.refuseOthersWrite(plist.path); err != nil {
			return serviceApp{}, err
		}
		expected, err := plist.render()
		if err != nil {
			return refuse(err.Error())
		}
		data, err := os.ReadFile(plist.path)
		if err != nil || !bytes.Equal(data, expected) {
			return refuse(plist.what + " is not the one this build of cozysoc ships")
		}
	}
	return serviceApp{Bundle: bundle, Controller: controller, Executable: executables[1].path}, nil
}

// checkAncestors refuses a bundle location that someone else could rename or
// replace between these checks and a later launchd start: every directory from
// dir up to the root must belong to the user or root and must not be group- or
// world-writable, unless it is a root-owned sticky directory.
func (e serviceEnv) checkAncestors(dir string) error {
	for current := dir; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("inspect %s: %w; nothing was registered", current, err)
		}
		root := e.ownedByRoot(info)
		if !info.IsDir() || !(root || e.ownedByUser(info)) || (info.Mode().Perm()&0o022 != 0 && !(root && info.Mode()&os.ModeSticky != 0)) {
			return fmt.Errorf("refusing to register the service from inside %s: every directory above the executable must be owned by you or root and not group- or world-writable; nothing was registered", current)
		}
		if err := e.refuseOthersWrite(current); err != nil {
			return err
		}
		if parent := filepath.Dir(current); parent == current {
			return nil
		}
	}
}

func (e serviceEnv) refuseOthersWrite(path string) error {
	ignores, err := e.ignoresOwnership(path)
	if err != nil {
		return fmt.Errorf("inspect the volume holding %s: %w; nothing was registered", path, err)
	}
	if ignores {
		return fmt.Errorf("refusing to register the service from %s: its volume ignores ownership, so any account can change it; nothing was registered", path)
	}
	others, err := e.othersMayWrite(path)
	if err != nil {
		return fmt.Errorf("inspect the access controls on %s: %w; nothing was registered", path, err)
	}
	if others {
		return fmt.Errorf("refusing to register the service: an access control entry on %s lets another account change it; nothing was registered", path)
	}
	return nil
}

// aclWritePermissions are the macOS ACL permissions that let a principal
// replace, rename or take over a file or directory entry.
var aclWritePermissions = map[string]bool{
	"write": true, "append": true, "add_file": true, "add_subdirectory": true, "delete": true,
	"delete_child": true, "writeattr": true, "writeextattr": true, "writesecurity": true, "chown": true,
}

// aclOtherTokens are the remaining permission and flag names ls prints. An
// entry with any other token is not understood, so it fails closed.
var aclOtherTokens = map[string]bool{
	"read": true, "execute": true, "list": true, "search": true, "readattr": true, "readextattr": true,
	"readsecurity": true, "file_inherit": true, "directory_inherit": true, "limit_inherit": true, "only_inherit": true,
}

// aclGrantsOthersWrite reads `ls -lde` output and reports whether any allow
// entry gives a write-type permission to a principal other than user. Apple's
// ls prints each entry on its own line as " N: PRINCIPAL[ inherited] allow|deny
// PERMISSIONS", numbered from 0, and prints principal names unescaped, so they
// can contain spaces or even newlines. The parser therefore fails closed: every
// line after the first must be the next numbered entry in exactly that shape,
// and anything else counts as a grant to someone else. The principal is
// compared byte for byte; "user:USER inherited" counts as another account,
// because a name ending in " inherited" prints the same way. Deny entries, such
// as the default "group:everyone deny delete" on a home directory, only remove
// access, and an only_inherit entry applies to children created later.
func aclGrantsOthersWrite(output []byte, user string) bool {
	lines := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	for i, line := range lines[min(1, len(lines)):] {
		rest, ok := strings.CutPrefix(line, " "+strconv.Itoa(i)+": ")
		cut := strings.LastIndexByte(rest, ' ')
		if !ok || cut < 0 {
			return true
		}
		head, list := rest[:cut], rest[cut+1:]
		var principal string
		allow := false
		if p, ok := strings.CutSuffix(head, " allow"); ok {
			principal, allow = p, true
		} else if p, ok := strings.CutSuffix(head, " deny"); ok {
			principal = p
		} else {
			return true
		}
		name, known := strings.CutPrefix(principal, "user:")
		if !known {
			name, known = strings.CutPrefix(principal, "group:")
		}
		if !known || name == "" {
			return true
		}
		inheritOnly, write := false, false
		for _, permission := range strings.Split(list, ",") {
			if !aclWritePermissions[permission] && !aclOtherTokens[permission] {
				return true
			}
			inheritOnly = inheritOnly || permission == "only_inherit"
			write = write || aclWritePermissions[permission]
		}
		if !allow || principal == "user:"+user {
			continue
		}
		if write && !inheritOnly {
			return true
		}
	}
	return false
}

const (
	machoLoadUUID = 0x1b // LC_UUID
	// machoMaxLoadCommands bounds the load-command area machoUUID reads.
	machoMaxLoadCommands = 1 << 20
)

// machoUUID returns the LC_UUID of a thin Mach-O executable. It reads only
// the header and the load commands, never the symbol table or the rest of the
// file, and refuses any load command that does not fit.
func machoUUID(path string) ([16]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return [16]byte{}, fmt.Errorf("read %s as a Mach-O executable: %w", path, err)
	}
	defer f.Close()
	uuid, err := readMachOUUID(f)
	if err != nil {
		return [16]byte{}, fmt.Errorf("%s: %w", path, err)
	}
	return uuid, nil
}

func readMachOUUID(r io.ReaderAt) ([16]byte, error) {
	var header [32]byte
	if _, err := r.ReadAt(header[:28], 0); err != nil {
		return [16]byte{}, errors.New("not a Mach-O executable")
	}
	var order binary.ByteOrder
	headerSize := int64(0)
	switch magic := binary.LittleEndian.Uint32(header[0:4]); magic {
	case macho.Magic64:
		order, headerSize = binary.LittleEndian, 32
	case macho.Magic32:
		order, headerSize = binary.LittleEndian, 28
	default:
		switch binary.BigEndian.Uint32(header[0:4]) {
		case macho.Magic64:
			order, headerSize = binary.BigEndian, 32
		case macho.Magic32:
			order, headerSize = binary.BigEndian, 28
		default:
			return [16]byte{}, errors.New("not a thin Mach-O executable")
		}
	}
	count, size := order.Uint32(header[16:20]), order.Uint32(header[20:24])
	if size > machoMaxLoadCommands || uint64(count)*8 > uint64(size) {
		return [16]byte{}, errors.New("malformed Mach-O load commands")
	}
	commands := make([]byte, size)
	if _, err := r.ReadAt(commands, headerSize); err != nil {
		return [16]byte{}, errors.New("truncated Mach-O load commands")
	}
	for i, offset := uint32(0), uint32(0); i < count; i++ {
		if size-offset < 8 {
			return [16]byte{}, errors.New("malformed Mach-O load commands")
		}
		cmd, cmdSize := order.Uint32(commands[offset:]), order.Uint32(commands[offset+4:])
		if cmdSize < 8 || cmdSize > size-offset {
			return [16]byte{}, errors.New("malformed Mach-O load commands")
		}
		if cmd == machoLoadUUID {
			var uuid [16]byte
			if cmdSize != 24 {
				return uuid, errors.New("malformed Mach-O build UUID")
			}
			copy(uuid[:], commands[offset+8:offset+24])
			if uuid == ([16]byte{}) {
				break
			}
			return uuid, nil
		}
		offset += cmdSize
	}
	return [16]byte{}, errors.New("no build UUID")
}
