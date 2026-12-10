package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func appearanceReq(r http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func superAdmin() *middleware.AdminAccess {
	return &middleware.AdminAccess{IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll,
		Permissions: []string{rbac.PermAppearanceRead, rbac.PermAppearanceWrite}}
}

func seedCodeBearingTheme(tStore *stubThemeMemStore) {
	tStore.themes["esm-theme"] = theme.ThemeRecord{
		ID: "esm-theme", ActiveVersion: "1.0.0", Status: theme.StatusRunning,
		Manifest: theme.ThemeManifest{
			ID: "esm-theme", Version: "1.0.0",
			Compatibility: &theme.ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*", UIContract: 1},
			Frontend:      &theme.ThemeFrontendManifest{Entry: "dist/theme.mjs"},
		},
	}
}

func TestAppearancePublish_CodeBearingThemeRequiresStepUp(t *testing.T) {
	h, _, tStore := newAppearanceTestHandler(t)
	seedCodeBearingTheme(tStore)
	r := newAppearanceTestRouter(h, superAdmin())

	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"esm-theme"}`); w.Code != http.StatusOK {
		t.Fatalf("draft = %d: %s", w.Code, w.Body.String())
	}

	publish := func(body string, headers ...string) *httptest.ResponseRecorder {
		return appearanceReq(r, http.MethodPost, "/api/v1/console/appearance/publish", body, headers...)
	}
	if w := publish(`{"scope":"platform","expected_revision":1}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "STEP_UP_REQUIRED") {
		t.Fatalf("missing step-up must be rejected, got %d %s", w.Code, w.Body.String())
	}
	if w := publish(`{"scope":"platform","expected_revision":1,"step_up_token":"forged"}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "STEP_UP_INVALID") {
		t.Fatalf("invalid step-up must be rejected, got %d %s", w.Code, w.Body.String())
	}
	if w := publish(`{"scope":"platform","expected_revision":1}`, "X-UrMail-Step-Up", "forged"); w.Code != http.StatusForbidden {
		t.Fatalf("invalid header step-up must be rejected, got %d", w.Code)
	}
	if w := publish(`{"scope":"platform","expected_revision":1,"step_up_token":"valid-step-up"}`); w.Code != http.StatusOK {
		t.Fatalf("valid step-up must publish, got %d %s", w.Code, w.Body.String())
	}
}

func TestAppearancePublish_SuppliedStepUpTokenIsAlwaysVerified(t *testing.T) {
	h, _, _ := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, superAdmin())
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"nordic-skin"}`); w.Code != http.StatusOK {
		t.Fatalf("draft = %d", w.Code)
	}
	// A skin theme does not need step-up, but a forged token must not be silently ignored.
	if w := appearanceReq(r, http.MethodPost, "/api/v1/console/appearance/publish", `{"scope":"platform","expected_revision":1,"step_up_token":"forged"}`); w.Code != http.StatusForbidden {
		t.Fatalf("forged token on skin publish must be rejected, got %d", w.Code)
	}
}

func TestAppearance_DomainAdminCannotTouchPlatformOrOtherDomains(t *testing.T) {
	h, _, _ := newAppearanceTestHandler(t)
	for name, access := range map[string]*middleware.AdminAccess{
		"selected scope": {DomainScope: rbac.DomainScopeSelected, AllowedDomainIDs: []int64{10}, Permissions: []string{rbac.PermAppearanceWrite}},
		"unknown scope":  {DomainScope: "weird", AllowedDomainIDs: []int64{10}, Permissions: []string{rbac.PermAppearanceWrite}},
	} {
		r := newAppearanceTestRouter(h, access)
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","identity_draft":{"site_name":"x"}}`},
			{http.MethodPost, "/api/v1/console/appearance/publish", `{"scope":"platform","expected_revision":1,"step_up_token":"valid-step-up"}`},
			{http.MethodPost, "/api/v1/console/appearance/discard", `{"scope":"platform"}`},
			{http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"domain","domain_id":20,"identity_draft":{"site_name":"x"}}`},
			{http.MethodPost, "/api/v1/console/appearance/publish", `{"scope":"domain","domain_id":20,"expected_revision":1,"step_up_token":"valid-step-up"}`},
			{http.MethodPost, "/api/v1/console/appearance/reset-inheritance", `{"domain_id":20,"keys":[]}`},
			{http.MethodDelete, "/api/v1/console/appearance/migration-reports", ``},
		} {
			if w := appearanceReq(r, tc.method, tc.path, tc.body); w.Code != http.StatusForbidden {
				t.Errorf("%s: %s %s expected 403, got %d: %s", name, tc.method, tc.path, w.Code, w.Body.String())
			}
		}
	}
}

func TestAppearanceSaveDraft_DedupesIDsRejectsLegacyAliasAndCorrupt(t *testing.T) {
	h, aStore, tStore := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, superAdmin())

	w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft",
		`{"scope":"platform","theme_id":"builtin-default","user_choice_theme_ids":["builtin-default","builtin-default","nordic-skin"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("builtin id must be accepted, got %d: %s", w.Code, w.Body.String())
	}
	// The retired builtin-vellum alias is no longer rewritten (migration 0210
	// normalized stored rows), so it is an unknown theme like any other.
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"builtin-vellum"}`); w.Code == http.StatusOK {
		t.Fatalf("legacy builtin-vellum alias must not be accepted, got %d: %s", w.Code, w.Body.String())
	}
	saved, err := aStore.GetAppearanceSettings(context.Background(), theme.ScopePlatform, nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved.DraftThemeID == nil || *saved.DraftThemeID != theme.BuiltinDefaultID {
		t.Fatalf("draft theme must be normalized to %s, got %v", theme.BuiltinDefaultID, saved.DraftThemeID)
	}
	if len(saved.UserChoiceThemeIDs) != 2 || saved.UserChoiceThemeIDs[0] != theme.BuiltinDefaultID || saved.UserChoiceThemeIDs[1] != "nordic-skin" {
		t.Fatalf("user choice ids must be de-duplicated, got %v", saved.UserChoiceThemeIDs)
	}

	rec := tStore.themes["nordic-skin"]
	rec.Status = theme.StatusDisabledCorrupt
	tStore.themes["nordic-skin"] = rec
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"nordic-skin"}`); w.Code != http.StatusConflict {
		t.Fatalf("corrupt theme must not be selectable, got %d", w.Code)
	}
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","user_choice_theme_ids":["nordic-skin"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("corrupt theme must not be user-choice selectable, got %d", w.Code)
	}
}

