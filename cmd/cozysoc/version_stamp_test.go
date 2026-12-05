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

// ownInfoPlist is the Info.plist this test binary accepts.
func ownInfoPlist(t *testing.T) []byte {
	t.Helper()
	plist, err := serviceAppInfoPlist()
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

func TestInfoPlistTemplateRendersTheVersionKeys(t *testing.T) {
	plist, err := renderServiceAppInfoPlist("1.2.3", "42")
	if err != nil {
		t.Fatal(err)
	}
	text := string(plist)
	for _, want := range []string{
		"<key>CFBundleShortVersionString</key><string>1.2.3</string>",
		"<key>CFBundleVersion</key><string>42</string>",
		"<key>LSMinimumSystemVersion</key><string>13.0</string>",
		"<key>CFBundleIdentifier</key><string>" + serviceBundleID + "</string>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("rendered Info.plist missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "@COZYSOC_") {
		t.Fatalf("placeholder left in:\n%s", text)
	}
	unstamped, err := renderServiceAppInfoPlist("", "")
	if err != nil || !bytes.Contains(unstamped, []byte("<string>0.0.0</string>")) || !bytes.Contains(unstamped, []byte("<key>CFBundleVersion</key><string>0</string>")) {
		t.Fatalf("unstamped Info.plist: %v\n%s", err, unstamped)
	}
	for _, bad := range [][2]string{{"1.2", "1"}, {"1.2.3", "0"}, {"1.2.3", "x"}, {"1.2.3</string>", "1"}, {"1.2.3", "1<"}} {
		if _, err := renderServiceAppInfoPlist(bad[0], bad[1]); err == nil {
			t.Fatalf("rendered %q", bad)
		}
	}
}

func TestServiceAppAcceptsOnlyThePlistItsOwnStampRenders(t *testing.T) {
	withStamp(t, "1.2.3", "42")
	f := newServiceFixture(t)
	bundle, _ := f.addApp(t)
	plistPath := filepath.Join(bundle, "Contents", "Info.plist")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(plistPath, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	own, _ := renderServiceAppInfoPlist("1.2.3", "42")
	write(own)
	if app, err := f.env.findServiceApp(f.executable); err != nil || app.Bundle != bundle {
		t.Fatalf("the rendered Info.plist was refused: %v", err)
	}
	other, _ := renderServiceAppInfoPlist("1.2.4", "42")
	newer, _ := renderServiceAppInfoPlist("1.2.3", "43")
	unstamped, _ := renderServiceAppInfoPlist("", "")
	for name, data := range map[string][]byte{
		"another version":      other,
		"another build":        newer,
		"unstamped":            unstamped,
		"raw template":         serviceAppInfoPlistTemplate,
		"trailing byte":        append(append([]byte{}, own...), '\n'),
		"edited minimum macOS": bytes.Replace(own, []byte("13.0"), []byte("12.0"), 1),
	} {
		write(data)
		if _, err := f.env.findServiceApp(f.executable); err == nil || !strings.Contains(err.Error(), "not the one this build of cozysoc ships") {
			t.Fatalf("%s: accepted or wrong error: %v", name, err)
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
	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := renderServiceAppInfoPlist("1.2.3", "42"); !bytes.Equal(plist, want) {
		t.Fatalf("script and Go render different Info.plists:\n%s\n---\n%s", plist, want)
	}
	for _, path := range []string{
		filepath.Join(app, "Contents", "MacOS", serviceAppMainExecName),
		filepath.Join(app, "Contents", "MacOS", serviceAppExecName),
		filepath.Join(app, "Contents", "Library", "LaunchAgents", serviceLabel+".plist"),
	} {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("bundle is missing %s: %v", path, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(app, "Contents", "Resources", "ui")); !os.IsNotExist(err) {
		t.Fatalf("a bundle built without UI_DIST has a UI: %v", err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", "--deep", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign --verify: %v\n%s", err, out)
	}
	for path, identifier := range map[string]string{
		app: serviceBundleID,
		filepath.Join(app, "Contents", "MacOS", serviceAppExecName): "com.cozysoc.controller.cozysoc",
	} {
		details, _ := exec.Command("/usr/bin/codesign", "-dv", "--verbose=2", path).CombinedOutput()
		if !strings.Contains(string(details), "Signature=adhoc") || strings.Contains(string(details), "(runtime)") || !strings.Contains(string(details), "\nIdentifier="+identifier+"\n") {
			t.Fatalf("the ad-hoc path changed for %s:\n%s", path, details)
		}
	}
	out, err = exec.Command(filepath.Join(app, "Contents", "MacOS", serviceAppExecName), "version").Output()
	if err != nil || !strings.HasPrefix(string(out), "cozysoc 1.2.3 (build 42)\n") {
		t.Fatalf("bundled controller version: %v\n%s", err, out)
	}
	env, err := newServiceEnv()
	if err != nil {
		t.Fatal(err)
	}
	withStamp(t, "1.2.3", "42")
	if found, err := env.findServiceApp(executable); err != nil || found.Bundle != app {
		t.Fatalf("install refuses the app the script built: %v", err)
	}
	withStamp(t, "", "")
	if _, err := env.findServiceApp(executable); err == nil || !strings.Contains(err.Error(), "not the one this build of cozysoc ships") {
		t.Fatalf("an unstamped build accepted a stamped app: %v", err)
	}
}
