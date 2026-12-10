package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const defaultPluginUICSP = "sandbox allow-scripts allow-forms; default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"

// ThemePluginStore supplies installed packages to the authenticated UI proxy.
type ThemePluginStore interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
}

// PluginRuntimeBootstrapHandler serves authenticated assets for isolated plugin pages.
type PluginRuntimeBootstrapHandler struct {
	recovery     recoveryHolder
	PlatformPool *db.Pool
	PluginStore  ThemePluginStore
	AccessStore  plugin.WorkspaceAccessStore

	PluginHostBaseURL string
	HTTPClient        *http.Client
}

func (h *PluginRuntimeBootstrapHandler) accessStore() plugin.WorkspaceAccessStore {
	if h == nil {
		return nil
	}
	if h.AccessStore != nil {
		return h.AccessStore
	}
	if h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *PluginRuntimeBootstrapHandler) pluginStore() ThemePluginStore {
	if h == nil {
		return nil
	}
	if h.PluginStore != nil {
		return h.PluginStore
	}
	if h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgPluginResolver{
			pool:  h.PlatformPool,
			store: plugin.NewPGStore(h.PlatformPool.Pool),
		}
	}
	return nil
}

func (h *PluginRuntimeBootstrapHandler) pluginHostBaseURL() string {
	if h != nil && strings.TrimSpace(h.PluginHostBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(h.PluginHostBaseURL), "/")
	}
	return defaultBridgePluginHostURL
}

