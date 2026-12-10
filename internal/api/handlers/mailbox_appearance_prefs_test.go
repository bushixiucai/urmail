package handlers

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubMailboxSelfSettingsStore struct {
	mu       sync.Mutex
	settings map[string]MailboxSettings
}

func newStubMailboxSelfSettingsStore() *stubMailboxSelfSettingsStore {
	return &stubMailboxSelfSettingsStore{
		settings: make(map[string]MailboxSettings),
	}
}

func (s *stubMailboxSelfSettingsStore) key(tenantID, mailboxID int64) string {
	return fmt.Sprintf("%d:%d", tenantID, mailboxID)
}

func (s *stubMailboxSelfSettingsStore) Settings(_ context.Context, tenantID, mailboxID int64) (MailboxSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.settings[s.key(tenantID, mailboxID)]; ok {
		return rec, nil
	}
	return MailboxSettings{Preferences: json.RawMessage("{}")}, nil
}

func (s *stubMailboxSelfSettingsStore) SaveSettings(_ context.Context, save MailboxSettingsSave) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.key(save.TenantID, save.MailboxID)
	cur, ok := s.settings[k]
	var curVer int64
	if ok {
		curVer = cur.Version
	}
	if save.ExpectedVersion != curVer {
		return 0, ErrSettingsConflict
	}
	nextVer := curVer + 1
	s.settings[k] = MailboxSettings{
		IdentityProfiles: slices.Clone(save.IdentityProfiles),
		DisplayName:      save.DisplayName,
		SignatureText:    save.SignatureText,
		SignatureHTML:    save.SignatureHTML,
		Preferences:      slices.Clone(save.Preferences),
		Version:          nextVer,
		UpdatedAt:        time.Now().UTC(),
	}
	return nextVer, nil
}

func (s *stubMailboxSelfSettingsStore) Quota(_ context.Context, _, _ int64) (int64, int64, error) {
	return 0, 0, nil
}

func (s *stubMailboxSelfSettingsStore) SenderIdentities(_ context.Context, _ int64, sender string) ([]string, error) {
	return []string{sender}, nil
}

func (s *stubMailboxSelfSettingsStore) SenderIdentityAllowed(_ context.Context, _ int64, sender, from string) (bool, error) {
	return sender == from, nil
}

func buildTestAppThemeArchive(t *testing.T, id, publisher string, priv ed25519.PrivateKey) []byte {
	t.Helper()
	manifest := theme.ThemeManifest{
		SchemaVersion: 2,
		Kind:          "theme",
		ID:            id,
		Name:          "App " + id,
		Version:       "1.0.0",
		Publisher:     publisher,
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			UrmailVersion: "^1.0.0",
			ThemeSDK:      "^1.0.0",
		},
	}
	raw, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest:   manifest,
		TokensJSON: []byte(`{"light":{"--um-ground":"#123456"},"dark":{}}`),
		DistFiles: map[string][]byte{
			"theme.css": []byte(`[data-urmail-skin="active"] { --um-ground: #123456; }`),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive app: %v", err)
	}
	return raw
}

func setupAppearancePrefsTestEnv(t *testing.T) (
	*MailboxAppearancePrefsHandler,
	*ThemeBootstrapHandler,
	*stubMailboxSelfSettingsStore,
	*mockAppearanceStore,
	*stubThemeMemStore,
	*theme.Service,
) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinDefault(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinDefault: %v", err)
	}

	oceanArchive := buildTestSkinArchive(t, "ocean-skin", "acme", map[string]string{
		"--um-ground": "#0b192c",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), oceanArchive, false); err != nil {
		t.Fatalf("InstallPackage ocean: %v", err)
	}

	sunsetArchive := buildTestSkinArchive(t, "sunset-skin", "acme", map[string]string{
		"--um-ground": "#3a1c1a",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), sunsetArchive, false); err != nil {
		t.Fatalf("InstallPackage sunset: %v", err)
	}

	appArchive := buildTestAppThemeArchive(t, "custom-app", "acme", priv)
	if _, err := tSvc.InstallPackage(context.Background(), appArchive, false); err != nil {
		t.Fatalf("InstallPackage custom-app: %v", err)
	}

	incompatArchive := buildTestSkinArchive(t, "broken-skin", "acme", map[string]string{
		"--um-ground": "#000000",
	}, priv)
	if _, err := tSvc.InstallPackage(context.Background(), incompatArchive, false); err != nil {
		t.Fatalf("InstallPackage broken: %v", err)
	}
	if _, err := tStore.SetThemeCompatState(context.Background(), "broken-skin", theme.StatusDisabledIncompatible, nil, "1.0.0", false); err != nil {
		t.Fatalf("SetThemeCompatState: %v", err)
	}

	dom10 := int64(10)
	if err := tSvc.AssignTheme(context.Background(), theme.ScopeDomain, &dom10, "ocean-skin"); err != nil {
		t.Fatalf("AssignTheme: %v", err)
	}

	sStore := newStubMailboxSelfSettingsStore()
	aStore := newMockAppearanceStore()
	dResolver := &stubThemeDomainResolver{mailboxDomainID: 10, mailboxDomain: "example.com"}

	prefsHandler := &MailboxAppearancePrefsHandler{
		SettingsStore:   sStore,
		Themes:          tSvc,
		ThemeStore:      tStore,
		AppearanceStore: aStore,
		DomainResolver:  dResolver,
	}
	bootstrapHandler := &ThemeBootstrapHandler{
		Themes:          tSvc,
		ThemeStore:      tStore,
		AppearanceStore: aStore,
		SettingsStore:   sStore,
		DomainResolver:  dResolver,
	}
	return prefsHandler, bootstrapHandler, sStore, aStore, tStore, tSvc
}

