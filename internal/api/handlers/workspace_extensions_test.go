package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubWorkspaceExtensionsStore struct {
	domainID   int64
	plugins    []WorkspaceExtensionPluginCandidate
	theme      *WorkspaceExtensionThemeCandidate
	pluginsErr error
	themeErr   error
}

func (s *stubWorkspaceExtensionsStore) ResolveMailboxDomain(_ context.Context, _ int64, _ string) (int64, string, error) {
	return s.domainID, "example.com", nil
}

func (s *stubWorkspaceExtensionsStore) ListESMPluginCandidates(_ context.Context, _ int64) ([]WorkspaceExtensionPluginCandidate, error) {
	return s.plugins, s.pluginsErr
}

func (s *stubWorkspaceExtensionsStore) ResolveActiveDomainTheme(_ context.Context, _ int64) (*WorkspaceExtensionThemeCandidate, error) {
	return s.theme, s.themeErr
}

func workspaceThemeManifest(uiContract int) theme.ThemeManifest {
	return theme.ThemeManifest{
		SchemaVersion: 2, Kind: "theme", ID: "nordic-theme", Version: "2.0.0",
		Compatibility: &theme.ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*", UIContract: uiContract},
		Frontend:      &theme.ThemeFrontendManifest{Entry: "dist/theme.mjs"},
		Stylesheets:   []string{"styles/theme.css"},
	}
}

func workspaceExtRouter(h *WorkspaceExtensionsHandler) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 7, Address: "user@example.com"})
		c.Next()
	})
	h.RegisterMailboxRoutes(r)
	return r
}

func goodWorkspaceStore() *stubWorkspaceExtensionsStore {
	return &stubWorkspaceExtensionsStore{
		domainID: 42,
		plugins: []WorkspaceExtensionPluginCandidate{{
			SignatureVerified: true, DomainAllowed: true, Digest: testExtDigest,
			Record: plugin.PluginRecord{
				ID: "p1", Version: "1.0.0", Enabled: true, Status: plugin.StatusRunning,
				ESMAuthorized: true, ESMAuthorizedPublisher: "studio", Publisher: "studio", ESMRenderMode: "esm",
				Manifest: plugin.Manifest{Frontend: &plugin.FrontendManifest{Entry: "dist/index.mjs", RenderMode: "esm"}},
			},
		}},
		theme: &WorkspaceExtensionThemeCandidate{
			SignatureVerified: true, Digest: testExtDigest,
			Record: theme.ThemeRecord{
				ID: "nordic-theme", ActiveVersion: "2.0.0", Status: theme.StatusRunning,
				ESMAuthorized: true, ESMAuthorizedPublisher: "studio", Publisher: "studio", ESMRenderMode: "esm",
				Manifest: workspaceThemeManifest(1),
			},
		},
	}
}

