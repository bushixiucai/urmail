package handlers

import (
	"context"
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

func TestAppearancePublish_SuppliedStepUpTokenIsAlwaysVerified(t *testing.T) {
	h, _ := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, superAdmin())
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"builtin-default"}`); w.Code != http.StatusOK {
		t.Fatalf("draft = %d: %s", w.Code, w.Body.String())
	}
	// A forged step-up token must never be silently ignored.
	if w := appearanceReq(r, http.MethodPost, "/api/v1/console/appearance/publish", `{"scope":"platform","expected_revision":1,"step_up_token":"forged"}`); w.Code != http.StatusForbidden {
		t.Fatalf("forged token on publish must be rejected, got %d", w.Code)
	}
	if w := appearanceReq(r, http.MethodPost, "/api/v1/console/appearance/publish", `{"scope":"platform","expected_revision":1,"step_up_token":"valid-step-up"}`); w.Code != http.StatusOK {
		t.Fatalf("valid token on publish must succeed, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAppearance_DomainAdminCannotTouchPlatformOrOtherDomains(t *testing.T) {
	h, _ := newAppearanceTestHandler(t)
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

func TestAppearanceSaveDraft_DedupesIDsAndRejectsUnknownThemes(t *testing.T) {
	h, aStore := newAppearanceTestHandler(t)
	r := newAppearanceTestRouter(h, superAdmin())

	w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft",
		`{"scope":"platform","theme_id":"builtin-default","user_choice_theme_ids":["builtin-default","builtin-default","builtin-high-contrast"]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("builtin ids must be accepted, got %d: %s", w.Code, w.Body.String())
	}
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"builtin-vellum"}`); w.Code == http.StatusOK {
		t.Fatalf("legacy builtin-vellum alias must not be accepted, got %d: %s", w.Code, w.Body.String())
	}
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","theme_id":"builtin-high-contrast"}`); w.Code != http.StatusConflict {
		t.Fatalf("supplement theme must not be base theme, got %d: %s", w.Code, w.Body.String())
	}
	if w := appearanceReq(r, http.MethodPut, "/api/v1/console/appearance/draft", `{"scope":"platform","user_choice_theme_ids":["external-skin"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown external theme must not be user-choice selectable, got %d", w.Code)
	}
	saved, err := aStore.GetAppearanceSettings(context.Background(), theme.ScopePlatform, nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved.DraftThemeID == nil || *saved.DraftThemeID != theme.BuiltinDefaultID {
		t.Fatalf("draft theme must be %s, got %v", theme.BuiltinDefaultID, saved.DraftThemeID)
	}
	if len(saved.UserChoiceThemeIDs) != 2 || saved.UserChoiceThemeIDs[0] != theme.BuiltinDefaultID || saved.UserChoiceThemeIDs[1] != theme.BuiltinHighContrastID {
		t.Fatalf("user choice ids must be de-duplicated, got %v", saved.UserChoiceThemeIDs)
	}
}
