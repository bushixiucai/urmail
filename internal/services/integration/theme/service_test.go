package theme

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

type memoryThemeStore struct {
	mu                sync.RWMutex
	themes            map[string]ThemeRecord
	packages          map[string][]ThemePackageRecord
	assignments       map[string]ThemeAssignmentRecord
	trustedPublishers map[string]TrustedPublisherRecord
	options           map[string]json.RawMessage
	preservedOptions  map[string]json.RawMessage
	nextPkgID         int64
}

func newMemoryThemeStore() *memoryThemeStore {
	return &memoryThemeStore{
		themes:            make(map[string]ThemeRecord),
		packages:          make(map[string][]ThemePackageRecord),
		assignments:       make(map[string]ThemeAssignmentRecord),
		trustedPublishers: make(map[string]TrustedPublisherRecord),
		options:           make(map[string]json.RawMessage),
		preservedOptions:  make(map[string]json.RawMessage),
		nextPkgID:         1,
	}
}

func assignmentKey(scope string, domainID *int64) string {
	if scope == ScopePlatform {
		return ScopePlatform
	}
	if domainID == nil {
		return ScopeDomain + ":0"
	}
	return fmt.Sprintf("%s:%d", ScopeDomain, *domainID)
}

func (m *memoryThemeStore) EnsureBuiltinTheme(_ context.Context, rec ThemeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	rec.IsBuiltin = true
	rec.InstallSource = "builtin"
	rec.Status = StatusRunning
	if rec.InstalledAt.IsZero() {
		rec.InstalledAt = now
	}
	rec.UpdatedAt = now
	m.themes[rec.ID] = rec
	return nil
}

func (m *memoryThemeStore) SaveThemePackage(_ context.Context, pkg ThemePackageRecord, checkedCoreVersion string) (ThemePackageRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now().UTC()
	if pkg.InstalledAt.IsZero() {
		pkg.InstalledAt = now
	}
	pkg.ID = m.nextPkgID
	m.nextPkgID++

	list := m.packages[pkg.ThemeID]
	replaced := false
	for i := range list {
		if list[i].Version == pkg.Version {
			pkg.ID = list[i].ID
			list[i] = pkg
			replaced = true
			break
		}
	}
	if !replaced {
		list = append([]ThemePackageRecord{pkg}, list...)
	}
	m.packages[pkg.ThemeID] = list

	existing, exists := m.themes[pkg.ThemeID]
	status := StatusStopped
	autoUpdate := pkg.Publisher == OfficialPublisher
	installedAt := now
	var cfg string
	var wasActive bool
	if exists {
		status = existing.Status
		if status == StatusDisabledIncompatible {
			status = StatusStopped
		}
		autoUpdate = existing.AutoUpdate
		installedAt = existing.InstalledAt
		cfg = existing.ConfigEncrypted
		wasActive = existing.WasActiveBeforeIncompat
	}

	installSource := strings.TrimSpace(pkg.InstallSource)
	if installSource == "" {
		installSource = "unknown"
	}

	m.themes[pkg.ThemeID] = ThemeRecord{
		ID:                      pkg.ThemeID,
		ThemeType:               pkg.Manifest.ThemeType,
		ActiveVersion:           pkg.Version,
		Publisher:               pkg.Publisher,
		Manifest:                pkg.Manifest,
		IsBuiltin:               false,
		AutoUpdate:              autoUpdate,
		InstallSource:           installSource,
		Status:                  status,
		CheckedCoreVersion:      checkedCoreVersion,
		WasActiveBeforeIncompat: wasActive,
		ConfigEncrypted:         cfg,
		InstalledAt:             installedAt,
		UpdatedAt:               now,
	}
	if !exists {
		if preserved, hasPreserved := m.preservedOptions[pkg.ThemeID]; hasPreserved {
			if len(preserved) > 0 && string(preserved) != "{}" {
				m.options[pkg.ThemeID] = append(json.RawMessage(nil), preserved...)
			}
			delete(m.preservedOptions, pkg.ThemeID)
		}
	}
	return pkg, nil
}

