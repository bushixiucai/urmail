package handlers

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func buildTestAppArchive(t *testing.T, id, version string, distFiles map[string][]byte, previewPNG []byte, priv ed25519.PrivateKey) []byte {
	t.Helper()
	manifest := theme.ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     theme.ThemeTypeApp,
		ID:            id,
		Name:          id,
		Version:       version,
		Publisher:     "acme",
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
		Entry:         "dist/index.html",
		CSPConnectSrc: []string{"https://cdn.example.test"},
	}
	raw, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest:   manifest,
		DistFiles:  distFiles,
		PreviewPNG: previewPNG,
		TokensJSON: []byte(`{"--accent":"#2563eb"}`),
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive(%s): %v", id, err)
	}
	return raw
}

func TestThemeServeHandler_AppThemeCSPAndBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinVellum(ctx); err != nil {
		t.Fatalf("EnsureBuiltinVellum: %v", err)
	}

	appRaw := buildTestAppArchive(t, "nordic-app", "1.0.0", map[string][]byte{
		"index.html":     []byte("<!doctype html><html><body>Nordic App</body></html>"),
		"assets/app.js":  []byte("console.log('nordic');"),
		"assets/app.css": []byte("body{margin:0}"),
	}, []byte("\x89PNG\r\n\x1a\npngbytes"), priv)
	if _, err := tSvc.InstallPackage(ctx, appRaw, false); err != nil {
		t.Fatalf("InstallPackage nordic-app: %v", err)
	}

	skinArchive := buildTestSkinArchive(t, "warm-skin", "acme", map[string]string{"--bg": "#fff"}, priv)
	if _, err := tSvc.InstallPackage(ctx, skinArchive, false); err != nil {
		t.Fatalf("InstallPackage warm-skin: %v", err)
	}

	dom10 := int64(10)
	if err := tSvc.AssignTheme(ctx, theme.ScopeDomain, &dom10, "nordic-app"); err != nil {
		t.Fatalf("AssignTheme nordic-app: %v", err)
	}
	if err := tSvc.AssignTheme(ctx, theme.ScopePlatform, nil, "warm-skin"); err != nil {
		t.Fatalf("AssignTheme warm-skin: %v", err)
	}

	vellumNext := func(c *gin.Context) {
		c.String(http.StatusOK, "VELLUM_SPA:%s", c.Request.URL.Path)
	}

	h := &ThemeServeHandler{
		Themes:     tSvc,
		ThemeStore: tStore,
		DomainResolver: &stubThemeDomainResolver{
			hostDomains: map[string]int64{
				"app.example.test": 10,
			},
		},
		SigningKey: []byte("test-signing-key-32-bytes-minimum"),
	}

	r := gin.New()
	wrapped := h.WrapWebmail(vellumNext)
	r.GET("/workspace", wrapped)
	r.HEAD("/workspace", wrapped)
	r.GET("/workspace/*filepath", wrapped)
	r.HEAD("/workspace/*filepath", wrapped)
	// Also test passing non-workspace paths through WrapWebmail directly to verify D-E05 guard.
	r.GET("/console/*filepath", wrapped)
	r.GET("/login", wrapped)
	r.GET("/api/v1/healthz", wrapped)
	r.GET("/_plugin-ui/*filepath", wrapped)
	r.GET("/.well-known/mta-sts.txt", wrapped)

	t.Run("serves active app theme on /workspace and /workspace/mail with strict CSP", func(t *testing.T) {
		for _, p := range []string{"/workspace", "/workspace/", "/workspace/mail", "/workspace/calendar"} {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, p, nil)
			req.Host = "app.example.test"
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", p, w.Code)
			}
			if w.Body.String() != "<!doctype html><html><body>Nordic App</body></html>" {
				t.Fatalf("GET %s unexpected body: %q", p, w.Body.String())
			}
			csp := w.Header().Get("Content-Security-Policy")
			if strings.Contains(csp, "unsafe-eval") {
				t.Fatalf("CSP must never contain unsafe-eval: %s", csp)
			}
			for _, directive := range []string{
				"default-src 'self'",
				"script-src 'self'",
				"style-src 'self' 'unsafe-inline'",
				"img-src 'self' data: blob:",
				"font-src 'self' data:",
				"connect-src 'self' https://cdn.example.test;",
				"frame-src 'self'",
				"object-src 'none'",
				"base-uri 'self'",
			} {
				if !strings.Contains(csp, directive) {
					t.Fatalf("GET %s CSP missing %q: %s", p, directive, csp)
				}
			}
			if w.Header().Get(ThemeFallbackHeader) != "" {
				t.Fatalf("GET %s unexpected fallback header", p)
			}
		}

		// Static asset with ETag & 304 support
		reqJS := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/assets/app.js", nil)
		reqJS.Host = "app.example.test"
		wJS := httptest.NewRecorder()
		r.ServeHTTP(wJS, reqJS)
		if wJS.Code != http.StatusOK || wJS.Body.String() != "console.log('nordic');" {
			t.Fatalf("unexpected js response: %d %q", wJS.Code, wJS.Body.String())
		}
		etag := wJS.Header().Get("ETag")
		if etag == "" {
			t.Fatal("expected ETag on static app asset")
		}
		req304 := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/assets/app.js", nil)
		req304.Host = "app.example.test"
		req304.Header.Set("If-None-Match", etag)
		w304 := httptest.NewRecorder()
		r.ServeHTTP(w304, req304)
		if w304.Code != http.StatusNotModified {
			t.Fatalf("expected 304 on If-None-Match, got %d", w304.Code)
		}
	})

	t.Run("D-E05 never replaces /console, /login, /api/*, /_plugin-ui/*, or /.well-known/*", func(t *testing.T) {
		for _, p := range []string{"/console/themes", "/login", "/api/v1/healthz", "/_plugin-ui/my-plugin/index.html", "/.well-known/mta-sts.txt"} {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, p, nil)
			req.Host = "app.example.test"
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK || w.Body.String() != "VELLUM_SPA:"+p {
				t.Fatalf("path %s must pass through to next handler, got %d %q", p, w.Code, w.Body.String())
			}
		}
	})

	t.Run("skin theme runs through built-in Vellum without fallback header", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail", nil)
		req.Host = "skin.example.test"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != "VELLUM_SPA:/workspace/mail" {
			t.Fatalf("expected Vellum SPA for skin theme, got %d %q", w.Code, w.Body.String())
		}
		if w.Header().Get(ThemeFallbackHeader) != "" {
			t.Fatalf("expected no fallback header for skin theme, got %q", w.Header().Get(ThemeFallbackHeader))
		}
	})

	t.Run("fallback_theme=1 forces Vellum with fallback header", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail?fallback_theme=1", nil)
		req.Host = "app.example.test"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != "VELLUM_SPA:/workspace/mail" {
			t.Fatalf("expected Vellum fallback on ?fallback_theme=1, got %d %q", w.Code, w.Body.String())
		}
		if w.Header().Get(ThemeFallbackHeader) != "1" {
			t.Fatalf("expected %s=1, got %q", ThemeFallbackHeader, w.Header().Get(ThemeFallbackHeader))
		}
	})

	t.Run("rejects path traversal on /workspace/*", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/%2e%2e/secret.txt", nil)
		req.Host = "app.example.test"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on path traversal, got %d", w.Code)
		}
	})
}

