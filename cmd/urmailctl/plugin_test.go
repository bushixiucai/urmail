package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type memPluginCLIStore struct {
	plugins         map[string]*pluginCLISummary
	pluginPublisher map[string]string
	versions        map[string][]string
	publishers      map[string]string
	revoked         map[string]bool
	allowUnsigned   []string
}

func newMemPluginCLIStore() *memPluginCLIStore {
	return &memPluginCLIStore{
		plugins:         make(map[string]*pluginCLISummary),
		pluginPublisher: make(map[string]string),
		versions:        make(map[string][]string),
		publishers:      make(map[string]string),
		revoked:         make(map[string]bool),
	}
}

func (m *memPluginCLIStore) InstallPackage(_ context.Context, pkg *urplugPackage, allowUnsigned bool) error {
	id := pkg.Manifest.ID
	if allowUnsigned {
		m.allowUnsigned = append(m.allowUnsigned, id)
	}
	m.versions[id] = append(m.versions[id], pkg.Manifest.Version)
	m.pluginPublisher[id] = pkg.Manifest.Publisher
	status := "stopped"
	if pkg.CompatReport != nil {
		status = plugin.StatusDisabledIncompatible
	}
	if existing, ok := m.plugins[id]; ok {
		existing.ActiveVersion = pkg.Manifest.Version
		if pkg.CompatReport != nil {
			existing.Enabled = false
			existing.Status = status
		}
	} else {
		m.plugins[id] = &pluginCLISummary{
			PluginID:      id,
			ActiveVersion: pkg.Manifest.Version,
			Enabled:       false,
			Status:        status,
		}
	}
	return nil
}

func (m *memPluginCLIStore) ListPlugins(_ context.Context) ([]pluginCLISummary, error) {
	keys := make([]string, 0, len(m.plugins))
	for k := range m.plugins {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]pluginCLISummary, 0, len(keys))
	for _, k := range keys {
		out = append(out, *m.plugins[k])
	}
	return out, nil
}

func (m *memPluginCLIStore) SetPluginEnabled(_ context.Context, pluginID string, enabled bool) error {
	p, ok := m.plugins[pluginID]
	if !ok {
		return fmt.Errorf("plugin %q not found", pluginID)
	}
	p.Enabled = enabled
	if enabled {
		p.Status = "running"
	} else {
		p.Status = "stopped"
	}
	return nil
}

func (m *memPluginCLIStore) RollbackPlugin(_ context.Context, pluginID, version string) error {
	p, ok := m.plugins[pluginID]
	if !ok {
		return fmt.Errorf("plugin %q not found", pluginID)
	}
	vers := m.versions[pluginID]
	if version == "" {
		for i := len(vers) - 1; i >= 0; i-- {
			if vers[i] != p.ActiveVersion {
				version = vers[i]
				break
			}
		}
	}
	if version == "" {
		return fmt.Errorf("no previous version for %q", pluginID)
	}
	p.ActiveVersion = version
	return nil
}

func (m *memPluginCLIStore) RemovePlugin(_ context.Context, pluginID string) error {
	if _, ok := m.plugins[pluginID]; !ok {
		return fmt.Errorf("plugin %q not found", pluginID)
	}
	delete(m.plugins, pluginID)
	delete(m.versions, pluginID)
	return nil
}

func (m *memPluginCLIStore) AddTrustedPublisher(_ context.Context, publisher, pubkeyB64 string) error {
	m.publishers[publisher] = pubkeyB64
	delete(m.revoked, publisher)
	return nil
}

func (m *memPluginCLIStore) ListTrustedPublishers(_ context.Context) ([]trustedPublisherEntry, error) {
	out := make([]trustedPublisherEntry, 0, 1+len(m.publishers))
	out = append(out, trustedPublisherEntry{
		Publisher: officialPluginPublisher,
		PublicKey: officialPluginPubKeyB64,
		BuiltIn:   true,
	})
	for pub, key := range m.publishers {
		out = append(out, trustedPublisherEntry{Publisher: pub, PublicKey: key})
	}
	return out, nil
}

func (m *memPluginCLIStore) RemoveTrustedPublisher(_ context.Context, publisher string) error {
	if _, ok := m.publishers[publisher]; !ok {
		return fmt.Errorf("publisher %q not found", publisher)
	}
	delete(m.publishers, publisher)
	return nil
}