func (m *memoryThemeStore) GetThemePackage(_ context.Context, themeID, version string) (ThemePackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, pkg := range m.packages[themeID] {
		if pkg.Version == version {
			return pkg, nil
		}
	}
	return ThemePackageRecord{}, ErrPackageNotFound
}

func (m *memoryThemeStore) ListThemePackages(_ context.Context, themeID string) ([]ThemePackageRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ThemePackageRecord, len(m.packages[themeID]))
	copy(out, m.packages[themeID])
	return out, nil
}

func (m *memoryThemeStore) GetTheme(_ context.Context, themeID string) (ThemeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return ThemeRecord{}, ErrThemeNotFound
	}
	return rec, nil
}

func (m *memoryThemeStore) ListThemes(_ context.Context) ([]ThemeRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ThemeRecord, 0, len(m.themes))
	for _, rec := range m.themes {
		out = append(out, rec)
	}
	return out, nil
}

func (m *memoryThemeStore) DeleteTheme(ctx context.Context, themeID string) error {
	return m.DeleteThemeWithOptions(ctx, themeID, false)
}

func (m *memoryThemeStore) DeleteThemeWithOptions(_ context.Context, themeID string, purgeData bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return ErrThemeNotFound
	}
	if rec.IsBuiltin || themeID == BuiltinVellumID {
		return ErrBuiltinThemeImmutable
	}
	if !purgeData {
		opts := m.options[themeID]
		if len(opts) == 0 {
			opts = json.RawMessage(`{}`)
		}
		m.preservedOptions[themeID] = append(json.RawMessage(nil), opts...)
	} else {
		delete(m.preservedOptions, themeID)
	}
	delete(m.options, themeID)
	delete(m.themes, themeID)
	delete(m.packages, themeID)
	for k, a := range m.assignments {
		if a.ThemeID == themeID {
			delete(m.assignments, k)
		}
	}
	return nil
}

func (m *memoryThemeStore) RollbackTheme(_ context.Context, themeID, targetVersion string) (ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return ThemeRecord{}, ErrThemeNotFound
	}
	if rec.IsBuiltin || themeID == BuiltinVellumID {
		return ThemeRecord{}, ErrBuiltinThemeImmutable
	}
	for _, pkg := range m.packages[themeID] {
		if pkg.Version == targetVersion {
			rec.ActiveVersion = pkg.Version
			rec.Publisher = pkg.Publisher
			rec.Manifest = pkg.Manifest
			if pkg.Manifest.ThemeType != "" {
				rec.ThemeType = pkg.Manifest.ThemeType
			}
			if rec.Status == StatusDisabledIncompatible {
				rec.Status = StatusStopped
			}
			rec.IncompatibleReason = nil
			rec.UpdatedAt = time.Now().UTC()
			m.themes[themeID] = rec
			return rec, nil
		}
	}
	return ThemeRecord{}, ErrPackageNotFound
}

func (m *memoryThemeStore) DeleteStaleBuiltinTheme(_ context.Context, themeID string) error {
	if IsBuiltinThemeID(themeID) {
		return ErrBuiltinThemeImmutable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok || !rec.IsBuiltin {
		return nil
	}
	delete(m.themes, themeID)
	delete(m.packages, themeID)
	return nil
}

func (m *memoryThemeStore) SetThemeCompatState(
	_ context.Context,
	themeID, status string,
	incompatibleReason *contracts.CompatibilityReport,
	checkedCoreVersion string,
	wasActiveBeforeIncompat bool,
) (ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return ThemeRecord{}, ErrThemeNotFound
	}
	rec.Status = status
	rec.IncompatibleReason = incompatibleReason
	rec.CheckedCoreVersion = checkedCoreVersion
	rec.WasActiveBeforeIncompat = wasActiveBeforeIncompat
	rec.UpdatedAt = time.Now().UTC()
	m.themes[themeID] = rec
	return rec, nil
}