func TestThemeServeHandler_IncompatibleAndBrokenAppFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinVellum(ctx); err != nil {
		t.Fatalf("EnsureBuiltinVellum: %v", err)
	}

	incompatRaw := buildTestAppArchive(t, "incompat-app", "1.0.0", map[string][]byte{
		"index.html": []byte("<html>incompat</html>"),
	}, nil, priv)
	if _, err := tSvc.InstallPackage(ctx, incompatRaw, false); err != nil {
		t.Fatalf("InstallPackage incompat: %v", err)
	}
	if _, err := tStore.SetThemeCompatState(ctx, "incompat-app", theme.StatusDisabledIncompatible, nil, "1.0.0", false); err != nil {
		t.Fatalf("SetThemeCompatState: %v", err)
	}
	dom1 := int64(1)
	tStore.assignments["domain:1"] = theme.ThemeAssignmentRecord{Scope: theme.ScopeDomain, DomainID: &dom1, ThemeID: "incompat-app"}

	// Broken app theme: missing dist/index.html in archive
	brokenRaw := buildTestAppArchive(t, "broken-app", "1.0.0", map[string][]byte{
		"assets/only.js": []byte("console.log(1);"),
	}, nil, priv)
	if _, err := tSvc.InstallPackage(ctx, brokenRaw, false); err != nil {
		t.Fatalf("InstallPackage broken: %v", err)
	}
	dom2 := int64(2)
	if err := tSvc.AssignTheme(ctx, theme.ScopeDomain, &dom2, "broken-app"); err != nil {
		t.Fatalf("AssignTheme broken: %v", err)
	}

	h := &ThemeServeHandler{
		Themes:     tSvc,
		ThemeStore: tStore,
		DomainResolver: &stubThemeDomainResolver{
			hostDomains: map[string]int64{
				"incompat.example.test": 1,
				"broken.example.test":   2,
			},
		},
	}

	r := gin.New()
	wrapped := h.WrapWebmail(func(c *gin.Context) {
		c.String(http.StatusOK, "VELLUM_FALLBACK")
	})
	r.GET("/workspace", wrapped)
	r.GET("/workspace/*filepath", wrapped)

	for _, host := range []string{"incompat.example.test", "broken.example.test"} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail", nil)
		req.Host = host
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != "VELLUM_FALLBACK" {
			t.Fatalf("%s expected Vellum fallback, got %d %q", host, w.Code, w.Body.String())
		}
		if w.Header().Get(ThemeFallbackHeader) != "1" {
			t.Fatalf("%s expected %s=1, got %q", host, ThemeFallbackHeader, w.Header().Get(ThemeFallbackHeader))
		}
	}
}

