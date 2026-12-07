package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginCatalogSignAndVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)

	tmp := t.TempDir()
	indexPath := filepath.Join(tmp, "index.json")
	sigPath := filepath.Join(tmp, "index.json.sig")
	if err := os.WriteFile(indexPath, []byte(`{"schema_version":1,"publisher":"urmail-official","plugins":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runPluginCatalogCmd([]string{"sign", "--index", indexPath, "--key", privB64, "--out", sigPath}, &out); err != nil {
		t.Fatalf("catalog sign failed: %v", err)
	}
	if !strings.Contains(out.String(), sigPath) {
		t.Fatalf("expected sig path in output, got %q", out.String())
	}

	out.Reset()
	if err := runPluginCatalogCmd([]string{"verify", "--index", indexPath, "--sig", sigPath, "--pubkey", pubB64}, &out); err != nil {
		t.Fatalf("catalog verify failed: %v", err)
	}
	if !strings.Contains(out.String(), "signature valid") {
		t.Fatalf("expected signature valid output, got %q", out.String())
	}

	// Tampered index must fail verification.
	if err := os.WriteFile(indexPath, []byte(`{"schema_version":1,"publisher":"evil","plugins":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runPluginCatalogCmd([]string{"verify", "--index", indexPath, "--sig", sigPath, "--pubkey", pubB64}, &out); err == nil {
		t.Fatal("expected verification failure for tampered index")
	}
}