func (m *memoryThemeStore) SetThemeAutoUpdate(_ context.Context, themeID string, autoUpdate bool) (ThemeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return ThemeRecord{}, ErrThemeNotFound
	}
	rec.AutoUpdate = autoUpdate
	rec.UpdatedAt = time.Now().UTC()
	m.themes[themeID] = rec
	return rec, nil
}

func (m *memoryThemeStore) AssignTheme(_ context.Context, scope string, domainID *int64, themeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.themes[themeID]
	if !ok {
		return ErrThemeNotFound
	}
	var domCopy *int64
	if domainID != nil {
		v := *domainID
		domCopy = &v
	}
	m.assignments[assignmentKey(scope, domainID)] = ThemeAssignmentRecord{
		Scope:    scope,
		DomainID: domCopy,
		ThemeID:  themeID,
	}
	if rec.Status == StatusStopped {
		rec.Status = StatusRunning
		rec.UpdatedAt = time.Now().UTC()
		m.themes[themeID] = rec
	}
	return nil
}

func (m *memoryThemeStore) GetThemeAssignment(_ context.Context, scope string, domainID *int64) (ThemeAssignmentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.assignments[assignmentKey(scope, domainID)]
	if !ok {
		return ThemeAssignmentRecord{}, ErrThemeNotFound
	}
	return a, nil
}

func (m *memoryThemeStore) ListThemeAssignments(_ context.Context) ([]ThemeAssignmentRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ThemeAssignmentRecord, 0, len(m.assignments))
	for _, a := range m.assignments {
		out = append(out, a)
	}
	return out, nil
}

func (m *memoryThemeStore) GetTrustedPublisher(_ context.Context, publisher string) (TrustedPublisherRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tp, ok := m.trustedPublishers[publisher]
	if !ok || tp.RevokedAt != nil {
		return TrustedPublisherRecord{}, ErrUntrustedPublisher
	}
	return tp, nil
}

func buildSignedSkinTheme(t *testing.T, id, version, publisher, webmailRange, testedUpTo string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	m := ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     ThemeTypeSkin,
		ID:            id,
		Name:          "Test Skin " + id,
		Version:       version,
		Publisher:     publisher,
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    webmailRange,
			UrmailVersion: "^1.0.0",
			TestedUpTo:    testedUpTo,
		},
		CSPConnectSrc: []string{"https://fonts.example.com"},
	}
	manifestRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	archiveBytes, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		TokensJSON:  []byte(`{"--brand-accent":"#2563eb"}`),
		DistFiles:   map[string][]byte{"theme.css": []byte(":root{--brand-accent:#2563eb;}")},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return archiveBytes
}

func buildSignedAppTheme(t *testing.T, id, version, publisher, webmailRange, sdkRange, urmailRange string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	m := ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     ThemeTypeApp,
		ID:            id,
		Name:          "Test App " + id,
		Version:       version,
		Publisher:     publisher,
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    webmailRange,
			ThemeSDK:      sdkRange,
			UrmailVersion: urmailRange,
		},
		Entry:         "dist/index.html",
		CSPConnectSrc: []string{"https://api.theme.example"},
	}
	manifestRaw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	archiveBytes, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		TokensJSON:  []byte(`{"--bg":"#111"}`),
		DistFiles: map[string][]byte{
			"index.html":    []byte("<!doctype html><html></html>"),
			"assets/app.js": []byte("console.log('ok');"),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return archiveBytes
}

