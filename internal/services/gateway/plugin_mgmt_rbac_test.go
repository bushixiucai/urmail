package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// M8: plugin lifecycle mutations that change what code or permissions run on the
// platform are restricted to a super admin. Disable stays available to a normal
// admin so an incident can still be contained without Step-Up.
func TestPluginLifecycleRequiresSuperAdmin(t *testing.T) {
	store := &compatMemPluginStore{
		memPluginStore: &memPluginStore{
			tenants: make(map[string]plugin.TenantPluginRecord),
			plugins: map[string]plugin.PluginRecord{
				"headless": {
					ID: "headless", Version: "1.0.0", ActiveVersion: "1.0.0",
					Status: plugin.StatusReadyToRestore, Enabled: false, ApprovedByOperator: true,
					ApprovedScopes: []string{"ops:read"},
					Manifest: plugin.Manifest{
						SchemaVersion: 4, ID: "headless", Version: "1.0.0",
						Scopes:        []string{"ops:read"},
						Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
					},
				},
				"with-ui": {
					ID: "with-ui", Version: "1.0.0", ActiveVersion: "1.0.0",
					Status: plugin.StatusStopped, Enabled: false, ApprovedByOperator: false,
					Manifest: plugin.Manifest{
						SchemaVersion: 4, ID: "with-ui", Version: "1.0.0",
						Scopes:        []string{"ops:read"},
						Frontend:      &plugin.FrontendManifest{Entry: "dist/index.mjs"},
						Routes:        []plugin.RouteManifest{{Path: "/app", Kind: plugin.RouteKindStatic}},
						Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
					},
				},
				"running": {
					ID: "running", Version: "1.0.0", ActiveVersion: "1.0.0",
					Status: plugin.StatusRunning, Enabled: true, ApprovedByOperator: true,
					Manifest: plugin.Manifest{
						SchemaVersion: 4, ID: "running", Version: "1.0.0",
						Scopes:        []string{"ops:read"},
						Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0", HostABI: "^2.0.0", HostAPI: "^1.0.0", UrmailVersion: "^1.0.0"},
					},
				},
			},
		},
		packages:       make(map[string][]plugin.PackageRecord),
		publishers:     make(map[string]plugin.TrustedPublisherRecord),
		safeModeStages: make(map[string]plugin.HookStageSafeModeRecord),
	}
	pluginSvc, err := plugin.NewService(store, memPluginBinder{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	tStore := newMemThemeCompatStore()
	themeSvc := theme.NewService(tStore)

	var active *principal.Principal
	svc, err := New(Options{
		CoreVersion: "1.0.0",
		OpenAPI: &OpenAPIDeps{
			Plugins: pluginSvc,
			Themes:  themeSvc,
			SessionResolver: func(_ context.Context, _ *http.Request) (*principal.Principal, error) {
				return active, nil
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

	call := func(method, path, body string, stepUp bool) *httptest.ResponseRecorder {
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

	superOnly := []struct{ method, path, body string }{
		{http.MethodPost, "/api/open/v1/plugins/with-ui/enable", `{"approved_scopes":["ops:read"]}`},
		{http.MethodPost, "/api/open/v1/plugins/headless/restore", `{}`},
		{http.MethodPost, "/api/open/v1/plugins/with-ui/approve", `{"enabled":true,"approved_scopes":["ops:read"]}`},
		{http.MethodPost, "/api/open/v1/plugins/running/rollback", `{"version":"1.0.0"}`},
		{http.MethodDelete, "/api/open/v1/plugins/running", `{}`},
		{http.MethodPost, "/api/open/v1/plugins/catalog-sources", `{"name":"x","index_url":"https://example/index.json","publisher":"p","public_key_b64":"QQ=="}`},
		{http.MethodDelete, "/api/open/v1/plugins/catalog-sources/1", `{}`},
		{http.MethodPost, "/api/open/v1/plugins/running/auto-update", `{"auto_update":true}`},
		{http.MethodPut, "/api/open/v1/plugins/running/domain-scope", `{"domain_scope":"all"}`},
	}

	// A normal platform admin (not super) is rejected even with a valid Step-Up.
	active = &principal.Principal{
		UserID: 2, TenantID: 1, Role: "platform_admin", IsSuperAdmin: false, DomainScope: "all",
		AuthType: principal.AuthTypeSession, Scopes: []string{"plugins:read", "plugins:write"},
	}
	for _, rt := range superOnly {
		if w := call(rt.method, rt.path, rt.body, true); w.Code != http.StatusForbidden {
			t.Errorf("non-super %s %s expected 403 FORBIDDEN, got %d: %s", rt.method, rt.path, w.Code, w.Body.String())
		}
	}
	// Disable stays available to a normal admin and does not require Step-Up.
	if w := call(http.MethodPost, "/api/open/v1/plugins/running/disable", `{}`, false); w.Code != http.StatusOK {
		t.Fatalf("disable by normal admin expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// Super admin without Step-Up is challenged on the gated mutations.
	active = &principal.Principal{
		UserID: 1, TenantID: 1, Role: "platform_admin", IsSuperAdmin: true,
		AuthType: principal.AuthTypeSession, Scopes: []string{"plugins:read", "plugins:write"},
	}
	for _, rt := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/open/v1/plugins/with-ui/enable", `{"approved_scopes":["ops:read"]}`},
		{http.MethodPost, "/api/open/v1/plugins/with-ui/approve", `{"enabled":true}`},
		{http.MethodPost, "/api/open/v1/plugins/running/auto-update", `{"auto_update":true}`},
		{http.MethodPut, "/api/open/v1/plugins/running/domain-scope", `{"domain_scope":"all"}`},
	} {
		w := call(rt.method, rt.path, rt.body, false)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("super without step-up %s %s expected 401 STEP_UP_REQUIRED, got %d: %s", rt.method, rt.path, w.Code, w.Body.String())
			continue
		}
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body["code"] != "STEP_UP_REQUIRED" {
			t.Errorf("%s %s expected code STEP_UP_REQUIRED, got %v", rt.method, rt.path, body["code"])
		}
	}

	// A headless ready_to_restore plugin can be restored by a super admin without Step-Up.
	if w := call(http.MethodPost, "/api/open/v1/plugins/headless/restore", `{}`, false); w.Code != http.StatusOK {
		t.Fatalf("headless restore without step-up expected 200, got %d: %s", w.Code, w.Body.String())
	}
	// A plugin with a frontend entry / static route always needs Step-Up on restore.
	store.plugins["with-ui"] = plugin.PluginRecord{
		ID: "with-ui", Version: "1.0.0", ActiveVersion: "1.0.0", Status: plugin.StatusReadyToRestore,
		Enabled: false, ApprovedByOperator: true, ApprovedScopes: []string{"ops:read"},
		Manifest: store.plugins["with-ui"].Manifest,
	}
	if w := call(http.MethodPost, "/api/open/v1/plugins/with-ui/restore", `{}`, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("UI plugin restore without step-up expected 401, got %d: %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPost, "/api/open/v1/plugins/with-ui/restore", `{}`, true); w.Code != http.StatusOK {
		t.Fatalf("UI plugin restore with step-up expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

// M10a: isSelectedDomainAdmin is the single definition of "domain-restricted" used by
// every domain-scoped handler and by themeAssignAllowed. A Role=super_admin principal
// (even without the IsSuperAdmin flag) is never restricted; an empty DomainScope means all domains.
func TestDomainScopeAuthzUnifiesWithThemeAssign(t *testing.T) {
	cases := []struct {
		name       string
		p          principal.Principal
		wantSelect bool
		wantAssign bool
	}{
		{"flag super admin", principal.Principal{IsSuperAdmin: true, DomainScope: "selected", AllowedDomainIDs: []int64{1}}, false, true},
		{"role super_admin", principal.Principal{Role: "super_admin", DomainScope: "selected", AllowedDomainIDs: []int64{1}}, false, true},
		{"empty domain scope = all", principal.Principal{Role: "platform_admin", DomainScope: ""}, false, true},
		{"explicit all", principal.Principal{Role: "platform_admin", DomainScope: "all"}, false, true},
		{"selected with allow-list", principal.Principal{Role: "platform_admin", DomainScope: "selected", AllowedDomainIDs: []int64{7}}, true, true},
		{"unknown scope fails closed", principal.Principal{Role: "platform_admin", DomainScope: "weird", AllowedDomainIDs: []int64{7}}, true, true},
		{"selected without the domain", principal.Principal{Role: "platform_admin", DomainScope: "selected", AllowedDomainIDs: []int64{1}}, true, false},
	}
	domainID := int64(7)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSelectedDomainAdmin(tc.p); got != tc.wantSelect {
				t.Fatalf("isSelectedDomainAdmin = %v, want %v", got, tc.wantSelect)
			}
			if got := themeAssignAllowed(tc.p, theme.ScopeDomain, &domainID); got != tc.wantAssign {
				t.Fatalf("themeAssignAllowed = %v, want %v", got, tc.wantAssign)
			}
			// Platform scope is never available to a domain-restricted principal.
			if isSelectedDomainAdmin(tc.p) && themeAssignAllowed(tc.p, theme.ScopePlatform, nil) {
				t.Fatal("a domain-restricted principal must not assign at platform scope")
			}
		})
	}
}