func fetchWorkspaceExtensions(t *testing.T, h *WorkspaceExtensionsHandler, query string) (items []WorkspaceExtensionItem, safe bool, cacheControl string) {
	t.Helper()
	w := httptest.NewRecorder()
	workspaceExtRouter(h).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workspace/extensions"+query, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Extensions []WorkspaceExtensionItem `json:"extensions"`
		SafeMode   bool                     `json:"safe_mode"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return resp.Extensions, resp.SafeMode, w.Header().Get("Cache-Control")
}

func TestGetWorkspaceExtensions_SafeMode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Baseline: both items are delivered.
	h := &WorkspaceExtensionsHandler{Store: goodWorkspaceStore(), CoreVersion: "1.0.0", Recovery: staticRecoveryProvider(false)}
	if items, safe, _ := fetchWorkspaceExtensions(t, h, ""); len(items) != 2 || safe {
		t.Fatalf("baseline expected 2 items and safe_mode=false, got %d safe=%v", len(items), safe)
	}

	// Per-request ?safe_mode=1.
	if items, safe, cc := fetchWorkspaceExtensions(t, h, "?safe_mode=1"); len(items) != 0 || !safe || cc != "no-store" {
		t.Fatalf("?safe_mode=1 must yield empty list + safe_mode=true + no-store, got %d safe=%v cc=%q", len(items), safe, cc)
	}
	// Other values do not trigger safe mode.
	if items, safe, _ := fetchWorkspaceExtensions(t, h, "?safe_mode=0"); len(items) != 2 || safe {
		t.Fatalf("?safe_mode=0 must not trigger safe mode, got %d safe=%v", len(items), safe)
	}

	// Global recovery state.
	h.Recovery = staticRecoveryProvider(true)
	if items, safe, _ := fetchWorkspaceExtensions(t, h, ""); len(items) != 0 || !safe {
		t.Fatalf("global recovery must yield empty list + safe_mode=true, got %d safe=%v", len(items), safe)
	}
}

func TestGetWorkspaceExtensions_RuntimeGates(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := map[string]func(*stubWorkspaceExtensionsStore){
		"plugin publisher revoked": func(s *stubWorkspaceExtensionsStore) { s.plugins[0].PublisherRevoked = true },
		"plugin publisher drift":   func(s *stubWorkspaceExtensionsStore) { s.plugins[0].Record.Publisher = "other" },
		"plugin no digest":         func(s *stubWorkspaceExtensionsStore) { s.plugins[0].Digest = "" },
	}
	for name, mut := range cases {
		st := goodWorkspaceStore()
		mut(st)
		h := &WorkspaceExtensionsHandler{Store: st, CoreVersion: "1.0.0", Recovery: staticRecoveryProvider(false)}
		items, _, _ := fetchWorkspaceExtensions(t, h, "")
		for _, it := range items {
			if it.Kind == "plugin" {
				t.Errorf("%s: plugin must not be delivered", name)
			}
		}
	}

	themeCases := map[string]func(*stubWorkspaceExtensionsStore){
		"theme publisher revoked": func(s *stubWorkspaceExtensionsStore) { s.theme.PublisherRevoked = true },
		"theme publisher drift":   func(s *stubWorkspaceExtensionsStore) { s.theme.Record.Publisher = "other" },
		"theme disabled_corrupt":  func(s *stubWorkspaceExtensionsStore) { s.theme.Record.Status = theme.StatusDisabledCorrupt },
		"theme newer ui_contract": func(s *stubWorkspaceExtensionsStore) {
			s.theme.Record.Manifest = workspaceThemeManifest(contracts.CurrentUIContract + 1)
		},
		"theme no compatibility": func(s *stubWorkspaceExtensionsStore) { s.theme.Record.Manifest.Compatibility = nil },
		// Assignment / authorization consistency: once the theme is no longer
		// the published one (store resolves nil), or its ESM authorization,
		// signature or digest is gone, nothing may be delivered.
		"theme unassigned":            func(s *stubWorkspaceExtensionsStore) { s.theme = nil },
		"theme lookup error":          func(s *stubWorkspaceExtensionsStore) { s.themeErr = errors.New("db down") },
		"theme esm authorization off": func(s *stubWorkspaceExtensionsStore) { s.theme.Record.ESMAuthorized = false },
		"theme unsigned":              func(s *stubWorkspaceExtensionsStore) { s.theme.SignatureVerified = false },
		"theme no digest":             func(s *stubWorkspaceExtensionsStore) { s.theme.Digest = "" },
	}
	for name, mut := range themeCases {
		st := goodWorkspaceStore()
		mut(st)
		h := &WorkspaceExtensionsHandler{Store: st, CoreVersion: "1.0.0", Recovery: staticRecoveryProvider(false)}
		items, _, _ := fetchWorkspaceExtensions(t, h, "")
		for _, it := range items {
			if it.Kind == "theme" {
				t.Errorf("%s: theme must not be delivered", name)
			}
		}
	}
}

func TestGetWorkspaceExtensions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := &stubWorkspaceExtensionsStore{
		domainID: 42,
		plugins: []WorkspaceExtensionPluginCandidate{
			{
				SignatureVerified: true,
				DomainAllowed:     true,
				Digest:            testExtDigest,
				Record: plugin.PluginRecord{
					ID:                     "allowed-esm",
					Version:                "1.2.3",
					Enabled:                true,
					Status:                 plugin.StatusRunning,
					ESMAuthorized:          true,
					ESMAuthorizedPublisher: "studio",
					Publisher:              "studio",
					ESMRenderMode:          "esm",
					Manifest: plugin.Manifest{
						Frontend: &plugin.FrontendManifest{
							Entry:       "dist/index.mjs",
							Stylesheets: []string{"dist/style.css"},
							RenderMode:  "esm",
						},
					},
				},
			},
			{
				SignatureVerified: false, // unsigned -> excluded
				DomainAllowed:     true,
				Record: plugin.PluginRecord{
					ID:            "unsigned-esm",
					Version:       "1.0.0",
					Enabled:       true,
					Status:        plugin.StatusRunning,
					ESMAuthorized: true,
					ESMRenderMode: "esm",
					Manifest: plugin.Manifest{
						Frontend: &plugin.FrontendManifest{
							Entry:      "dist/index.mjs",
							RenderMode: "esm",
						},
					},
				},
			},
			{
				SignatureVerified: true,
				DomainAllowed:     false, // domain denied -> excluded
				Record: plugin.PluginRecord{
					ID:            "domain-denied-esm",
					Version:       "1.0.0",
					Enabled:       true,
					Status:        plugin.StatusRunning,
					ESMAuthorized: true,
					ESMRenderMode: "esm",
					Manifest: plugin.Manifest{
						Frontend: &plugin.FrontendManifest{
							Entry:      "dist/index.mjs",
							RenderMode: "esm",
						},
					},
				},
			},
			{
				SignatureVerified: true,
				DomainAllowed:     true,
				Record: plugin.PluginRecord{
					ID:            "unauth-esm",
					Version:       "1.0.0",
					Enabled:       true,
					Status:        plugin.StatusRunning,
					ESMAuthorized: false, // not esm_authorized -> excluded
					ESMRenderMode: "esm",
					Manifest: plugin.Manifest{
						Frontend: &plugin.FrontendManifest{
							Entry:      "dist/index.mjs",
							RenderMode: "esm",
						},
					},
				},
			},
			{
				SignatureVerified: true,
				DomainAllowed:     true,
				Record: plugin.PluginRecord{
					ID:            "iframe-plugin",
					Version:       "1.0.0",
					Enabled:       true,
					Status:        plugin.StatusRunning,
					ESMAuthorized: true,
					ESMRenderMode: "iframe", // iframe mode -> excluded
					Manifest: plugin.Manifest{
						Frontend: &plugin.FrontendManifest{
							Entry:      "dist/index.mjs",
							RenderMode: "sandboxed_iframe",
						},
					},
				},
			},
			{
				SignatureVerified: true,
				DomainAllowed:     true,
				Record: plugin.PluginRecord{
					ID:            "disabled-esm",
					Version:       "1.0.0",
					Enabled:       false, // disabled -> excluded
					Status:        plugin.StatusStopped,
					ESMAuthorized: true,
					ESMRenderMode: "esm",
					Manifest: plugin.Manifest{
						Frontend: &plugin.FrontendManifest{
							Entry:      "dist/index.mjs",
							RenderMode: "esm",
						},
					},
				},
			},
		},
		theme: &WorkspaceExtensionThemeCandidate{
			SignatureVerified: true,
			Digest:            testExtDigest,
			Record: theme.ThemeRecord{
				ID:                     "nordic-theme",
				ActiveVersion:          "2.0.0",
				Status:                 theme.StatusRunning,
				ESMAuthorized:          true,
				ESMAuthorizedPublisher: "studio",
				Publisher:              "studio",
				ESMRenderMode:          "esm",
				Manifest:               workspaceThemeManifest(1),
			},
		},
	}

	h := &WorkspaceExtensionsHandler{Store: store, CoreVersion: "1.0.0", Recovery: staticRecoveryProvider(false)}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 7,
			Address:   "user@example.com",
		})
		c.Next()
	})
	h.RegisterMailboxRoutes(r)

	req := httptest.NewRequest(http.MethodGet, "/workspace/extensions", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Extensions []WorkspaceExtensionItem `json:"extensions"`
		SafeMode   *bool                    `json:"safe_mode"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.SafeMode == nil || *resp.SafeMode {
		t.Fatalf("safe_mode must be present and false in normal operation: %s", w.Body.String())
	}
	if len(resp.Extensions) != 2 {
		t.Fatalf("expected 2 extensions (1 plugin + 1 theme), got %d: %+v", len(resp.Extensions), resp.Extensions)
	}

	pl := resp.Extensions[0]
	if pl.ID != "allowed-esm" || pl.Kind != "plugin" || pl.Version != "1.2.3" ||
		pl.EntryURL != "/_ext/plugins/allowed-esm/1.2.3/"+testExtDigestTag+"/dist/index.mjs" ||
		len(pl.Stylesheets) != 1 || pl.Stylesheets[0] != "/_ext/plugins/allowed-esm/1.2.3/"+testExtDigestTag+"/dist/style.css" {
		t.Fatalf("unexpected plugin extension item: %+v", pl)
	}

	th := resp.Extensions[1]
	if th.ID != "nordic-theme" || th.Kind != "theme" || th.Version != "2.0.0" ||
		th.EntryURL != "/_ext/themes/nordic-theme/2.0.0/"+testExtDigestTag+"/dist/theme.mjs" ||
		len(th.Stylesheets) != 1 || th.Stylesheets[0] != "/_ext/themes/nordic-theme/2.0.0/"+testExtDigestTag+"/styles/theme.css" {
		t.Fatalf("unexpected theme extension item: %+v", th)
	}
}

func TestGetWorkspaceExtensions_UnauthorizedThemeExcluded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := &WorkspaceExtensionsHandler{
		Recovery: staticRecoveryProvider(false),
		Store: &stubWorkspaceExtensionsStore{
			domainID: 42,
			theme: &WorkspaceExtensionThemeCandidate{
				Record: theme.ThemeRecord{
					ID:            "nordic-theme",
					ActiveVersion: "2.0.0",
					Status:        theme.StatusRunning,
					ESMAuthorized: false,
					ESMRenderMode: "esm",
					Manifest: theme.ThemeManifest{
						Frontend: &theme.ThemeFrontendManifest{
							Entry: "dist/theme.mjs",
						},
					},
				},
			},
		},
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{
			TenantID:  1,
			MailboxID: 7,
			Address:   "user@example.com",
		})
		c.Next()
	})
	h.RegisterMailboxRoutes(r)

	req := httptest.NewRequest(http.MethodGet, "/workspace/extensions", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var resp struct {
		Extensions []WorkspaceExtensionItem `json:"extensions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(resp.Extensions) != 0 {
		t.Fatalf("expected 0 extensions, got %+v", resp.Extensions)
	}
}
