package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

func attachTestAdmin(isSuper bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
			UserID:       1,
			IsSuperAdmin: isSuper,
			RolePreset:   rbac.PresetMailAdmin,
			Permissions:  []string{rbac.PermSystemManage},
		})
		c.Set(middleware.ContextTenantID, int64(1))
		c.Next()
	}
}

func TestRequireSuperAdminMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/non-super", attachTestAdmin(false), middleware.RequireSuperAdmin(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	r.GET("/super", attachTestAdmin(true), middleware.RequireSuperAdmin(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req1 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/non-super", nil)
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)
	if w1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-super-admin, got %d", w1.Code)
	}

	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/super", nil)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for super-admin, got %d", w2.Code)
	}
}

func TestCaddySitesPreviewAndMailProxyRejection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &CaddySitesHandler{
		MyHostname: "box.example.com",
		PublicIPv4: "203.0.113.10",
	}
	r := gin.New()
	r.Use(attachTestAdmin(true), middleware.RequireSuperAdmin())
	r.POST("/preview", h.Preview)
	r.POST("/dns-probe", h.DNSProbe)

	// Valid static + reverse_proxy route preview
	okBody, _ := json.Marshal(map[string]any{
		"site_key": "blog-site",
		"domain":   "blog.example.com",
		"mode":     "static",
		"routes": []map[string]any{
			{"path_pattern": "/api/*", "strip_prefix": true, "route_type": "reverse_proxy", "target": "http://127.0.0.1:9000"},
		},
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/preview", bytes.NewReader(okBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "blog.example.com") {
		t.Fatalf("expected 200 preview, got %d: %s", w.Code, w.Body.String())
	}

	// Blocked internal port
	badPortBody, _ := json.Marshal(map[string]any{
		"site_key":     "bad-port",
		"domain":       "bad.example.com",
		"mode":         "reverse_proxy",
		"upstream_url": "http://127.0.0.1:8080",
	})
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/preview", bytes.NewReader(badPortBody))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for blocked internal port, got %d: %s", w2.Code, w2.Body.String())
	}

	// Mail host Cloudflare proxy rejection
	mailProxyBody, _ := json.Marshal(map[string]any{
		"domain":             "mail.example.com",
		"dns_record_type":    "a_aaaa",
		"cloudflare_proxied": true,
	})
	req3 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/dns-probe", bytes.NewReader(mailProxyBody))
	req3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusBadRequest || !strings.Contains(w3.Body.String(), "CADDY_SITE_MAIL_HOST_PROXY_FORBIDDEN") {
		t.Fatalf("expected 400 mail host proxy forbidden, got %d: %s", w3.Code, w3.Body.String())
	}

	// Independent web host Cloudflare proxy allowed
	webProxyBody, _ := json.Marshal(map[string]any{
		"domain":             "blog.example.com",
		"dns_record_type":    "a_aaaa",
		"cloudflare_proxied": true,
	})
	req4 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/dns-probe", bytes.NewReader(webProxyBody))
	req4.Header.Set("Content-Type", "application/json")
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK || !strings.Contains(w4.Body.String(), `"proxy_allowed":true`) {
		t.Fatalf("expected 200 proxy_allowed=true, got %d: %s", w4.Code, w4.Body.String())
	}
}
