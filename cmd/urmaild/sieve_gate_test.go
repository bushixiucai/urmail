package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsSafelyTraversableRuntimeDir(t *testing.T) {
	base := t.TempDir()

	dir0750 := filepath.Join(base, "run-0750")
	if err := os.Mkdir(dir0750, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir0750, 0o750); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dir0750)
	if err != nil || !isSafelyTraversableRuntimeDir(info) {
		t.Fatalf("expected 0750 dir to be safely traversable, err=%v", err)
	}

	dir0755 := filepath.Join(base, "run-0755")
	if err := os.Mkdir(dir0755, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir0755, 0o755); err != nil {
		t.Fatal(err)
	}
	info, err = os.Lstat(dir0755)
	if err != nil || !isSafelyTraversableRuntimeDir(info) {
		t.Fatalf("expected 0755 dir to be safely traversable, err=%v", err)
	}

	dir0700 := filepath.Join(base, "run-0700")
	if err := os.Mkdir(dir0700, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir0700, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err = os.Lstat(dir0700)
	if err != nil || isSafelyTraversableRuntimeDir(info) {
		t.Fatalf("0700 dir must be rejected")
	}

	dir0777 := filepath.Join(base, "run-0777")
	if err := os.Mkdir(dir0777, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir0777, 0o777); err != nil {
		t.Fatal(err)
	}
	info, err = os.Lstat(dir0777)
	if err != nil || isSafelyTraversableRuntimeDir(info) {
		t.Fatalf("world-writable 0777 dir must be rejected")
	}

	linkPath := filepath.Join(base, "run-link")
	if err := os.Symlink(dir0750, linkPath); err != nil {
		t.Fatal(err)
	}
	info, err = os.Lstat(linkPath)
	if err != nil || isSafelyTraversableRuntimeDir(info) {
		t.Fatalf("symlink must be rejected")
	}
}
