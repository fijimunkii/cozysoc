package main

import (
	"bytes"
	"debug/macho"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// macOS gives a per-user launchd agent Local Network access only through an
// app that LaunchServices knows (Apple TN3179). Without one, sends to the
// gateway or a local resolver fail with EHOSTUNREACH and no prompt appears. The
// developer bundle therefore carries a minimal Cozy SOC.app holding a copy of
// the top-level cozysoc, and the service runs that copy. Signing the bundle
// rewrites the copy's code signature, so install matches the two by their
// Mach-O LC_UUID, the build identity Local Network privacy itself keys on.
const (
	serviceAppName     = "Cozy SOC.app"
	serviceBundleID    = "com.cozysoc.controller"
	serviceAppExecName = "cozysoc"
)

// serviceAppInfoPlist is the exact Info.plist scripts/make-macos-app.sh copies
// into the bundle. Install accepts only these bytes, so the bundle identifier
// launchd names is the one the app declares.
//
//go:embed macos/Info.plist
var serviceAppInfoPlist []byte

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
// directories that only the user can change, and the Info.plist to be the one
// this build ships.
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
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	info, err := os.Lstat(plist)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
		return refuse("its Info.plist must be a regular file owned by you and not group- or world-writable")
	}
	if err := e.refuseOthersWrite(plist); err != nil {
		return err
	}
	data, err := os.ReadFile(plist)
	if err != nil || !bytes.Equal(data, serviceAppInfoPlist) {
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

// aclGrantsOthersWrite reads `ls -lde` output and reports whether any allow
// entry gives a write-type permission to a principal other than user. Apple's
// ls prints each entry as "N: PRINCIPAL [inherited] allow|deny PERMISSIONS",
// where the principal may contain spaces, so the action and permissions are
// read from the right. Deny entries, such as the default "group:everyone deny
// delete" on a home directory, only remove access, and an only_inherit entry
// applies to children created later, not to this path. Only an entry that is
// exactly "user:USER" counts as the user's own: "user:USER inherited" could also
// be another account whose name ends in " inherited", so it is treated as
// someone else's. Only an entry that is
// exactly "user:USER" counts as the user's own: "user:USER inherited" could also
// be another account whose name ends in " inherited", so it is treated as
// someone else's.
func aclGrantsOthersWrite(output []byte, user string) bool {
	lines := strings.Split(string(output), "\n")
	for _, line := range lines[min(1, len(lines)):] {
		// The principal is compared byte for byte: names may contain any
		// whitespace, so nothing inside it is normalized.
		index, rest, ok := strings.Cut(strings.TrimLeft(line, " "), ": ")
		if !ok || index == "" || strings.Trim(index, "0123456789") != "" {
			continue
		}
		cut := strings.LastIndexByte(rest, ' ')
		if cut < 0 {
			continue
		}
		head, list := rest[:cut], rest[cut+1:]
		principal, allow := strings.CutSuffix(head, " allow")
		if !allow || principal == "user:"+user {
			continue
		}
		permissions := strings.Split(list, ",")
		inheritOnly, write := false, false
		for _, permission := range permissions {
			inheritOnly = inheritOnly || permission == "only_inherit"
			write = write || aclWritePermissions[permission]
		}
		if write && !inheritOnly {
			return true
		}
	}
	return false
}

const machoLoadUUID = 0x1b // LC_UUID

// machoUUID returns the LC_UUID of a Mach-O executable.
func machoUUID(path string) ([16]byte, error) {
	var uuid [16]byte
	f, err := macho.Open(path)
	if err != nil {
		return uuid, fmt.Errorf("read %s as a Mach-O executable: %w", path, err)
	}
	defer f.Close()
	for _, load := range f.Loads {
		raw := load.Raw()
		if len(raw) >= 24 && f.ByteOrder.Uint32(raw[0:4]) == machoLoadUUID {
			copy(uuid[:], raw[8:24])
			if uuid == ([16]byte{}) {
				break
			}
			return uuid, nil
		}
	}
	return [16]byte{}, fmt.Errorf("%s has no build UUID", path)
}
