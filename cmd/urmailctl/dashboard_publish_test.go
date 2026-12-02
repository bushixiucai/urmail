package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func dashboardTestDirectory(t *testing.T) (string, *os.File, dashboardFileID) {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := dashOpenDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	id, err := dashDirectoryID(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, dir, id
}

func TestDashboardPublishRequiresPinnedDirectoryAndPrivateStaging(t *testing.T) {
	path, _, id := dashboardTestDirectory(t)
	privatePath, private, other := dashboardTestDirectory(t)
	path = filepath.Join(path, "config")
	old, next := []byte("old configuration"), []byte("approved configuration")
	if err := os.WriteFile(path, old, 0640); err != nil {
		t.Fatal(err)
	}
	_, before, err := dashboardFile(path)
	if err != nil {
		t.Fatal(err)
	}
	run := func(target, original dashboardFileID) error {
		return dashPublish(path, dashboardDigest(old), next, target, private, 1, original)
	}
	if err := run(other, dashFileID(before)); err == nil {
		t.Fatal("accepted unapproved directory")
	}
	if err := run(id, other); err == nil {
		t.Fatal("accepted unapproved source inode")
	}
	if err := private.Chmod(0755); err != nil {
		t.Fatal(err)
	}
	if err := run(id, dashFileID(before)); err == nil {
		t.Fatal("used shared staging directory")
	}
	if err := private.Chmod(0700); err != nil {
		t.Fatal(err)
	}
	if err := run(id, dashFileID(before)); err != nil {
		t.Fatal(err)
	}
	out, after, err := dashboardFile(path)
	if err != nil || !bytes.Equal(out, next) || os.SameFile(before, after) || after.Mode().Perm() != 0640 {
		t.Fatal("incorrect published inode or bytes")
	}
	if names, err := os.ReadDir(privatePath); err != nil || len(names) != 0 {
		t.Fatal("temporary objects left after publication")
	}
}

func TestDashboardStartupBindMirrorsOnlyTheApprovedForwardChange(t *testing.T) {
	path, dir, id := dashboardTestDirectory(t)
	_, private, _ := dashboardTestDirectory(t)
	path = filepath.Join(path, "Caddyfile")
	old, next := []byte("old local proxy\n"), []byte("approved longer local proxy\n")
	if err := os.WriteFile(path, old, 0644); err != nil {
		t.Fatal(err)
	}
	stale, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	_, fi, err := dashReadDescriptor(stale)
	if err != nil {
		t.Fatal(err)
	}
	p := dashboardCutoverPlan{CaddyBefore: dashboardDigest(old), CaddyAfter: dashboardDigest(next), StartupID: dashFileID(fi)}
	if err := dashAnchorCaddy(dir, private, p); err != nil {
		t.Fatal(err)
	}
	if err := dashAnchorCaddy(dir, private, p); err != nil {
		t.Fatal("interrupted preparation", err)
	}
	if err := dashPublish(path, p.CaddyBefore, next, id, private, 2, p.StartupID); err != nil {
		t.Fatal(err)
	}
	bound, _, err := dashReadDescriptor(stale)
	if err != nil || !bytes.Equal(bound, old) {
		t.Fatal("old open file did not keep its inode")
	}
	if err := dashMirrorCaddy(private, p, id, next); err == nil {
		t.Fatal("accepted unrelated mount identity")
	}
	if err := dashMirrorCaddy(private, p, p.StartupID, []byte("unapproved")); err == nil {
		t.Fatal("accepted unrelated content")
	}
	// A short, already journaled write is recoverable without reverting the published file.
	name, _ := dashAnchorNames(p)
	writer, err := dashOpenAt(private, name, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteAt(next[:3], 0); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := dashMirrorCaddy(private, p, p.StartupID, next); err != nil {
			t.Fatal(err)
		}
	}
	bound, _, err = dashReadDescriptor(stale)
	if err != nil || !bytes.Equal(bound, next) {
		t.Fatal("startup descriptor did not receive the candidate")
	}
	disk, di, err := dashboardFile(path)
	if err != nil || !bytes.Equal(disk, next) || os.SameFile(fi, di) {
		t.Fatal("canonical disk file changed unexpectedly")
	}
}

func TestDashboardStartupMirrorRejectsUnrelatedContents(t *testing.T) {
	old, next := []byte("original content"), []byte("new longer configuration")
	for _, c := range [][]byte{old, append(bytes.Clone(next[:4]), old[4:]...), next[:len(old)+1], next} {
		if !dashPartialMirror(c, old, next) {
			t.Fatal("did not recognize a valid forward prefix")
		}
	}
	for _, c := range [][]byte{[]byte(""), []byte("another file"), []byte("new long outside")} {
		if dashPartialMirror(c, old, next) {
			t.Fatal("accepted unrecognized contents")
		}
	}
}