func TestAppearanceSaveDraft_OptionsValidatedAgainstManifest(t *testing.T) {
	h, _, tStore := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, superAdmin())
	tStore.themes["opt-theme"] = theme.ThemeRecord{
		ID: "opt-theme", ActiveVersion: "1.0.0", Status: theme.StatusRunning,
		Manifest: theme.ThemeManifest{
			ID: "opt-theme", Version: "1.0.0",
			Compatibility: &theme.ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*", UIContract: 1},
			ConfigSchema:  []byte(`{"type":"object","properties":{"accent":{"type":"string"}}}`),
		},
	}
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft",
		`{"scope":"platform","theme_id":"opt-theme","options_draft":{"custom":{"accent":7}}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("custom option of wrong type must be rejected, got %d: %s", w.Code, w.Body.String())
	}
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft",
		`{"scope":"platform","theme_id":"opt-theme","options_draft":{"custom":{"accent":"teal"}}}`); w.Code != http.StatusOK {
		t.Fatalf("well-typed custom option must be accepted, got %d: %s", w.Code, w.Body.String())
	}
}

// failingGetThemeStore wraps a theme.Store and fails GetTheme on demand.
type failingGetThemeStore struct {
	theme.Store
	err error
}

func (s *failingGetThemeStore) GetTheme(ctx context.Context, id string) (theme.ThemeRecord, error) {
	if s.err != nil {
		return theme.ThemeRecord{}, s.err
	}
	return s.Store.GetTheme(ctx, id)
}

// Publish must fail closed: when the theme to publish cannot be inspected, the
// request is never published without Step-Up.
func TestAppearancePublish_LookupFailureFailsClosed(t *testing.T) {
	h, aStore, tStore := newAppearanceTestHandler(t)
	seedCodeBearingTheme(tStore)
	r := newAppearanceTestRouter(h, superAdmin())
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"esm-theme"}`); w.Code != http.StatusOK {
		t.Fatalf("draft = %d: %s", w.Code, w.Body.String())
	}
	publish := func(body string) *httptest.ResponseRecorder {
		return appearanceReq(r, http.MethodPost, "/api/v1/console/appearance/publish", body)
	}
	assertNotPublished := func(label string) {
		t.Helper()
		rec, err := aStore.GetAppearanceSettings(context.Background(), theme.ScopePlatform, nil)
		if err != nil {
			t.Fatal(err)
		}
		if rec.DraftThemeID == nil || rec.PublishedAt != nil {
			t.Fatalf("%s: settings must stay unpublished (draft=%v publishedAt=%v)", label, rec.DraftThemeID, rec.PublishedAt)
		}
	}

	// 1. Transient lookup failure (database error): 503, nothing published, even
	// with a valid Step-Up token (the theme could not be classified).
	failing := &failingGetThemeStore{Store: tStore, err: errors.New("connection reset")}
	h.Themes = theme.NewService(failing)
	h.ThemeStore = failing
	for _, body := range []string{
		`{"scope":"platform","expected_revision":1}`,
		`{"scope":"platform","expected_revision":1,"step_up_token":"valid-step-up"}`,
	} {
		w := publish(body)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "THEME_LOOKUP_FAILED") {
			t.Fatalf("lookup failure must fail closed with 503, got %d %s", w.Code, w.Body.String())
		}
		assertNotPublished("lookup error")
	}

	// 2. Theme row vanished (ErrThemeNotFound): treated as code-bearing, so Step-Up is required.
	failing.err = theme.ErrThemeNotFound
	if w := publish(`{"scope":"platform","expected_revision":1}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "STEP_UP_REQUIRED") {
		t.Fatalf("missing theme without Step-Up must be refused, got %d %s", w.Code, w.Body.String())
	}
	assertNotPublished("theme not found")
	if w := publish(`{"scope":"platform","expected_revision":1,"step_up_token":"forged"}`); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "STEP_UP_INVALID") {
		t.Fatalf("forged Step-Up must be refused, got %d %s", w.Code, w.Body.String())
	}
	assertNotPublished("theme not found + forged step-up")

	// 3. Recovery: with the lookup healthy again the normal rules apply.
	failing.err = nil
	if w := publish(`{"scope":"platform","expected_revision":1,"step_up_token":"valid-step-up"}`); w.Code != http.StatusOK {
		t.Fatalf("valid Step-Up must publish once lookups work, got %d %s", w.Code, w.Body.String())
	}
}
