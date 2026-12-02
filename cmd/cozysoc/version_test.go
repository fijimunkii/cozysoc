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
