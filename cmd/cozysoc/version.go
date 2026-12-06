package main

import (
	"fmt"
	"io"
	"regexp"
	"runtime/debug"

	"github.com/fijimunkii/cozysoc/internal/controller/api"
)

// version, buildNumber and buildChannel are stamped at link time, for example
// by scripts/build-dev-bundle.sh:
//
//	go build -ldflags "-X main.version=1.2.3 -X main.buildNumber=42" ./cmd/cozysoc
//
// Unstamped or malformed values count as absent: the controller then reports
// the module version or "dev", and its app's Info.plist carries 0.0.0 and 0.
// buildChannel is "release" only in builds scripts/release-macos.sh makes; see
// stampedBuildChannel.
var (
	version      string
	buildNumber  string
	buildChannel string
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

// stampedBuildChannel returns api.BuildChannelRelease when the link-time
// channel says release and the build also carries a release version and build
// number, and api.BuildChannelDeveloper otherwise. The channel is a label the
// release script stamps, not proof of a signature.
func stampedBuildChannel() string {
	if buildChannel == api.BuildChannelRelease && stampedVersion() != "" && stampedBuildNumber() != "" {
		return api.BuildChannelRelease
	}
	return api.BuildChannelDeveloper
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
	_, err := fmt.Fprintf(stdout, "%s\n%s\n", line, buildChannelLine(stampedBuildChannel()))
	return err
}

func buildChannelLine(channel string) string {
	if channel == api.BuildChannelRelease {
		return "Build channel: release. This executable was built for a signed, notarized Cozy SOC release; macOS checks the app's Developer ID signature and notarization, and this label is not proof of either."
	}
	return "Build channel: developer. This is an unsigned developer build, not a signed or supported release."
}
