package main

import (
	"os"
	"os/exec"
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
	// The default entry on a home directory only removes access.
	denied := filepath.Join(dir, "denied")
	if err := os.Mkdir(denied, 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/bin/chmod", "+a", "group:everyone deny delete", denied).CombinedOutput(); err != nil {
		t.Fatalf("add deny entry: %v: %s", err, output)
	}
	t.Cleanup(func() { _ = exec.Command("/bin/chmod", "-N", denied).Run() })
	if others, err := othersMayWriteACL(account.Username, denied); err != nil || others {
		t.Fatalf("deny-only entry: others = %v, %v", others, err)
	}
	granted := filepath.Join(dir, "granted")
	if err := os.Mkdir(granted, 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/bin/chmod", "+a", "group:everyone allow add_file", granted).CombinedOutput(); err != nil {
		t.Fatalf("add allow entry: %v: %s", err, output)
	}
	if others, err := othersMayWriteACL(account.Username, granted); err != nil || !others {
		t.Fatalf("write grant to everyone: others = %v, %v", others, err)
	}
	if _, err := othersMayWriteACL(account.Username, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing path was not reported")
	}
}
