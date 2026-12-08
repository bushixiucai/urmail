package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

type mockAppearanceStore struct {
	mu       sync.Mutex
	settings map[string]theme.AppearanceSettingsRecord
	options  map[string]theme.ThemeOptionsRecord
	assets   map[string]theme.AppearanceAssetRecord
	reports  []theme.AppearanceMigrationReport
}

func newMockAppearanceStore() *mockAppearanceStore {
	return &mockAppearanceStore{
		settings: make(map[string]theme.AppearanceSettingsRecord),
		options:  make(map[string]theme.ThemeOptionsRecord),
		assets:   make(map[string]theme.AppearanceAssetRecord),
	}
}

func appearanceSettingsKey(scope string, domainID *int64) string {
	if scope == theme.ScopePlatform || domainID == nil {
		return "platform"
	}
	return fmt.Sprintf("domain:%d", *domainID)
}

func themeOptionsKey(scope string, domainID *int64, themeID string) string {
	return appearanceSettingsKey(scope, domainID) + ":" + themeID
}

func (m *mockAppearanceStore) GetAppearanceSettings(_ context.Context, scope string, domainID *int64) (theme.AppearanceSettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.settings[appearanceSettingsKey(scope, domainID)]
	if !ok {
		return theme.AppearanceSettingsRecord{}, theme.ErrThemeNotFound
	}
	return rec, nil
}

func (m *mockAppearanceStore) SaveAppearanceDraft(
	_ context.Context,
	scope string,
	domainID *int64,
	draftThemeID *string,
	identityDraft *theme.SiteIdentity,
	userChoiceEnabled *bool,
	userChoiceThemeIDs []string,
) (theme.AppearanceSettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := appearanceSettingsKey(scope, domainID)
	rec, ok := m.settings[k]
	if !ok {
		rec = theme.AppearanceSettingsRecord{
			ID:                 1,
			Scope:              scope,
			DomainID:           domainID,
			ThemeID:            theme.BuiltinVellumID,
			UserChoiceThemeIDs: []string{},
			Revision:           1,
		}
	}
	if draftThemeID != nil {
		v := *draftThemeID
		rec.DraftThemeID = &v
	}
	if identityDraft != nil {
		clean, err := theme.ValidateSiteIdentity(*identityDraft)
		if err != nil {
			return theme.AppearanceSettingsRecord{}, err
		}
		rec.IdentityDraft = &clean
	}
	if userChoiceEnabled != nil {
		rec.UserChoiceEnabled = *userChoiceEnabled
	}
	if userChoiceThemeIDs != nil {
		rec.UserChoiceThemeIDs = slices.Clone(userChoiceThemeIDs)
	}
	rec.UpdatedAt = time.Now().UTC()
	m.settings[k] = rec
	return rec, nil
}

func (m *mockAppearanceStore) PublishAppearance(_ context.Context, scope string, domainID *int64, expectedRevision int64, actorID int64) (theme.AppearanceSettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := appearanceSettingsKey(scope, domainID)
	rec, ok := m.settings[k]
	if !ok {
		return theme.AppearanceSettingsRecord{}, theme.ErrRevisionConflict
	}
	if expectedRevision > 0 && rec.Revision != expectedRevision {
		return theme.AppearanceSettingsRecord{}, theme.ErrRevisionConflict
	}
	if rec.DraftThemeID != nil {
		rec.ThemeID = *rec.DraftThemeID
		rec.DraftThemeID = nil
	}
	if rec.IdentityDraft != nil {
		rec.Identity = *rec.IdentityDraft
		rec.IdentityDraft = nil
	}
	rec.Revision++
	now := time.Now().UTC()
	rec.PublishedAt = &now
	rec.PublishedBy = &actorID
	rec.UpdatedAt = now
	m.settings[k] = rec

	prefix := appearanceSettingsKey(scope, domainID) + ":"
	for okKey, optRec := range m.options {
		if strings.HasPrefix(okKey, prefix) && optRec.OptionsDraft != nil {
			optRec.Options = *optRec.OptionsDraft
			optRec.OptionsDraft = nil
			optRec.Revision++
			optRec.UpdatedAt = now
			m.options[okKey] = optRec
		}
	}
	return rec, nil
}

