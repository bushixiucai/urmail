package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const defaultPluginUICSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"

// ThemePluginStore abstracts plugin and capability queries needed by PluginRuntimeBootstrapHandler.
type ThemePluginStore interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
	ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error)
}

// ThemeBootstrapUISlot represents a declarative plugin UI slot filtered for the active mailbox domain.
type ThemeBootstrapUISlot struct {
	PluginID        string          `json:"plugin_id"`
	ID              string          `json:"id,omitempty"`
	Slot            string          `json:"slot"`
	Kind            string          `json:"kind,omitempty"`
	LabelKey        string          `json:"label_key,omitempty"`
	TitleKey        string          `json:"title_key,omitempty"`
	Icon            string          `json:"icon,omitempty"`
	IframeURL       string          `json:"iframe_url,omitempty"`
	Path            string          `json:"path,omitempty"`
	Sandbox         []string        `json:"sandbox,omitempty"`
	Action          json.RawMessage `json:"action,omitempty"`
	VisibleWhen     json.RawMessage `json:"visible_when,omitempty"`
	Granted         bool            `json:"granted"`
	ConsentRequired bool            `json:"consent_required"`
}

// PluginRuntimeHomeWidget represents a plugin-contributed workspace home widget.
type PluginRuntimeHomeWidget struct {
	PluginID        string          `json:"plugin_id"`
	ID              string          `json:"id"`
	TitleKey        string          `json:"title_key"`
	Icon            string          `json:"icon,omitempty"`
	Slot            string          `json:"slot,omitempty"`
	Size            string          `json:"size,omitempty"`
	Kind            string          `json:"kind,omitempty"`
	Frameless       bool            `json:"frameless,omitempty"`
	Height          int             `json:"height,omitempty"`
	RPCPath         string          `json:"rpc_path,omitempty"`
	IframeURL       string          `json:"iframe_url,omitempty"`
	Path            string          `json:"path,omitempty"`
	DefaultEnabled  bool            `json:"default_enabled"`
	ConfigSchema    json.RawMessage `json:"config_schema,omitempty"`
	Granted         bool            `json:"granted"`
	ConsentRequired bool            `json:"consent_required"`
}

// PluginRuntimeCommandAction represents a plugin-contributed command palette action.
type PluginRuntimeCommandAction struct {
	PluginID        string   `json:"plugin_id"`
	ID              string   `json:"id"`
	LabelKey        string   `json:"label_key"`
	Keywords        []string `json:"keywords,omitempty"`
	Icon            string   `json:"icon,omitempty"`
	Shortcut        string   `json:"shortcut,omitempty"`
	Action          string   `json:"action,omitempty"`
	Route           string   `json:"route,omitempty"`
	RPCMethod       string   `json:"rpc_method,omitempty"`
	RPCPath         string   `json:"rpc_path,omitempty"`
	Granted         bool     `json:"granted"`
	ConsentRequired bool     `json:"consent_required"`
}

