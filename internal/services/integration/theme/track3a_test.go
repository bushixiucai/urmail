package theme

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestThemeManifestDefaultOptions(t *testing.T) {
	validJSON := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "frost-test",
		"version": "1.0.0",
		"compatibility": {"webmail_api": "^1.0.0"},
		"default_options": {
			"color_mode_default": "light",
			"density_default": "comfortable",
			"radius": "rounded",
			"font_stack": "sans",
			"layout": {"sidebar": "rail", "list_row": "two_line"}
		}
	}`)
	m, err := ParseThemeManifest(validJSON)
	if err != nil {
		t.Fatalf("ParseThemeManifest valid default_options: %v", err)
	}
	payload := m.DefaultOptionsPayload()
	if payload.ColorModeDefault != "light" || payload.DensityDefault != "comfortable" ||
		payload.Radius != "rounded" || payload.FontStack != "sans" ||
		payload.Layout.Sidebar != "rail" || payload.Layout.ListRow != "two_line" {
		t.Fatalf("unexpected DefaultOptionsPayload: %+v", payload)
	}

	unknownKeyJSON := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "frost-bad",
		"version": "1.0.0",
		"compatibility": {"webmail_api": "^1.0.0"},
		"default_options": {"unexpected_key": "x"}
	}`)
	if _, err := ParseThemeManifest(unknownKeyJSON); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for unknown default_options key, got %v", err)
	}

	invalidValJSON := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "frost-badval",
		"version": "1.0.0",
		"compatibility": {"webmail_api": "^1.0.0"},
		"default_options": {"radius": "pill"}
	}`)
	if _, err := ParseThemeManifest(invalidValJSON); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for invalid default_options value, got %v", err)
	}
}

func TestBuiltinVellumManifestWorkspaceSlots(t *testing.T) {
	m := BuiltinVellumManifest()
	if m.Compatibility == nil || m.Compatibility.WebmailAPI != "^1.1.0" {
		t.Fatalf("expected WebmailAPI ^1.1.0, got %+v", m.Compatibility)
	}
	for _, slot := range []string{
		"workspace.app@1",
		"workspace.sidebar.nav@1",
		"workspace.mail.message.toolbar@1",
		"workspace.mail.message.banner@1",
		"workspace.mail.compose.toolbar@1",
		"workspace.settings.nav@1",
		"console.plugin.settings@1",
		"console.menu@1",
		"workspace.home.widget@1",
		"workspace.command.action@1",
		"workspace.mail.reading.sidebar@1",
		"workspace.calendar.event.toolbar@1",
		"workspace.contacts.detail.panel@1",
		"workspace.tasks.item.action@1",
		"workspace.notes.editor.toolbar@1",
		"webmail.sidebar.nav@1",
		"webmail.message.toolbar@1",
		"webmail.message.banner@1",
		"webmail.compose.toolbar@1",
		"webmail.settings.nav@1",
	} {
		if !slices.Contains(m.SupportedUISlots, slot) {
			t.Fatalf("BuiltinVellumManifest missing slot %q", slot)
		}
	}
}

func TestValidateSkinDistFileSVGSecurity(t *testing.T) {
	badSVGs := []string{
		`<svg onload="alert(1)"></svg>`,
		`<svg ONCLICK = "x()"></svg>`,
		`<svg><foreignObject><div>hi</div></foreignObject></svg>`,
		`<svg><a href="javascript:alert(1)">x</a></svg>`,
		`<svg><iframe src="https://evil.test"></iframe></svg>`,
		`<svg><embed src="x"/></svg>`,
		`<svg><object data="x"/></svg>`,
		`<svg><animate attributeName="href" to="javascript:alert(1)"/></svg>`,
	}
	for _, body := range badSVGs {
		if err := validateSkinDistFile("icon.svg", []byte(body)); !errors.Is(err, ErrSkinScriptForbidden) {
			t.Fatalf("expected ErrSkinScriptForbidden for SVG %q, got %v", body, err)
		}
	}

	safeSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M0 0h24v24H0z"/></svg>`
	if err := validateSkinDistFile("icon.svg", []byte(safeSVG)); err != nil {
		t.Fatalf("expected clean SVG to pass, got %v", err)
	}
}

func TestMergeThemeOptionsDefaults(t *testing.T) {
	out := MergeThemeOptions()
	if out.ColorModeDefault != "system" ||
		out.DensityDefault != "comfortable" ||
		out.Layout.ListRow != "two_line" ||
		out.Radius != "standard" ||
		out.FontStack != "system" {
		t.Fatalf("unexpected default MergeThemeOptions: %+v", out)
	}
}

type stubThemeCompatHooks struct {
	alertsUpserted []string
	alertsResolved []string
	auditActions   []string
	updateArchive  []byte
	updateVersion  string
}

func (s *stubThemeCompatHooks) UpsertAlert(_ context.Context, alertKey, _, _ string, _ any) error {
	s.alertsUpserted = append(s.alertsUpserted, alertKey)
	return nil
}