func TestThemeService_InstallSignatureAndCompatCheck1(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.2.0")

	pubB64, privKey, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store.trustedPublishers["trusted-studio"] = TrustedPublisherRecord{
		Publisher:    "trusted-studio",
		PublicKeyB64: pubB64,
		AddedAt:      time.Now().UTC(),
	}

	// 1. Unsigned package rejected when allowUnsigned=false.
	unsigned := buildSignedSkinTheme(t, "unsigned-skin", "1.0.0", "trusted-studio", "^1.0.0", "1.2.0", nil)
	if _, err := svc.InstallPackage(ctx, unsigned, false); !errors.Is(err, ErrPackageUnsigned) {
		t.Fatalf("expected ErrPackageUnsigned, got %v", err)
	}

	// 2. Unsigned package succeeds when allowUnsigned=true.
	if _, err := svc.InstallPackage(ctx, unsigned, true); err != nil {
		t.Fatalf("expected unsigned install with allowUnsigned=true to succeed, got %v", err)
	}

	// 3. Untrusted publisher rejected.
	untrusted := buildSignedSkinTheme(t, "rogue-skin", "1.0.0", "unknown-pub", "^1.0.0", "1.2.0", privKey)
	if _, err := svc.InstallPackage(ctx, untrusted, false); !errors.Is(err, ErrUntrustedPublisher) {
		t.Fatalf("expected ErrUntrustedPublisher, got %v", err)
	}

	// 4. Revoked publisher rejected.
	revokedTime := time.Now().UTC()
	_, revPriv, _ := GeneratePublisherKeypair()
	revPub, _, _ := GeneratePublisherKeypair()
	store.trustedPublishers["revoked-pub"] = TrustedPublisherRecord{
		Publisher:    "revoked-pub",
		PublicKeyB64: revPub,
		AddedAt:      revokedTime.Add(-time.Hour),
		RevokedAt:    &revokedTime,
	}
	revokedPkg := buildSignedSkinTheme(t, "revoked-skin", "1.0.0", "revoked-pub", "^1.0.0", "1.2.0", revPriv)
	if _, err := svc.InstallPackage(ctx, revokedPkg, false); !errors.Is(err, ErrUntrustedPublisher) {
		t.Fatalf("expected ErrUntrustedPublisher for revoked publisher, got %v", err)
	}

	// 5. Incompatible package returns *ThemeCompatibilityError wrapping ErrThemeIncompatible.
	incompat := buildSignedAppTheme(t, "future-app", "1.0.0", "trusted-studio", "^2.0.0", "^1.0.0", "^1.0.0", privKey)
	_, err = svc.InstallPackage(ctx, incompat, false)
	var compatErr *ThemeCompatibilityError
	if !errors.As(err, &compatErr) || !errors.Is(err, ErrThemeIncompatible) {
		t.Fatalf("expected ThemeCompatibilityError, got %v", err)
	}
	if compatErr.ThemeID != "future-app" || compatErr.Report.Compatible {
		t.Fatalf("unexpected compat error details: %+v", compatErr)
	}

	// 6. Valid signed package succeeds and sets auto_update=false for third-party.
	valid := buildSignedSkinTheme(t, "warm-skin", "1.0.0", "trusted-studio", "^1.0.0", "1.0.0", privKey)
	saved, err := svc.InstallPackage(ctx, valid, false)
	if err != nil {
		t.Fatalf("InstallPackage valid: %v", err)
	}
	if saved.ThemeID != "warm-skin" || saved.Version != "1.0.0" {
		t.Fatalf("unexpected saved package: %+v", saved)
	}

	rec, err := svc.GetTheme(ctx, "warm-skin")
	if err != nil {
		t.Fatalf("GetTheme: %v", err)
	}
	if !rec.WarningUntested {
		t.Fatal("expected WarningUntested=true when core 1.2.0 > tested_up_to 1.0.0")
	}

	updated, err := svc.SetThemeAutoUpdate(ctx, "warm-skin", true)
	if err != nil {
		t.Fatalf("SetThemeAutoUpdate: %v", err)
	}
	if !updated.AutoUpdate {
		t.Fatal("expected AutoUpdate=true after SetThemeAutoUpdate")
	}
}

