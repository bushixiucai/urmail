package composev2

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func testFileSigner(t *testing.T) (*os.File, string, []byte, ed25519.PublicKey) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "private"), 0o700); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	raw := append(hex.AppendEncode(nil, priv), '\n')
	path := filepath.Join(dir, "private", "key")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, path, raw, pub
}

func TestComposeFileSignerReceiptAndRelease(t *testing.T) {
	root, path, raw, pub := testFileSigner(t)
	signer, err := openFileSignerAt(int(root.Fd()), "private/key", uint32(os.Geteuid()))
	if err != nil {
		t.Fatal(err)
	}
	if !signer.PublicKey().Equal(pub) {
		t.Fatal("public key mismatch")
	}
	signer.PublicKey()[0] ^= 1
	if !signer.PublicKey().Equal(pub) {
		t.Fatal("public key alias exposes internal key")
	}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		if got := fmt.Sprintf(format, signer); got != "Compose file signer" {
			t.Fatal("signer diagnostic did not redact its contents")
		}
	}
	now := time.Now().UTC()
	issued, err := IssuePreflightReceipt(context.Background(), signer, fixtureLookup(map[int64][2]string{1: {"success", "uploaded"}}), IssuanceInput{
		Generation: 3, Candidate: "candidate", SourceIdentity: "host", BackupRunID: 1,
		FreshWindowSec: 60, ManifestSHA256: strings.Repeat("a", 64), ManifestBytes: 1, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReceipt(pub, issued.JSON, issued.SigHex, now); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyReceipt(pub, issued.JSON, issued.SigHex, now.Add(time.Hour)); !errors.Is(err, ErrReceiptExpired) {
		t.Fatalf("expired preflight verdict: %v", err)
	}
	release, err := signer.SignRelease(issued.JSON)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReleaseSignature(pub, issued.JSON, release); err != nil {
		t.Fatal(err)
	}
	if err := VerifyReleaseSignature(pub, issued.JSON, issued.SigHex); !errors.Is(err, ErrWrongSignature) {
		t.Fatalf("preflight used for release: %v", err)
	}
	if _, err := VerifyReceipt(pub, issued.JSON, release, now); !errors.Is(err, ErrWrongSignature) {
		t.Fatalf("release used for preflight: %v", err)
	}
	if _, err := signer.Sign([]byte(`{"verdict":"released"}`)); err == nil {
		t.Fatal("preflight signer signed a release document")
	}
	if _, err := signer.Sign(append(issued.JSON, '\n')); err == nil {
		t.Fatal("preflight signer signed a noncanonical receipt")
	}
	if err := VerifyReleaseSignature(pub, []byte("different evidence"), release); !errors.Is(err, ErrWrongSignature) {
		t.Fatalf("tampered release evidence: %v", err)
	}
	otherPub, _, err := GenerateSyntheticKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		pub ed25519.PublicKey
		sig []byte
	}{
		{otherPub, release}, {nil, release}, {pub, []byte("ab")}, {pub, bytes.Repeat([]byte("z"), 128)},
	} {
		if err := VerifyReleaseSignature(tc.pub, issued.JSON, tc.sig); !errors.Is(err, ErrWrongSignature) {
			t.Fatalf("invalid release signature accepted: %v", err)
		}
	}
	unchanged, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(unchanged, raw) {
		t.Fatal("key file changed during signing")
	}
}

func TestComposeFileSignerRejectsUntrustedFiles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(string) error
	}{
		{"missing", os.Remove},
		{"broad_key_permissions", func(p string) error { return os.Chmod(p, 0o640) }},
		{"writable_key_directory", func(p string) error { return os.Chmod(filepath.Dir(p), 0o770) }},
		{"key_symlink", func(p string) error {
			if err := os.Rename(p, p+".key"); err != nil {
				return err
			}
			return os.Symlink(p+".key", p)
		}},
		{"directory_symlink", func(p string) error {
			d := filepath.Dir(p)
			if err := os.Rename(d, d+".real"); err != nil {
				return err
			}
			return os.Symlink(d+".real", d)
		}},
		{"hard_link", func(p string) error { return os.Link(p, p+".link") }},
		{"fifo", func(p string) error {
			if err := os.Remove(p); err != nil {
				return err
			}
			return unix.Mkfifo(p, 0o600)
		}},
		{"oversize", func(p string) error { return os.WriteFile(p, bytes.Repeat([]byte("a"), 4097), 0o600) }},
		{"invalid_hex", func(p string) error { return os.WriteFile(p, bytes.Repeat([]byte("z"), 128), 0o600) }},
		{"mismatched_public_half", func(p string) error { return os.WriteFile(p, bytes.Repeat([]byte("0"), 128), 0o600) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path, _, _ := testFileSigner(t)
			if err := tc.mutate(path); err != nil {
				t.Fatal(err)
			}
			if _, err := openFileSignerAt(int(root.Fd()), "private/key", uint32(os.Geteuid())); err == nil {
				t.Fatal("unsafe key accepted")
			}
			if tc.name == "missing" {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("missing key was not left absent: %v", err)
				}
			}
		})
	}
	t.Run("wrong_owner", func(t *testing.T) {
		root, path, _, _ := testFileSigner(t)
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		wrongUID := uint32(os.Geteuid()) + 1
		for _, tc := range []struct {
			parent *os.File
			name   string
		}{{root, "private/key"}, {dir, "key"}} {
			if _, err := openFileSignerAt(int(tc.parent.Fd()), tc.name, wrongUID); err == nil {
				t.Fatal("unexpected key owner accepted")
			}
		}
	})
	t.Run("public_entry", func(t *testing.T) {
		for _, path := range []string{"key", "/", "/etc/../etc/key", "/key/"} {
			if _, err := OpenFileSigner(path); err == nil {
				t.Fatalf("unsafe path accepted: %s", path)
			}
		}
		_, path, _, _ := testFileSigner(t)
		if err := os.Chmod(filepath.Dir(path), 0o770); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenFileSigner(path); err == nil {
			t.Fatal("untrusted temporary directory accepted through public entry")
		}
	})
}