func (m *memPluginCLIStore) RevokeTrustedPublisher(_ context.Context, publisher string) ([]string, error) {
	if publisher == officialPluginPublisher {
		return nil, plugin.ErrBuiltinPublisherImmutable
	}
	if _, ok := m.publishers[publisher]; !ok {
		return nil, plugin.ErrUntrustedPublisher
	}
	m.revoked[publisher] = true
	var disabled []string
	for id, p := range m.plugins {
		if m.pluginPublisher[id] == publisher && p.Enabled {
			p.Enabled = false
			p.Status = plugin.StatusDisabledIncompatible
			disabled = append(disabled, id)
		}
	}
	return disabled, nil
}

func (m *memPluginCLIStore) LookupPublisherKey(_ context.Context, publisher string) (string, bool, error) {
	if publisher == officialPluginPublisher {
		return officialPluginPubKeyB64, true, nil
	}
	if m.revoked[publisher] {
		return "", false, nil
	}
	k, ok := m.publishers[publisher]
	return k, ok, nil
}

func writeTestPluginDir(t *testing.T, dir, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "static"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "i18n"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{
  "schema_version": 5,
  "kind": "plugin",
  "id": "sample-bot",
  "name": "Sample Bot",
  "version": %q,
  "publisher": "acme-plugins",
  "compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "host_api": "^1.0.0", "urmail_version": ">=2.0.0 <3.0.0"},
  "scopes": [],
  "config_schema": {}
}`, version)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "static", "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "i18n", "en.json"), []byte(`{"ok":"OK"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPluginCLI_PackTrustInstallLifecycle(t *testing.T) {
	ctx := context.Background()
	store := newMemPluginCLIStore()
	tmp := t.TempDir()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)

	// Pack v1.0.0 unsigned and v1.1.0 signed.
	srcV1 := filepath.Join(tmp, "src-v1")
	writeTestPluginDir(t, srcV1, "1.0.0")
	pkgV1 := filepath.Join(tmp, "sample-bot-1.0.0.urplug")

	var out bytes.Buffer
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", srcV1, "--out", pkgV1}, &out, store); err != nil {
		t.Fatalf("pack unsigned v1 failed: %v", err)
	}
	if !strings.Contains(out.String(), "unsigned") {
		t.Fatalf("expected unsigned label in pack output, got %q", out.String())
	}

	// Installing unsigned without --allow-unsigned must fail.
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"install", pkgV1}, &out, store); err == nil {
		t.Fatal("expected error installing unsigned package without --allow-unsigned")
	}

	// Installing unsigned with --allow-unsigned must fail when URMAIL_EXTENSION_DEV_MODE is unset (D-E13).
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"install", "--allow-unsigned", pkgV1}, &out, store); err == nil {
		t.Fatal("expected error installing unsigned package with --allow-unsigned when URMAIL_EXTENSION_DEV_MODE is unset")
	}

	// Installing unsigned with --allow-unsigned succeeds when URMAIL_EXTENSION_DEV_MODE=1.
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	if err := runPluginWithStore(ctx, []string{"install", "--allow-unsigned", pkgV1}, &out, store); err != nil {
		t.Fatalf("install --allow-unsigned failed: %v", err)
	}

	// Pack v1.1.0 signed.
	srcV2 := filepath.Join(tmp, "src-v2")
	writeTestPluginDir(t, srcV2, "1.1.0")
	pkgV2 := filepath.Join(tmp, "sample-bot-1.1.0.urplug")
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", srcV2, "--out", pkgV2, "--key", privB64}, &out, store); err != nil {
		t.Fatalf("pack signed v2 failed: %v", err)
	}
	if !strings.Contains(out.String(), ", signed)") {
		t.Fatalf("expected signed label in pack output, got %q", out.String())
	}

	// Installing signed before trusting publisher must fail.
	if err := runPluginWithStore(ctx, []string{"install", pkgV2}, &out, store); err == nil {
		t.Fatal("expected error installing signed package from untrusted publisher")
	}

	// Trust add -> list -> install signed v2 succeeds.
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"trust", "add", "acme-plugins", pubB64}, &out, store); err != nil {
		t.Fatalf("trust add failed: %v", err)
	}
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"trust", "list"}, &out, store); err != nil {
		t.Fatalf("trust list failed: %v", err)
	}
	if !strings.Contains(out.String(), "acme-plugins") || !strings.Contains(out.String(), officialPluginPublisher) {
		t.Fatalf("unexpected trust list output:\n%s", out.String())
	}
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"install", pkgV2}, &out, store); err != nil {
		t.Fatalf("install signed v2 failed: %v", err)
	}

	// Enable, disable, list, rollback, remove.
	if err := runPluginWithStore(ctx, []string{"enable", "sample-bot"}, &out, store); err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if !store.plugins["sample-bot"].Enabled {
		t.Fatal("expected sample-bot to be enabled")
	}
	if err := runPluginWithStore(ctx, []string{"disable", "sample-bot"}, &out, store); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if store.plugins["sample-bot"].Enabled {
		t.Fatal("expected sample-bot to be disabled")
	}

	out.Reset()
	if err := runPluginWithStore(ctx, []string{"list"}, &out, store); err != nil {
		t.Fatalf("list failed: %v", err)
	}
	if !strings.Contains(out.String(), "sample-bot") || !strings.Contains(out.String(), "1.1.0") {
		t.Fatalf("unexpected list output:\n%s", out.String())
	}

	if err := runPluginWithStore(ctx, []string{"rollback", "sample-bot"}, &out, store); err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	if store.plugins["sample-bot"].ActiveVersion != "1.0.0" {
		t.Fatalf("expected rollback to 1.0.0, got %q", store.plugins["sample-bot"].ActiveVersion)
	}

	if err := runPluginWithStore(ctx, []string{"remove", "sample-bot"}, &out, store); err != nil {
		t.Fatalf("remove failed: %v", err)
	}
	if _, ok := store.plugins["sample-bot"]; ok {
		t.Fatal("expected sample-bot to be removed")
	}

	// Trust remove.
	if err := runPluginWithStore(ctx, []string{"trust", "remove", officialPluginPublisher}, &out, store); err == nil {
		t.Fatal("must not allow removing built-in official publisher")
	}
	if err := runPluginWithStore(ctx, []string{"trust", "remove", "acme-plugins"}, &out, store); err != nil {
		t.Fatalf("trust remove failed: %v", err)
	}
}

