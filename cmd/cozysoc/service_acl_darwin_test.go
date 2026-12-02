package main

import (
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func TestServiceACLCheckReadsRealEntries(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if others, err := othersMayWriteACL(account.Username, dir); err != nil || others {
		t.Fatalf("plain temporary directory: others = %v, %v", others, err)
	}
	// A path with spaces and a leading dash must reach ls as one operand.
	odd := filepath.Join(dir, "-Cozy SOC.app")
	if err := os.Mkdir(odd, 0o700); err != nil {
		t.Fatal(err)
	}
	if others, err := othersMayWriteACL(account.Username, odd); err != nil || others {
		t.Fatalf("%s: others = %v, %v", odd, others, err)
	}
	// Home directories carry "group:everyone deny delete" by default.
	if home, err := os.UserHomeDir(); err == nil {
		if others, err := othersMayWriteACL(account.Username, home); err != nil || others {
			t.Fatalf("home directory %s: others = %v, %v", home, others, err)
		}
	}
	if _, err := othersMayWriteACL(account.Username, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing path was not reported")
	}
}
