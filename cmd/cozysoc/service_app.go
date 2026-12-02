package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// macOS gives a per-user launchd agent Local Network access only through an
// app that LaunchServices knows (Apple TN3179). Without one, sends to the
// gateway or a local resolver fail with EHOSTUNREACH and no prompt appears. The
// developer bundle therefore carries a minimal Cozy SOC.app whose executable is
// the same bytes as the top-level cozysoc, and the service runs that copy.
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
		if err := e.checkAppBundle(bundle); err != nil {
			return serviceApp{}, err
		}
		return serviceApp{Bundle: bundle, Executable: executable}, nil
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
	same, err := sameFileContents(executable, inner)
	if err != nil {
		return serviceApp{}, err
	}
	if !same {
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
	}
	plist := filepath.Join(bundle, "Contents", "Info.plist")
	info, err := os.Lstat(plist)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || !e.ownedByUser(info) {
		return refuse("its Info.plist must be a regular file owned by you and not group- or world-writable")
	}
	data, err := os.ReadFile(plist)
	if err != nil || !bytes.Equal(data, serviceAppInfoPlist) {
		return refuse("its Info.plist is not the one this build of cozysoc ships")
	}
	return nil
}

func sameFileContents(a, b string) (bool, error) {
	digest := func(path string) ([]byte, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		return h.Sum(nil), nil
	}
	da, err := digest(a)
	if err != nil {
		return false, err
	}
	db, err := digest(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(da, db), nil
}