func TestThemeService_AssignResolveAndBuiltinProtection(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.1.0")

	if err := svc.EnsureBuiltinVellum(ctx); err != nil {
		t.Fatalf("EnsureBuiltinVellum: %v", err)
	}
	if err := svc.DeleteTheme(ctx, BuiltinVellumID); !errors.Is(err, ErrBuiltinThemeImmutable) {
		t.Fatalf("expected ErrBuiltinThemeImmutable for vellum, got %v", err)
	}

	// Before any assignments, ResolveThemeForDomain falls back to builtin-vellum.
	res, err := svc.ResolveThemeForDomain(ctx, 10, false)
	if err != nil {
		t.Fatalf("ResolveThemeForDomain empty: %v", err)
	}
	if res.ID != BuiltinVellumID || !res.Fallback {
		t.Fatalf("expected builtin fallback, got %+v", res)
	}

	pubB64, privKey, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}

	platBytes := buildSignedSkinTheme(t, "plat-skin", "1.0.0", "studio", "^1.0.0", "1.0.0", privKey)
	domBytes := buildSignedAppTheme(t, "dom-app", "1.0.0", "studio", "^1.0.0", "^1.0.0", "^1.0.0", privKey)
	if _, err := svc.InstallPackage(ctx, platBytes, false); err != nil {
		t.Fatalf("install plat-skin: %v", err)
	}
	if _, err := svc.InstallPackage(ctx, domBytes, false); err != nil {
		t.Fatalf("install dom-app: %v", err)
	}

	if err := svc.AssignTheme(ctx, ScopePlatform, nil, "plat-skin"); err != nil {
		t.Fatalf("AssignTheme platform: %v", err)
	}
	domID := int64(42)
	if err := svc.AssignTheme(ctx, ScopeDomain, &domID, "dom-app"); err != nil {
		t.Fatalf("AssignTheme domain: %v", err)
	}

	// Domain 42 resolves dom-app; domain 99 inherits platform plat-skin.
	res42, err := svc.ResolveThemeForDomain(ctx, 42, false)
	if err != nil {
		t.Fatalf("ResolveThemeForDomain(42): %v", err)
	}
	if res42.ID != "dom-app" || res42.ThemeType != ThemeTypeApp || res42.Fallback {
		t.Fatalf("unexpected res42: %+v", res42)
	}
	if !strings.Contains(res42.CSPHeader, "https://api.theme.example") || strings.Contains(res42.CSPHeader, "unsafe-eval") {
		t.Fatalf("unexpected CSP header: %s", res42.CSPHeader)
	}

	res99, err := svc.ResolveThemeForDomain(ctx, 99, false)
	if err != nil {
		t.Fatalf("ResolveThemeForDomain(99): %v", err)
	}
	if res99.ID != "plat-skin" || res99.Fallback || !res99.WarningUntested {
		t.Fatalf("unexpected res99: %+v", res99)
	}
	if string(res99.Tokens) != `{"light":{"--brand-accent":"#2563eb"},"dark":{}}` {
		t.Fatalf("expected normalized tokens.json to be surfaced, got %s", res99.Tokens)
	}

	// forceFallback=true returns builtin-vellum even when domain has assignment.
	forced, err := svc.ResolveThemeForDomain(ctx, 42, true)
	if err != nil {
		t.Fatalf("ResolveThemeForDomain(forceFallback): %v", err)
	}
	if forced.ID != BuiltinVellumID || !forced.Fallback {
		t.Fatalf("expected forced fallback to builtin-vellum, got %+v", forced)
	}

	// If assigned theme becomes disabled_incompatible, ResolveThemeForDomain auto-falls back.
	if _, err := store.SetThemeCompatState(ctx, "dom-app", StatusDisabledIncompatible, nil, "2.0.0", true); err != nil {
		t.Fatalf("SetThemeCompatState: %v", err)
	}
	resIncompat, err := svc.ResolveThemeForDomain(ctx, 42, false)
	if err != nil {
		t.Fatalf("ResolveThemeForDomain(disabled_incompatible): %v", err)
	}
	if resIncompat.ID != BuiltinVellumID || !resIncompat.Fallback {
		t.Fatalf("expected fallback for disabled_incompatible theme, got %+v", resIncompat)
	}
}

