package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMachO is the smallest 64-bit Mach-O executable debug/macho reads: a
// header and one LC_UUID load command whose bytes are all id.
func fakeMachO(id byte, extra string) []byte {
	var out bytes.Buffer
	for _, v := range []uint32{0xfeedfacf, 0x0100000c, 0, 2, 1, 24, 0, 0} {
		_ = binary.Write(&out, binary.LittleEndian, v)
	}
	_ = binary.Write(&out, binary.LittleEndian, uint32(machoLoadUUID))
	_ = binary.Write(&out, binary.LittleEndian, uint32(24))
	out.Write(bytes.Repeat([]byte{id}, 16))
	out.WriteString(extra)
	return out.Bytes()
}

// addApp puts a Cozy SOC.app beside the fixture executable, as
// scripts/build-dev-bundle.sh does on macOS, and returns it and the controller
// nested in it.
func (f *serviceFixture) addApp(t *testing.T) (bundle, inner string) {
	t.Helper()
	bundle = filepath.Join(filepath.Dir(f.executable), serviceAppName)
	controller := filepath.Join(bundle, serviceControllerAppPath)
	for _, dir := range []string{filepath.Join(bundle, "Contents", "MacOS"), filepath.Join(controller, "Contents", "MacOS")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), ownMenuAppInfoPlist(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(controller, "Contents", "Info.plist"), ownInfoPlist(t), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same build, different signature bytes, as after signing the bundle.
	if err := os.WriteFile(f.executable, fakeMachO(7, "linker signature"), 0o700); err != nil {
		t.Fatal(err)
	}
	inner = filepath.Join(controller, "Contents", "MacOS", serviceAppExecName)
	if err := os.WriteFile(inner, fakeMachO(7, "bundle signature"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The menu-bar app, the outer bundle's main executable: another build
	// entirely.
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName), fakeMachO(9, "menu app"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bundle, inner
}

func (f *serviceFixture) definition(t *testing.T) (serviceDefinition, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.home, "Library", "LaunchAgents", serviceLabel+".plist"))
	if err != nil {
		t.Fatal(err)
	}
	def, err := parseServicePlist(data)
	if err != nil {
		t.Fatalf("parse installed definition: %v\n%s", err, data)
	}
	return def, string(data)
}

func TestServiceAppInfoPlistsDeclareTheirIdentities(t *testing.T) {
	// The controller app is the one launchd associates with the agent and
	// macOS grants Local Network access to, so the controller is its main
	// executable.
	controller := string(ownInfoPlist(t))
	for _, want := range []string{
		"<key>CFBundleIdentifier</key><string>" + serviceBundleID + "</string>",
		"<key>CFBundleExecutable</key><string>" + serviceAppExecName + "</string>",
		"<key>CFBundlePackageType</key><string>APPL</string>",
		"<key>LSUIElement</key><true/>",
		"<key>LSMinimumSystemVersion</key><string>13.0</string>",
		"<key>NSLocalNetworkUsageDescription</key><string>",
	} {
		if !strings.Contains(controller, want) {
			t.Fatalf("controller Info.plist missing %q:\n%s", want, controller)
		}
	}
	menu := string(ownMenuAppInfoPlist(t))
	for _, want := range []string{
		"<key>CFBundleIdentifier</key><string>" + serviceAppBundleID + "</string>",
		"<key>CFBundleExecutable</key><string>" + serviceAppMainExecName + "</string>",
		"<key>CFBundleIconFile</key><string>AppIcon</string>",
		"<key>CFBundlePackageType</key><string>APPL</string>",
		"<key>LSUIElement</key><true/>",
		"<key>LSMinimumSystemVersion</key><string>13.0</string>",
	} {
		if !strings.Contains(menu, want) {
			t.Fatalf("menu app Info.plist missing %q:\n%s", want, menu)
		}
	}
	if serviceAppBundleID == serviceBundleID || strings.Contains(menu, ">"+serviceBundleID+"<") {
		t.Fatalf("the menu app must not claim the controller's identity:\n%s", menu)
	}
	// Only the outer app updates (ADR 0012 §4). Install compares both
	// Info.plists byte for byte with these renderings, so the Sparkle keys are
	// part of what install accepts; macos/CozySOCApp's BundlePlistTests pin the
	// same template.
	for _, want := range []string{
		"<key>SUFeedURL</key><string>https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml</string>",
		"<key>SUPublicEDKey</key><string>",
		"<key>SURequireSignedFeed</key><true/>",
		"<key>SUVerifyUpdateBeforeExtraction</key><true/>",
		"<key>SUEnableSystemProfiling</key><false/>",
		"<key>SUPromptUserOnFirstLaunch</key><true/>",
	} {
		if !strings.Contains(menu, want) {
			t.Fatalf("menu app Info.plist missing %q:\n%s", want, menu)
		}
	}
	if strings.Contains(menu, "<key>SUEnableAutomaticChecks</key>") {
		t.Fatalf("automatic update checks must stay unset until the person agrees:\n%s", menu)
	}
	if strings.Contains(controller, "<key>SU") {
		t.Fatalf("the controller app must not carry Sparkle settings:\n%s", controller)
	}
}

func TestServiceInstallRunsTheAppBesideTheExecutable(t *testing.T) {
	f := newServiceFixture(t)
	bundle, inner := f.addApp(t)
	out := f.install(t)
	def, data := f.definition(t)
	want := serviceDefinition{Executable: inner, StateDir: f.stateDir, LogPath: filepath.Join(f.home, "Library", "Logs", "cozysoc", "controller.log"), ActiveChecks: true, AppBundle: true}
	if def != want {
		t.Fatalf("definition = %+v; want %+v", def, want)
	}
	if !strings.Contains(data, "  <key>AssociatedBundleIdentifiers</key>\n  <array>\n    <string>com.cozysoc.controller</string>\n  </array>\n") {
		t.Fatalf("definition does not name the app bundle:\n%s", data)
	}
	controller := filepath.Join(bundle, serviceControllerAppPath)
	// The outer app first, so a stale record from a build that gave it the
	// controller's identifier is replaced, then the controller app.
	if len(f.registered) != 2 || f.registered[0] != bundle || f.registered[1] != controller {
		t.Fatalf("LaunchServices registrations = %q; want %q then %q", f.registered, bundle, controller)
	}
	for _, want := range []string{"macOS app:  " + controller + " (com.cozysoc.controller), inside " + bundle, "Choose Allow, then run the check again", "Privacy & Security > Local Network", "an ad-hoc signed build may need to be allowed again"} {
		if !strings.Contains(out, want) {
			t.Fatalf("install output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "No Cozy SOC.app was found") {
		t.Fatalf("install output claims there is no app:\n%s", out)
	}

	var status bytes.Buffer
	if err := f.env.status(context.Background(), "", &status); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Runs: " + inner + " serve", "Checks: gateway, resolver and HTTPS checks enabled", "macOS app: " + controller + ";"} {
		if !strings.Contains(status.String(), want) {
			t.Fatalf("status output missing %q:\n%s", want, status.String())
		}
	}
}

func TestServiceAncestorCheckAcceptsRootStickyDirectories(t *testing.T) {
	f := newServiceFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sticky := filepath.Join(root, "shared")
	if err := os.Mkdir(sticky, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sticky, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	f.env.ownedByUser = func(info os.FileInfo) bool { return info.Name() != "shared" }
	f.env.ownedByRoot = func(info os.FileInfo) bool { return info.Name() == "shared" || fixtureOwnedByRoot(info) }
	if err := f.env.checkAncestors(sticky); err != nil {
		t.Fatalf("root-owned sticky directory refused: %v", err)
	}
	if err := os.Chmod(sticky, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := f.env.checkAncestors(sticky); err == nil {
		t.Fatal("accepted a world-writable directory without the sticky bit")
	}
}

func TestServiceACLParserFindsWriteGrantsToOthers(t *testing.T) {
	header := "drwxr-xr-x+ 5 me staff 160 Dec  1 17:28 /Users/me/Applications\n"
	for name, tc := range map[string]struct {
		entries string
		want    bool
	}{
		"no entries":                {"", false},
		"home default deny":         {" 0: group:everyone deny delete\n", false},
		"own allow":                 {" 0: user:me allow add_file,delete_child\n", false},
		"read-only grant to group":  {" 0: group:staff allow list,search,readattr\n", false},
		"write grant to user":       {" 0: user:bob allow add_file\n", true},
		"inherited delete_child":    {" 0: group:everyone deny delete\n 1: group:staff inherited allow list,delete_child\n", true},
		"takeover via chown":        {" 0: user:bob allow chown\n", true},
		"writesecurity":             {" 0: group:admin allow writesecurity\n", true},
		"allow inside a group name": {" 0: group:Build allow Contractors deny delete\n", false},
		"padded name like mine":     {" 0: user:me  allow add_file\n", true},
		"tab in a name":             {" 0: user:me\t allow add_file\n", true},
		"newline splits a grant":    {" 0: user:a\nb allow add_file\n", true},
		"skipped entry number":      {" 0: user:me allow add_file\n 2: user:bob deny delete\n", true},
		"unknown action":            {" 0: user:bob permit add_file\n", true},
		"empty principal":           {" 0: user: deny delete\n", true},
		"unknown principal kind":    {" 0: role:x deny delete\n", true},
		"unknown permission":        {" 0: group:staff allow list,frobnicate\n", true},
		"two entries in order":      {" 0: group:everyone deny delete\n 1: user:me allow add_file\n", false},
		"spaced group with grant":   {" 0: group:Build Team allow add_file\n", true},
		"inherited own entry":       {" 0: user:me inherited allow add_file\n", true},
		"only_inherit grant":        {" 0: user:bob allow add_file,file_inherit,only_inherit\n", false},
		"inheritable grant":         {" 0: user:bob allow add_file,file_inherit,directory_inherit\n", true},
	} {
		if got := aclGrantsOthersWrite([]byte(header+tc.entries), "me"); got != tc.want {
			t.Errorf("%s: aclGrantsOthersWrite = %v; want %v", name, got, tc.want)
		}
	}
}

func TestServiceInstallFromInsideTheAppRunsItInPlace(t *testing.T) {
	f := newServiceFixture(t)
	bundle, inner := f.addApp(t)
	f.executable = inner
	f.install(t)
	def, _ := f.definition(t)
	if def.Executable != inner || !def.AppBundle || !def.ActiveChecks {
		t.Fatalf("definition = %+v; want the app executable with its bundle", def)
	}
	if len(f.registered) != 2 || f.registered[0] != bundle || f.registered[1] != filepath.Join(bundle, serviceControllerAppPath) {
		t.Fatalf("LaunchServices registrations = %q", f.registered)
	}
}

func TestServiceAppOnlyCountsTheNestedController(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), serviceAppName)
	if got, ok := enclosingServiceApp(filepath.Join(bundle, serviceControllerExecPath)); !ok || got != bundle {
		t.Fatalf("enclosingServiceApp = %q, %v; want %q", got, ok, bundle)
	}
	// A cozysoc in the outer app's own Contents/MacOS, as an earlier layout
	// had, or a controller app that is not nested in Cozy SOC.app, is not the
	// nested controller.
	for _, executable := range []string{
		filepath.Join(bundle, "Contents", "MacOS", serviceAppExecName),
		filepath.Join(filepath.Dir(bundle), serviceControllerAppName, "Contents", "MacOS", serviceAppExecName),
		filepath.Join(filepath.Dir(bundle), "Other.app", serviceControllerExecPath),
		filepath.Join(bundle, "Contents", "Library", "Helpers", serviceControllerAppName, "Contents", "MacOS", serviceAppExecName),
	} {
		if _, ok := enclosingServiceApp(executable); ok {
			t.Fatalf("%s counted as the nested controller", executable)
		}
	}
}

func TestServiceInstallRefusesAnExecutableInsideAnotherApp(t *testing.T) {
	for name, place := range map[string]func(bundle string) string{
		// The earlier layout ran cozysoc from the outer app's Contents/MacOS,
		// beside the menu-bar app.
		"the earlier layout": func(bundle string) string {
			return filepath.Join(bundle, "Contents", "MacOS", serviceAppExecName)
		},
		"a controller app that is not nested": func(bundle string) string {
			return filepath.Join(filepath.Dir(bundle), serviceControllerAppName, "Contents", "MacOS", serviceAppExecName)
		},
		"another app": func(bundle string) string {
			return filepath.Join(filepath.Dir(bundle), "Other.app", "Contents", "Resources", serviceAppExecName)
		},
		"an app name in another case": func(bundle string) string {
			return filepath.Join(filepath.Dir(bundle), "Tools.APP", "bin", serviceAppExecName)
		},
		"the wrong helpers folder": func(bundle string) string {
			return filepath.Join(bundle, "Contents", "Library", "Helpers", serviceControllerAppName, "Contents", "MacOS", serviceAppExecName)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServiceFixture(t)
			bundle, _ := f.addApp(t)
			f.executable = place(bundle)
			if err := os.MkdirAll(filepath.Dir(f.executable), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.executable, fakeMachO(7, "stale"), 0o755); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := f.env.install(context.Background(), f.stateDir, &out)
			if err == nil || !strings.Contains(err.Error(), "Rebuild the bundle") || !strings.Contains(err.Error(), "nothing was registered") ||
				!strings.Contains(err.Error(), "Local Network") {
				t.Fatalf("install error = %v; want a refusal that says to rebuild the bundle", err)
			}
			if _, statErr := os.Lstat(filepath.Join(f.home, "Library", "LaunchAgents", serviceLabel+".plist")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("install wrote a definition after refusing: %v", statErr)
			}
			if len(f.job.calls) != 0 || len(f.registered) != 0 {
				t.Fatalf("install acted after refusing: launchd %q, LaunchServices %q", f.job.calls, f.registered)
			}
		})
	}
}

func TestServiceAppFinderOnlyRefusesAppBundles(t *testing.T) {
	for path, want := range map[string]string{
		"/Users/u/cozysoc/cozysoc":                          "",
		"/Users/u/apps/cozysoc":                             "",
		"/Users/u/.app/cozysoc":                             "",
		"/Users/u/x.application/cozysoc":                    "",
		"/Users/u/Cozy SOC.app/Contents/MacOS/cozysoc":      "/Users/u/Cozy SOC.app",
		"/Applications/Tool.App/Contents/Resources/cozysoc": "/Applications/Tool.App",
	} {
		got, ok := insideAppBundle(path)
		if got != want || ok != (want != "") {
			t.Fatalf("insideAppBundle(%q) = %q, %v; want %q", path, got, ok, want)
		}
	}
}

func TestServiceInstallKeepsGoingWhenLaunchServicesFails(t *testing.T) {
	f := newServiceFixture(t)
	f.addApp(t)
	f.registerErr = errors.New("lsregister exited 1")
	out := f.install(t)
	if def, _ := f.definition(t); !def.AppBundle {
		t.Fatalf("definition = %+v; want the app", def)
	}
	if !strings.Contains(out, "LaunchServices did not register the app (lsregister exited 1)") || strings.Contains(out, "Choose Allow") {
		t.Fatalf("install output does not report the registration failure:\n%s", out)
	}
	// A failure on the outer app still registers the controller app.
	if len(f.registered) != 2 {
		t.Fatalf("LaunchServices registrations = %q; want both apps tried", f.registered)
	}
}

func TestServiceInstallRefusesAnAppItCannotTrust(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(t *testing.T, f *serviceFixture, bundle, inner string)
		want   string
	}{
		"different build": {func(t *testing.T, _ *serviceFixture, _, inner string) {
			if err := os.WriteFile(inner, fakeMachO(8, ""), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "holds a different build"},
		"not a Mach-O executable": {func(t *testing.T, _ *serviceFixture, _, inner string) {
			if err := os.WriteFile(inner, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "holds a different build"},
		"no build UUID": {func(t *testing.T, f *serviceFixture, _, inner string) {
			for _, path := range []string{f.executable, inner} {
				if err := os.WriteFile(path, fakeMachO(0, ""), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}, "holds a different build"},
		"group-writable bundle parent": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.Chmod(filepath.Dir(bundle), 0o770); err != nil {
				t.Fatal(err)
			}
		}, "every directory above the executable must be owned by you or root"},
		"edited controller Info.plist": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			edited := bytes.Replace(ownInfoPlist(t), []byte(serviceBundleID), []byte("com.example.other"), 1)
			if err := os.WriteFile(filepath.Join(bundle, serviceControllerAppPath, "Contents", "Info.plist"), edited, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "its controller's Info.plist is not the one this build of cozysoc ships"},
		"edited menu app Info.plist": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			edited := bytes.Replace(ownMenuAppInfoPlist(t), []byte(serviceAppBundleID), []byte(serviceBundleID), 1)
			if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), edited, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "its Info.plist is not the one this build of cozysoc ships"},
		"missing executable": {func(t *testing.T, _ *serviceFixture, _, inner string) {
			if err := os.Remove(inner); err != nil {
				t.Fatal(err)
			}
		}, "it has no controller"},
		"missing controller app": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.RemoveAll(filepath.Join(bundle, serviceControllerAppPath)); err != nil {
				t.Fatal(err)
			}
		}, "it is incomplete"},
		"controller app Info.plist from the menu app": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.WriteFile(filepath.Join(bundle, serviceControllerAppPath, "Contents", "Info.plist"), ownMenuAppInfoPlist(t), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "its controller's Info.plist is not the one this build of cozysoc ships"},
		"menu app Info.plist from the controller app": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), ownInfoPlist(t), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "its Info.plist is not the one this build of cozysoc ships"},
		"group-writable controller app": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.Chmod(filepath.Join(bundle, serviceControllerAppPath), 0o775); err != nil {
				t.Fatal(err)
			}
		}, "real directories owned by you"},
		"symlinked Helpers": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			helpers := filepath.Join(bundle, "Contents", "Helpers")
			moved := filepath.Join(filepath.Dir(bundle), "helpers-elsewhere")
			if err := os.Rename(helpers, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, helpers); err != nil {
				t.Fatal(err)
			}
		}, "real directories owned by you"},
		"ACL on the controller app": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.aclOpen = map[string]bool{filepath.Join(bundle, serviceControllerAppPath): true}
		}, "lets another account change it"},
		"ACL on the controller Info.plist": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.aclOpen = map[string]bool{filepath.Join(bundle, serviceControllerAppPath, "Contents", "Info.plist"): true}
		}, "lets another account change it"},
		"missing main executable": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.Remove(filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName)); err != nil {
				t.Fatal(err)
			}
		}, "has no main executable"},
		"group-writable main executable": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.Chmod(filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName), 0o775); err != nil {
				t.Fatal(err)
			}
		}, "its main executable must be a regular executable file"},
		"symlinked main executable": {func(t *testing.T, _ *serviceFixture, bundle, inner string) {
			main := filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName)
			if err := os.Remove(main); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(inner, main); err != nil {
				t.Fatal(err)
			}
		}, "its main executable must be a regular executable file"},
		"ACL on the main executable": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.aclOpen = map[string]bool{filepath.Join(bundle, "Contents", "MacOS", serviceAppMainExecName): true}
		}, "lets another account change it"},
		"group-writable executable": {func(t *testing.T, _ *serviceFixture, _, inner string) {
			if err := os.Chmod(inner, 0o775); err != nil {
				t.Fatal(err)
			}
		}, "its controller executable must be a regular executable file"},
		"symlinked controller executable": {func(t *testing.T, f *serviceFixture, _, inner string) {
			if err := os.Remove(inner); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(f.executable, inner); err != nil {
				t.Fatal(err)
			}
		}, "its controller executable must be a regular executable file"},
		"group-writable bundle": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			if err := os.Chmod(bundle, 0o775); err != nil {
				t.Fatal(err)
			}
		}, "real directories owned by you"},
		"symlinked Contents": {func(t *testing.T, _ *serviceFixture, bundle, _ string) {
			contents := filepath.Join(bundle, "Contents")
			moved := filepath.Join(filepath.Dir(bundle), "elsewhere")
			if err := os.Rename(contents, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, contents); err != nil {
				t.Fatal(err)
			}
		}, "real directories owned by you"},
		"app owned by someone else": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.env.ownedByUser = func(info os.FileInfo) bool { return info.Name() != filepath.Base(bundle) }
			f.env.ownedByRoot = func(info os.FileInfo) bool { return info.Name() != filepath.Base(bundle) && fixtureOwnedByRoot(info) }
		}, "real directories owned by you"},
		"ACL on the bundle": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.aclOpen = map[string]bool{bundle: true}
		}, "lets another account change it"},
		"ACL on the app executable": {func(t *testing.T, f *serviceFixture, _, inner string) {
			f.aclOpen = map[string]bool{inner: true}
		}, "lets another account change it"},
		"volume ignores ownership": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.env.ignoresOwnership = func(path string) (bool, error) { return path == bundle, nil }
		}, "its volume ignores ownership"},
		"ACL on a parent directory": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			f.aclOpen = map[string]bool{filepath.Dir(filepath.Dir(bundle)): true}
		}, "lets another account change it"},
		"bundle parent owned by someone else": {func(t *testing.T, f *serviceFixture, bundle, _ string) {
			parent := filepath.Base(filepath.Dir(bundle))
			f.env.ownedByUser = func(info os.FileInfo) bool { return info.Name() != parent }
			f.env.ownedByRoot = func(info os.FileInfo) bool { return info.Name() != parent && fixtureOwnedByRoot(info) }
		}, "every directory above the executable must be owned by you or root"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServiceFixture(t)
			bundle, inner := f.addApp(t)
			tc.mutate(t, f, bundle, inner)
			var out bytes.Buffer
			err := f.env.install(context.Background(), f.stateDir, &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "nothing was registered") {
				t.Fatalf("install error = %v; want one containing %q that says nothing was registered", err, tc.want)
			}
			if _, statErr := os.Lstat(filepath.Join(f.home, "Library", "LaunchAgents", serviceLabel+".plist")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("install wrote a definition after refusing: %v", statErr)
			}
			if len(f.job.calls) != 0 || len(f.registered) != 0 {
				t.Fatalf("install acted after refusing: launchd %q, LaunchServices %q", f.job.calls, f.registered)
			}
		})
	}
}

