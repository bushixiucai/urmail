package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

type memThemeCLIStore struct {
	mu                sync.RWMutex
	themes            map[string]theme.ThemeRecord
	packages          map[string][]theme.ThemePackageRecord
	assignments       map[string]theme.ThemeAssignmentRecord
	trustedPublishers map[string]theme.TrustedPublisherRecord
	auditEvents       []string
	nextPkgID         int64
}

func newMemThemeCLIStore() *memThemeCLIStore {
	return &memThemeCLIStore{
		themes:            make(map[string]theme.ThemeRecord),
		packages:          make(map[string][]theme.ThemePackageRecord),
		assignments:       make(map[string]theme.ThemeAssignmentRecord),
		trustedPublishers: make(map[string]theme.TrustedPublisherRecord),
		nextPkgID:         1,
	}
}

func (m *memThemeCLIStore) RecordThemeAudit(_ context.Context, action, themeID, digest, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auditEvents = append(m.auditEvents, fmt.Sprintf("%s:%s:%s:%s", action, themeID, digest, detail))
}

func (m *memThemeCLIStore) EnsureBuiltinTheme(_ context.Context, rec theme.ThemeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec.IsBuiltin = true
	rec.Status = theme.StatusRunning
	if rec.InstalledAt.IsZero() {
		rec.InstalledAt = now
	}
	rec.UpdatedAt = now
	m.themes[rec.ID] = rec
	return nil
}

func (m *memThemeCLIStore) SaveThemePackage(_ context.Context, pkg theme.ThemePackageRecord, checkedCoreVersion string) (theme.ThemePackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if pkg.InstalledAt.IsZero() {
		pkg.InstalledAt = now
	}
	pkg.ID = m.nextPkgID
	m.nextPkgID++
	m.packages[pkg.ThemeID] = append([]theme.ThemePackageRecord{pkg}, m.packages[pkg.ThemeID]...)
	m.themes[pkg.ThemeID] = theme.ThemeRecord{
		ID:                 pkg.ThemeID,
		ActiveVersion:      pkg.Version,
		Publisher:          pkg.Publisher,
		Manifest:           pkg.Manifest,
		Status:             theme.StatusStopped,
		CheckedCoreVersion: checkedCoreVersion,
		InstalledAt:        now,
		UpdatedAt:          now,
	}
	return pkg, nil
}

func (m *memThemeCLIStore) GetThemePackage(_ context.Context, themeID, version string) (theme.ThemePackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pkg := range m.packages[themeID] {
		if pkg.Version == version {
			return pkg, nil
		}
	}
	return theme.ThemePackageRecord{}, theme.ErrPackageNotFound
}

func (m *memThemeCLIStore) ListThemePackages(_ context.Context, themeID string) ([]theme.ThemePackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]theme.ThemePackageRecord(nil), m.packages[themeID]...), nil
}

func (m *memThemeCLIStore) GetTheme(_ context.Context, themeID string) (theme.ThemeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *memThemeCLIStore) ListThemes(_ context.Context) ([]theme.ThemeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]theme.ThemeRecord, 0, len(m.themes))
	for _, rec := range m.themes {
		out = append(out, rec)
	}
	return out, nil
}

func (m *memThemeCLIStore) DeleteTheme(_ context.Context, themeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if themeID == theme.BuiltinDefaultID {
		return theme.ErrBuiltinThemeImmutable
	}
	if _, ok := m.themes[themeID]; !ok {
		return theme.ErrThemeNotFound
	}
	delete(m.themes, themeID)
	delete(m.packages, themeID)
	for k, a := range m.assignments {
		if a.ThemeID == themeID {
			delete(m.assignments, k)
		}
	}
	return nil
}

func (m *memThemeCLIStore) SetThemeCompatState(_ context.Context, themeID, status string, incompatibleReason *contracts.CompatibilityReport, checkedCoreVersion string, wasActiveBeforeIncompat bool) (theme.ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.Status = status
	rec.IncompatibleReason = incompatibleReason
	rec.CheckedCoreVersion = checkedCoreVersion
	rec.WasActiveBeforeIncompat = wasActiveBeforeIncompat
	m.themes[themeID] = rec
	return rec, nil
}

