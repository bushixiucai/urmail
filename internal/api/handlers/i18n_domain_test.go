package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type fakePluginPackageReader struct {
	plugins map[string]plugin.PluginRecord
	pkgs    map[string]plugin.PackageRecord
	allowed map[string]map[int64]bool
}

func (f *fakePluginPackageReader) GetPlugin(_ context.Context, pluginID string) (plugin.PluginRecord, error) {
	rec, ok := f.plugins[pluginID]
	if !ok {
		return plugin.PluginRecord{}, plugin.ErrPluginNotFound
	}
	return rec, nil
}

func (f *fakePluginPackageReader) GetPackage(_ context.Context, pluginID, version string) (plugin.PackageRecord, error) {
	pkg, ok := f.pkgs[pluginID+"@"+version]
	if !ok {
		return plugin.PackageRecord{}, plugin.ErrPluginNotFound
	}
	return pkg, nil
}

func (f *fakePluginPackageReader) IsPluginAllowedForDomain(_ context.Context, pluginID string, domainID int64) (bool, error) {
	if f.allowed == nil {
		return true, nil
	}
	doms, ok := f.allowed[pluginID]
	if !ok {
		return true, nil
	}
	return doms[domainID], nil
}

type fakeI18nDomainResolver struct {
	domainID int64
	domain   string
}

func (f fakeI18nDomainResolver) ResolveMailboxDomain(_ context.Context, _ int64, _ string) (int64, string, error) {
	return f.domainID, f.domain, nil
}

func (f fakeI18nDomainResolver) ResolveDomainByHost(_ context.Context, _ string) (int64, string, error) {
	return f.domainID, f.domain, nil
}

func TestI18nDomainHandler_CoreETagAnd304(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := i18n.NewStore()
	if err != nil {
		t.Fatalf("i18n.NewStore: %v", err)
	}

	h := &I18nDomainHandler{Messages: store}
	r := gin.New()
	r.GET("/api/v1/i18n/core/:locale", h.GetCoreI18n)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/core/en", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET core i18n status=%d body=%s", w.Code, w.Body.String())
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}
	var decoded map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("decode core i18n JSON: %v", err)
	}
	if len(decoded) == 0 {
		t.Fatal("expected non-empty core i18n catalog")
	}

	// Second request with If-None-Match should return 304 Not Modified.
	req304 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/core/en", nil)
	req304.Header.Set("If-None-Match", etag)
	w304 := httptest.NewRecorder()
	r.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", w304.Code)
	}

	// Invalid locale should return 400.
	reqBad := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/core/bad!locale", nil)
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid locale, got %d", wBad.Code)
	}
}