func TestThemeService_ReconcileBootCompatibilityUpgradeAndDowngrade(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")

	pubB64, privKey, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}

	appBytes := buildSignedAppTheme(t, "nordic-app", "1.0.0", "studio", "^1.0.0", "^1.0.0", "^1.0.0", privKey)
	if _, err := svc.InstallPackage(ctx, appBytes, false); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}
	if err := svc.AssignTheme(ctx, ScopePlatform, nil, "nordic-app"); err != nil {
		t.Fatalf("AssignTheme platform: %v", err)
	}
	domID := int64(7)
	if err := svc.AssignTheme(ctx, ScopeDomain, &domID, "nordic-app"); err != nil {
		t.Fatalf("AssignTheme domain: %v", err)
	}

	// Core upgrades to 2.0.0 (breaking urmail_version ^1.0.0 and webmail_api ^1.0.0).
	coreV2 := contracts.CurrentCoreContracts("2.0.0")
	coreV2.WebmailAPI = "2.0.0"

	resUpgrade, err := svc.ReconcileBootCompatibility(ctx, coreV2)
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility(v2): %v", err)
	}
	if len(resUpgrade.DisabledIDs) != 1 || resUpgrade.DisabledIDs[0] != "nordic-app" {
		t.Fatalf("expected nordic-app disabled, got %+v", resUpgrade)
	}

	rec, err := svc.GetTheme(ctx, "nordic-app")
	if err != nil {
		t.Fatalf("GetTheme: %v", err)
	}
	if rec.Status != StatusDisabledIncompatible || !rec.WasActiveBeforeIncompat || rec.IncompatibleReason == nil {
		t.Fatalf("unexpected theme state after upgrade incompat: %+v", rec)
	}

	// Assignments must have fallen back to builtin-vellum.
	platAssign, err := store.GetThemeAssignment(ctx, ScopePlatform, nil)
	if err != nil || platAssign.ThemeID != BuiltinVellumID {
		t.Fatalf("expected platform assignment fallback to builtin-vellum, got %+v, err=%v", platAssign, err)
	}
	domAssign, err := store.GetThemeAssignment(ctx, ScopeDomain, &domID)
	if err != nil || domAssign.ThemeID != BuiltinVellumID {
		t.Fatalf("expected domain assignment fallback to builtin-vellum, got %+v, err=%v", domAssign, err)
	}

	// Assigning disabled_incompatible theme fails with ThemeCompatibilityError.
	if err := svc.AssignTheme(ctx, ScopePlatform, nil, "nordic-app"); !errors.Is(err, ErrThemeIncompatible) {
		t.Fatalf("expected ErrThemeIncompatible when assigning disabled theme, got %v", err)
	}

	// Core downgrades back to 1.0.0 -> auto-restore when was_active_before_incompat == true.
	coreV1 := contracts.CurrentCoreContracts("1.0.0")
	resDowngrade, err := svc.ReconcileBootCompatibility(ctx, coreV1)
	if err != nil {
		t.Fatalf("ReconcileBootCompatibility(v1): %v", err)
	}
	if len(resDowngrade.RestoredIDs) != 1 || resDowngrade.RestoredIDs[0] != "nordic-app" {
		t.Fatalf("expected nordic-app restored on downgrade, got %+v", resDowngrade)
	}

	restored, err := svc.GetTheme(ctx, "nordic-app")
	if err != nil {
		t.Fatalf("GetTheme after restore: %v", err)
	}
	if restored.Status != StatusRunning || restored.WasActiveBeforeIncompat || restored.IncompatibleReason != nil {
		t.Fatalf("unexpected theme state after downgrade restore: %+v", restored)
	}
}