func (s *stubThemeCompatHooks) ResolveAlert(_ context.Context, alertKey string) error {
	s.alertsResolved = append(s.alertsResolved, alertKey)
	return nil
}

func (s *stubThemeCompatHooks) WriteAuditLog(_ context.Context, action, targetID string, _ any) error {
	s.auditActions = append(s.auditActions, action+":"+targetID)
	return nil
}

func (s *stubThemeCompatHooks) FindAndFetchCompatibleUpdate(_ context.Context, _ ThemeRecord, _ contracts.CoreContracts) ([]byte, string, bool, error) {
	if len(s.updateArchive) == 0 {
		return nil, "", false, nil
	}
	return s.updateArchive, s.updateVersion, true, nil
}

func buildSignedTestSkin(t *testing.T, id, ver, webmailAPI string, caps, csp []string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	m := ThemeManifest{
		SchemaVersion:         1,
		Kind:                  "theme",
		ThemeType:             ThemeTypeSkin,
		ID:                    id,
		Version:               ver,
		Publisher:             "acme",
		Compatibility:         &ThemeCompatibilityManifest{WebmailAPI: webmailAPI, UrmailVersion: "*"},
		SupportedCapabilities: caps,
		CSPConnectSrc:         csp,
	}
	raw, _, _, err := PackThemeArchive(ThemeArchive{
		Manifest:  m,
		DistFiles: map[string][]byte{"theme.css": []byte(":root{--a:1;}")},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return raw
}

func TestReconcileThemesAlertsAuditAndAutoUpdate(t *testing.T) {
	ctx := context.Background()
	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	store := newMemoryThemeStore()
	store.trustedPublishers["acme"] = TrustedPublisherRecord{Publisher: "acme", PublicKeyB64: pubB64}
	svc := NewService(store)

	// Install v1.0.0 requiring webmail_api ^1.0.0 and assign it.
	v1 := buildSignedTestSkin(t, "auto-skin", "1.0.0", ">=1.0.0 <2.0.0", []string{"mail.source@1"}, nil, priv)
	if _, err := svc.InstallPackage(ctx, v1, false); err != nil {
		t.Fatalf("InstallPackage v1: %v", err)
	}
	if err := svc.AssignTheme(ctx, ScopePlatform, nil, "auto-skin"); err != nil {
		t.Fatalf("AssignTheme: %v", err)
	}
	if _, err := svc.SetThemeAutoUpdate(ctx, "auto-skin", true); err != nil {
		t.Fatalf("SetThemeAutoUpdate: %v", err)
	}

	coreV2 := contracts.CurrentCoreContracts("2.0.0")
	coreV2.WebmailAPI = "2.0.0"

	// 1. Auto-update with expanded capability is rejected -> auto-disable + alert + audit log.
	v2Expanded := buildSignedTestSkin(t, "auto-skin", "2.0.0", ">=2.0.0 <3.0.0", []string{"mail.source@1", "ai.assistant@1"}, nil, priv)
	hooksExpanded := &stubThemeCompatHooks{updateArchive: v2Expanded, updateVersion: "2.0.0"}
	res1, err := svc.ReconcileThemes(ctx, coreV2, hooksExpanded)
	if err != nil {
		t.Fatalf("ReconcileThemes expanded: %v", err)
	}
	if !slices.Equal(res1.DisabledIDs, []string{"auto-skin"}) || len(res1.AutoUpgraded) != 0 {
		t.Fatalf("expected auto-skin disabled when capability expands, got %+v", res1)
	}
	if !slices.Contains(hooksExpanded.alertsUpserted, "theme_incompatible:auto-skin") {
		t.Fatalf("expected alert on auto-disable, got %+v", hooksExpanded.alertsUpserted)
	}
	if !slices.Contains(hooksExpanded.auditActions, "theme.auto_disabled_incompatible:auto-skin") {
		t.Fatalf("expected audit log on auto-disable, got %+v", hooksExpanded.auditActions)
	}

	// 2. Re-assign/re-enable v1 and try safe auto-update without capability/CSP expansion.
	_, _ = store.SetThemeCompatState(ctx, "auto-skin", StatusRunning, nil, "1.0.0", false)
	_ = store.AssignTheme(ctx, ScopePlatform, nil, "auto-skin")
	v2Safe := buildSignedTestSkin(t, "auto-skin", "2.0.1", ">=2.0.0 <3.0.0", []string{"mail.source@1"}, nil, priv)
	hooksSafe := &stubThemeCompatHooks{updateArchive: v2Safe, updateVersion: "2.0.1"}
	res2, err := svc.ReconcileThemes(ctx, coreV2, hooksSafe)
	if err != nil {
		t.Fatalf("ReconcileThemes safe: %v", err)
	}
	if !slices.Equal(res2.AutoUpgraded, []string{"auto-skin"}) || len(res2.DisabledIDs) != 0 {
		t.Fatalf("expected auto-skin auto-upgraded, got %+v", res2)
	}
	if !slices.Contains(hooksSafe.alertsResolved, "theme_incompatible:auto-skin") {
		t.Fatalf("expected alert resolved on auto-upgrade, got %+v", hooksSafe.alertsResolved)
	}
	if !slices.Contains(hooksSafe.auditActions, "theme.auto_upgraded:auto-skin") {
		t.Fatalf("expected audit log on auto-upgrade, got %+v", hooksSafe.auditActions)
	}
}

func TestBuiltinVellumStyleVariationsAndTokenMerge(t *testing.T) {
	m := BuiltinVellumManifest()
	if len(m.StyleVariations) != 3 {
		t.Fatalf("expected 3 style variations on BuiltinVellumManifest, got %d", len(m.StyleVariations))
	}
	ids := make([]string, 0, len(m.StyleVariations))
	for _, v := range m.StyleVariations {
		ids = append(ids, v.ID)
	}
	if !slices.Equal(ids, []string{"warm-paper", "inkstone", "mist-blue"}) {
		t.Fatalf("unexpected style variation IDs: %v", ids)
	}

	// Verify manifest parsing validates & sanitizes variation tokens and token_bindings.
	validManifest := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "custom-var-theme",
		"version": "1.0.0",
		"compatibility": {"webmail_api": "^1.1.0"},
		"default_options": {"style_variation": "midnight"},
		"style_variations": [
			{
				"id": "midnight",
				"name": "Midnight",
				"tokens": {
					"light": {"--vellum-ground": "#f0f4f8", "--evil-var": "#000", "--vellum-bad": "url(https://evil.test)"},
					"dark": {"--vellum-ground": "#0d1117"}
				}
			}
		],
		"token_bindings": {
			"accent_hex": {"light": "--brand-primary", "dark": "--brand-primary"},
			"sidebar_width": {"css_var": "--vellum-sidebar-width", "unit": "px"}
		}
	}`)
	parsed, err := ParseThemeManifest(validManifest)
	if err != nil {
		t.Fatalf("ParseThemeManifest with variations and bindings: %v", err)
	}
	if _, exists := parsed.StyleVariations[0].Tokens.Light["--evil-var"]; exists {
		t.Fatal("expected non-whitelisted --evil-var to be stripped")
	}
	if _, exists := parsed.StyleVariations[0].Tokens.Light["--vellum-bad"]; exists {
		t.Fatal("expected unsafe url() value to be stripped")
	}

	// Verify merge order: base -> style_variation -> token_bindings -> identity.primary_color_*.
	baseJSON := []byte(`{"light":{"--vellum-ground":"#ffffff","--vellum-ink":"#111111"},"dark":{"--vellum-ground":"#000000"}}`)
	opts := ThemeOptionsPayload{
		StyleVariation: "midnight",
		Custom: map[string]any{
			"accent_hex":    "#10b981",
			"sidebar_width": 260,
		},
	}
	identity := SiteIdentity{PrimaryColorLight: "#e11d48"}
	mergedJSON, activeVar := MergeAndResolveTokens(baseJSON, parsed, opts, identity)
	if activeVar != "midnight" {
		t.Fatalf("activeVar = %q, want midnight", activeVar)
	}
	mergedTokens, err := ParseThemeTokens(mergedJSON)
	if err != nil {
		t.Fatalf("ParseThemeTokens merged: %v", err)
	}
	if mergedTokens.Light["--vellum-ground"] != "#f0f4f8" {
		t.Fatalf("expected variation to override base --vellum-ground, got %q", mergedTokens.Light["--vellum-ground"])
	}
	if mergedTokens.Light["--vellum-ink"] != "#111111" {
		t.Fatalf("expected base --vellum-ink to be preserved, got %q", mergedTokens.Light["--vellum-ink"])
	}
	if mergedTokens.Light["--vellum-sidebar-width"] != "260px" {
		t.Fatalf("expected token_binding with unit, got %q", mergedTokens.Light["--vellum-sidebar-width"])
	}
	if mergedTokens.Light["--brand-primary"] != "#e11d48" {
		t.Fatalf("expected identity.primary_color_light to override token_binding, got %q", mergedTokens.Light["--brand-primary"])
	}
	if mergedTokens.Dark["--brand-primary"] != "#10b981" {
		t.Fatalf("expected token_binding dark --brand-primary, got %q", mergedTokens.Dark["--brand-primary"])
	}

	// Reject non-whitelisted CSS var in token_bindings.
	badBinding := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "bad-binding",
		"version": "1.0.0",
		"compatibility": {"webmail_api": "^1.1.0"},
		"token_bindings": {"foo": {"css_var": "--arbitrary-var"}}
	}`)
	if _, err := ParseThemeManifest(badBinding); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for non-whitelisted token_binding css_var, got %v", err)
	}
}