func (m *mockAppearanceStore) DiscardAppearanceDraft(_ context.Context, scope string, domainID *int64) (theme.AppearanceSettingsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := appearanceSettingsKey(scope, domainID)
	rec, ok := m.settings[k]
	if !ok {
		return theme.AppearanceSettingsRecord{}, theme.ErrThemeNotFound
	}
	rec.DraftThemeID = nil
	rec.IdentityDraft = nil
	rec.UpdatedAt = time.Now().UTC()
	m.settings[k] = rec
	return rec, nil
}

func (m *mockAppearanceStore) ResetDomainInheritance(_ context.Context, domainID int64, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if domainID <= 0 {
		return theme.ErrInvalidScope
	}
	k := appearanceSettingsKey(theme.ScopeDomain, &domainID)
	if len(keys) == 0 {
		delete(m.settings, k)
		prefix := k + ":"
		for okKey := range m.options {
			if strings.HasPrefix(okKey, prefix) {
				delete(m.options, okKey)
			}
		}
		return nil
	}
	for _, key := range keys {
		switch key {
		case "theme_id":
			delete(m.settings, k)
		case "options":
			prefix := k + ":"
			for okKey := range m.options {
				if strings.HasPrefix(okKey, prefix) {
					delete(m.options, okKey)
				}
			}
		default:
			if rec, ok := m.settings[k]; ok {
				if key == "site_name" {
					rec.Identity.SiteName = ""
				}
				m.settings[k] = rec
			}
		}
	}
	return nil
}

func (m *mockAppearanceStore) GetThemeOptions(_ context.Context, scope string, domainID *int64, themeID string) (theme.ThemeOptionsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.options[themeOptionsKey(scope, domainID, themeID)]
	if !ok {
		return theme.ThemeOptionsRecord{Scope: scope, DomainID: domainID, ThemeID: themeID}, nil
	}
	return rec, nil
}

func (m *mockAppearanceStore) SaveThemeOptionsDraft(_ context.Context, scope string, domainID *int64, themeID string, opts theme.ThemeOptionsPayload) (theme.ThemeOptionsRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	clean, err := theme.ValidateThemeOptions(opts)
	if err != nil {
		return theme.ThemeOptionsRecord{}, err
	}
	k := themeOptionsKey(scope, domainID, themeID)
	rec, ok := m.options[k]
	if !ok {
		rec = theme.ThemeOptionsRecord{
			ID:       1,
			Scope:    scope,
			DomainID: domainID,
			ThemeID:  themeID,
			Revision: 1,
		}
	}
	rec.OptionsDraft = &clean
	rec.UpdatedAt = time.Now().UTC()
	m.options[k] = rec
	return rec, nil
}

func (m *mockAppearanceStore) SaveAppearanceAsset(_ context.Context, asset theme.AppearanceAssetRecord) (theme.AppearanceAssetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	asset.CreatedAt = time.Now().UTC()
	m.assets[asset.SHA256] = asset
	return asset, nil
}

func (m *mockAppearanceStore) GetAppearanceAsset(_ context.Context, sha256Hex string) (theme.AppearanceAssetRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	asset, ok := m.assets[sha256Hex]
	if !ok {
		return theme.AppearanceAssetRecord{}, theme.ErrAssetRecordMissing
	}
	return asset, nil
}

func (m *mockAppearanceStore) ListAppearanceMigrationReports(_ context.Context) ([]theme.AppearanceMigrationReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.reports), nil
}

func (m *mockAppearanceStore) DeleteAppearanceMigrationReport(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id <= 0 {
		m.reports = nil
		return nil
	}
	filtered := make([]theme.AppearanceMigrationReport, 0, len(m.reports))
	for _, r := range m.reports {
		if r.ID != id {
			filtered = append(filtered, r)
		}
	}
	m.reports = filtered
	return nil
}

