package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// withStamp sets the link-time version and build number for one test.
func withStamp(t *testing.T, v, b string) {
	t.Helper()
	oldVersion, oldBuild := version, buildNumber
	version, buildNumber = v, b
	t.Cleanup(func() { version, buildNumber = oldVersion, oldBuild })
}

// ownInfoPlist is the controller app's Info.plist this test binary accepts.
func ownInfoPlist(t *testing.T) []byte {
	t.Helper()
	plist, err := controllerInfoPlist()
	if err != nil {
		t.Fatal(err)
	}
	return plist
}

// ownMenuAppInfoPlist is the outer menu-bar app's Info.plist this test binary
// accepts.
func ownMenuAppInfoPlist(t *testing.T) []byte {
	t.Helper()
	plist, err := menuAppInfoPlist()
	if err != nil {
		t.Fatal(err)
	}
	return plist
}

func TestBuildVersionUsesOnlyAValidStamp(t *testing.T) {
	withStamp(t, "", "")
	// An unstamped test binary reports "dev" or its module version.
	unstamped := buildVersion()
	for _, tc := range []struct{ version, build, want, wantBuild string }{
		{"1.2.3", "42", "1.2.3", "42"},
		{"0.1.0", "1", "0.1.0", "1"},
		{"", "", unstamped, ""},
		{"v1.2.3", "0", unstamped, ""},
		{"1.02.3", "042", unstamped, ""},
		{"1.2", "-1", unstamped, ""},
		{"1.2.3-beta", "1.2", unstamped, ""},
		{"1.2.3\n", "1e3", unstamped, ""},
	} {
		withStamp(t, tc.version, tc.build)
		if got := buildVersion(); got != tc.want {
			t.Fatalf("stamp %q: version %q; want %q", tc.version, got, tc.want)
		}
		if stampedBuildNumber() != tc.wantBuild {
			t.Fatalf("build %q: got %q; want %q", tc.build, stampedBuildNumber(), tc.wantBuild)
		}
	}
}

func TestVersionCommandShowsTheStamp(t *testing.T) {
	withStamp(t, "1.2.3", "42")
	var out bytes.Buffer
	if err := runVersionCommand(nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "cozysoc 1.2.3 (build 42)\nBuild channel: developer.") {
		t.Fatalf("version output:\n%s", out.String())
	}
	withStamp(t, "1.2.3", "")
	out.Reset()
	if err := runVersionCommand(nil, &out); err != nil || !strings.HasPrefix(out.String(), "cozysoc 1.2.3\n") {
		t.Fatalf("version output without a build number:\n%s %v", out.String(), err)
	}
}

func TestInfoPlistTemplatesRenderTheVersionKeys(t *testing.T) {
	for name, tc := range map[string]struct {
		template   []byte
		identifier string
	}{
		"controller": {controllerInfoPlistTemplate, serviceBundleID},
		"menu app":   {menuAppInfoPlistTemplate, serviceAppBundleID},
	} {
		plist, err := renderInfoPlist(tc.template, "1.2.3", "42")
		if err != nil {
			t.Fatal(err)
		}
		text := string(plist)
		for _, want := range []string{
			"<key>CFBundleShortVersionString</key><string>1.2.3</string>",
			"<key>CFBundleVersion</key><string>42</string>",
			"<key>LSMinimumSystemVersion</key><string>13.0</string>",
			"<key>CFBundleIdentifier</key><string>" + tc.identifier + "</string>",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: rendered Info.plist missing %q:\n%s", name, want, text)
			}
		}
		if strings.Contains(text, "@COZYSOC_") {
			t.Fatalf("%s: placeholder left in:\n%s", name, text)
		}
		unstamped, err := renderInfoPlist(tc.template, "", "")
		if err != nil || !bytes.Contains(unstamped, []byte("<string>0.0.0</string>")) || !bytes.Contains(unstamped, []byte("<key>CFBundleVersion</key><string>0</string>")) {
			t.Fatalf("%s: unstamped Info.plist: %v\n%s", name, err, unstamped)
		}
		for _, bad := range [][2]string{{"1.2", "1"}, {"1.2.3", "0"}, {"1.2.3", "x"}, {"1.2.3</string>", "1"}, {"1.2.3", "1<"}} {
			if _, err := renderInfoPlist(tc.template, bad[0], bad[1]); err == nil {
				t.Fatalf("%s: rendered %q", name, bad)
			}
		}
	}
	if _, err := renderInfoPlist([]byte("<plist/>"), "1.2.3", "42"); err == nil {
		t.Fatal("rendered a template without placeholders")
	}
}

