package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubWorkspacePluginCatalogStore struct {
	plugins       map[string]plugin.PluginRecord
	domainAllowed map[string]map[int64]bool
	mailboxDomain int64
	mailboxDepts  []int64
	mailboxGroups []int64
}

func (s *stubWorkspacePluginCatalogStore) ListPlugins(_ context.Context) ([]plugin.PluginRecord, error) {
	out := make([]plugin.PluginRecord, 0, len(s.plugins))
	for _, rec := range s.plugins {
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b plugin.PluginRecord) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out, nil
}

func (s *stubWorkspacePluginCatalogStore) GetPlugin(_ context.Context, pluginID string) (plugin.PluginRecord, error) {
	rec, ok := s.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func (s *stubWorkspacePluginCatalogStore) IsPluginAllowedForDomain(_ context.Context, pluginID string, domainID int64) (bool, error) {
	if s.domainAllowed == nil {
		return true, nil
	}
	allowedMap, ok := s.domainAllowed[pluginID]
	if !ok {
		return true, nil
	}
	return allowedMap[domainID], nil
}

func (s *stubWorkspacePluginCatalogStore) ResolveMailboxOrgContext(_ context.Context, _, _ int64, _ string) (int64, []int64, []int64, error) {
	return s.mailboxDomain, slices.Clone(s.mailboxDepts), slices.Clone(s.mailboxGroups), nil
}

type stubWorkspaceAccessStore struct {
	policies map[string]plugin.VisibilityPolicy
	grants   map[int64]map[string]plugin.MailboxPluginGrant
}

func newStubWorkspaceAccessStore() *stubWorkspaceAccessStore {
	return &stubWorkspaceAccessStore{
		policies: make(map[string]plugin.VisibilityPolicy),
		grants:   make(map[int64]map[string]plugin.MailboxPluginGrant),
	}
}

func (s *stubWorkspaceAccessStore) GetVisibilityPolicy(_ context.Context, pluginID string) (plugin.VisibilityPolicy, error) {
	if p, ok := s.policies[pluginID]; ok {
		return p, nil
	}
	return plugin.VisibilityPolicy{
		PluginID:       pluginID,
		VisibilityMode: plugin.VisibilityAll,
		DomainIDs:      []int64{},
		DepartmentIDs:  []int64{},
		GroupIDs:       []int64{},
	}, nil
}

func (s *stubWorkspaceAccessStore) SetVisibilityPolicy(_ context.Context, policy plugin.VisibilityPolicy) (plugin.VisibilityPolicy, error) {
	if !plugin.IsValidVisibilityMode(policy.VisibilityMode) {
		return plugin.VisibilityPolicy{}, plugin.ErrInvalidVisibilityMode
	}
	saved := plugin.VisibilityPolicy{
		PluginID:       policy.PluginID,
		VisibilityMode: policy.VisibilityMode,
		DomainIDs:      nonNilInt64s(policy.DomainIDs),
		DepartmentIDs:  nonNilInt64s(policy.DepartmentIDs),
		GroupIDs:       nonNilInt64s(policy.GroupIDs),
		UpdatedAt:      time.Now().UTC(),
	}
	s.policies[policy.PluginID] = saved
	return saved, nil
}

func (s *stubWorkspaceAccessStore) ListMailboxGrants(_ context.Context, tenantID, mailboxID int64) ([]plugin.MailboxPluginGrant, error) {
	m := s.grants[mailboxID]
	out := make([]plugin.MailboxPluginGrant, 0, len(m))
	for _, g := range m {
		if g.TenantID == tenantID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *stubWorkspaceAccessStore) GrantScopes(_ context.Context, tenantID, mailboxID int64, pluginID string, scopes []string) (plugin.MailboxPluginGrant, error) {
	if s.grants[mailboxID] == nil {
		s.grants[mailboxID] = make(map[string]plugin.MailboxPluginGrant)
	}
	now := time.Now().UTC()
	g := plugin.MailboxPluginGrant{
		TenantID:         tenantID,
		MailboxID:        mailboxID,
		PluginID:         pluginID,
		AddedToWorkspace: true,
		GrantedScopes:    nonNilStrings(scopes),
		GrantedAt:        now,
		UpdatedAt:        now,
	}
	s.grants[mailboxID][pluginID] = g
	return g, nil
}

func (s *stubWorkspaceAccessStore) RevokeGrant(_ context.Context, _, mailboxID int64, pluginID string) error {
	if m := s.grants[mailboxID]; m != nil {
		if g, ok := m[pluginID]; ok {
			now := time.Now().UTC()
			g.AddedToWorkspace = false
			g.RevokedAt = &now
			g.UpdatedAt = now
			m[pluginID] = g
		}
	}
	return nil
}

func (s *stubWorkspaceAccessStore) HasDelegatedScopes(_ context.Context, _, mailboxID int64, pluginID string, requiredScopes []string) (bool, error) {
	if len(requiredScopes) == 0 {
		return true, nil
	}
	g, ok := s.grants[mailboxID][pluginID]
	if !ok || g.RevokedAt != nil || !g.AddedToWorkspace {
		return false, nil
	}
	for _, req := range requiredScopes {
		if !slices.Contains(g.GrantedScopes, req) {
			return false, nil
		}
	}
	return true, nil
}

func nonNilInt64s(in []int64) []int64 {
	if len(in) == 0 {
		return []int64{}
	}
	return slices.Clone(in)
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}

func TestWorkspacePluginsConsoleVisibilityRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	catalog := &stubWorkspacePluginCatalogStore{
		plugins: map[string]plugin.PluginRecord{
			"notes-ext": {ID: "notes-ext", Version: "1.0.0", Enabled: true, Status: plugin.StatusRunning},
		},
	}
	access := newStubWorkspaceAccessStore()
	h := &WorkspacePluginsHandler{
		PluginStore: catalog,
		AccessStore: access,
	}

	withPerms := func(perms ...string) gin.HandlerFunc {
		return func(c *gin.Context) {
			c.Set(middleware.ContextUserID, int64(1))
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
				UserID:      1,
				Permissions: perms,
			})
			c.Next()
		}
	}

	t.Run("enforces RBAC on GET and PUT visibility", func(t *testing.T) {
		r := gin.New()
		deniedGroup := r.Group("/denied", withPerms(rbac.PermMailboxesRead))
		h.RegisterConsoleRoutes(deniedGroup)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/denied/plugins/notes-ext/visibility", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without PermPluginsRead, got %d", rec.Code)
		}

		readOnlyGroup := r.Group("/ro", withPerms(rbac.PermPluginsRead))
		h.RegisterConsoleRoutes(readOnlyGroup)

		reqPutDenied := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPut,
			"/ro/plugins/notes-ext/visibility",
			bytes.NewBufferString(`{"visibility_mode":"all"}`),
		)
		reqPutDenied.Header.Set("Content-Type", "application/json")
		recPutDenied := httptest.NewRecorder()
		r.ServeHTTP(recPutDenied, reqPutDenied)
		if recPutDenied.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without PermPluginsWrite, got %d", recPutDenied.Code)
		}
	})

	t.Run("GET default, PUT update, GET updated, and validation errors", func(t *testing.T) {
		r := gin.New()
		adminGroup := r.Group("/console", withPerms(rbac.PermPluginsRead, rbac.PermPluginsWrite))
		h.RegisterConsoleRoutes(adminGroup)

		// Default policy
		reqGet := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/console/plugins/notes-ext/visibility", nil)
		recGet := httptest.NewRecorder()
		r.ServeHTTP(recGet, reqGet)
		if recGet.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", recGet.Code, recGet.Body.String())
		}
		var pol plugin.VisibilityPolicy
		if err := json.Unmarshal(recGet.Body.Bytes(), &pol); err != nil {
			t.Fatalf("decode policy: %v", err)
		}
		if pol.VisibilityMode != plugin.VisibilityAll {
			t.Fatalf("expected default visibility_mode=all, got %q", pol.VisibilityMode)
		}

		// Unknown plugin -> 404
		req404 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/console/plugins/missing/visibility", nil)
		rec404 := httptest.NewRecorder()
		r.ServeHTTP(rec404, req404)
		if rec404.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown plugin, got %d", rec404.Code)
		}

		// Invalid mode -> 400
		reqBad := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPut,
			"/console/plugins/notes-ext/visibility",
			bytes.NewBufferString(`{"visibility_mode":"invalid"}`),
		)
		reqBad.Header.Set("Content-Type", "application/json")
		recBad := httptest.NewRecorder()
		r.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid mode, got %d", recBad.Code)
		}

		// Valid PUT -> 200
		reqPut := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPut,
			"/console/plugins/notes-ext/visibility",
			bytes.NewBufferString(`{"visibility_mode":"custom","domain_ids":[10],"department_ids":[20],"group_ids":[30]}`),
		)
		reqPut.Header.Set("Content-Type", "application/json")
		recPut := httptest.NewRecorder()
		r.ServeHTTP(recPut, reqPut)
		if recPut.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", recPut.Code, recPut.Body.String())
		}
		if err := json.Unmarshal(recPut.Body.Bytes(), &pol); err != nil {
			t.Fatalf("decode put policy: %v", err)
		}
		if pol.VisibilityMode != plugin.VisibilityCustom || len(pol.DomainIDs) != 1 || pol.DomainIDs[0] != 10 {
			t.Fatalf("unexpected saved policy: %+v", pol)
		}
	})
}

func TestWorkspacePluginsMailboxRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	catalog := &stubWorkspacePluginCatalogStore{
		mailboxDomain: 10,
		mailboxDepts:  []int64{100},
		mailboxGroups: []int64{200},
		domainAllowed: map[string]map[int64]bool{
			"visible-app":   {10: true},
			"dept-app":      {10: true},
			"hidden-group":  {10: true},
			"domain-denied": {10: false},
		},
		plugins: map[string]plugin.PluginRecord{
			"visible-app": {
				ID:             "visible-app",
				Version:        "1.0.0",
				Enabled:        true,
				Status:         plugin.StatusRunning,
				ApprovedScopes: []string{"mail:read", "mail:send"},
				Manifest: plugin.Manifest{
					Name:            "Visible App",
					Publisher:       "urmail-official",
					Description:     "Visible workspace app",
					Provides:        []string{"ai.assistant@1"},
					DelegatedScopes: []string{"mail:read", "mail:send"},
				},
			},
			"dept-app": {
				ID:      "dept-app",
				Version: "2.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					Name: "Dept App",
				},
			},
			"hidden-group": {
				ID:      "hidden-group",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
			},
			"domain-denied": {
				ID:      "domain-denied",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
			},
			"stopped-app": {
				ID:      "stopped-app",
				Version: "1.0.0",
				Enabled: false,
				Status:  plugin.StatusStopped,
			},
		},
	}

	access := newStubWorkspaceAccessStore()
	access.policies["dept-app"] = plugin.VisibilityPolicy{
		PluginID:       "dept-app",
		VisibilityMode: plugin.VisibilityDepartments,
		DepartmentIDs:  []int64{100},
	}
	access.policies["hidden-group"] = plugin.VisibilityPolicy{
		PluginID:       "hidden-group",
		VisibilityMode: plugin.VisibilityGroups,
		GroupIDs:       []int64{999},
	}

	h := &WorkspacePluginsHandler{
		PluginStore: catalog,
		AccessStore: access,
	}

	rUnauth := gin.New()
	h.RegisterMailboxRoutes(rUnauth)

	rAuth := gin.New()
	authGrp := rAuth.Group("", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 7,
			Address:   "alice@example.com",
		})
		c.Next()
	})
	h.RegisterMailboxRoutes(authGrp)

	t.Run("requires mailbox session", func(t *testing.T) {
		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/workspace/apps"},
			{http.MethodPost, "/workspace/apps/visible-app/grant"},
			{http.MethodDelete, "/workspace/apps/visible-app/grant"},
		} {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			rec := httptest.NewRecorder()
			rUnauth.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s: expected 401, got %d", tc.method, tc.path, rec.Code)
			}
		}
	})

	t.Run("lists visible apps and tracks grant/consent lifecycle", func(t *testing.T) {
		// 1. Initial GET /workspace/apps
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil)
		rec := httptest.NewRecorder()
		rAuth.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		var listResp struct {
			Apps []WorkspaceAppItem `json:"apps"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode apps: %v", err)
		}
		if len(listResp.Apps) != 2 {
			t.Fatalf("expected 2 visible apps (dept-app, visible-app), got %d: %+v", len(listResp.Apps), listResp.Apps)
		}
		// Sorted by ID: dept-app, visible-app
		if listResp.Apps[0].ID != "dept-app" || listResp.Apps[0].PluginID != "dept-app" || listResp.Apps[0].NeedsConsent || listResp.Apps[0].Connected {
			t.Fatalf("unexpected dept-app item: %+v", listResp.Apps[0])
		}
		if listResp.Apps[1].ID != "visible-app" ||
			listResp.Apps[1].PluginID != "visible-app" ||
			listResp.Apps[1].Publisher != "urmail-official" ||
			listResp.Apps[1].Description != "Visible workspace app" ||
			!listResp.Apps[1].NeedsConsent ||
			listResp.Apps[1].AddedToWorkspace ||
			listResp.Apps[1].Connected {
			t.Fatalf("unexpected visible-app item before grant: %+v", listResp.Apps[1])
		}

		// 2. Reject undeclared scope in POST grant
		reqBadScope := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPost,
			"/workspace/apps/visible-app/grant",
			bytes.NewBufferString(`{"scopes":["mail:read","admin:all"]}`),
		)
		reqBadScope.Header.Set("Content-Type", "application/json")
		recBadScope := httptest.NewRecorder()
		rAuth.ServeHTTP(recBadScope, reqBadScope)
		if recBadScope.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for undeclared scope, got %d", recBadScope.Code)
		}

		// 2b. Reject scope declared in manifest but NOT approved by operator
		catalog.plugins["partial-app"] = plugin.PluginRecord{
			ID:             "partial-app",
			Version:        "1.0.0",
			Enabled:        true,
			Status:         plugin.StatusRunning,
			ApprovedScopes: []string{"mail:read"},
			Manifest: plugin.Manifest{
				Name:            "Partial App",
				DelegatedScopes: []string{"mail:read", "mail:send"},
			},
		}
		reqUnapprovedScope := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPost,
			"/workspace/apps/partial-app/grant",
			bytes.NewBufferString(`{"scopes":["mail:send"]}`),
		)
		reqUnapprovedScope.Header.Set("Content-Type", "application/json")
		recUnapprovedScope := httptest.NewRecorder()
		rAuth.ServeHTTP(recUnapprovedScope, reqUnapprovedScope)
		if recUnapprovedScope.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for unapproved scope, got %d body=%s", recUnapprovedScope.Code, recUnapprovedScope.Body.String())
		}
		delete(catalog.plugins, "partial-app")

		// 3. Reject hidden plugin in POST grant
		reqHidden := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPost,
			"/workspace/apps/hidden-group/grant",
			bytes.NewBufferString(`{"scopes":[]}`),
		)
		reqHidden.Header.Set("Content-Type", "application/json")
		recHidden := httptest.NewRecorder()
		rAuth.ServeHTTP(recHidden, reqHidden)
		if recHidden.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for hidden plugin, got %d", recHidden.Code)
		}

		// 4. Grant all delegated scopes
		reqGrant := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPost,
			"/workspace/apps/visible-app/grant",
			bytes.NewBufferString(`{"scopes":["mail:read","mail:send"]}`),
		)
		reqGrant.Header.Set("Content-Type", "application/json")
		recGrant := httptest.NewRecorder()
		rAuth.ServeHTTP(recGrant, reqGrant)
		if recGrant.Code != http.StatusOK {
			t.Fatalf("expected 200 on grant, got %d body=%s", recGrant.Code, recGrant.Body.String())
		}

		// 5. Verify GET /workspace/apps reflects granted state
		recAfterGrant := httptest.NewRecorder()
		rAuth.ServeHTTP(recAfterGrant, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil))
		if err := json.Unmarshal(recAfterGrant.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode apps after grant: %v", err)
		}
		if !listResp.Apps[1].AddedToWorkspace || !listResp.Apps[1].Connected || listResp.Apps[1].NeedsConsent || len(listResp.Apps[1].GrantedScopes) != 2 {
			t.Fatalf("expected granted visible-app without needs_consent, got %+v", listResp.Apps[1])
		}

		// 6. Revoke grant via DELETE
		reqDel := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/workspace/apps/visible-app/grant", nil)
		recDel := httptest.NewRecorder()
		rAuth.ServeHTTP(recDel, reqDel)
		if recDel.Code != http.StatusOK {
			t.Fatalf("expected 200 on revoke, got %d body=%s", recDel.Code, recDel.Body.String())
		}

		// 7. Verify GET /workspace/apps reflects revoked state
		recAfterRevoke := httptest.NewRecorder()
		rAuth.ServeHTTP(recAfterRevoke, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil))
		if err := json.Unmarshal(recAfterRevoke.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode apps after revoke: %v", err)
		}
		if listResp.Apps[1].AddedToWorkspace || !listResp.Apps[1].NeedsConsent || len(listResp.Apps[1].GrantedScopes) != 0 {
			t.Fatalf("expected revoked visible-app needing consent again, got %+v", listResp.Apps[1])
		}

		// 8. Grant without explicit scopes defaults to all declared delegated_scopes
		reqEmptyGrant := httptest.NewRequestWithContext(
			t.Context(),
			http.MethodPost,
			"/workspace/apps/visible-app/grant",
			bytes.NewBufferString(`{}`),
		)
		reqEmptyGrant.Header.Set("Content-Type", "application/json")
		recEmptyGrant := httptest.NewRecorder()
		rAuth.ServeHTTP(recEmptyGrant, reqEmptyGrant)
		if recEmptyGrant.Code != http.StatusOK {
			t.Fatalf("expected 200 on empty-body grant, got %d body=%s", recEmptyGrant.Code, recEmptyGrant.Body.String())
		}
		recAfterEmptyGrant := httptest.NewRecorder()
		rAuth.ServeHTTP(recAfterEmptyGrant, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil))
		if err := json.Unmarshal(recAfterEmptyGrant.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode apps after empty grant: %v", err)
		}
		if !listResp.Apps[1].AddedToWorkspace || listResp.Apps[1].NeedsConsent || len(listResp.Apps[1].GrantedScopes) != 2 {
			t.Fatalf("expected empty-body grant to satisfy all delegated_scopes, got %+v", listResp.Apps[1])
		}
	})
}

func TestWorkspaceAppsExposesManifestExtensions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	catalog := &stubWorkspacePluginCatalogStore{
		mailboxDomain: 10,
		plugins: map[string]plugin.PluginRecord{
			"ext-app": {
				ID:      "ext-app",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:                 "ext-app",
					Name:               "Ext App",
					Version:            "1.0.0",
					UserSettingsSchema: json.RawMessage(`{"type":"object"}`),
					ConsoleMenus: []plugin.ConsoleMenuManifest{
						{ID: "cm1", LabelKey: "k.cm1", Path: "/console/cm1"},
					},
				},
			},
		},
	}
	h := &WorkspacePluginsHandler{
		PluginStore: catalog,
		AccessStore: newStubWorkspaceAccessStore(),
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 101, Address: "u@example.com"})
		c.Next()
	})
	h.RegisterMailboxRoutes(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Apps []WorkspaceAppItem `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Apps) != 1 {
		t.Fatalf("expected 1 app, got %d", len(resp.Apps))
	}
	app := resp.Apps[0]
	if len(app.UserSettingsSchema) == 0 || len(app.ConsoleMenus) != 1 {
		t.Fatalf("expected user_settings_schema and console_menus in WorkspaceAppItem, got %+v", app)
	}
}

