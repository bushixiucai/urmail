package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func openExtAssetPG(t *testing.T) *pgExtAssetStore {
	t.Helper()
	dsn := testdb.New(t)
	entries, err := fs.ReadDir(db.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	var latest uint
	for _, e := range entries {
		var n uint
		name := e.Name()
		if len(name) > 5 && name[4] == '_' {
			if _, scanErr := fmt.Sscanf(name, "%d", &n); scanErr == nil && n > latest {
				latest = n
			}
		}
	}
	if latest == 0 {
		t.Fatal("no migrations found")
	}
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, latest)
	platform, err := db.OpenPlatform(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platform.Close)
	return &pgExtAssetStore{pool: platform}
}

// Metadata queries must never select package_bytes; a digest mismatch must leave
// the package unread; the digest SQL falls back to hashing bytes only when the
// stored digest is malformed.
func TestPGExtAssetStore_DigestAndPackageSeparation(t *testing.T) {
	ctx := context.Background()
	store := openExtAssetPG(t)
	pool := store.pool

	payload := []byte(strings.Repeat("PAYLOAD-BYTES-", 4096))
	sum := sha256.Sum256(payload)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	mustExec(`INSERT INTO integration.plugins
	            (id, version, active_version, image_digest, manifest, publisher, enabled, status, esm_authorized, esm_authorized_publisher, esm_render_mode)
	          VALUES ('demo-plugin', '1.0.0', '1.0.0', $1, '{}'::jsonb, $2, true, 'running', true, $2, 'esm')`,
		digest, theme.OfficialPublisher)
	mustExec(`INSERT INTO integration.plugin_packages
	            (plugin_id, version, digest, package_bytes, signature, publisher, manifest)
	          VALUES ('demo-plugin', '1.0.0', $1, $2, 'sig', $3, '{}'::jsonb)`,
		digest, payload, theme.OfficialPublisher)

	info, err := store.GetExtPluginAsset(ctx, "demo-plugin", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if info.Digest != digest {
		t.Fatalf("digest = %q, want %q", info.Digest, digest)
	}
	if !info.Enabled || info.Publisher != theme.OfficialPublisher || !info.SignatureVerified {
		t.Fatalf("unexpected info: %+v", info)
	}

	if _, err := store.GetExtPluginPackage(ctx, "demo-plugin", "1.0.0", "sha256:"+strings.Repeat("0", 64)); !errors.Is(err, plugin.ErrPluginNotFound) {
		t.Fatalf("mismatched digest must miss, got %v", err)
	}
	pkg, err := store.GetExtPluginPackage(ctx, "demo-plugin", "1.0.0", digest)
	if err != nil {
		t.Fatal(err)
	}
	if string(pkg) != string(payload) {
		t.Fatal("package bytes must match")
	}

	// Malformed stored digest: SQL falls back to hashing package_bytes.
	mustExec(`UPDATE integration.plugin_packages SET digest = 'not-a-digest' WHERE plugin_id = 'demo-plugin'`)
	info, err = store.GetExtPluginAsset(ctx, "demo-plugin", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if info.Digest != digest {
		t.Fatalf("fallback digest = %q, want %q", info.Digest, digest)
	}
	pkg, err = store.GetExtPluginPackage(ctx, "demo-plugin", "1.0.0", digest)
	if err != nil || string(pkg) != string(payload) {
		t.Fatalf("package by fallback digest: err=%v len=%d", err, len(pkg))
	}
}