func TestInstallThemePackageInstallSourceAndRejectDowngrade(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	svc := NewService(store)

	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store.trustedPublishers["acme"] = TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
		AddedAt:      time.Now().UTC(),
	}

	v2 := buildSignedSkinTheme(t, "downgrade-theme", "2.0.0", "acme", "^1.0.0", "1.0.0", priv)
	v1 := buildSignedSkinTheme(t, "downgrade-theme", "1.0.0", "acme", "^1.0.0", "1.0.0", priv)

	if _, err := svc.InstallPackageWithOptions(ctx, v2, InstallPackageOptions{
		InstallSource:   "catalog",
		RejectDowngrade: true,
	}); err != nil {
		t.Fatalf("install v2: %v", err)
	}

	rec, err := svc.GetTheme(ctx, "downgrade-theme")
	if err != nil {
		t.Fatalf("GetTheme: %v", err)
	}
	if rec.InstallSource != "catalog" {
		t.Fatalf("InstallSource = %q, want catalog", rec.InstallSource)
	}

	if _, err := svc.InstallPackageWithOptions(ctx, v2, InstallPackageOptions{
		InstallSource:   "catalog",
		RejectDowngrade: true,
	}); !errors.Is(err, ErrDowngradeNotAllowed) {
		t.Fatalf("expected ErrDowngradeNotAllowed for equal version, got %v", err)
	}

	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{
		InstallSource:   "catalog",
		RejectDowngrade: true,
	}); !errors.Is(err, ErrDowngradeNotAllowed) {
		t.Fatalf("expected ErrDowngradeNotAllowed for older version, got %v", err)
	}

	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{
		InstallSource: "upload",
	}); err != nil {
		t.Fatalf("expected v1 install without RejectDowngrade to succeed, got %v", err)
	}
	rec, _ = svc.GetTheme(ctx, "downgrade-theme")
	if rec.InstallSource != "upload" {
		t.Fatalf("InstallSource = %q, want upload", rec.InstallSource)
	}
}

func TestDeleteThemeWithOptionsAndRollback(t *testing.T) {
	store := newMemoryThemeStore()
	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")
	ctx := context.Background()

	pubB64, privKey, _ := GeneratePublisherKeypair()
	store.trustedPublishers["studio"] = TrustedPublisherRecord{Publisher: "studio", PublicKeyB64: pubB64}

	v1 := buildSignedAppTheme(t, "frost", "1.0.0", "studio", "^1.0.0", "^1.0.0", "^1.0.0", privKey)
	v2 := buildSignedAppTheme(t, "frost", "2.0.0", "studio", "^1.0.0", "^1.0.0", "^1.0.0", privKey)
	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{AllowUnsigned: true, InstallSource: "upload"}); err != nil {
		t.Fatalf("install v1: %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, v2, InstallPackageOptions{AllowUnsigned: true, InstallSource: "upload"}); err != nil {
		t.Fatalf("install v2: %v", err)
	}

	pkgs, err := svc.ListThemePackages(ctx, "frost")
	if err != nil || len(pkgs) != 2 {
		t.Fatalf("ListThemePackages = %d, err=%v", len(pkgs), err)
	}

	rolled, err := svc.RollbackTheme(ctx, "frost", "1.0.0")
	if err != nil {
		t.Fatalf("RollbackTheme: %v", err)
	}
	if rolled.ActiveVersion != "1.0.0" {
		t.Fatalf("ActiveVersion = %q, want 1.0.0", rolled.ActiveVersion)
	}

	store.mu.Lock()
	store.options["frost"] = json.RawMessage(`{"density":"compact"}`)
	store.mu.Unlock()

	if err := svc.DeleteThemeWithOptions(ctx, "frost", false); err != nil {
		t.Fatalf("DeleteThemeWithOptions(false): %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{AllowUnsigned: true, InstallSource: "upload"}); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	store.mu.RLock()
	restored := string(store.options["frost"])
	store.mu.RUnlock()
	if restored != `{"density":"compact"}` {
		t.Fatalf("expected preserved options restored, got %q", restored)
	}

	if err := svc.DeleteThemeWithOptions(ctx, "frost", true); err != nil {
		t.Fatalf("DeleteThemeWithOptions(true): %v", err)
	}
	if _, err := svc.InstallPackageWithOptions(ctx, v1, InstallPackageOptions{AllowUnsigned: true, InstallSource: "upload"}); err != nil {
		t.Fatalf("reinstall after purge: %v", err)
	}
	store.mu.RLock()
	afterPurge := string(store.options["frost"])
	store.mu.RUnlock()
	if afterPurge != "" {
		t.Fatalf("expected empty options after purge, got %q", afterPurge)
	}
}