func (m *memThemeCLIStore) SetThemeAutoUpdate(_ context.Context, themeID string, autoUpdate bool) (theme.ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ThemeRecord{}, theme.ErrThemeNotFound
	}
	rec.AutoUpdate = autoUpdate
	m.themes[themeID] = rec
	return rec, nil
}

func (m *memThemeCLIStore) AssignTheme(_ context.Context, scope string, domainID *int64, themeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := theme.ScopePlatform
	if scope == theme.ScopeDomain && domainID != nil {
		key = fmt.Sprintf("domain:%d", *domainID)
	}
	m.assignments[key] = theme.ThemeAssignmentRecord{Scope: scope, DomainID: domainID, ThemeID: themeID}
	if rec, ok := m.themes[themeID]; ok && rec.Status == theme.StatusStopped {
		rec.Status = theme.StatusRunning
		m.themes[themeID] = rec
	}
	return nil
}

func (m *memThemeCLIStore) GetThemeAssignment(_ context.Context, scope string, domainID *int64) (theme.ThemeAssignmentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	key := theme.ScopePlatform
	if scope == theme.ScopeDomain {
		if domainID == nil {
			return theme.ThemeAssignmentRecord{}, theme.ErrThemeNotFound
		}
		key = fmt.Sprintf("domain:%d", *domainID)
	}
	rec, ok := m.assignments[key]
	if !ok {
		return theme.ThemeAssignmentRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *memThemeCLIStore) ListThemeAssignments(_ context.Context) ([]theme.ThemeAssignmentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]theme.ThemeAssignmentRecord, 0, len(m.assignments))
	for _, a := range m.assignments {
		out = append(out, a)
	}
	return out, nil
}

func (m *memThemeCLIStore) GetTrustedPublisher(_ context.Context, publisher string) (theme.TrustedPublisherRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.trustedPublishers[publisher]
	if !ok || rec.RevokedAt != nil {
		return theme.TrustedPublisherRecord{}, theme.ErrUntrustedPublisher
	}
	return rec, nil
}