// PluginRuntimeBootstrapHandler serves mailbox plugin runtime metadata
// (UI slots, home widgets, command actions, capabilities) and the /_plugin-ui/ reverse proxy.
type PluginRuntimeBootstrapHandler struct {
	PlatformPool      *db.Pool
	PluginStore       ThemePluginStore
	AccessStore       plugin.WorkspaceAccessStore
	DomainResolver    ThemeDomainResolver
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

func (h *PluginRuntimeBootstrapHandler) domainResolver() ThemeDomainResolver {
	if h != nil && h.DomainResolver != nil {
		return h.DomainResolver
	}
	var pool *db.Pool
	if h != nil {
		pool = h.PlatformPool
	}
	return &pgThemeDomainResolver{pool: pool}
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

// GetMailboxRuntime handles GET /api/v1/mailbox/plugins/runtime.
// It returns enabled, compatible, domain-scoped and org-visible plugins' UI slots,
// home widgets, command actions, and capability providers for the active mailbox.
func (h *PluginRuntimeBootstrapHandler) GetMailboxRuntime(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, deptIDs, groupIDs, _ := resolveMailboxOrgContextFromResolver(ctx, h.domainResolver(), sess.TenantID, sess.MailboxID, sess.Address)

	uiSlots := make([]ThemeBootstrapUISlot, 0)
	homeWidgets := make([]PluginRuntimeHomeWidget, 0)
	commandActions := make([]PluginRuntimeCommandAction, 0)
	capabilities := make(map[string][]string)

	if pStore := h.pluginStore(); pStore != nil {
		if records, err := pStore.ListPlugins(ctx); err == nil {
			access := h.accessStore()
			grantByPlugin := make(map[string]plugin.MailboxPluginGrant)
			if access != nil {
				if grants, grantErr := access.ListMailboxGrants(ctx, sess.TenantID, sess.MailboxID); grantErr == nil {
					for _, g := range grants {
						grantByPlugin[g.PluginID] = g
					}
				}
			}

			allowedIDs := make(map[string]bool, len(records))
			for _, rec := range records {
				if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
					continue
				}
				allowed, allowErr := pStore.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
				if allowErr != nil || !allowed {
					continue
				}
				if access != nil {
					policy, polErr := access.GetVisibilityPolicy(ctx, rec.ID)
					if polErr != nil || !plugin.IsPluginVisibleToMailbox(policy, domainID, deptIDs, groupIDs) {
						continue
					}
				}
				allowedIDs[rec.ID] = true

				granted := len(rec.Manifest.DelegatedScopes) == 0
				consentRequired := len(rec.Manifest.DelegatedScopes) > 0
				if access != nil {
					if grant, hasGrant := grantByPlugin[rec.ID]; hasGrant {
						activeGrant := grant.RevokedAt == nil && grant.AddedToWorkspace
						if len(rec.Manifest.DelegatedScopes) > 0 {
							granted = activeGrant
							consentRequired = !activeGrant
						} else if grant.RevokedAt != nil {
							granted = false
						}
					}
				}

				for _, slot := range rec.Manifest.UISlots {
					if strings.HasPrefix(slot.Slot, "console.") {
						continue
					}
					uiSlots = append(uiSlots, ThemeBootstrapUISlot{
						PluginID:        rec.ID,
						ID:              slot.ID,
						Slot:            slot.Slot,
						Kind:            slot.Kind,
						LabelKey:        slot.LabelKey,
						TitleKey:        slot.TitleKey,
						Icon:            slot.Icon,
						IframeURL:       slot.IframeURL,
						Path:            slot.Path,
						Sandbox:         slices.Clone(slot.Sandbox),
						Action:          slot.Action,
						VisibleWhen:     slot.VisibleWhen,
						Granted:         granted,
						ConsentRequired: consentRequired,
					})
				}

				for _, hw := range rec.Manifest.HomeWidgets {
					defaultEnabled := true
					if hw.DefaultEnabled != nil {
						defaultEnabled = *hw.DefaultEnabled
					}
					homeWidgets = append(homeWidgets, PluginRuntimeHomeWidget{
						PluginID:        rec.ID,
						ID:              hw.ID,
						TitleKey:        hw.TitleKey,
						Icon:            hw.Icon,
						Slot:            hw.Slot,
						Size:            hw.Size,
						Kind:            hw.Kind,
						Frameless:       hw.Frameless,
						Height:          hw.Height,
						RPCPath:         hw.RPCPath,
						IframeURL:       hw.IframeURL,
						Path:            hw.Path,
						DefaultEnabled:  defaultEnabled,
						ConfigSchema:    hw.ConfigSchema,
						Granted:         granted,
						ConsentRequired: consentRequired,
					})
				}

				for _, ca := range rec.Manifest.CommandActions {
					commandActions = append(commandActions, PluginRuntimeCommandAction{
						PluginID:        rec.ID,
						ID:              ca.ID,
						LabelKey:        ca.LabelKey,
						Keywords:        slices.Clone(ca.Keywords),
						Icon:            ca.Icon,
						Shortcut:        ca.Shortcut,
						Action:          ca.Action,
						Route:           ca.Route,
						RPCMethod:       ca.RPCMethod,
						RPCPath:         ca.RPCPath,
						Granted:         granted,
						ConsentRequired: consentRequired,
					})
				}
			}

			if providers, provErr := pStore.ListCapabilityProviders(ctx, "", domainID); provErr == nil {
				for _, prov := range providers {
					if !prov.Enabled || !allowedIDs[prov.PluginID] {
						continue
					}
					capabilities[prov.Capability] = append(capabilities[prov.Capability], prov.PluginID)
				}
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"ui_slots":        uiSlots,
		"home_widgets":    homeWidgets,
		"command_actions": commandActions,
		"capabilities":    capabilities,
	})
}

// ProxyPluginUI handles GET /_plugin-ui/:plugin_id and GET /_plugin-ui/:plugin_id/*path.
// It checks that the target plugin is enabled and not disabled_incompatible before proxying
// to <PluginHostBaseURL>/_plugin-ui/:plugin_id/*path and preserving strict UI security headers.
func (h *PluginRuntimeBootstrapHandler) ProxyPluginUI(c *gin.Context) {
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
	if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
		authError(c, http.StatusForbidden, "PLUGIN_DISABLED")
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
	return "default-src 'none'; script-src " + origin + "/_plugin-ui/" + escapedID + "/ " + origin + "/_plugin-sdk/ 'unsafe-inline'; style-src " + origin + "/_plugin-ui/" + escapedID + "/ " + origin + "/_plugin-sdk/ 'unsafe-inline'; img-src " + origin + "/_plugin-ui/" + escapedID + "/ data:; font-src " + origin + "/_plugin-ui/" + escapedID + "/ data:; connect-src 'none'; frame-src 'self' about: data: blob:; child-src 'self' about: data: blob:; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"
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
