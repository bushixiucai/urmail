package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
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

func TestGetWorkspaceExtensions(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := &stubWorkspaceExtensionsStore{
		domainID: 42,
		plugins: []WorkspaceExtensionPluginCandidate{
			{
				SignatureVerified: true,
				DomainAllowed:     true,
				Record: plugin.PluginRecord{
					ID:            "allowed-esm",
					Version:       "1.2.3",
					Enabled:       true,
					Status:        plugin.StatusRunning,
					ESMAuthorized: true,
					ESMRenderMode: "esm",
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
			Record: theme.ThemeRecord{
				ID:            "nordic-theme",
				ActiveVersion: "2.0.0",
				Status:        theme.StatusRunning,
				ESMAuthorized: true,
				ESMRenderMode: "esm",
				Manifest: theme.ThemeManifest{
					Frontend: &theme.ThemeFrontendManifest{
						Entry: "dist/theme.mjs",
					},
					Stylesheets: []string{"styles/theme.css"},
				},
			},
		},
	}

	h := &WorkspaceExtensionsHandler{Store: store}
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
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(resp.Extensions) != 2 {
		t.Fatalf("expected 2 extensions (1 plugin + 1 theme), got %d: %+v", len(resp.Extensions), resp.Extensions)
	}

	pl := resp.Extensions[0]
	if pl.ID != "allowed-esm" || pl.Kind != "plugin" || pl.Version != "1.2.3" ||
		pl.EntryURL != "/_ext/plugins/allowed-esm/1.2.3/dist/index.mjs" ||
		len(pl.Stylesheets) != 1 || pl.Stylesheets[0] != "/_ext/plugins/allowed-esm/1.2.3/dist/style.css" {
		t.Fatalf("unexpected plugin extension item: %+v", pl)
	}

	th := resp.Extensions[1]
	if th.ID != "nordic-theme" || th.Kind != "theme" || th.Version != "2.0.0" ||
		th.EntryURL != "/_ext/themes/nordic-theme/2.0.0/dist/theme.mjs" {
		t.Fatalf("unexpected theme extension item: %+v", th)
	}
}

func TestGetWorkspaceExtensions_UnauthorizedThemeExcluded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	h := &WorkspaceExtensionsHandler{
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
