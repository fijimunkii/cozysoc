//go:build unix

package statelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAcquireIsExclusiveUntilRelease(t *testing.T) {
	dir := t.TempDir()
	first, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir); !errors.Is(err, ErrHeld) {
		t.Fatalf("second Acquire = %v, want ErrHeld", err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(dir)
	if err != nil {
		t.Fatalf("Acquire after release: %v", err)
	}
	_ = second.Release()
}

func TestAcquireFollowsSymlinksButAcquireNoFollowRefusesThem(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	lock, err := Acquire(link)
	if err != nil {
		t.Fatalf("Acquire through a symlink: %v", err)
	}
	if _, err := Acquire(target); !errors.Is(err, ErrHeld) {
		t.Fatalf("the symlink and its target are one lock; Acquire(target) = %v", err)
	}
	_ = lock.Release()
	if lock, err := AcquireNoFollow(link); err == nil {
		_ = lock.Release()
		t.Fatal("AcquireNoFollow followed a symlink")
	}
	if lock, err := Acquire(filepath.Join(root, "missing")); err == nil {
		_ = lock.Release()
		t.Fatal("Acquire of a missing directory succeeded")
	}
}
