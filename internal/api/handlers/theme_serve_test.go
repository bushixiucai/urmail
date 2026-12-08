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
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func buildTestCompleteThemeArchive(t *testing.T, id, version string, assetFiles map[string][]byte, previewPNG []byte, priv ed25519.PrivateKey) []byte {
	t.Helper()
	manifest := theme.ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     theme.ThemeTypeTheme,
		ID:            id,
		Name:          id,
		Version:       version,
		Publisher:     "acme",
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
		Stylesheets:   []string{"assets/theme.css"},
		CSPConnectSrc: []string{"https://cdn.example.test"},
	}
	raw, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest:   manifest,
		AssetFiles: assetFiles,
		PreviewPNG: previewPNG,
		TokensJSON: []byte(`{"light":{"--accent":"#2563eb"},"dark":{"--accent":"#60a5fa"}}`),
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive(%s): %v", id, err)
	}
	return raw
}

func TestThemeServeHandler_WrapWebmailPassesThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)

	vellumNext := func(c *gin.Context) {
		c.String(http.StatusOK, "VELLUM_SPA:%s", c.Request.URL.Path)
	}

	h := &ThemeServeHandler{
		SigningKey: []byte("test-signing-key-32-bytes-minimum"),
	}

	r := gin.New()
	wrapped := h.WrapWebmail(vellumNext)
	r.GET("/workspace", wrapped)
	r.GET("/workspace/*filepath", wrapped)

	for _, p := range []string{"/workspace", "/workspace/", "/workspace/mail", "/workspace/calendar"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK || w.Body.String() != "VELLUM_SPA:"+p {
			t.Fatalf("GET %s = %d %q, want VELLUM_SPA:%s", p, w.Code, w.Body.String(), p)
		}
	}
}

