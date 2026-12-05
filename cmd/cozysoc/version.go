package main

import (
	"fmt"
	"io"
	"regexp"
	"runtime/debug"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// version and buildNumber are stamped at link time, for example by
// scripts/build-dev-bundle.sh:
//
//	go build -ldflags "-X main.version=1.2.3 -X main.buildNumber=42" ./cmd/cozysoc
//
// Unstamped or malformed values count as absent: the controller then reports
// the module version or "dev", and its app's Info.plist carries 0.0.0 and 0.
var (
	version     string
	buildNumber string
)

var (
	// releaseVersionPattern is MAJOR.MINOR.PATCH without leading zeros, as
	// CFBundleShortVersionString needs.
	releaseVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)
	// buildNumberPattern is a positive integer, as CFBundleVersion needs.
	buildNumberPattern = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)
)

// stampedVersion returns the link-time version, or "" when there is none.
func stampedVersion() string {
	if releaseVersionPattern.MatchString(version) {
		return version
	}
	return ""
}

// stampedBuildNumber returns the link-time build number, or "" when there is
// none.
func stampedBuildNumber() string {
	if buildNumberPattern.MatchString(buildNumber) {
		return buildNumber
	}
	return ""
}

func buildVersion() string {
	if stamped := stampedVersion(); stamped != "" {
		return stamped
	}
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return info.Main.Version
}

// runVersionCommand prints this executable's version and build channel. It
// does not contact a controller, which may be a different build.
func runVersionCommand(args []string, stdout io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("version takes no arguments")
	}
	line := "cozysoc " + buildVersion()
	if build := stampedBuildNumber(); build != "" {
		line += " (build " + build + ")"
	}
	_, err := fmt.Fprintf(stdout, "%s\nBuild channel: %s. This is an unsigned developer build, not a signed or supported release.\n", line, api.BuildChannelDeveloper)
	return err
}