func TestPluginCLI_RejectsInvalidManifestAndArgs(t *testing.T) {
	ctx := context.Background()
	store := newMemPluginCLIStore()
	tmp := t.TempDir()

	// Old manifest schemas and removed v2/v3 fields must be rejected by pack.
	oldManifests := map[string]string{
		"schema 3": `{"schema_version":3,"id":"bad-bot","version":"1.0.0","publisher":"acme","config_schema":{}}`,
		"schema 0": `{"id":"bad-bot","version":"1.0.0","publisher":"acme","config_schema":{}}`,
		"ui_slots": `{"schema_version":4,"kind":"plugin","id":"bad-bot","version":"1.0.0","publisher":"acme","compatibility":{"core_sdk":"^2.0.0"},"scopes":[],"events":[],"config_schema":{},"ui_slots":[]}`,
		"runtime":  `{"schema_version":4,"kind":"plugin","id":"bad-bot","version":"1.0.0","publisher":"acme","compatibility":{"core_sdk":"^2.0.0"},"scopes":[],"events":[],"config_schema":{},"runtime":{}}`,
	}
	var out bytes.Buffer
	for name, manifest := range oldManifests {
		badDir := filepath.Join(tmp, "bad-"+strings.ReplaceAll(name, " ", "-"))
		if err := os.MkdirAll(badDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(badDir, "manifest.json"), []byte(manifest), 0o644)
		_ = os.WriteFile(filepath.Join(badDir, "plugin.wasm"), []byte("\x00asm"), 0o644)
		if err := runPluginWithStore(ctx, []string{"pack", "--dir", badDir}, &out, store); err == nil {
			t.Fatalf("expected pack to reject old manifest (%s)", name)
		}
	}

	for _, args := range [][]string{
		{},
		{"unknown"},
		{"enable", "../evil"},
		{"trust", "add", "acme", "not-base64"},
	} {
		if err := runPluginWithStore(ctx, args, &out, store); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
}

func TestPluginCLI_InstallCompatibilityCheck(t *testing.T) {
	ctx := context.Background()
	store := newMemPluginCLIStore()
	tmp := t.TempDir()

	srcDir := filepath.Join(tmp, "incompat-src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "schema_version": 4,
  "kind": "plugin",
  "id": "future-plugin",
  "name": "Future Plugin",
  "version": "1.0.0",
  "publisher": "acme-plugins",
  "scopes": [],
  "config_schema": {},
  "compatibility": {
    "host_abi": ">=99.0.0",
    "host_api": ">=1.0.0 <2.0.0",
    "core_sdk": "^2.0.0",
    "urmail_version": ">=1.0.0"
  }
}`
	if err := os.WriteFile(filepath.Join(srcDir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgPath := filepath.Join(tmp, "future-plugin-1.0.0.urplug")
	var out bytes.Buffer
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", srcDir, "--out", pkgPath}, &out, store); err != nil {
		t.Fatalf("pack failed: %v", err)
	}

	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	out.Reset()
	err := runPluginWithStore(ctx, []string{"install", "--allow-unsigned", pkgPath}, &out, store)
	var compatErr *plugin.CompatibilityError
	if !errors.As(err, &compatErr) {
		t.Fatalf("expected CompatibilityError without --force-install-disabled, got %v", err)
	}

	out.Reset()
	if err := runPluginWithStore(ctx, []string{"install", "--allow-unsigned", "--force-install-disabled", pkgPath}, &out, store); err != nil {
		t.Fatalf("install --force-install-disabled failed: %v", err)
	}
	if !strings.Contains(out.String(), "disabled_incompatible") {
		t.Fatalf("expected disabled_incompatible in output, got %q", out.String())
	}
	if got := store.plugins["future-plugin"].Status; got != plugin.StatusDisabledIncompatible {
		t.Fatalf("expected status %q, got %q", plugin.StatusDisabledIncompatible, got)
	}
}

func TestPluginSeedCmd(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	seedDir := filepath.Join(tmp, "plugins")
	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(tmp, "src")
	writeTestPluginDir(t, srcDir, "1.0.0")
	pkgPath := filepath.Join(seedDir, "sample-bot-1.0.0.urplug")

	var out bytes.Buffer
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", srcDir, "--out", pkgPath}, &out, newMemPluginCLIStore()); err != nil {
		t.Fatalf("pack failed: %v", err)
	}

	store := newMemPluginCLIStore()

	// Unsigned seed must fail when URMAIL_EXTENSION_DEV_MODE is unset.
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"seed", "--dir", seedDir}, &out, store); err == nil {
		t.Fatal("expected seed of unsigned plugin to fail when URMAIL_EXTENSION_DEV_MODE is unset")
	}

	// With URMAIL_EXTENSION_DEV_MODE=1, seed installs when DB is empty.
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"seed", "--dir", seedDir}, &out, store); err != nil {
		t.Fatalf("seed failed: %v", err)
	}
	if !strings.Contains(out.String(), "seeded plugin sample-bot@1.0.0") {
		t.Fatalf("unexpected seed output: %q", out.String())
	}

	// Subsequent seed without --force skips when DB is non-empty.
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"seed", "--dir", seedDir}, &out, store); err != nil {
		t.Fatalf("second seed failed: %v", err)
	}
	if !strings.Contains(out.String(), "already seeded") {
		t.Fatalf("expected already seeded message, got %q", out.String())
	}

	// Seed with --force re-seeds even when DB is non-empty.
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"seed", "--dir", seedDir, "--force"}, &out, store); err != nil {
		t.Fatalf("seed --force failed: %v", err)
	}
	if !strings.Contains(out.String(), "seeded plugin sample-bot@1.0.0") {
		t.Fatalf("unexpected seed --force output: %q", out.String())
	}
}

func TestPluginCLI_PackV4ManifestAndDist(t *testing.T) {
	ctx := context.Background()
	store := newMemPluginCLIStore()
	tmp := t.TempDir()

	srcDir := filepath.Join(tmp, "v4-src")
	if err := os.MkdirAll(filepath.Join(srcDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcDir, "manifest.json"), []byte(`{
  "schema_version": 4,
  "kind": "plugin",
  "id": "v4-bot",
  "name": "V4 Bot",
  "version": "4.0.0",
  "publisher": "acme",
  "config_schema": {},
  "compatibility": {
    "host_abi": ">=1.0.0 <2.0.0",
    "host_api": ">=1.0.0 <2.0.0",
    "core_sdk": "^2.0.0",
    "urmail_version": ">=1.0.0 <2.0.0",
    "ui_contract": 1
  },
  "frontend": {"entry": "dist/index.mjs", "render_mode": "esm"},
  "host_capabilities": ["core:api@1"],
  "scopes": [],
  "events": [],
  "hooks": [
    {"stage": "smtp_pre_queue@1", "priority": 50, "timeout_ms": 500, "fail_policy": "fail-open"}
  ],
  "backend_hooks": [
    {"hook": "mail.message.render_meta", "type": "filter", "priority": 10, "timeout_ms": 200, "fail_policy": "fail-open"}
  ]
}`), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "plugin.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "dist", "index.mjs"), []byte("export default {};"), 0o644)

	outUrplug := filepath.Join(tmp, "v4-bot-4.0.0.urplug")
	var out bytes.Buffer
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", srcDir, "--out", outUrplug}, &out, store); err != nil {
		t.Fatalf("pack v4 manifest failed: %v", err)
	}

	raw, err := os.ReadFile(outUrplug)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := plugin.UnpackArchive(raw)
	if err != nil {
		t.Fatalf("unpack v4 .urplug failed: %v", err)
	}
	if len(pkg.Manifest.Hooks) != 1 || pkg.Manifest.Hooks[0].Stage != "smtp_pre_queue@1" {
		t.Fatalf("expected 1 hook, got %+v", pkg.Manifest.Hooks)
	}
	if len(pkg.Manifest.BackendHooks) != 1 || pkg.Manifest.BackendHooks[0].Hook != "mail.message.render_meta" {
		t.Fatalf("expected 1 backend hook, got %+v", pkg.Manifest.BackendHooks)
	}
	if string(pkg.DistFiles["index.mjs"]) != "export default {};" {
		t.Fatalf("expected dist/index.mjs in unpacked archive, got %q", string(pkg.DistFiles["index.mjs"]))
	}
}

func TestPluginCLI_TrustRevokeAndSeedCompat(t *testing.T) {
	ctx := context.Background()
	store := newMemPluginCLIStore()
	tmp := t.TempDir()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)

	var out bytes.Buffer
	if err := runPluginWithStore(ctx, []string{"trust", "add", "acme-plugins", pubB64}, &out, store); err != nil {
		t.Fatalf("trust add failed: %v", err)
	}

	srcDir := filepath.Join(tmp, "src")
	writeTestPluginDir(t, srcDir, "1.0.0")
	pkgPath := filepath.Join(tmp, "sample-bot-1.0.0.urplug")
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", srcDir, "--out", pkgPath, "--key", privB64}, &out, store); err != nil {
		t.Fatalf("pack signed failed: %v", err)
	}
	if err := runPluginWithStore(ctx, []string{"install", pkgPath}, &out, store); err != nil {
		t.Fatalf("install signed failed: %v", err)
	}
	if err := runPluginWithStore(ctx, []string{"enable", "sample-bot"}, &out, store); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	// Builtin official publisher cannot be revoked.
	if err := runPluginWithStore(ctx, []string{"trust", "revoke", officialPluginPublisher}, &out, store); err == nil {
		t.Fatal("expected error revoking built-in official publisher")
	}

	// Revoking acme-plugins disables sample-bot and rejects subsequent signed installs.
	out.Reset()
	if err := runPluginWithStore(ctx, []string{"trust", "revoke", "acme-plugins"}, &out, store); err != nil {
		t.Fatalf("trust revoke failed: %v", err)
	}
	if !strings.Contains(out.String(), "disabled 1 plugins") {
		t.Fatalf("unexpected revoke output: %q", out.String())
	}
	if store.plugins["sample-bot"].Enabled {
		t.Fatal("expected sample-bot to be disabled after publisher revocation")
	}
	if err := runPluginWithStore(ctx, []string{"install", pkgPath}, &out, store); err == nil || !strings.Contains(err.Error(), "untrusted publisher") {
		t.Fatalf("expected untrusted publisher error after revocation, got %v", err)
	}

	// Seed must reject incompatible plugin with CompatibilityError.
	seedDir := filepath.Join(tmp, "seed-incompat")
	incompatSrc := filepath.Join(tmp, "incompat-src")
	if err := os.MkdirAll(seedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(incompatSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(incompatSrc, "manifest.json"), []byte(`{
  "schema_version": 4,
  "kind": "plugin",
  "id": "future-seed",
  "name": "Future Seed",
  "version": "1.0.0",
  "publisher": "acme-plugins",
  "scopes": [],
  "config_schema": {},
  "compatibility": {
    "host_abi": ">=99.0.0",
    "host_api": ">=1.0.0 <2.0.0",
    "core_sdk": "^2.0.0",
    "urmail_version": ">=1.0.0"
  }
}`), 0o644)
	_ = os.WriteFile(filepath.Join(incompatSrc, "plugin.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o644)
	incompatPkg := filepath.Join(seedDir, "future-seed-1.0.0.urplug")
	if err := runPluginWithStore(ctx, []string{"pack", "--dir", incompatSrc, "--out", incompatPkg}, &out, store); err != nil {
		t.Fatalf("pack incompat failed: %v", err)
	}
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	err = runPluginWithStore(ctx, []string{"seed", "--dir", seedDir, "--force"}, &out, store)
	var compatErr *plugin.CompatibilityError
	if !errors.As(err, &compatErr) {
		t.Fatalf("expected CompatibilityError from seed, got %v", err)
	}
}

func TestPluginCLIInstallAfterESMRetirementPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 219)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := newPGPluginCLIStore(pool.Pool)
	for _, test := range []struct {
		id     string
		report *contracts.CompatibilityReport
	}{{"cli-v5", nil}, {"cli-quarantined", &contracts.CompatibilityReport{CheckedCoreVer: "2.0.0"}}} {
		manifest := plugin.Manifest{ID: test.id, Version: "1.0.0", SchemaVersion: 5, Publisher: "fixture"}
		raw, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		pkg := &urplugPackage{Manifest: manifest, ManifestRaw: raw, ArchiveBytes: []byte(test.id), Digest: "digest-" + test.id, CompatReport: test.report}
		if err := store.InstallPackage(ctx, pkg, false); err != nil {
			t.Fatalf("CLI %s install: %v", test.id, err)
		}
		rec, err := store.pgStore.GetPlugin(ctx, test.id)
		if err != nil || rec.Enabled || (test.report != nil) != (rec.Status == plugin.StatusDisabledIncompatible) {
			t.Fatalf("CLI %s state: %s %v", test.id, rec.Status, err)
		}
	}
}

// 纯声明式应用的 ID（local.<slug>）必须能通过 CLI 的 ID 校验；但 CLI 只允许「止血」操作
// （disable / remove / list），启用与回滚必须走声明式安装轨（摘要核对 + 超管批准 + Step-Up）。
func TestPluginCLI_LocalDeclarativeAppIDs(t *testing.T) {
	for _, id := range []string{"local.crm", "local.a", "local.my-tool-2", "telegram-bot", "ab"} {
		if !pluginIDPattern.MatchString(id) {
			t.Errorf("%q must be an accepted plugin id", id)
		}
	}
	for _, id := range []string{
		"", "local.", "local.Crm", "local.-x", "local.a.b", "local..x", "local.crm/../x", "local.crm ", "localx.crm",
		"../evil", "a", "Local.crm", "local._x", "local." + strings.Repeat("a", 42),
	} {
		if pluginIDPattern.MatchString(id) {
			t.Errorf("%q must be rejected", id)
		}
	}

	ctx := context.Background()
	store := newMemPluginCLIStore()
	store.plugins["local.crm"] = &pluginCLISummary{PluginID: "local.crm", ActiveVersion: "1.0.0", Enabled: true, Status: "running"}
	store.versions["local.crm"] = []string{"1.0.0", "1.1.0"}
	var out bytes.Buffer

	// 启用与回滚被拒绝，且不触达存储。
	for _, args := range [][]string{{"enable", "local.crm"}, {"rollback", "local.crm"}, {"rollback", "--version", "1.0.0", "local.crm"}} {
		err := runPluginWithStore(ctx, args, &out, store)
		if err == nil || !strings.Contains(err.Error(), "declarative") {
			t.Fatalf("%v must be refused for a declarative app, got %v", args, err)
		}
	}
	if store.plugins["local.crm"].ActiveVersion != "1.0.0" {
		t.Fatal("a refused rollback must not touch the store")
	}

	// 止血操作可用。
	if err := runPluginWithStore(ctx, []string{"disable", "local.crm"}, &out, store); err != nil {
		t.Fatalf("disable local.crm: %v", err)
	}
	if store.plugins["local.crm"].Enabled {
		t.Fatal("disable must stop the app")
	}
	if err := runPluginWithStore(ctx, []string{"remove", "local.crm"}, &out, store); err != nil {
		t.Fatalf("remove local.crm: %v", err)
	}
	if _, ok := store.plugins["local.crm"]; ok {
		t.Fatal("remove must delete the app record")
	}
	// 伪装的 ID 在入口即被拒绝。
	for _, id := range []string{"local.crm/../x", "local..x"} {
		if err := runPluginWithStore(ctx, []string{"disable", id}, &out, store); err == nil {
			t.Fatalf("disable %q must be rejected", id)
		}
	}
}