func TestThemeServeHandler_ServeThemeAsset(t *testing.T) {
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

	raw := buildTestCompleteThemeArchive(t, "nordic-theme", "1.0.0", map[string][]byte{
		"theme.css":         []byte("body { margin: 0; }"),
		"fonts/inter.woff2": []byte("woff2bytes"),
		"images/logo.png":   []byte("\x89PNG\r\n\x1a\nlogo"),
	}, []byte("\x89PNG\r\n\x1a\npngbytes"), priv)
	if _, err := tSvc.InstallPackage(ctx, raw, false); err != nil {
		t.Fatalf("InstallPackage nordic-theme: %v", err)
	}

	h := &ThemeServeHandler{
		Themes:     tSvc,
		ThemeStore: tStore,
		SigningKey: []byte("test-signing-key-32-bytes-minimum"),
	}

	r := gin.New()
	r.GET("/api/v1/themes/:id/assets/*filepath", h.ServeThemeAsset)
	r.HEAD("/api/v1/themes/:id/assets/*filepath", h.ServeThemeAsset)

	t.Run("serves css and fonts with cache headers and nosniff", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/themes/nordic-theme/assets/theme.css", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
		}
		if w.Body.String() != "body { margin: 0; }" {
			t.Fatalf("unexpected css body: %q", w.Body.String())
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
			t.Fatalf("unexpected Content-Type: %q", w.Header().Get("Content-Type"))
		}
		if w.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("unexpected Cache-Control: %q", w.Header().Get("Cache-Control"))
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("unexpected X-Content-Type-Options: %q", w.Header().Get("X-Content-Type-Options"))
		}
		etag := w.Header().Get("ETag")
		if etag == "" {
			t.Fatal("expected non-empty ETag")
		}

		// Conditional 304 Not Modified.
		req304 := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/themes/nordic-theme/assets/theme.css", nil)
		req304.Header.Set("If-None-Match", etag)
		w304 := httptest.NewRecorder()
		r.ServeHTTP(w304, req304)
		if w304.Code != http.StatusNotModified {
			t.Fatalf("expected 304 Not Modified, got %d", w304.Code)
		}

		// Font asset.
		reqFont := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/themes/nordic-theme/assets/fonts/inter.woff2", nil)
		wFont := httptest.NewRecorder()
		r.ServeHTTP(wFont, reqFont)
		if wFont.Code != http.StatusOK || wFont.Header().Get("Content-Type") != "font/woff2" {
			t.Fatalf("expected 200 font/woff2, got %d %q", wFont.Code, wFont.Header().Get("Content-Type"))
		}
	})

	t.Run("rejects path traversal and returns 404 for missing asset or theme", func(t *testing.T) {
		reqBad := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/themes/nordic-theme/assets/%2e%2e/secret.txt", nil)
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 on traversal, got %d", wBad.Code)
		}

		reqMissing := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/themes/nordic-theme/assets/missing.css", nil)
		wMissing := httptest.NewRecorder()
		r.ServeHTTP(wMissing, reqMissing)
		if wMissing.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for missing asset, got %d", wMissing.Code)
		}

		reqNoTheme := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/themes/unknown-theme/assets/theme.css", nil)
		wNoTheme := httptest.NewRecorder()
		r.ServeHTTP(wNoTheme, reqNoTheme)
		if wNoTheme.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for unknown theme, got %d", wNoTheme.Code)
		}
	})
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

	previewPNG := []byte("\x89PNG\r\n\x1a\nsandbox-preview")
	sandboxRaw := buildTestCompleteThemeArchive(t, "sandbox-theme", "1.0.0", map[string][]byte{
		"theme.css": []byte("body { background: #fafafa; }"),
	}, previewPNG, priv)
	if _, err := tSvc.InstallPackage(ctx, sandboxRaw, false); err != nil {
		t.Fatalf("InstallPackage sandbox-theme: %v", err)
	}

	// Also install an incompatible theme to test 422 on preview-session.
	tStore.mu.Lock()
	tStore.themes["bad-theme"] = theme.ThemeRecord{
		ID:            "bad-theme",
		ThemeType:     theme.ThemeTypeTheme,
		ActiveVersion: "1.0.0",
		Status:        theme.StatusDisabledIncompatible,
		Manifest: theme.ThemeManifest{
			SchemaVersion: 1,
			Kind:          "theme",
			ThemeType:     theme.ThemeTypeTheme,
			ID:            "bad-theme",
			Version:       "1.0.0",
			Compatibility: &theme.ThemeCompatibilityManifest{WebmailAPI: "^99.0.0"},
		},
	}
	tStore.mu.Unlock()

	h := &ThemeServeHandler{
		Themes:     tSvc,
		ThemeStore: tStore,
		SigningKey: []byte("test-signing-key-32-bytes-minimum"),
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(7))
		c.Next()
	})
	r.GET("/api/v1/console/themes/:id/preview.png", h.GetThemePreviewPNG)
	r.POST("/api/v1/console/themes/:id/preview-session", h.CreatePreviewSession)

	t.Run("serves preview.png for installed theme and builtin-vellum", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/console/themes/sandbox-theme/preview.png", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.String() != string(previewPNG) {
			t.Fatalf("unexpected preview.png response: code=%d ct=%q len=%d", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}

		reqV := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/console/themes/builtin-vellum/preview.png", nil)
		wV := httptest.NewRecorder()
		r.ServeHTTP(wV, reqV)
		if wV.Code != http.StatusOK || wV.Header().Get("Content-Type") != "image/png" || wV.Body.Len() == 0 {
			t.Fatalf("unexpected vellum preview.png response: code=%d ct=%q len=%d", wV.Code, wV.Header().Get("Content-Type"), wV.Body.Len())
		}
	})

	t.Run("creates Path=/ signed preview cookie", func(t *testing.T) {
		reqCreate := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/console/themes/sandbox-theme/preview-session", nil)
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
		if !previewCookie.HttpOnly || previewCookie.SameSite != http.SameSiteLaxMode || previewCookie.Path != "/" || previewCookie.MaxAge != 1800 {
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
		if body.ThemeID != "sandbox-theme" || body.ThemeType != theme.ThemeTypeTheme || body.PreviewURL != "/workspace/?preview_theme=sandbox-theme" {
			t.Fatalf("unexpected preview-session payload: %+v", body)
		}
	})

	t.Run("rejects incompatible theme preview-session and tampered cookies", func(t *testing.T) {
		reqBad := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/console/themes/bad-theme/preview-session", nil)
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 for incompatible theme, got %d", wBad.Code)
		}

		signed, _, err := h.signPreviewCookie("sandbox-theme", 7)
		if err != nil {
			t.Fatalf("signPreviewCookie: %v", err)
		}
		if tid, ok := h.verifyPreviewCookie(signed); !ok || tid != "sandbox-theme" {
			t.Fatalf("expected verifyPreviewCookie to accept valid cookie, got %q %v", tid, ok)
		}
		tampered := signed + "tamper"
		if _, ok := h.verifyPreviewCookie(tampered); ok {
			t.Fatal("expected verifyPreviewCookie to reject tampered cookie")
		}
		otherHandler := &ThemeServeHandler{SigningKey: []byte("different-key")}
		if _, ok := otherHandler.verifyPreviewCookie(signed); ok {
			t.Fatal("expected verifyPreviewCookie to reject cookie signed by different key")
		}
		parts := strings.Split(signed, ".")
		expiredPayload, _ := json.Marshal(themePreviewTokenPayload{
			ThemeID: "sandbox-theme",
			Exp:     time.Now().Add(-1 * time.Minute).Unix(),
			Nonce:   "deadbeef",
		})
		expiredToken := base64.RawURLEncoding.EncodeToString(expiredPayload) + "." + parts[1]
		if _, ok := h.verifyPreviewCookie(expiredToken); ok {
			t.Fatal("expected expired cookie to be rejected")
		}
	})
}