func newAppearanceTestRouter(h *AppearanceHandler, access *middleware.AdminAccess) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(42))
		if access != nil {
			c.Set(middleware.ContextAdminAccess, access)
		}
		c.Next()
	})
	v1 := r.Group("/api/v1")
	v1.GET("/appearance/assets/:sha256", h.GetAsset)
	v1.GET("/console/appearance/themes", h.ListThemes)
	v1.GET("/console/appearance/settings", h.GetSettings)
	v1.PUT("/console/appearance/draft", h.SaveDraft)
	v1.POST("/console/appearance/publish", h.Publish)
	v1.POST("/console/appearance/discard", h.DiscardDraft)
	v1.POST("/console/appearance/reset-inheritance", h.ResetInheritance)
	v1.POST("/console/appearance/assets", h.UploadAsset)
	v1.GET("/console/appearance/migration-reports", h.ListMigrationReports)
	v1.DELETE("/console/appearance/migration-reports", h.DismissMigrationReport)
	v1.DELETE("/console/appearance/migration-reports/:id", h.DismissMigrationReport)
	return r
}

func newAppearanceTestHandler(t *testing.T) (*AppearanceHandler, *mockAppearanceStore, *stubThemeMemStore) {
	t.Helper()
	aStore := newMockAppearanceStore()
	tStore := newStubThemeMemStore()
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinThemes(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Seed an app theme and a custom skin theme.
	tStore.themes["nordic-skin"] = theme.ThemeRecord{
		ID:            "nordic-skin",
		ThemeType:     theme.ThemeTypeSkin,
		ActiveVersion: "1.0.0",
		Status:        theme.StatusRunning,
		IsBuiltin:     true,
		Manifest:      theme.ThemeManifest{ID: "nordic-skin", ThemeType: theme.ThemeTypeSkin, Version: "1.0.0"},
	}
	tStore.themes["custom-app"] = theme.ThemeRecord{
		ID:            "custom-app",
		ThemeType:     theme.ThemeTypeApp,
		ActiveVersion: "1.0.0",
		Status:        theme.StatusRunning,
		IsBuiltin:     true,
		Manifest:      theme.ThemeManifest{ID: "custom-app", ThemeType: theme.ThemeTypeApp, Version: "1.0.0"},
	}

	h := &AppearanceHandler{
		Themes:     tSvc,
		Store:      aStore,
		ThemeStore: tStore,
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok == "valid-step-up" {
				return "totp", nil
			}
			return "", errors.New("invalid step-up")
		},
	}
	return h, aStore, tStore
}

