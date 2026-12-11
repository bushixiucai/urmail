package handlers

import (
	"context"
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

func setupAppearancePrefsTestEnv(t *testing.T) (
	*MailboxAppearancePrefsHandler,
	*ThemeBootstrapHandler,
	*stubMailboxSelfSettingsStore,
	*mockAppearanceStore,
) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	sStore := newStubMailboxSelfSettingsStore()
	aStore := newMockAppearanceStore()
	domResolver := &stubThemeDomainResolver{
		mailboxDomainID: 10,
		mailboxDomain:   "example.test",
	}

	prefsH := &MailboxAppearancePrefsHandler{
		SettingsStore:   sStore,
		AppearanceStore: aStore,
		DomainResolver:  domResolver,
	}
	bootH := &ThemeBootstrapHandler{
		AppearanceStore: aStore,
		SettingsStore:   sStore,
		DomainResolver:  domResolver,
	}
	return prefsH, bootH, sStore, aStore
}

func newMailboxAppearanceRouter(prefsH *MailboxAppearancePrefsHandler, bootH *ThemeBootstrapHandler) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 42,
			Address:   "alice@example.test",
		})
		c.Next()
	})
	if prefsH != nil {
		r.GET("/api/v1/mailbox/preferences/appearance", prefsH.Get)
		r.PUT("/api/v1/mailbox/preferences/appearance", prefsH.Put)
		r.PATCH("/api/v1/mailbox/preferences/appearance", prefsH.Patch)
	}
	if bootH != nil {
		r.GET("/api/v1/mailbox/theme/bootstrap", bootH.GetMailboxBootstrap)
	}
	return r
}

func TestMailboxAppearancePrefs_GetAndPutPreservesExistingKeys(t *testing.T) {
	prefsH, _, sStore, _ := setupAppearancePrefsTestEnv(t)

	sStore.settings["1:42"] = MailboxSettings{
		DisplayName: "Alice",
		Preferences: json.RawMessage(`{"allow_all_remote_images":true,"custom_flag":"keep-me"}`),
		Version:     3,
	}

	r := newMailboxAppearanceRouter(prefsH, nil)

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

	// PUT valid appearance prefs (legacy theme_id is ignored/cleared).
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
	if putResp.Version != 4 || putResp.Preferences.ThemeID != "" || putResp.Preferences.ThemeMode != "dark" || putResp.Preferences.Density != "comfortable" || putResp.Preferences.SplitMode != "horizontal" || putResp.Preferences.MailPaperLight == nil || !*putResp.Preferences.MailPaperLight {
		t.Fatalf("unexpected PUT response: %+v", putResp)
	}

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
	prefsH, _, _, _ := setupAppearancePrefsTestEnv(t)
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

func TestMailboxAppearancePrefs_SupplementValidationAndBootstrap(t *testing.T) {
	prefsH, bootH, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, bootH)

	// External supplement is rejected with 403.
	reqBad := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance",
		strings.NewReader(`{"supplement_theme_ids":["external-supp"]}`))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-builtin supplement, got %d body=%s", wBad.Code, wBad.Body.String())
	}

	// builtin-high-contrast supplement is accepted and applied in bootstrap tokens.
	reqOK := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance",
		strings.NewReader(`{"supplement_theme_ids":["builtin-high-contrast"]}`))
	reqOK.Header.Set("Content-Type", "application/json")
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for builtin-high-contrast, got %d body=%s", wOK.Code, wOK.Body.String())
	}

	reqBoot := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/theme/bootstrap", nil)
	wBoot := httptest.NewRecorder()
	r.ServeHTTP(wBoot, reqBoot)
	if wBoot.Code != http.StatusOK {
		t.Fatalf("bootstrap = %d: %s", wBoot.Code, wBoot.Body.String())
	}
	var boot struct {
		Theme      BootstrapThemePayload `json:"theme"`
		UserChoice struct {
			SelectedSupplementIDs []string `json:"selected_supplement_ids"`
		} `json:"user_choice"`
	}
	if err := json.Unmarshal(wBoot.Body.Bytes(), &boot); err != nil {
		t.Fatalf("unmarshal bootstrap: %v", err)
	}
	if !slices.Equal(boot.UserChoice.SelectedSupplementIDs, []string{theme.BuiltinHighContrastID}) {
		t.Fatalf("expected builtin-high-contrast in selected_supplement_ids, got %v", boot.UserChoice.SelectedSupplementIDs)
	}
	var tok theme.ThemeTokens
	if err := json.Unmarshal(boot.Theme.Tokens, &tok); err != nil {
		t.Fatalf("unmarshal tokens: %v", err)
	}
	if tok.Light["--um-ink"] != "#000000" || tok.Dark["--um-ink"] != "#ffffff" {
		t.Fatalf("expected high-contrast tokens applied, got light=%v dark=%v", tok.Light, tok.Dark)
	}
}

func TestMailboxAppearancePrefs_ColorModeLocked(t *testing.T) {
	prefsH, _, _, aStore := setupAppearancePrefsTestEnv(t)

	locked := true
	_, _ = aStore.SaveAppearanceDraft(context.Background(), theme.ScopePlatform, nil, nil, nil, nil, nil, false)
	_, _ = aStore.SaveThemeOptionsDraft(context.Background(), theme.ScopePlatform, nil, theme.BuiltinDefaultID, theme.ThemeOptionsPayload{
		ColorModeDefault: "light",
		ColorModeLocked:  &locked,
	})
	_, _ = aStore.PublishAppearance(context.Background(), theme.ScopePlatform, nil, 0, 1)

	r := newMailboxAppearanceRouter(prefsH, nil)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance",
		strings.NewReader(`{"theme_mode":"dark"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "APPEARANCE_COLOR_MODE_LOCKED") {
		t.Fatalf("expected 403 APPEARANCE_COLOR_MODE_LOCKED, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestAppearancePrefs_HomeWidgetsSizeAndConfig(t *testing.T) {
	prefsH, _, _, _ := setupAppearancePrefsTestEnv(t)
	r := newMailboxAppearanceRouter(prefsH, nil)

	body := `{"home_widgets":[{"id":"unread","enabled":true,"order":1,"size":"2x1","config":{"limit":5}}]}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT home_widgets = %d: %s", w.Code, w.Body.String())
	}

	badBody := `{"home_widgets":[{"id":"unread","enabled":true,"order":1,"size":"9x9"}]}`
	reqBad := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/mailbox/preferences/appearance", strings.NewReader(badBody))
	reqBad.Header.Set("Content-Type", "application/json")
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid widget size expected 400, got %d", wBad.Code)
	}
}
