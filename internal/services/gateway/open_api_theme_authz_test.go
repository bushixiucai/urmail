package gateway

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func newThemeAuthzService(t *testing.T, active **principal.Principal) *Service {
	t.Helper()
	tStore := newMemThemeCompatStore()
	themeSvc := theme.NewService(tStore)
	if err := themeSvc.EnsureBuiltinDefault(context.Background()); err != nil {
		t.Fatalf("EnsureBuiltinDefault: %v", err)
	}
	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Themes:     themeSvc,
			ThemeStore: tStore,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return *active, nil
			},
			StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
				if tok == "valid-step-up" {
					return "totp", nil
				}
				return "", errors.New("invalid step-up")
			},
		},
	})
	if err != nil {
		t.Fatalf("gateway.New: %v", err)
	}
	return svc
}

func themeCall(svc *Service, method, path, body string, stepUp bool) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	if stepUp {
		req.Header.Set("X-UrMail-Step-Up", "valid-step-up")
	}
	w := httptest.NewRecorder()
	svc.Router().ServeHTTP(w, req)
	return w
}

func TestThemeMutationsRequireSuperAdminAndStepUp(t *testing.T) {
	var active *principal.Principal
	svc := newThemeAuthzService(t, &active)

	routes := []struct{ method, path, body string }{
		{http.MethodDelete, "/api/open/v1/themes/some-theme", ""},
		{http.MethodPost, "/api/open/v1/themes/some-theme/rollback", `{"version":"1.0.0"}`},
		{http.MethodPost, "/api/open/v1/themes/some-theme/auto-update", `{"auto_update":true}`},
	}

	// A delegated (non-super) admin with appearance:write is rejected even with a valid Step-Up.
	active = &principal.Principal{
		UserID: 2, TenantID: 1, Role: "platform_admin", IsSuperAdmin: false, DomainScope: "all",
		AuthType: principal.AuthTypeSession, Scopes: []string{"appearance:write", "plugins:write"},
	}
	for _, rt := range routes {
		if w := themeCall(svc, rt.method, rt.path, rt.body, true); w.Code != http.StatusForbidden {
			t.Errorf("non-super %s %s expected 403, got %d: %s", rt.method, rt.path, w.Code, w.Body.String())
		}
	}

	// A super admin without Step-Up is challenged.
	active = &principal.Principal{
		UserID: 1, TenantID: 1, Role: "platform_admin", IsSuperAdmin: true,
		AuthType: principal.AuthTypeSession, Scopes: []string{"appearance:write", "plugins:write"},
	}
	for _, rt := range routes {
		if w := themeCall(svc, rt.method, rt.path, rt.body, false); w.Code != http.StatusUnauthorized {
			t.Errorf("super admin without step-up %s %s expected 401, got %d: %s", rt.method, rt.path, w.Code, w.Body.String())
		}
	}
}

func TestThemeAssignScopeIsDefaultDeny(t *testing.T) {
	var active *principal.Principal
	svc := newThemeAuthzService(t, &active)

	// An unknown domain-scope value must never be treated as "all".
	active = &principal.Principal{
		UserID: 3, TenantID: 1, Role: "platform_admin", IsSuperAdmin: false, DomainScope: "weird",
		AllowedDomainIDs: []int64{10}, AuthType: principal.AuthTypeSession, Scopes: []string{"appearance:write"},
	}
	for _, body := range []string{`{"scope":"platform"}`, `{"scope":"domain","domain_id":99}`} {
		if w := themeCall(svc, http.MethodPost, "/api/open/v1/themes/builtin-default/assign", body, true); w.Code != http.StatusForbidden {
			t.Errorf("weird scope assign %s expected 403, got %d: %s", body, w.Code, w.Body.String())
		}
	}
	if w := themeCall(svc, http.MethodPost, "/api/open/v1/themes/builtin-default/assign", `{"scope":"domain","domain_id":10}`, true); w.Code != http.StatusOK {
		t.Errorf("allow-listed domain assign expected 200, got %d: %s", w.Code, w.Body.String())
	}
}