func TestServicePlistAcceptsOnlyKnownShapes(t *testing.T) {
	base := serviceDefinition{Executable: "/Users/u/Applications/cozysoc/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc", StateDir: "/Users/u/state", LogPath: "/Users/u/Library/Logs/cozysoc/controller.log"}
	for _, def := range []serviceDefinition{
		base, // written before install enabled the checks
		{Executable: base.Executable, StateDir: base.StateDir, LogPath: base.LogPath, ActiveChecks: true},
		{Executable: base.Executable, StateDir: base.StateDir, LogPath: base.LogPath, ActiveChecks: true, AppBundle: true},
	} {
		plist, err := renderServicePlist(def)
		if err != nil {
			t.Fatal(err)
		}
		if parsed, err := parseServicePlist(plist); err != nil || parsed != def {
			t.Fatalf("round trip of %+v = %+v, %v", def, parsed, err)
		}
	}
	legacy, _ := renderServicePlist(base)
	if strings.Count(string(legacy), "<string>") != 9 || strings.Contains(string(legacy), "experimental") || strings.Contains(string(legacy), "Associated") {
		t.Fatalf("a definition without checks must keep the original shape:\n%s", legacy)
	}
	for _, other := range []string{
		"/opt/cozysoc/cozysoc",
		// The earlier layout, whose outer app's main executable was not the
		// controller.
		"/Users/u/Applications/cozysoc/Cozy SOC.app/Contents/MacOS/cozysoc",
		"/Users/u/Applications/cozysoc/Cozy SOC Controller.app/Contents/MacOS/cozysoc",
	} {
		if _, err := renderServicePlist(serviceDefinition{Executable: other, StateDir: base.StateDir, LogPath: base.LogPath, AppBundle: true}); err == nil {
			t.Fatalf("rendered a definition that names the app but runs %s", other)
		}
	}
	full, _ := renderServicePlist(serviceDefinition{Executable: base.Executable, StateDir: base.StateDir, LogPath: base.LogPath, ActiveChecks: true, AppBundle: true})
	for name, edited := range map[string]string{
		"other bundle id":   strings.Replace(string(full), "<string>"+serviceBundleID+"</string>\n  </array>", "<string>com.example.other</string>\n  </array>", 1),
		"two bundle ids":    strings.Replace(string(full), "<string>"+serviceBundleID+"</string>\n  </array>", "<string>"+serviceBundleID+"</string>\n    <string>com.example.other</string>\n  </array>", 1),
		"reordered checks":  strings.Replace(string(full), "<string>--experimental-gateway-checks</string>\n    <string>--experimental-resolver-checks</string>", "<string>--experimental-resolver-checks</string>\n    <string>--experimental-gateway-checks</string>", 1),
		"repeated checks":   strings.Replace(string(full), "<string>--experimental-https-checks</string>", "<string>--experimental-https-checks</string>\n    <string>--experimental-https-checks</string>", 1),
		"another argument":  strings.Replace(string(full), "<string>--experimental-https-checks</string>", "<string>--experimental-https-checks</string>\n    <string>--ui-dir</string>", 1),
		"empty association": strings.Replace(string(full), "\n    <string>"+serviceBundleID+"</string>", "", 1),
	} {
		if _, err := parseServicePlist([]byte(edited)); err == nil {
			t.Fatalf("%s: accepted an edited definition:\n%s", name, edited)
		}
	}
}

func TestServiceStatusReportsAnOlderDefinitionWithoutChecks(t *testing.T) {
	f := newServiceFixture(t)
	old := serviceDefinition{Executable: f.executable, StateDir: f.stateDir, LogPath: filepath.Join(f.home, "Library", "Logs", "cozysoc", "controller.log")}
	plist, err := renderServicePlist(old)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.home, "Library", "LaunchAgents", serviceLabel+".plist")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, plist, 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := f.env.status(context.Background(), "", &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Runs: " + f.executable + " serve", "not enabled by this older definition", "macOS app: none"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status output missing %q:\n%s", want, out.String())
		}
	}
}
