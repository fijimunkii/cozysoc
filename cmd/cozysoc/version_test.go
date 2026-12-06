package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionCommandMarksUnsignedDeveloperBuild(t *testing.T) {
	var out bytes.Buffer
	if err := runVersionCommand(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cozysoc " + buildVersion(), "Build channel: developer", "unsigned developer build", "not a signed or supported release"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("version output missing %q:\n%s", want, out.String())
		}
	}
	if err := runVersionCommand([]string{"--state-dir", "x"}, &out); err == nil {
		t.Fatal("version accepted arguments")
	}
}

func TestReleaseChannelNeedsTheReleaseStamp(t *testing.T) {
	savedVersion, savedBuild, savedChannel := version, buildNumber, buildChannel
	t.Cleanup(func() { version, buildNumber, buildChannel = savedVersion, savedBuild, savedChannel })
	for _, tc := range []struct {
		version, build, channel, want string
	}{
		{"0.1.1", "2", "release", "release"},
		{"0.1.1", "2", "", "developer"},
		{"0.1.1", "2", "developer", "developer"},
		{"0.1.1", "2", "Release", "developer"},
		{"", "", "release", "developer"},
		{"0.1.1", "", "release", "developer"},
		{"01.1.1", "2", "release", "developer"},
	} {
		version, buildNumber, buildChannel = tc.version, tc.build, tc.channel
		if got := stampedBuildChannel(); got != tc.want {
			t.Fatalf("%+v: channel = %q", tc, got)
		}
	}
	version, buildNumber, buildChannel = "0.1.1", "2", "release"
	var out bytes.Buffer
	if err := runVersionCommand(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cozysoc 0.1.1 (build 2)", "Build channel: release.", "not proof"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("version output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "unsigned developer build") {
		t.Fatalf("release version output still says developer build:\n%s", out.String())
	}
}