func newMailboxAppearanceRouter(prefsHandler *MailboxAppearancePrefsHandler, bootstrapHandler *ThemeBootstrapHandler) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 42,
			Address:   "alice@example.com",
		})
		c.Next()
	})
	r.GET("/api/v1/mailbox/preferences/appearance", prefsHandler.Get)
	r.PUT("/api/v1/mailbox/preferences/appearance", prefsHandler.Put)
	if bootstrapHandler != nil {
		r.GET("/api/v1/mailbox/theme/bootstrap", bootstrapHandler.GetMailboxBootstrap)
	}
	return r
}

func TestMailboxAppearancePrefs_GetAndPutPreservesExistingKeys(t *testing.T) {
	prefsH, _, sStore, aStore, _, _ := setupAppearancePrefsTestEnv(t)

	// Seed existing mailbox_settings.preferences with unrelated keys.
	sStore.settings["1:42"] = MailboxSettings{
		DisplayName: "Alice",
		Preferences: json.RawMessage(`{"allow_all_remote_images":true,"custom_flag":"keep-me"}`),
		Version:     3,
	}

	dom10 := int64(10)
	enabled := true
	if _, err := aStore.SaveAppearanceDraft(context.Background(), theme.ScopeDomain, &dom10, nil, nil, &enabled, []string{"ocean-skin", "sunset-skin"}, false); err != nil {
		t.Fatalf("SaveAppearanceDraft: %v", err)
	}
	if _, err := aStore.PublishAppearance(context.Background(), theme.ScopeDomain, &dom10, 1, 1); err != nil {
		t.Fatalf("PublishAppearance: %v", err)
	}

	r := newMailboxAppearanceRouter(prefsH, nil)

	// Initial GET returns empty appearance prefs and existing version.
	getReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/preferences/appearance", nil)
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET expected 200, got %d body=%s", getRec.Code, getRec.Body.String())
	}
	var getBody struct {
		Preferences theme.UserAppearancePrefs `json:"preferences"`
		Version     int64                     `json:"version"`
	}
	if err := json.Unmarshal(getRec.Body.Bytes(), &getBody); err != nil {
		t.Fatalf("unmarshal GET: %v", err)
	}
	if getBody.Version != 3 || getBody.Preferences.ThemeID != "" {
		t.Fatalf("unexpected initial GET body: %+v", getBody)
	}

	// PUT valid appearance prefs.
	putBody := `{"theme_id":"sunset-skin","theme_mode":"dark","density":"comfortable","split_mode":"horizontal","mail_paper_light":true}`
	putReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d body=%s", putRec.Code, putRec.Body.String())
	}
	var putResp struct {
		Preferences theme.UserAppearancePrefs `json:"preferences"`
		Version     int64                     `json:"version"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &putResp); err != nil {
		t.Fatalf("unmarshal PUT: %v", err)
	}
	if putResp.Version != 4 || putResp.Preferences.ThemeID != "sunset-skin" || putResp.Preferences.ThemeMode != "dark" || putResp.Preferences.Density != "comfortable" || putResp.Preferences.SplitMode != "horizontal" || putResp.Preferences.MailPaperLight == nil || !*putResp.Preferences.MailPaperLight {
		t.Fatalf("unexpected PUT response: %+v", putResp)
	}

	// Verify unrelated keys in mailbox_settings.preferences are preserved.
	saved, err := sStore.Settings(context.Background(), 1, 42)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}
	var rawPrefs map[string]any
	if err := json.Unmarshal(saved.Preferences, &rawPrefs); err != nil {
		t.Fatalf("unmarshal saved preferences: %v", err)
	}
	if rawPrefs["allow_all_remote_images"] != true || rawPrefs["custom_flag"] != "keep-me" {
		t.Fatalf("existing keys were clobbered: %+v", rawPrefs)
	}
	if _, hasAppearance := rawPrefs["appearance"]; !hasAppearance {
		t.Fatalf("expected appearance key in preferences: %+v", rawPrefs)
	}
}

func TestMailboxAppearancePrefs_RejectsStructuralKeys(t *testing.T) {
	prefsH, _, _, _, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, nil)

	for _, payload := range []string{
		`{"layout":{"sidebar":"rail"}}`,
		`{"sidebar":"rail"}`,
		`{"radius":"rounded"}`,
		`{"font_stack":"serif"}`,
	} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("payload %s: expected 400, got %d body=%s", payload, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "APPEARANCE_STRUCTURAL_OVERRIDE_FORBIDDEN") {
			t.Fatalf("payload %s: expected APPEARANCE_STRUCTURAL_OVERRIDE_FORBIDDEN, got %s", payload, rec.Body.String())
		}
	}
}

func TestMailboxAppearancePrefs_UserChoiceValidation(t *testing.T) {
	prefsH, _, _, aStore, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, nil)
	dom10 := int64(10)

	// 1. user_choice_enabled == false -> reject non-empty theme_id, allow empty theme_id.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_id":"sunset-skin"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "APPEARANCE_USER_CHOICE_FORBIDDEN") {
		t.Fatalf("expected 403 APPEARANCE_USER_CHOICE_FORBIDDEN when disabled, got %d %s", rec.Code, rec.Body.String())
	}

	reqEmpty := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_id":"","density":"compact"}`))
	reqEmpty.Header.Set("Content-Type", "application/json")
	recEmpty := httptest.NewRecorder()
	r.ServeHTTP(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty theme_id, got %d %s", recEmpty.Code, recEmpty.Body.String())
	}

	// Enable user choice with ocean-skin, custom-app (app type), and broken-skin (incompatible).
	enabled := true
	if _, err := aStore.SaveAppearanceDraft(context.Background(), theme.ScopeDomain, &dom10, nil, nil, &enabled, []string{"ocean-skin", "custom-app", "broken-skin"}, false); err != nil {
		t.Fatalf("SaveAppearanceDraft: %v", err)
	}
	if _, err := aStore.PublishAppearance(context.Background(), theme.ScopeDomain, &dom10, 1, 1); err != nil {
		t.Fatalf("PublishAppearance: %v", err)
	}

	// Compatible app theme in allowlist should now be accepted.
	reqApp := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_id":"custom-app"}`))
	reqApp.Header.Set("Content-Type", "application/json")
	recApp := httptest.NewRecorder()
	r.ServeHTTP(recApp, reqApp)
	if recApp.Code != http.StatusOK {
		t.Fatalf("expected 200 for compatible custom-app, got %d %s", recApp.Code, recApp.Body.String())
	}

	for _, forbiddenID := range []string{"sunset-skin", "broken-skin", "nonexistent-skin"} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_id":"`+forbiddenID+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "APPEARANCE_USER_CHOICE_FORBIDDEN") {
			t.Fatalf("theme_id %s: expected 403 APPEARANCE_USER_CHOICE_FORBIDDEN, got %d %s", forbiddenID, rec.Code, rec.Body.String())
		}
	}
}

func TestMailboxAppearancePrefs_ColorModeLocked(t *testing.T) {
	prefsH, _, _, aStore, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, nil)
	dom10 := int64(10)

	locked := true
	if _, err := aStore.SaveAppearanceDraft(context.Background(), theme.ScopeDomain, &dom10, nil, nil, nil, nil, false); err != nil {
		t.Fatalf("SaveAppearanceDraft: %v", err)
	}
	if _, err := aStore.SaveThemeOptionsDraft(context.Background(), theme.ScopeDomain, &dom10, "ocean-skin", theme.ThemeOptionsPayload{
		ColorModeDefault: "dark",
		ColorModeLocked:  &locked,
	}); err != nil {
		t.Fatalf("SaveThemeOptionsDraft: %v", err)
	}
	if _, err := aStore.PublishAppearance(context.Background(), theme.ScopeDomain, &dom10, 1, 1); err != nil {
		t.Fatalf("PublishAppearance: %v", err)
	}

	// Trying to set theme_mode="light" when locked to "dark" -> 403 APPEARANCE_COLOR_MODE_LOCKED.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_mode":"light"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "APPEARANCE_COLOR_MODE_LOCKED") {
		t.Fatalf("expected 403 APPEARANCE_COLOR_MODE_LOCKED, got %d %s", rec.Code, rec.Body.String())
	}

	// Setting theme_mode="dark" (matching color_mode_default) -> 200 OK.
	reqOK := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_mode":"dark"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	recOK := httptest.NewRecorder()
	r.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 when theme_mode matches locked default, got %d %s", recOK.Code, recOK.Body.String())
	}
}

func TestGetMailboxBootstrap_AppliesUserSelectedSkin(t *testing.T) {
	prefsH, bootstrapH, _, aStore, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, bootstrapH)
	dom10 := int64(10)

	enabled := true
	if _, err := aStore.SaveAppearanceDraft(context.Background(), theme.ScopeDomain, &dom10, nil, nil, &enabled, []string{"ocean-skin", "sunset-skin", "custom-app"}, false); err != nil {
		t.Fatalf("SaveAppearanceDraft: %v", err)
	}
	if _, err := aStore.PublishAppearance(context.Background(), theme.ScopeDomain, &dom10, 1, 1); err != nil {
		t.Fatalf("PublishAppearance: %v", err)
	}

	// User selects sunset-skin.
	putReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"theme_id":"sunset-skin","density":"comfortable"}`))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	r.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT expected 200, got %d %s", putRec.Code, putRec.Body.String())
	}

	// Bootstrap should now serve sunset-skin and its tokens, plus user_choice and user_preferences.
	bootReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap", nil)
	bootRec := httptest.NewRecorder()
	r.ServeHTTP(bootRec, bootReq)
	if bootRec.Code != http.StatusOK {
		t.Fatalf("GET bootstrap expected 200, got %d %s", bootRec.Code, bootRec.Body.String())
	}

	var body struct {
		Theme      theme.ResolvedTheme `json:"theme"`
		UserChoice struct {
			Enabled         bool                  `json:"enabled"`
			AllowedThemeIDs []string              `json:"allowed_theme_ids"`
			AllowedThemes   []UserChoiceThemeItem `json:"allowed_themes"`
			SelectedThemeID string                `json:"selected_theme_id"`
		} `json:"user_choice"`
		UserPreferences theme.UserAppearancePrefs `json:"user_preferences"`
	}
	if err := json.Unmarshal(bootRec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if body.Theme.ID != "sunset-skin" {
		t.Fatalf("expected resolved theme sunset-skin, got %s", body.Theme.ID)
	}
	var tokens theme.ThemeTokens
	if err := json.Unmarshal(body.Theme.Tokens, &tokens); err != nil || tokens.Light["--um-ground"] != "#3a1c1a" {
		t.Fatalf("expected sunset-skin tokens, got %s", string(body.Theme.Tokens))
	}
	if !body.UserChoice.Enabled || body.UserChoice.SelectedThemeID != "sunset-skin" {
		t.Fatalf("unexpected user_choice: %+v", body.UserChoice)
	}
	if len(body.UserChoice.AllowedThemes) != 3 {
		t.Fatalf("expected 3 allowed compatible themes, got %+v", body.UserChoice.AllowedThemes)
	}
	if body.UserPreferences.ThemeID != "sunset-skin" || body.UserPreferences.Density != "comfortable" {
		t.Fatalf("unexpected user_preferences: %+v", body.UserPreferences)
	}

	// Verify split_mode: "none" is accepted and persisted.
	noneReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"split_mode":"none"}`))
	noneReq.Header.Set("Content-Type", "application/json")
	noneRec := httptest.NewRecorder()
	r.ServeHTTP(noneRec, noneReq)
	if noneRec.Code != http.StatusOK {
		t.Fatalf("PUT split_mode=none = %d: %s", noneRec.Code, noneRec.Body.String())
	}
	var noneResp struct {
		Preferences theme.UserAppearancePrefs `json:"preferences"`
	}
	if err := json.Unmarshal(noneRec.Body.Bytes(), &noneResp); err != nil {
		t.Fatalf("unmarshal split_mode=none: %v", err)
	}
	if noneResp.Preferences.SplitMode != "none" {
		t.Fatalf("expected split_mode=none, got %q", noneResp.Preferences.SplitMode)
	}
}

func TestAppearancePrefs_HomeWidgetsSizeAndConfig(t *testing.T) {
	prefsH, _, _, _, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, nil)

	payload := `{
		"home_widgets": [
			{"id": "core:inbox_summary", "enabled": true, "order": 1, "size": "2x1", "config": {"limit": 5, "folder": "INBOX"}},
			{"id": "plugin:urmail-ai:digest", "enabled": false, "order": 2, "size": "1x1", "config": {"tone": "concise"}}
		]
	}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Preferences MailboxAppearancePrefs `json:"preferences"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Preferences.HomeWidgets) != 2 {
		t.Fatalf("expected 2 widgets, got %+v", resp.Preferences.HomeWidgets)
	}
	if resp.Preferences.HomeWidgets[0].Size != "2x1" || resp.Preferences.HomeWidgets[0].Config["folder"] != "INBOX" {
		t.Fatalf("unexpected first widget: %+v", resp.Preferences.HomeWidgets[0])
	}
	if resp.Preferences.HomeWidgets[1].ID != "plugin:urmail-ai:digest" || resp.Preferences.HomeWidgets[1].Size != "1x1" {
		t.Fatalf("unexpected second widget: %+v", resp.Preferences.HomeWidgets[1])
	}

	// Invalid size is rejected.
	badSizeReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"home_widgets":[{"id":"core:inbox","enabled":true,"order":1,"size":"3x1"}]}`))
	badSizeReq.Header.Set("Content-Type", "application/json")
	badSizeRec := httptest.NewRecorder()
	r.ServeHTTP(badSizeRec, badSizeReq)
	if badSizeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid size, got %d", badSizeRec.Code)
	}

	// Config > 8 KiB is rejected.
	oversize := strings.Repeat("a", 9*1024)
	badCfgReq := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(`{"home_widgets":[{"id":"core:inbox","enabled":true,"order":1,"config":{"blob":"`+oversize+`"}}]}`))
	badCfgReq.Header.Set("Content-Type", "application/json")
	badCfgRec := httptest.NewRecorder()
	r.ServeHTTP(badCfgRec, badCfgReq)
	if badCfgRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for oversized config, got %d", badCfgRec.Code)
	}
}