func TestThemeServeHandler_AdminSandboxPreviewAndPreviewPNG(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	pubB64, priv, err := theme.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	tStore := newStubThemeMemStore()
	tStore.trustedPublishers["acme"] = theme.TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}
	tSvc := theme.NewService(tStore)
	if err := tSvc.EnsureBuiltinVellum(ctx); err != nil {
		t.Fatalf("EnsureBuiltinVellum: %v", err)
	}

	wantPNG := []byte("\x89PNG\r\n\x1a\npreview-screenshot")
	previewAppRaw := buildTestAppArchive(t, "sandbox-app", "1.0.0", map[string][]byte{
		"index.html": []byte("<!doctype html><html><body>Sandbox Preview App</body></html>"),
	}, wantPNG, priv)
	if _, err := tSvc.InstallPackage(ctx, previewAppRaw, false); err != nil {
		t.Fatalf("InstallPackage sandbox-app: %v", err)
	}

	incompatRaw := buildTestAppArchive(t, "bad-preview-app", "1.0.0", map[string][]byte{
		"index.html": []byte("<html>bad</html>"),
	}, nil, priv)
	if _, err := tSvc.InstallPackage(ctx, incompatRaw, false); err != nil {
		t.Fatalf("InstallPackage bad-preview-app: %v", err)
	}
	if _, err := tStore.SetThemeCompatState(ctx, "bad-preview-app", theme.StatusDisabledIncompatible, nil, "1.0.0", false); err != nil {
		t.Fatalf("SetThemeCompatState: %v", err)
	}

	h := &ThemeServeHandler{
		Themes:         tSvc,
		ThemeStore:     tStore,
		DomainResolver: &stubThemeDomainResolver{},
		SigningKey:     []byte("sandbox-preview-secret-key-0001"),
	}

	r := gin.New()
	withPerms := func(perms ...string) gin.HandlerFunc {
		return func(c *gin.Context) {
			c.Set(middleware.ContextUserID, int64(7))
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
				UserID:      7,
				Permissions: perms,
			})
			c.Next()
		}
	}

	r.GET("/api/v1/console/themes/:id/preview.png",
		withPerms(rbac.PermPluginsRead),
		middleware.RequirePermission(rbac.PermPluginsRead),
		h.GetThemePreviewPNG,
	)
	r.GET("/api/v1/console/themes/:id/preview-denied.png",
		withPerms(rbac.PermMailboxesRead),
		middleware.RequirePermission(rbac.PermPluginsRead),
		h.GetThemePreviewPNG,
	)
	r.POST("/api/v1/console/themes/:id/preview-session",
		withPerms(rbac.PermPluginsWrite),
		middleware.RequirePermission(rbac.PermPluginsWrite),
		h.CreatePreviewSession,
	)
	r.POST("/api/v1/console/themes/:id/preview-session-denied",
		withPerms(rbac.PermPluginsRead),
		middleware.RequirePermission(rbac.PermPluginsWrite),
		h.CreatePreviewSession,
	)

	wrapped := h.WrapWebmail(func(c *gin.Context) {
		c.String(http.StatusOK, "VELLUM_DEFAULT")
	})
	r.GET("/workspace", wrapped)
	r.GET("/workspace/*filepath", wrapped)

	t.Run("GET preview.png enforces PermPluginsRead and returns PNG", func(t *testing.T) {
		reqDenied := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/console/themes/sandbox-app/preview-denied.png", nil)
		wDenied := httptest.NewRecorder()
		r.ServeHTTP(wDenied, reqDenied)
		if wDenied.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", wDenied.Code)
		}

		reqOK := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/console/themes/sandbox-app/preview.png", nil)
		wOK := httptest.NewRecorder()
		r.ServeHTTP(wOK, reqOK)
		if wOK.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", wOK.Code, wOK.Body.String())
		}
		if wOK.Header().Get("Content-Type") != "image/png" || wOK.Body.String() != string(wantPNG) {
			t.Fatalf("unexpected PNG response: ct=%q body=%q", wOK.Header().Get("Content-Type"), wOK.Body.String())
		}
	})

	t.Run("POST preview-session sets signed /webmail cookie and isolates preview to that admin session", func(t *testing.T) {
		reqDenied := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/console/themes/sandbox-app/preview-session-denied", nil)
		wDenied := httptest.NewRecorder()
		r.ServeHTTP(wDenied, reqDenied)
		if wDenied.Code != http.StatusForbidden {
			t.Fatalf("expected 403 without PermPluginsWrite, got %d", wDenied.Code)
		}

		reqIncompat := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/console/themes/bad-preview-app/preview-session", nil)
		wIncompat := httptest.NewRecorder()
		r.ServeHTTP(wIncompat, reqIncompat)
		if wIncompat.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for incompatible preview theme, got %d", wIncompat.Code)
		}

		reqCreate := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/console/themes/sandbox-app/preview-session", nil)
		wCreate := httptest.NewRecorder()
		r.ServeHTTP(wCreate, reqCreate)
		if wCreate.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", wCreate.Code, wCreate.Body.String())
		}

		var previewCookie *http.Cookie
		for _, ck := range wCreate.Result().Cookies() {
			if ck.Name == ThemePreviewCookieName {
				previewCookie = ck
				break
			}
		}
		if previewCookie == nil {
			t.Fatalf("expected %s cookie to be set", ThemePreviewCookieName)
		}
		if !previewCookie.HttpOnly || previewCookie.SameSite != http.SameSiteLaxMode || previewCookie.Path != "/workspace" || previewCookie.MaxAge != 1800 {
			t.Fatalf("unexpected preview cookie attributes: %+v", previewCookie)
		}

		var body struct {
			ThemeID    string `json:"theme_id"`
			ThemeType  string `json:"theme_type"`
			PreviewURL string `json:"preview_url"`
		}
		if err := json.Unmarshal(wCreate.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body.ThemeID != "sandbox-app" || body.ThemeType != theme.ThemeTypeApp || body.PreviewURL != "/workspace/?preview_theme=sandbox-app" {
			t.Fatalf("unexpected preview-session payload: %+v", body)
		}

		// Admin session with valid signed cookie sees sandbox-app.
		reqAdmin := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail", nil)
		reqAdmin.AddCookie(previewCookie)
		wAdmin := httptest.NewRecorder()
		r.ServeHTTP(wAdmin, reqAdmin)
		if wAdmin.Code != http.StatusOK || wAdmin.Body.String() != "<!doctype html><html><body>Sandbox Preview App</body></html>" {
			t.Fatalf("expected sandbox-app with valid cookie, got %d %q", wAdmin.Code, wAdmin.Body.String())
		}
		if wAdmin.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("expected no-store cache-control on preview response, got %q", wAdmin.Header().Get("Cache-Control"))
		}

		// ?fallback_theme=1 overrides even a valid preview cookie.
		reqBypass := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail?fallback_theme=1", nil)
		reqBypass.AddCookie(previewCookie)
		wBypass := httptest.NewRecorder()
		r.ServeHTTP(wBypass, reqBypass)
		if wBypass.Code != http.StatusOK || wBypass.Body.String() != "VELLUM_DEFAULT" || wBypass.Header().Get(ThemeFallbackHeader) != "1" {
			t.Fatalf("expected fallback to Vellum on ?fallback_theme=1, got %d %q hdr=%q", wBypass.Code, wBypass.Body.String(), wBypass.Header().Get(ThemeFallbackHeader))
		}

		// Other user without cookie still sees default Vellum.
		reqOther := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail", nil)
		wOther := httptest.NewRecorder()
		r.ServeHTTP(wOther, reqOther)
		if wOther.Code != http.StatusOK || wOther.Body.String() != "VELLUM_DEFAULT" {
			t.Fatalf("expected other user without cookie to see VELLUM_DEFAULT, got %d %q", wOther.Code, wOther.Body.String())
		}

		// Tampered cookie signature is rejected (ignored) and falls back to normal theme.
		tamperedCookie := *previewCookie
		tamperedCookie.Value += "tampered"
		reqTampered := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail", nil)
		reqTampered.AddCookie(&tamperedCookie)
		wTampered := httptest.NewRecorder()
		r.ServeHTTP(wTampered, reqTampered)
		if wTampered.Code != http.StatusOK || wTampered.Body.String() != "VELLUM_DEFAULT" {
			t.Fatalf("expected tampered cookie to be ignored, got %d %q", wTampered.Code, wTampered.Body.String())
		}

		// Cookie signed with a different key or expired TTL is rejected.
		otherHandler := &ThemeServeHandler{SigningKey: []byte("different-key")}
		wrongKeyVal, _, err := otherHandler.signPreviewCookie("sandbox-app", 7)
		if err != nil {
			t.Fatalf("signPreviewCookie: %v", err)
		}
		reqWrongKey := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mail", nil)
		reqWrongKey.AddCookie(&http.Cookie{Name: ThemePreviewCookieName, Value: wrongKeyVal})
		wWrongKey := httptest.NewRecorder()
		r.ServeHTTP(wWrongKey, reqWrongKey)
		if wWrongKey.Code != http.StatusOK || wWrongKey.Body.String() != "VELLUM_DEFAULT" {
			t.Fatalf("expected wrong-key cookie to be ignored, got %d %q", wWrongKey.Code, wWrongKey.Body.String())
		}

		// Expired token verification fails even with valid HMAC signature.
		expiredPayload, _ := json.Marshal(themePreviewTokenPayload{
			ThemeID: "sandbox-app",
			UserID:  7,
			Exp:     time.Now().Add(-time.Minute).Unix(),
			Nonce:   "abcd",
		})
		expiredB64 := base64.RawURLEncoding.EncodeToString(expiredPayload)
		expiredMAC := computePreviewTokenMAC(h.previewHMACKey(), expiredB64)
		expiredCookieVal := expiredB64 + "." + base64.RawURLEncoding.EncodeToString(expiredMAC)
		if _, ok := h.verifyPreviewCookie(expiredCookieVal); ok {
			t.Fatal("expected expired token verification to fail")
		}
	})
}
