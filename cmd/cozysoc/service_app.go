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
// app that LaunchServices knows (Apple TN3179). Without one, sends to the
// gateway or a local resolver fail with EHOSTUNREACH and no prompt appears. The
// developer bundle therefore carries Cozy SOC.app, whose main executable is the
// menu-bar app and which holds a copy of the top-level cozysoc beside it in
// Contents/MacOS; the service runs that copy. Signing the bundle rewrites the
// copy's code signature, so install matches the two by their Mach-O LC_UUID,
// the build identity Local Network privacy itself keys on.
const (
	serviceAppName     = "Cozy SOC.app"
	serviceBundleID    = "com.cozysoc.controller"
	serviceAppExecName = "cozysoc"
	// serviceAppMainExecName is the bundle's CFBundleExecutable, the menu-bar
	// app from macos/CozySOCApp.
	serviceAppMainExecName = "Cozy SOC"
)

// serviceAppInfoPlistTemplate is the Info.plist scripts/make-macos-app.sh
// renders into the bundle, shared by the menu-bar app and the controller. The script and renderServiceAppInfoPlist replace
// each placeholder, which occurs exactly once, with the same validated value:
// digits and dots only, so neither needs escaping and both produce the same
// bytes.
//
//go:embed macos/Info.plist.template
var serviceAppInfoPlistTemplate []byte

const (
	infoPlistVersionPlaceholder = "@COZYSOC_VERSION@"
	infoPlistBuildPlaceholder   = "@COZYSOC_BUILD_NUMBER@"
	// Unstamped builds carry these, so they never look like a release.
	unstampedInfoPlistVersion = "0.0.0"
	unstampedInfoPlistBuild   = "0"
)

// renderServiceAppInfoPlist fills the template with a version and build number.
// Empty values mean an unstamped build.
func renderServiceAppInfoPlist(releaseVersion, build string) ([]byte, error) {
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
	template := serviceAppInfoPlistTemplate
	if bytes.Count(template, []byte(infoPlistVersionPlaceholder)) != 1 || bytes.Count(template, []byte(infoPlistBuildPlaceholder)) != 1 {
		return nil, errors.New("the embedded Info.plist template is malformed")
	}
	out := bytes.Replace(template, []byte(infoPlistVersionPlaceholder), []byte(releaseVersion), 1)
	return bytes.Replace(out, []byte(infoPlistBuildPlaceholder), []byte(build), 1), nil
}

// serviceAppInfoPlist is the exact Info.plist an app holding this build
// carries: the template filled with this executable's own stamped version and
// build number. Install accepts only these bytes, so the bundle identifier
// launchd names is the one the app declares, and the app's version is this
// build's.
func serviceAppInfoPlist() ([]byte, error) {
	return renderServiceAppInfoPlist(stampedVersion(), stampedBuildNumber())
}

// serviceApp is an app bundle install has checked. The zero value means there
// is none.
type serviceApp struct {
	Bundle     string
	Executable string
}

// findServiceApp returns the app the service should run for the resolved
// executable: the bundle containing it, or the Cozy SOC.app beside it. It
// returns the zero value when there is no such bundle, and an error when a
// bundle is present but is not one install can trust to be this build.
func (e serviceEnv) findServiceApp(executable string) (serviceApp, error) {
	dir := filepath.Dir(executable)
	if filepath.Base(executable) == serviceAppExecName && filepath.Base(dir) == "MacOS" &&
		filepath.Base(filepath.Dir(dir)) == "Contents" && filepath.Base(filepath.Dir(filepath.Dir(dir))) == serviceAppName {
		bundle := filepath.Dir(filepath.Dir(dir))
		if err := e.checkAncestors(filepath.Dir(bundle)); err != nil {
			return serviceApp{}, err
		}
		if err := e.checkAppBundle(bundle); err != nil {
			return serviceApp{}, err
		}
		return serviceApp{Bundle: bundle, Executable: executable}, nil
	}
	if err := e.checkAncestors(dir); err != nil {
		return serviceApp{}, err
	}
	bundle := filepath.Join(dir, serviceAppName)
	if _, err := os.Lstat(bundle); errors.Is(err, os.ErrNotExist) {
		return serviceApp{}, nil
	} else if err != nil {
		return serviceApp{}, fmt.Errorf("inspect %s: %w", bundle, err)
	}
	if err := e.checkAppBundle(bundle); err != nil {
		return serviceApp{}, err
	}
	inner := filepath.Join(bundle, "Contents", "MacOS", serviceAppExecName)
	info, err := os.Lstat(inner)
	if err != nil {
		return serviceApp{}, fmt.Errorf("%s has no executable: %w. Rebuild the bundle; nothing was registered", bundle, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
		return serviceApp{}, fmt.Errorf("refusing to register %s: its executable must be a regular executable file owned by you and not group- or world-writable. Rebuild the bundle; nothing was registered", bundle)
	}
	if err := e.refuseOthersWrite(inner); err != nil {
		return serviceApp{}, err
	}
	outer, outerErr := machoUUID(executable)
	innerUUID, innerErr := machoUUID(inner)
	if outerErr != nil || innerErr != nil || outer != innerUUID {
		return serviceApp{}, fmt.Errorf("%s holds a different build from %s. Rebuild the bundle, or run install from the app's own executable; nothing was registered", bundle, executable)
	}
	return serviceApp{Bundle: bundle, Executable: inner}, nil
}

// checkAppBundle requires the bundle and its directories to be real
// directories that only the user can change, its main executable to be a
// regular executable file only the user can change, and the Info.plist to be
// the one this build ships.
func (e serviceEnv) checkAppBundle(bundle string) error {
	refuse := func(what string) error {
		return fmt.Errorf("refusing to register %s: %s. Rebuild the bundle; nothing was registered", bundle, what)
	}
	for _, dir := range []string{bundle, filepath.Join(bundle, "Contents"), filepath.Join(bundle, "Contents", "MacOS")} {
		info, err := os.Lstat(dir)
		if err != nil {
			return refuse("it is incomplete")
		}
		if !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
			return refuse("its directories must be real directories owned by you and not group- or world-writable")
		}
		if err := e.refuseOthersWrite(dir); err != nil {
			return err
		}
	}
	mainExec := filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName)
	info, err := os.Lstat(mainExec)
	if err != nil {
		return refuse("it has no main executable (Contents/MacOS/" + serviceAppMainExecName + ")")
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
		return refuse("its main executable must be a regular executable file owned by you and not group- or world-writable")
	}
	if err := e.refuseOthersWrite(mainExec); err != nil {
		return err
	}
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	info, err = os.Lstat(plist)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
		return refuse("its Info.plist must be a regular file owned by you and not group- or world-writable")
	}
	if err := e.refuseOthersWrite(plist); err != nil {
		return err
	}
	expected, err := serviceAppInfoPlist()
	if err != nil {
		return refuse(err.Error())
	}
	data, err := os.ReadFile(plist)
	if err != nil || !bytes.Equal(data, expected) {
		return refuse("its Info.plist is not the one this build of cozysoc ships")
	}
	return nil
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
