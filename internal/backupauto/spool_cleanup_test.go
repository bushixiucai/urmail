package backupauto

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneLocalSpoolKeepsNewestAndUnrelatedFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	stamps := []string{
		"20261201T000000Z",
		"20261202T000000Z",
		"20261203T000000Z",
		"20261204T000000Z",
	}
	for _, s := range stamps {
		for _, name := range []string{
			"urmail-" + s + ".dump",
			"urmail-config-" + s + ".tar.gz",
			"urmail-mail-" + s + ".tar.gz",
			"urmail-" + s + ".manifest.json",
			"urmail-" + s + ".sha256",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Unrelated files and directories must never be deleted.
	if err := os.WriteFile(filepath.Join(dir, ".cas-index.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "pre-v2.7.0-20261212"), 0o700); err != nil {
		t.Fatal(err)
	}

	deleted, err := PruneLocalSpool(dir, 2, "20261204T000000Z")
	if err != nil {
		t.Fatalf("PruneLocalSpool: %v", err)
	}
	if deleted != 10 {
		t.Fatalf("expected 10 deleted files (2 old generations x 5), got %d", deleted)
	}

	// Old generations gone
	for _, s := range stamps[:2] {
		if _, err := os.Stat(filepath.Join(dir, "urmail-"+s+".dump")); !os.IsNotExist(err) {
			t.Errorf("expected old dump %s to be deleted", s)
		}
	}
	// Newest 2 kept
	for _, s := range stamps[2:] {
		if _, err := os.Stat(filepath.Join(dir, "urmail-"+s+".dump")); err != nil {
			t.Errorf("expected kept dump %s to exist: %v", s, err)
		}
	}
	// Unrelated files/dirs kept
	if _, err := os.Stat(filepath.Join(dir, ".cas-index.json")); err != nil {
		t.Errorf("expected .cas-index.json to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pre-v2.7.0-20261212")); err != nil {
		t.Errorf("expected pre-v2.7.0-20261212 dir to exist: %v", err)
	}
}