func TestAppearanceSettingsDraftPublishAndConflict(t *testing.T) {
	h, _, _ := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, &middleware.AdminAccess{
		IsSuperAdmin: true,
		DomainScope:  rbac.DomainScopeAll,
		Permissions:  []string{rbac.PermAppearanceRead, rbac.PermAppearanceWrite},
	})

	// 1. Initial GET settings returns defaults.
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/console/appearance/settings?scope=platform", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings = %d: %s", w.Code, w.Body.String())
	}

	// 2. PUT draft with identity + options + skin theme.
	draftBody := `{
		"scope": "platform",
		"theme_id": "nordic-skin",
		"identity_draft": {"site_name": "Acme Mail", "primary_color_light": "#1e40af"},
		"options_draft": {"radius": "rounded", "layout": {"sidebar": "rail"}},
		"user_choice_enabled": true,
		"user_choice_theme_ids": ["builtin-vellum", "nordic-skin"]
	}`
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/console/appearance/draft", strings.NewReader(draftBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT draft = %d: %s", w.Code, w.Body.String())
	}

	// 3. Publish skin theme without step-up -> succeeds.
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/publish", strings.NewReader(`{"scope":"platform","expected_revision":1}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST publish skin = %d: %s", w.Code, w.Body.String())
	}
	var pubResp struct {
		Settings theme.AppearanceSettingsRecord `json:"settings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pubResp); err != nil {
		t.Fatal(err)
	}
	if pubResp.Settings.ThemeID != "nordic-skin" || pubResp.Settings.Identity.SiteName != "Acme Mail" || pubResp.Settings.Revision != 2 {
		t.Fatalf("unexpected published settings: %+v", pubResp.Settings)
	}

	// 4. Stale expected_revision -> 409 CONFLICT.
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/publish", strings.NewReader(`{"scope":"platform","expected_revision":1}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 on revision conflict, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAppearanceAppThemeRequiresStepUp(t *testing.T) {
	h, _, _ := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, &middleware.AdminAccess{
		IsSuperAdmin: true,
		DomainScope:  rbac.DomainScopeAll,
		Permissions:  []string{rbac.PermAppearanceRead, rbac.PermAppearanceWrite},
	})

	// Save draft selecting an app theme.
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/console/appearance/draft", strings.NewReader(`{"scope":"platform","theme_id":"custom-app"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT draft = %d: %s", w.Code, w.Body.String())
	}

	// Publish without step-up -> 403 STEP_UP_REQUIRED.
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/publish", strings.NewReader(`{"scope":"platform","expected_revision":1}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without step-up, got %d: %s", w.Code, w.Body.String())
	}

	// Publish with valid X-Step-Up-Token -> 200 OK.
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/publish", strings.NewReader(`{"scope":"platform","expected_revision":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Step-Up-Token", "valid-step-up")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid step-up, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAppearanceDomainScopeAuthorizationAndReset(t *testing.T) {
	h, _, _ := newAppearanceTestHandler(t)
	restricted := &middleware.AdminAccess{
		IsSuperAdmin:     false,
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10},
		Permissions:      []string{rbac.PermAppearanceRead, rbac.PermAppearanceWrite},
	}
	r := newAppearanceTestRouter(h, restricted)

	// 1. Restricted admin denied 403 on platform draft.
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/console/appearance/draft", strings.NewReader(`{"scope":"platform","identity_draft":{"site_name":"Nope"}}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on platform draft for restricted admin, got %d", w.Code)
	}

	// 2. Restricted admin denied 403 on unauthorized domain_id=20 (GET and PUT).
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/console/appearance/settings?scope=domain&domain_id=20", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on unauthorized domain GET, got %d", w.Code)
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/console/appearance/draft", strings.NewReader(`{"scope":"domain","domain_id":20,"identity_draft":{"site_name":"Nope"}}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on unauthorized domain PUT, got %d", w.Code)
	}

	// 3. Allowed domain_id=10 succeeds for draft, publish, and reset-inheritance.
	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/api/v1/console/appearance/draft", strings.NewReader(`{"scope":"domain","domain_id":10,"identity_draft":{"site_name":"Domain Ten"}}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on allowed domain PUT, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/publish", strings.NewReader(`{"scope":"domain","domain_id":10,"expected_revision":1}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on allowed domain publish, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/reset-inheritance", strings.NewReader(`{"domain_id":10,"keys":[]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on reset-inheritance, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAppearanceAssetsSVGRejectedPNGServedWithSandboxHeaders(t *testing.T) {
	h, _, _ := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, &middleware.AdminAccess{
		IsSuperAdmin: true,
		DomainScope:  rbac.DomainScopeAll,
		Permissions:  []string{rbac.PermAppearanceRead, rbac.PermAppearanceWrite},
	})

	upload := func(filename string, content []byte) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
		_ = mw.Close()

		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/console/appearance/assets", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		r.ServeHTTP(w, req)
		return w
	}

	// 1. SVG rejected 400.
	wSVG := upload("logo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	if wSVG.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for SVG upload, got %d: %s", wSVG.Code, wSVG.Body.String())
	}

	// 2. Valid 1x1 PNG accepted and served with nosniff + sandbox CSP.
	validPNG := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	wPNG := upload("logo.png", validPNG)
	if wPNG.Code != http.StatusOK {
		t.Fatalf("expected 200 for PNG upload, got %d: %s", wPNG.Code, wPNG.Body.String())
	}
	var upResp struct {
		SHA256 string `json:"sha256"`
		MIME   string `json:"mime"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(wPNG.Body.Bytes(), &upResp); err != nil {
		t.Fatal(err)
	}
	if upResp.MIME != "image/png" || !strings.HasPrefix(upResp.URL, "/api/v1/appearance/assets/") {
		t.Fatalf("unexpected upload response: %+v", upResp)
	}

	// Fetch uploaded asset.
	wGet := httptest.NewRecorder()
	reqGet := httptest.NewRequestWithContext(context.Background(), http.MethodGet, upResp.URL, nil)
	r.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET asset = %d: %s", wGet.Code, wGet.Body.String())
	}
	if wGet.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header: %q", wGet.Header().Get("X-Content-Type-Options"))
	}
	if wGet.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("unexpected CSP header: %q", wGet.Header().Get("Content-Security-Policy"))
	}
	if !bytes.Equal(wGet.Body.Bytes(), validPNG) {
		t.Fatal("served asset bytes mismatch")
	}
}

func TestAppearanceDismissMigrationReports(t *testing.T) {
	h, aStore, _ := newAppearanceTestHandler(t)
	aStore.reports = []theme.AppearanceMigrationReport{
		{ID: 1, BrandSlug: "urmail", BrandName: "urMail", Reason: "no_matching_domain"},
		{ID: 2, BrandSlug: "corp", BrandName: "Corp", Reason: "ambiguous_multiple_domains"},
	}

	// Restricted admin cannot dismiss platform migration reports.
	rRestricted := newAppearanceTestRouter(h, &middleware.AdminAccess{
		IsSuperAdmin:     false,
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{1},
	})
	w403 := httptest.NewRecorder()
	rRestricted.ServeHTTP(w403, httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/v1/console/appearance/migration-reports/1", nil))
	if w403.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for restricted admin, got %d", w403.Code)
	}

	// Super admin can dismiss single report and all reports.
	rSuper := newAppearanceTestRouter(h, &middleware.AdminAccess{IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
	wOne := httptest.NewRecorder()
	rSuper.ServeHTTP(wOne, httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/v1/console/appearance/migration-reports/1", nil))
	if wOne.Code != http.StatusOK {
		t.Fatalf("expected 200 for single dismiss, got %d", wOne.Code)
	}
	if len(aStore.reports) != 1 || aStore.reports[0].ID != 2 {
		t.Fatalf("expected only report 2 left, got %+v", aStore.reports)
	}

	wAll := httptest.NewRecorder()
	rSuper.ServeHTTP(wAll, httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/v1/console/appearance/migration-reports", nil))
	if wAll.Code != http.StatusOK || len(aStore.reports) != 0 {
		t.Fatalf("expected all reports cleared, code=%d len=%d", wAll.Code, len(aStore.reports))
	}
}

func TestAppearanceGetSettingsThemeIDQueryAndTokens(t *testing.T) {
	h, aStore, tStore := newAppearanceTestHandler(t)
	// Add a custom skin with manifest default_options.
	tStore.themes["nordic-skin"] = theme.ThemeRecord{
		ID:            "nordic-skin",
		ThemeType:     theme.ThemeTypeSkin,
		ActiveVersion: "1.0.0",
		Status:        theme.StatusRunning,
		Manifest: theme.ThemeManifest{
			SchemaVersion: 1,
			Kind:          "theme",
			ThemeType:     theme.ThemeTypeSkin,
			ID:            "nordic-skin",
			Version:       "1.0.0",
			DefaultOptions: map[string]any{
				"color_mode_default": "light",
				"radius":             "rounded",
			},
		},
	}
	_, _ = aStore.SaveAppearanceDraft(context.Background(), theme.ScopePlatform, nil, nil, nil, nil, nil)
	_, _ = aStore.SaveThemeOptionsDraft(context.Background(), theme.ScopePlatform, nil, "nordic-skin", theme.ThemeOptionsPayload{
		FontStack: "sans",
	})
	_, _ = aStore.PublishAppearance(context.Background(), theme.ScopePlatform, nil, 0, 1)

	r := newAppearanceTestRouter(h, &middleware.AdminAccess{
		IsSuperAdmin: true,
		DomainScope:  rbac.DomainScopeAll,
		Permissions:  []string{rbac.PermAppearanceRead},
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/console/appearance/settings?scope=platform&theme_id=nordic-skin", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings?theme_id=nordic-skin = %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Tokens    json.RawMessage `json:"tokens"`
		Effective struct {
			ThemeID string                    `json:"theme_id"`
			Options theme.ThemeOptionsPayload `json:"options"`
			Tokens  json.RawMessage           `json:"tokens"`
		} `json:"effective"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Effective.ThemeID != "nordic-skin" {
		t.Fatalf("expected effective.theme_id=nordic-skin, got %q", resp.Effective.ThemeID)
	}
	if resp.Effective.Options.ColorModeDefault != "light" || resp.Effective.Options.Radius != "rounded" || resp.Effective.Options.FontStack != "sans" {
		t.Fatalf("expected manifest default_options merged with platform options, got %+v", resp.Effective.Options)
	}
	if len(resp.Tokens) == 0 || len(resp.Effective.Tokens) == 0 {
		t.Fatalf("expected normalized tokens in response, got top=%s eff=%s", string(resp.Tokens), string(resp.Effective.Tokens))
	}
}