func (h *PluginRuntimeBootstrapHandler) httpClient() *http.Client {
	if h != nil && h.HTTPClient != nil {
		return h.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// ProxyPluginUI handles GET /_plugin-ui/:plugin_id and GET /_plugin-ui/:plugin_id/*path.
// It checks that the target plugin is enabled and not disabled_incompatible before proxying
// to <PluginHostBaseURL>/_plugin-ui/:plugin_id/*path and preserving strict UI security headers.
func (h *PluginRuntimeBootstrapHandler) ProxyPluginUI(c *gin.Context) {
	global, request := extRecoveryActive(c, h.recovery.get(nil, h.PlatformPool))
	if global || request {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}

	subPath := c.Param("path")
	if hasPluginUIPathTraversal(subPath) || hasPluginUIPathTraversal(c.Request.URL.RawPath) || hasPluginUIPathTraversal(c.Request.RequestURI) {
		authError(c, http.StatusBadRequest, "INVALID_PATH")
		return
	}

	pStore := h.pluginStore()
	if pStore == nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := pStore.GetPlugin(ctx, pluginID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	if !isPluginRunningAndEnabled(rec) {
		authError(c, http.StatusForbidden, "PLUGIN_DISABLED")
		return
	}

	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	access := h.accessStore()
	if access == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	checker, ok := access.(interface {
		IsEnabled(context.Context, string, string, int64, int64) (bool, error)
	})
	if !ok {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	enabled, err := checker.IsEnabled(ctx, plugin.AppPlugin, pluginID, sess.TenantID, sess.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	if !enabled {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	granted, err := access.HasDelegatedScopes(ctx, sess.TenantID, sess.MailboxID, pluginID, rec.Manifest.DelegatedScopes)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	if !granted || !hasAllApprovedScopes(rec.ApprovedScopes, rec.Manifest.DelegatedScopes) {
		authError(c, http.StatusForbidden, "PLUGIN_CONSENT_REQUIRED")
		return
	}

	targetURL := h.pluginHostBaseURL() + "/_plugin-ui/" + url.PathEscape(pluginID)
	if subPath != "" {
		if !strings.HasPrefix(subPath, "/") {
			targetURL += "/" + subPath
		} else {
			targetURL += subPath
		}
	}
	if c.Request.URL.RawQuery != "" {
		targetURL += "?" + c.Request.URL.RawQuery
	}

	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, targetURL, nil)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PATH")
		return
	}
	for _, hdr := range []string{"Accept", "If-None-Match", "If-Modified-Since"} {
		if val := strings.TrimSpace(c.Request.Header.Get(hdr)); val != "" {
			req.Header.Set(hdr, val)
		}
	}

	resp, err := h.httpClient().Do(req)
	if err != nil {
		authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	for _, hdr := range []string{
		"Content-Security-Policy",
		"Cross-Origin-Resource-Policy",
		"X-Content-Type-Options",
		"Referrer-Policy",
		"ETag",
		"Cache-Control",
		"Last-Modified",
	} {
		if val := resp.Header.Get(hdr); val != "" {
			c.Header(hdr, val)
		}
	}

	c.Header("Cache-Control", "private, no-store")
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotModified {
		c.Header("Content-Security-Policy", buildPluginUICSP(c, pluginID))
		if isPluginUIStaticSubresource(resp.Header.Get("Content-Type"), subPath) {
			c.Header("Cross-Origin-Resource-Policy", "cross-origin")
		} else if c.Writer.Header().Get("Cross-Origin-Resource-Policy") == "" {
			c.Header("Cross-Origin-Resource-Policy", "same-origin")
		}
		if c.Writer.Header().Get("X-Content-Type-Options") == "" {
			c.Header("X-Content-Type-Options", "nosniff")
		}
		if c.Writer.Header().Get("Referrer-Policy") == "" {
			c.Header("Referrer-Policy", "no-referrer")
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBridgeResponseBodyBytes))
	if err != nil {
		authError(c, http.StatusBadGateway, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	if resp.StatusCode == http.StatusNotModified || resp.StatusCode == http.StatusNoContent {
		c.Status(resp.StatusCode)
		return
	}

	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Data(resp.StatusCode, contentType, body)
}

func hasAllApprovedScopes(approved, required []string) bool {
	for _, scope := range required {
		if !slices.Contains(approved, scope) {
			return false
		}
	}
	return true
}

func buildPluginUICSP(c *gin.Context, pluginID string) string {
	if c == nil || c.Request == nil {
		return defaultPluginUICSP
	}
	scheme := strings.ToLower(strings.TrimSpace(c.Request.Header.Get("X-Forwarded-Proto")))
	if scheme != "http" && scheme != "https" {
		if c.Request.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	host := strings.TrimSpace(c.Request.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n\v\f;,\"'") {
		return defaultPluginUICSP
	}
	origin := scheme + "://" + host
	escapedID := url.PathEscape(pluginID)
	return "sandbox allow-scripts allow-forms; default-src 'none'; script-src " + origin + "/_plugin-ui/" + escapedID + "/ " + origin + "/_plugin-sdk/ 'unsafe-inline'; style-src " + origin + "/_plugin-ui/" + escapedID + "/ " + origin + "/_plugin-sdk/ 'unsafe-inline'; img-src " + origin + "/_plugin-ui/" + escapedID + "/ data:; font-src " + origin + "/_plugin-ui/" + escapedID + "/ data:; connect-src 'none'; frame-src 'self' about: data: blob:; child-src 'self' about: data: blob:; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"
}

func isPluginUIStaticSubresource(respContentType, subPath string) bool {
	ct := strings.ToLower(strings.TrimSpace(respContentType))
	if ct != "" && !strings.HasPrefix(ct, "text/html") {
		return true
	}
	switch strings.ToLower(path.Ext(subPath)) {
	case ".js", ".mjs", ".css", ".svg", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".woff", ".woff2", ".json", ".map":
		return true
	default:
		return false
	}
}

func hasPluginUIPathTraversal(raw string) bool {
	if raw == "" {
		return false
	}
	if q := strings.IndexByte(raw, '?'); q >= 0 {
		raw = raw[:q]
	}
	if strings.ContainsRune(raw, '\\') || strings.ContainsRune(raw, '\x00') {
		return true
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return true
		}
		if decoded, err := url.PathUnescape(seg); err == nil {
			if decoded == ".." || strings.ContainsRune(decoded, '\\') || strings.ContainsRune(decoded, '\x00') {
				return true
			}
		}
	}
	return false
}
