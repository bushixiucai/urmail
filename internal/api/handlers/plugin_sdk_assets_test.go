package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPluginSDKAssets_UIJSAndBaseCSS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/_plugin-sdk/ui-base.css", GetPluginSDKUIBaseCSS)
	r.GET("/_plugin-sdk/plugin-ui-sdk.js", GetPluginSDKUIJS)

	t.Run("serves plugin-ui-sdk.js with required headers and bridge API", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin-sdk/plugin-ui-sdk.js", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/javascript; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want application/javascript; charset=utf-8", ct)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=3600" {
			t.Fatalf("Cache-Control = %q, want public, max-age=3600", cc)
		}
		if corp := w.Header().Get("Cross-Origin-Resource-Policy"); corp != "cross-origin" {
			t.Fatalf("Cross-Origin-Resource-Policy = %q, want cross-origin", corp)
		}

		body := w.Body.String()
		for _, token := range []string{
			"urmailPluginUI",
			"UrmailPluginUISDK",
			"createPluginBridge",
			"createPluginUIBridge",
			"urmail:plugin-ui-bridge",
			"context_update",
			"theme_update",
			"document.documentElement.style",
			"onThemeChange",
			"loadTranslations",
			"emitAction",
			"getContext",
			"rpc:",
		} {
			if !strings.Contains(body, token) {
				t.Fatalf("plugin-ui-sdk.js missing expected symbol/token %q", token)
			}
		}
	})

	t.Run("serves ui-base.css with cross-origin CORP", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin-sdk/ui-base.css", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
			t.Fatalf("Content-Type = %q, want text/css; charset=utf-8", ct)
		}
		if corp := w.Header().Get("Cross-Origin-Resource-Policy"); corp != "cross-origin" {
			t.Fatalf("Cross-Origin-Resource-Policy = %q, want cross-origin", corp)
		}
	})
}