func writeTestThemeDir(t *testing.T, dir, id, version, webmailAPI string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{
  "schema_version": 2,
  "kind": "theme",
  "id": %q,
  "name": "Sample Theme",
  "version": %q,
  "publisher": "acme-themes",
  "compatibility": {
    "webmail_api": %q
  }
}`, id, version, webmailAPI)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tokens.json"), []byte(`{"light":{"--brand-accent":"#2563eb"},"dark":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "preview.png"), []byte("\x89PNG\r\n\x1a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dist", "theme.css"), []byte(`[data-urmail-skin="active"]{--accent:#2563eb}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestThemeCLI_PackInstallListAssignRemove(t *testing.T) {
	ctx := context.Background()
	store := newMemThemeCLIStore()
	tmp := t.TempDir()

	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	privB64 := base64.StdEncoding.EncodeToString(priv)
	store.trustedPublishers["acme-themes"] = theme.TrustedPublisherRecord{
		Publisher:    "acme-themes",
		PublicKeyB64: pubB64,
	}

	// 1. Pack unsigned skin theme & signed app theme.
	skinDir := filepath.Join(tmp, "skin-src")
	writeTestThemeDir(t, skinDir, "warm-skin", "1.0.0", "^1.0.0")
	skinPkg := filepath.Join(tmp, "warm-skin-1.0.0.urtheme")

	var out bytes.Buffer
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", skinDir, "--out", skinPkg}, &out, store); err != nil {
		t.Fatalf("pack unsigned skin: %v", err)
	}
	if !strings.Contains(out.String(), "unsigned") {
		t.Fatalf("expected unsigned pack output, got %q", out.String())
	}

	// Unsigned install fails without --allow-unsigned.
	if err := runThemeWithStore(ctx, []string{"install", skinPkg}, &out, store); !errors.Is(err, theme.ErrPackageUnsigned) {
		t.Fatalf("expected ErrPackageUnsigned without --allow-unsigned, got %v", err)
	}

	// --allow-unsigned fails when URMAIL_EXTENSION_DEV_MODE != 1.
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "")
	if err := runThemeWithStore(ctx, []string{"install", "--allow-unsigned", skinPkg}, &out, store); err == nil || !strings.Contains(err.Error(), "URMAIL_EXTENSION_DEV_MODE=1") {
		t.Fatalf("expected URMAIL_EXTENSION_DEV_MODE=1 error, got %v", err)
	}

	// --allow-unsigned succeeds when URMAIL_EXTENSION_DEV_MODE=1.
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	out.Reset()
	if err := runThemeWithStore(ctx, []string{"install", "--allow-unsigned", skinPkg}, &out, store); err != nil {
		t.Fatalf("install --allow-unsigned in dev mode: %v", err)
	}
	if !strings.Contains(out.String(), "installed theme warm-skin@1.0.0") {
		t.Fatalf("unexpected install output: %q", out.String())
	}

	// 2. Pack signed complete theme with key file and install without --allow-unsigned.
	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "")
	keyFile := filepath.Join(tmp, "acme.key")
	if err := os.WriteFile(keyFile, []byte(privB64), 0o600); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(tmp, "app-src")
	writeTestThemeDir(t, appDir, "nordic-app", "1.1.0", "^1.0.0")
	appPkg := filepath.Join(tmp, "nordic-app-1.1.0.urtheme")

	out.Reset()
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", appDir, "--out", appPkg, "--key", keyFile}, &out, store); err != nil {
		t.Fatalf("pack signed app: %v", err)
	}
	if !strings.Contains(out.String(), "signed") {
		t.Fatalf("expected signed output, got %q", out.String())
	}

	out.Reset()
	if err := runThemeWithStore(ctx, []string{"install", appPkg}, &out, store); err != nil {
		t.Fatalf("install signed app: %v", err)
	}
	if !strings.Contains(out.String(), "installed theme nordic-app@1.1.0") {
		t.Fatalf("unexpected signed install output: %q", out.String())
	}

	// 3. Signature signed by unknown key fails verification.
	_, wrongPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongKeyB64 := base64.StdEncoding.EncodeToString(wrongPriv)
	badSigPkg := filepath.Join(tmp, "bad-sig.urtheme")
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", appDir, "--out", badSigPkg, "--key", wrongKeyB64}, &out, store); err != nil {
		t.Fatalf("pack bad-sig: %v", err)
	}
	if err := runThemeWithStore(ctx, []string{"install", badSigPkg}, &out, store); !errors.Is(err, theme.ErrPackageSignatureInvalid) {
		t.Fatalf("expected ErrPackageSignatureInvalid, got %v", err)
	}

	// 4. Incompatible theme rejected by Check 1 compatibility evaluation.
	incompatDir := filepath.Join(tmp, "incompat-src")
	writeTestThemeDir(t, incompatDir, "future-app", "2.0.0", "^99.0.0")
	incompatPkg := filepath.Join(tmp, "future-app-2.0.0.urtheme")
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", incompatDir, "--out", incompatPkg, "--key", privB64}, &out, store); err != nil {
		t.Fatalf("pack incompat: %v", err)
	}
	var compatErr *theme.ThemeCompatibilityError
	if err := runThemeWithStore(ctx, []string{"install", incompatPkg}, &out, store); !errors.As(err, &compatErr) {
		t.Fatalf("expected ThemeCompatibilityError, got %v", err)
	}

	// 5. Assign to platform and domain, then list.
	out.Reset()
	if err := runThemeWithStore(ctx, []string{"assign", "--scope", "platform", "warm-skin"}, &out, store); err != nil {
		t.Fatalf("assign platform: %v", err)
	}
	if !strings.Contains(out.String(), "assigned theme warm-skin to platform") {
		t.Fatalf("unexpected assign platform output: %q", out.String())
	}

	out.Reset()
	if err := runThemeWithStore(ctx, []string{"assign", "--scope", "domain", "--domain-id", "42", "nordic-app"}, &out, store); err != nil {
		t.Fatalf("assign domain: %v", err)
	}
	if !strings.Contains(out.String(), "assigned theme nordic-app to domain 42") {
		t.Fatalf("unexpected assign domain output: %q", out.String())
	}

	// Invalid domain scope rejected.
	if err := runThemeWithStore(ctx, []string{"assign", "--scope", "domain", "nordic-app"}, &out, store); !errors.Is(err, theme.ErrInvalidScope) {
		t.Fatalf("expected ErrInvalidScope without --domain-id, got %v", err)
	}

	out.Reset()
	if err := runThemeWithStore(ctx, []string{"list"}, &out, store); err != nil {
		t.Fatalf("list: %v", err)
	}
	listOut := out.String()
	if !strings.Contains(listOut, "nordic-app") || !strings.Contains(listOut, "warm-skin") || !strings.Contains(listOut, "running") {
		t.Fatalf("unexpected list output:\n%s", listOut)
	}

	// 6. Remove custom theme succeeds; builtin-vellum is immutable.
	if err := runThemeWithStore(ctx, []string{"remove", theme.BuiltinDefaultID}, &out, store); !errors.Is(err, theme.ErrBuiltinThemeImmutable) {
		t.Fatalf("expected ErrBuiltinThemeImmutable, got %v", err)
	}

	out.Reset()
	if err := runThemeWithStore(ctx, []string{"remove", "warm-skin"}, &out, store); err != nil {
		t.Fatalf("remove warm-skin: %v", err)
	}
	if !strings.Contains(out.String(), "removed theme warm-skin") {
		t.Fatalf("unexpected remove output: %q", out.String())
	}
}

func TestThemeCLI_PackRejectsOldSchemasAndSkinJS(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	var out bytes.Buffer

	// Theme Manifest v1 (and theme_type) must be rejected.
	oldDir := filepath.Join(tmp, "old-schema")
	if err := os.MkdirAll(filepath.Join(oldDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "manifest.json"), []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "old-schema",
		"version": "1.0.0",
		"compatibility": {"webmail_api":"^1.0.0"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", oldDir}, &out, nil); err == nil || !errors.Is(err, theme.ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for schema 1, got %v", err)
	}
	// A v2 manifest still carrying theme_type must be rejected too.
	if err := os.WriteFile(filepath.Join(oldDir, "manifest.json"), []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"theme_type": "skin",
		"id": "old-schema",
		"version": "1.0.0",
		"compatibility": {"webmail_api":"^1.0.0"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", oldDir}, &out, nil); err == nil || !errors.Is(err, theme.ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for theme_type, got %v", err)
	}

	// Skin theme with JS in dist/
	evilSkinDir := filepath.Join(tmp, "evil-skin")
	if err := os.MkdirAll(filepath.Join(evilSkinDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evilSkinDir, "manifest.json"), []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "evil-skin",
		"version": "1.0.0",
		"compatibility": {"webmail_api":"^1.0.0"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evilSkinDir, "dist", "evil.js"), []byte("alert(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", evilSkinDir}, &out, nil); !errors.Is(err, theme.ErrSkinScriptForbidden) {
		t.Fatalf("expected ErrSkinScriptForbidden, got %v", err)
	}
}

func TestThemeCLI_InstallAllowUnsignedEmitsAudit(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	store := newMemThemeCLIStore()

	srcDir := filepath.Join(tmp, "unsigned-skin")
	if err := os.MkdirAll(filepath.Join(srcDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "manifest.json"), []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "unsigned-skin",
		"version": "1.0.0",
		"publisher": "acme-themes",
		"compatibility": {"webmail_api":"^1.0.0"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "dist", "theme.css"), []byte(`[data-urmail-skin="active"]{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	pkgPath := filepath.Join(tmp, "unsigned-skin-1.0.0.urtheme")
	var out bytes.Buffer
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", srcDir, "--out", pkgPath}, &out, nil); err != nil {
		t.Fatalf("pack unsigned theme: %v", err)
	}

	t.Setenv("URMAIL_EXTENSION_DEV_MODE", "1")
	out.Reset()
	if err := runThemeWithStore(ctx, []string{"install", "--allow-unsigned", pkgPath}, &out, store); err != nil {
		t.Fatalf("install --allow-unsigned theme: %v", err)
	}
	if len(store.auditEvents) != 1 || !strings.HasPrefix(store.auditEvents[0], "theme_install_unsigned:unsigned-skin:") {
		t.Fatalf("expected theme_install_unsigned audit event, got %v", store.auditEvents)
	}
}

func TestThemeCLI_PackIncludesI18nFiles(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	srcDir := filepath.Join(tmp, "frost")
	if err := os.MkdirAll(filepath.Join(srcDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, "i18n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "manifest.json"), []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "frost",
		"name": "Frost",
		"version": "1.0.0",
		"publisher": "urmail-official",
		"compatibility": {"webmail_api":"^1.0.0"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "dist", "theme.css"), []byte(`[data-urmail-skin="active"]{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "i18n", "en.json"), []byte(`{"theme.frost.name":"Frost"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "i18n", "zh-CN.json"), []byte(`{"theme.frost.name":"极简霜白"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	pkgPath := filepath.Join(tmp, "frost-1.0.0.urtheme")
	var out bytes.Buffer
	if err := runThemeWithStore(ctx, []string{"pack", "--dir", srcDir, "--out", pkgPath}, &out, nil); err != nil {
		t.Fatalf("pack theme with i18n: %v", err)
	}

	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatalf("read packed .urtheme: %v", err)
	}
	arc, err := theme.UnpackThemeArchive(raw)
	if err != nil {
		t.Fatalf("UnpackThemeArchive: %v", err)
	}
	if string(arc.I18nFiles["en.json"]) != `{"theme.frost.name":"Frost"}` {
		t.Fatalf("unexpected packed en.json: %q", arc.I18nFiles["en.json"])
	}
	if string(arc.I18nFiles["zh-CN.json"]) != `{"theme.frost.name":"极简霜白"}` {
		t.Fatalf("unexpected packed zh-CN.json: %q", arc.I18nFiles["zh-CN.json"])
	}
}

// RevokeThemeESMAuth lets memThemeCLIStore satisfy themeESMRevoker.
func (m *memThemeCLIStore) RevokeThemeESMAuth(_ context.Context, themeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return theme.ErrThemeNotFound
	}
	rec.ESMAuthorized = false
	rec.ESMAuthorizedPublisher = ""
	m.themes[themeID] = rec
	m.auditEvents = append(m.auditEvents, "theme.esm_revoked:"+themeID)
	return nil
}

func TestThemeCLI_ESMRevoke(t *testing.T) {
	ctx := context.Background()
	store := newMemThemeCLIStore()
	store.themes["frost"] = theme.ThemeRecord{
		ID: "frost", ESMAuthorized: true, ESMAuthorizedPublisher: "studio", Status: theme.StatusRunning,
	}

	var out bytes.Buffer
	if err := runThemeWithStore(ctx, []string{"esm-revoke", "frost"}, &out, store); err != nil {
		t.Fatalf("esm-revoke: %v", err)
	}
	if rec := store.themes["frost"]; rec.ESMAuthorized || rec.ESMAuthorizedPublisher != "" {
		t.Fatalf("ESM authorization must be cleared, got %+v", rec)
	}
	if !strings.Contains(out.String(), "revoked ESM authorization for theme frost") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	if len(store.auditEvents) == 0 || !strings.HasPrefix(store.auditEvents[len(store.auditEvents)-1], "theme.esm_revoked:frost") {
		t.Fatalf("revocation must be audited, got %v", store.auditEvents)
	}

	// Unknown themes and bad usage are rejected.
	if err := runThemeWithStore(ctx, []string{"esm-revoke", "ghost"}, &out, store); !errors.Is(err, theme.ErrThemeNotFound) {
		t.Fatalf("expected ErrThemeNotFound, got %v", err)
	}
	if err := runThemeWithStore(ctx, []string{"esm-revoke"}, &out, store); err == nil {
		t.Fatal("expected usage error without theme id")
	}
	if err := runThemeWithStore(ctx, []string{"esm-revoke", "a", "b"}, &out, store); err == nil {
		t.Fatal("expected usage error with extra args")
	}
	if err := runThemeWithStore(ctx, []string{"esm-revoke", "  "}, &out, store); err == nil {
		t.Fatal("expected error for blank theme id")
	}
}