func TestServiceAppAcceptsOnlyThePlistsItsOwnStampRenders(t *testing.T) {
	withStamp(t, "1.2.3", "42")
	for name, tc := range map[string]struct {
		relative, what string
		template       []byte
	}{
		"controller": {filepath.Join(serviceControllerAppPath, "Contents", "Info.plist"), "its controller's Info.plist", controllerInfoPlistTemplate},
		"menu app":   {filepath.Join("Contents", "Info.plist"), "its Info.plist", menuAppInfoPlistTemplate},
	} {
		f := newServiceFixture(t)
		bundle, _ := f.addApp(t)
		plistPath := filepath.Join(bundle, tc.relative)
		write := func(data []byte) {
			t.Helper()
			if err := os.WriteFile(plistPath, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		own, _ := renderInfoPlist(tc.template, "1.2.3", "42")
		write(own)
		if app, err := f.env.findServiceApp(f.executable); err != nil || app.Bundle != bundle {
			t.Fatalf("%s: the rendered Info.plist was refused: %v", name, err)
		}
		other, _ := renderInfoPlist(tc.template, "1.2.4", "42")
		newer, _ := renderInfoPlist(tc.template, "1.2.3", "43")
		unstamped, _ := renderInfoPlist(tc.template, "", "")
		for variant, data := range map[string][]byte{
			"another version":      other,
			"another build":        newer,
			"unstamped":            unstamped,
			"raw template":         tc.template,
			"trailing byte":        append(append([]byte{}, own...), '\n'),
			"edited minimum macOS": bytes.Replace(own, []byte("13.0"), []byte("12.0"), 1),
		} {
			write(data)
			if _, err := f.env.findServiceApp(f.executable); err == nil || !strings.Contains(err.Error(), tc.what+" is not the one this build of cozysoc ships") {
				t.Fatalf("%s, %s: accepted or wrong error: %v", name, variant, err)
			}
		}
	}
}

// TestDevBundleRefusesAPartialStamp checks that scripts/build-dev-bundle.sh
// refuses a version without a build number, or the reverse, before it builds
// or creates anything.
func TestDevBundleRefusesAPartialStamp(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repo, "scripts", "build-dev-bundle.sh")
	for _, partial := range [][]string{{"COZYSOC_VERSION=1.2.3", "COZYSOC_BUILD_NUMBER="}, {"COZYSOC_VERSION=", "COZYSOC_BUILD_NUMBER=42"}} {
		parent := t.TempDir()
		destination := filepath.Join(parent, "bundle")
		cmd := exec.Command("bash", script, destination)
		cmd.Env = append(os.Environ(), partial...)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), "set both COZYSOC_VERSION and COZYSOC_BUILD_NUMBER, or neither") {
			t.Fatalf("%q: err %v, output:\n%s", partial, err, out)
		}
		if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
			t.Fatalf("%q: the refused build left %v (%v)", partial, entries, err)
		}
	}
}