func TestI18nDomainHandler_PluginAllowlistAndETag(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pubArchiveBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			SchemaVersion: 4,
			Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0"},
			ID:            "login-helper",
			Name:          "Login Helper",
			Version:       "1.0.0",
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
			Routes: []plugin.RouteManifest{
				{Path: "/hooks/login-helper", Kind: plugin.RouteKindHTTP, Auth: plugin.RouteAuthPublic},
			},
		},
		WasmBytes: []byte("wasm"),
		I18nFiles: map[string][]byte{
			"en.json":    []byte(`{"title":"Login Helper"}`),
			"zh-CN.json": []byte(`{"title":"登录助手"}`),
		},
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive(login-helper): %v", err)
	}

	privArchiveBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			SchemaVersion: 4,
			Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0"},
			ID:            "private-plug",
			Name:          "Private Plug",
			Version:       "1.0.0",
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("wasm"),
		I18nFiles: map[string][]byte{
			"en.json": []byte(`{"secret":"Private"}`),
		},
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive(private-plug): %v", err)
	}

	reader := &fakePluginPackageReader{
		plugins: map[string]plugin.PluginRecord{
			"login-helper": {
				ID:      "login-helper",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:      "login-helper",
					Version: "1.0.0",
					Routes: []plugin.RouteManifest{
						{Path: "/hooks/login-helper", Kind: plugin.RouteKindHTTP, Auth: plugin.RouteAuthPublic},
					},
				},
			},
			"private-plug": {
				ID:      "private-plug",
				Version: "1.0.0",
				Enabled: true,
				Status:  plugin.StatusRunning,
				Manifest: plugin.Manifest{
					ID:      "private-plug",
					Version: "1.0.0",
				},
			},
		},
		pkgs: map[string]plugin.PackageRecord{
			"login-helper@1.0.0": {PluginID: "login-helper", Version: "1.0.0", PackageBytes: pubArchiveBytes},
			"private-plug@1.0.0": {PluginID: "private-plug", Version: "1.0.0", PackageBytes: privArchiveBytes},
		},
		allowed: map[string]map[int64]bool{
			"login-helper": {10: true, 20: false},
			"private-plug": {10: true},
		},
	}

	h := &I18nDomainHandler{
		PluginReader:    reader,
		PluginAllowlist: reader,
		DomainResolver:  fakeI18nDomainResolver{domainID: 10, domain: "example.test"},
	}

	r := gin.New()
	r.GET("/api/v1/i18n/plugins/:plugin_id/:locale", h.GetPluginI18n)
	r.GET("/authed/i18n/plugins/:plugin_id/:locale", func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(42))
		h.GetPluginI18n(c)
	})

	// 1. Unauthenticated /login request for public-allowed plugin on allowed domain -> 200 + ETag.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/plugins/login-helper/zh-CN", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for public login-helper, got %d body=%s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"title":"登录助手"}` {
		t.Fatalf("unexpected body: %s", w.Body.String())
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}

	// 2. Conditional GET -> 304.
	req304 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/plugins/login-helper/zh-CN", nil)
	req304.Header.Set("If-None-Match", etag)
	w304 := httptest.NewRecorder()
	r.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", w304.Code)
	}

	// 3. Fallback to en when locale missing.
	reqFallback := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/plugins/login-helper/fr", nil)
	wFallback := httptest.NewRecorder()
	r.ServeHTTP(wFallback, reqFallback)
	if wFallback.Code != http.StatusOK || wFallback.Header().Get("X-Urmail-I18n-Fallback") != "en" {
		t.Fatalf("expected en fallback, got status=%d header=%q", wFallback.Code, wFallback.Header().Get("X-Urmail-I18n-Fallback"))
	}

	// 4. Unauthenticated request for non-public plugin -> 403.
	reqPriv := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/plugins/private-plug/en", nil)
	wPriv := httptest.NewRecorder()
	r.ServeHTTP(wPriv, reqPriv)
	if wPriv.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-public plugin, got %d", wPriv.Code)
	}

	// 5. Authenticated user can fetch non-public plugin i18n -> 200.
	reqAuthed := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/authed/i18n/plugins/private-plug/en", nil)
	wAuthed := httptest.NewRecorder()
	r.ServeHTTP(wAuthed, reqAuthed)
	if wAuthed.Code != http.StatusOK || wAuthed.Body.String() != `{"secret":"Private"}` {
		t.Fatalf("expected 200 for authed user, got %d body=%s", wAuthed.Code, wAuthed.Body.String())
	}

	// 6. Disallowed domain -> 403.
	h.DomainResolver = fakeI18nDomainResolver{domainID: 20, domain: "blocked.test"}
	reqDom := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/i18n/plugins/login-helper/en", nil)
	wDom := httptest.NewRecorder()
	r.ServeHTTP(wDom, reqDom)
	if wDom.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed domain, got %d", wDom.Code)
	}

	// 7. Mailbox session on disallowed domain -> 403.
	rMailbox := gin.New()
	rMailbox.GET("/mb/i18n/plugins/:plugin_id/:locale", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 7, Address: "u@blocked.test"})
		h.GetPluginI18n(c)
	})
	reqMB := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/mb/i18n/plugins/login-helper/en", nil)
	wMB := httptest.NewRecorder()
	rMailbox.ServeHTTP(wMB, reqMB)
	if wMB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mailbox on disallowed domain, got %d", wMB.Code)
	}
}