func TestForcedBaseWithAllowedSupplement(t *testing.T) {
	prefs, bootstrap, _, settings, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefs, bootstrap)
	ctx := context.Background()
	domain := int64(10)
	forced := false
	base := "ocean-skin"
	if _, err := settings.SaveAppearanceDraft(ctx, theme.ScopeDomain, &domain, &base, nil, &forced, []string{highContrastSupplementID, "sunset-skin"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.PublishAppearance(ctx, theme.ScopeDomain, &domain, 1, 1); err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	const prefPath = "/api/v1/mailbox/preferences/appearance"
	do("PUT", prefPath, `{"theme_id":"sunset-skin"}`, 403)
	do("PUT", prefPath, `{"supplement_theme_ids":["sunset-skin"]}`, 403)
	do("PUT", prefPath, `{"supplement_theme_ids":["builtin-high-contrast"]}`, 200)
	read := func() (string, string, []string) {
		raw := do("GET", "/api/v1/mailbox/theme/bootstrap", "", 200)
		var b struct {
			Theme struct {
				ID     string `json:"id"`
				Tokens struct {
					Light map[string]string `json:"light"`
				} `json:"tokens"`
			} `json:"theme"`
			Choice struct {
				Enabled  bool     `json:"enabled"`
				Selected []string `json:"selected_supplement_ids"`
			} `json:"user_choice"`
		}
		if err := json.Unmarshal(raw, &b); err != nil || b.Choice.Enabled {
			t.Fatalf("forced base response %s: %v", raw, err)
		}
		return b.Theme.ID, b.Theme.Tokens.Light["--um-ink"], b.Choice.Selected
	}
	id, ink, selected := read()
	if id != base || ink != "#000000" || len(selected) != 1 || selected[0] != highContrastSupplementID {
		t.Fatalf("combined base=%s ink=%s selected=%v", id, ink, selected)
	}
	do("PUT", prefPath, `{"supplement_theme_ids":[]}`, 200)
	id, _, selected = read()
	if id != base || len(selected) != 0 {
		t.Fatalf("cleared supplement base=%s selected=%v", id, selected)
	}
	do("PUT", prefPath, `{"supplement_theme_ids":["builtin-high-contrast"]}`, 200)
	if _, err := settings.SaveAppearanceDraft(ctx, theme.ScopeDomain, &domain, nil, nil, nil, []string{"sunset-skin"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.PublishAppearance(ctx, theme.ScopeDomain, &domain, 2, 1); err != nil {
		t.Fatal(err)
	}
	id, ink, selected = read()
	if id != base || ink == "#000000" || len(selected) != 0 {
		t.Fatalf("revoked supplement base=%s ink=%s selected=%v", id, ink, selected)
	}
	do("PUT", prefPath, `{"supplement_theme_ids":["builtin-high-contrast"]}`, 403)
}