// TestStampedBuildAndAdHocAppBundle builds cozysoc with the release stamp, wraps
// it with scripts/make-macos-app.sh on the ad-hoc path, which also builds the
// Swift menu-bar app as the main executable, and checks that the installed
// service would accept the result.
func TestStampedBuildAndAdHocAppBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds cozysoc")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "cozysoc")
	build := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-X main.version=1.2.3 -X main.buildNumber=42", "-o", executable, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command(executable, "version").Output()
	if err != nil || !strings.HasPrefix(string(out), "cozysoc 1.2.3 (build 42)\n") {
		t.Fatalf("stamped version: %v\n%s", err, out)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	if err := exec.Command("xcrun", "--find", "swift").Run(); err != nil {
		t.Skip("the app bundle needs Xcode's Swift (xcrun swift)")
	}
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(repo, "scripts", "make-macos-app.sh")
	makeApp := func(app string, env ...string) ([]byte, error) {
		cmd := exec.Command("bash", script, executable, app)
		cmd.Env = append(append(os.Environ(), "COZYSOC_CODESIGN_IDENTITY="), env...)
		return cmd.CombinedOutput()
	}
	for _, bad := range [][]string{
		{"COZYSOC_VERSION=v1.2.3", "COZYSOC_BUILD_NUMBER=42"},
		{"COZYSOC_VERSION=1.02.3", "COZYSOC_BUILD_NUMBER=42"},
		{"COZYSOC_VERSION=1.2.3", "COZYSOC_BUILD_NUMBER=0"},
		{"COZYSOC_VERSION=1.2.3", "COZYSOC_BUILD_NUMBER=4x"},
		{"COZYSOC_VERSION=1.2.3"},
		{"COZYSOC_BUILD_NUMBER=42"},
	} {
		app := filepath.Join(t.TempDir(), serviceAppName)
		if out, err := makeApp(app, bad...); err == nil {
			t.Fatalf("make-macos-app.sh accepted %q:\n%s", bad, out)
		}
		if _, err := os.Lstat(app); err == nil {
			t.Fatalf("make-macos-app.sh left a bundle after refusing %q", bad)
		}
	}
	app := filepath.Join(dir, serviceAppName)
	if out, err := makeApp(app, "COZYSOC_VERSION=1.2.3", "COZYSOC_BUILD_NUMBER=42"); err != nil {
		t.Fatalf("make-macos-app.sh: %v\n%s", err, out)
	}
	controller := filepath.Join(app, serviceControllerAppPath)
	for path, template := range map[string][]byte{
		filepath.Join(app, "Contents", "Info.plist"):        menuAppInfoPlistTemplate,
		filepath.Join(controller, "Contents", "Info.plist"): controllerInfoPlistTemplate,
	} {
		plist, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want, _ := renderInfoPlist(template, "1.2.3", "42"); !bytes.Equal(plist, want) {
			t.Fatalf("script and Go render different Info.plists for %s:\n%s\n---\n%s", path, plist, want)
		}
	}
	for _, path := range []string{
		filepath.Join(app, "Contents", "MacOS", serviceAppMainExecName),
		filepath.Join(app, serviceControllerExecPath),
		filepath.Join(app, "Contents", "Library", "LaunchAgents", serviceLabel+".plist"),
	} {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("bundle is missing %s: %v", path, err)
		}
	}
	// The controller is the only executable beside the menu app's; the outer
	// app's Contents/MacOS holds nothing else.
	if entries, err := os.ReadDir(filepath.Join(app, "Contents", "MacOS")); err != nil || len(entries) != 1 {
		t.Fatalf("outer Contents/MacOS = %v, %v; want only %s", entries, err, serviceAppMainExecName)
	}
	if _, err := os.Lstat(filepath.Join(app, "Contents", "Resources", "ui")); !os.IsNotExist(err) {
		t.Fatalf("a bundle built without UI_DIST has a UI: %v", err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", "--deep", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign --verify: %v\n%s", err, out)
	}
	// Each app's signature is its main executable's: the controller's is
	// com.cozysoc.controller, the identity that holds the Local Network grant.
	// Sparkle keeps its own identifiers and is re-signed with the same
	// signature kind as the rest of the app.
	sparkle := filepath.Join(app, "Contents", "Frameworks", "Sparkle.framework")
	for path, identifier := range map[string]string{
		app: serviceAppBundleID,
		filepath.Join(app, "Contents", "MacOS", serviceAppMainExecName): serviceAppBundleID,
		controller: serviceBundleID,
		filepath.Join(app, serviceControllerExecPath): serviceBundleID,
		sparkle: "org.sparkle-project.Sparkle",
		filepath.Join(sparkle, "Versions", "B", "Autoupdate"):  "org.sparkle-project.Sparkle.Autoupdate",
		filepath.Join(sparkle, "Versions", "B", "Updater.app"): "org.sparkle-project.Sparkle.Updater",
	} {
		details, _ := exec.Command("/usr/bin/codesign", "-dv", "--verbose=2", path).CombinedOutput()
		if !strings.Contains(string(details), "Signature=adhoc") || strings.Contains(string(details), "(runtime)") || !strings.Contains(string(details), "\nIdentifier="+identifier+"\n") {
			t.Fatalf("the ad-hoc path changed for %s:\n%s", path, details)
		}
	}
	// Sparkle's XPC services, which only a sandboxed app uses, are not shipped.
	if _, err := os.Lstat(filepath.Join(sparkle, "Versions", "B", "XPCServices")); !os.IsNotExist(err) {
		t.Fatalf("the app ships Sparkle's XPC services: %v", err)
	}
	out, err = exec.Command(filepath.Join(app, serviceControllerExecPath), "version").Output()
	if err != nil || !strings.HasPrefix(string(out), "cozysoc 1.2.3 (build 42)\n") {
		t.Fatalf("bundled controller version: %v\n%s", err, out)
	}
	env, err := newServiceEnv()
	if err != nil {
		t.Fatal(err)
	}
	withStamp(t, "1.2.3", "42")
	for _, from := range []string{executable, filepath.Join(app, serviceControllerExecPath)} {
		found, err := env.findServiceApp(from)
		if err != nil || found != (serviceApp{Bundle: app, Controller: controller, Executable: filepath.Join(app, serviceControllerExecPath)}) {
			t.Fatalf("install from %s refuses the app the script built: %+v, %v", from, found, err)
		}
	}
	withStamp(t, "", "")
	if _, err := env.findServiceApp(executable); err == nil || !strings.Contains(err.Error(), "not the one this build of cozysoc ships") {
		t.Fatalf("an unstamped build accepted a stamped app: %v", err)
	}
}