func TestWorkspaceAppsIconResolution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const wantTag = "0123456789abcdef"

	catalog := &stubWorkspacePluginCatalogStore{
		mailboxDomain: 10,
		plugins: map[string]plugin.PluginRecord{
			"app-svg": {
				ID:            "app-svg",
				Version:       "1.2.0",
				ActiveVersion: "1.1.0",
				ImageDigest:   digest,
				Enabled:       true,
				Status:        plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-svg",
					Name: "SVG App",
					Icon: "assets/logo.svg",
					Providers: &contracts.Providers{
						Navigation: []contracts.NavigationProvider{
							{ID: "main", LabelKey: "k.main", Icon: "sparkles", Page: "ui/index.html"},
						},
					},
				},
			},
			"app-nav-png": {
				ID:          "app-nav-png",
				Version:     "2.0.0",
				ImageDigest: digest,
				Enabled:     true,
				Status:      plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-nav-png",
					Name: "Nav PNG App",
					Providers: &contracts.Providers{
						Navigation: []contracts.NavigationProvider{
							{ID: "main", LabelKey: "k.main", Icon: "dist/icon.png", Page: "ui/index.html"},
						},
					},
				},
			},
			"app-token": {
				ID:          "app-token",
				Version:     "1.0.0",
				ImageDigest: digest,
				Enabled:     true,
				Status:      plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-token",
					Name: "Token App",
					Icon: "mail-plus",
				},
			},
			"app-traversal": {
				ID:          "app-traversal",
				Version:     "1.0.0",
				ImageDigest: digest,
				Enabled:     true,
				Status:      plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-traversal",
					Name: "Traversal App",
					Icon: "../secret.svg",
				},
			},
			"app-abs": {
				ID:          "app-abs",
				Version:     "1.0.0",
				ImageDigest: digest,
				Enabled:     true,
				Status:      plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-abs",
					Name: "Abs App",
					Icon: "/etc/icon.webp",
				},
			},
			"app-remote": {
				ID:          "app-remote",
				Version:     "1.0.0",
				ImageDigest: digest,
				Enabled:     true,
				Status:      plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-remote",
					Name: "Remote App",
					Icon: "https://evil.example/icon.svg",
				},
			},
			"app-no-digest": {
				ID:      "app-no-digest",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:   "app-no-digest",
					Name: "No Digest App",
					Icon: "assets/icon.webp",
				},
			},
		},
	}

	h := &WorkspacePluginsHandler{
		PluginStore: catalog,
		AccessStore: newStubWorkspaceAccessStore(),
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 101, Address: "u@example.com"})
		c.Next()
	})
	h.RegisterMailboxRoutes(r)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Apps []WorkspaceAppItem `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	byID := make(map[string]WorkspaceAppItem, len(resp.Apps))
	for _, app := range resp.Apps {
		byID[app.ID] = app
	}

	if got := byID["app-svg"]; got.IconURL != "/_ext/plugins/app-svg/1.1.0/"+wantTag+"/assets/logo.svg" || got.Icon != "sparkles" {
		t.Fatalf("app-svg mismatch: got icon=%q icon_url=%q", got.Icon, got.IconURL)
	}
	if got := byID["app-nav-png"]; got.IconURL != "/_ext/plugins/app-nav-png/2.0.0/"+wantTag+"/dist/icon.png" || got.Icon != "" {
		t.Fatalf("app-nav-png mismatch: got icon=%q icon_url=%q", got.Icon, got.IconURL)
	}
	if got := byID["app-token"]; got.Icon != "mail-plus" || got.IconURL != "" {
		t.Fatalf("app-token mismatch: got icon=%q icon_url=%q", got.Icon, got.IconURL)
	}
	for _, id := range []string{"app-traversal", "app-abs", "app-remote", "app-no-digest"} {
		if got := byID[id]; got.IconURL != "" || got.Icon != "" {
			t.Fatalf("%s should reject unsafe/unresolvable icon, got icon=%q icon_url=%q", id, got.Icon, got.IconURL)
		}
	}
}
