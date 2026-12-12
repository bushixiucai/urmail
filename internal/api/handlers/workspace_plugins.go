package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// WorkspacePluginCatalogStore abstracts plugin metadata lookup and mailbox org
// membership resolution for workspace plugin discovery and consent endpoints.
type WorkspacePluginCatalogStore interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
	ResolveMailboxOrgContext(ctx context.Context, tenantID, mailboxID int64, address string) (domainID int64, deptIDs []int64, groupIDs []int64, err error)
}

// WorkspaceAppItem describes an enabled, visible plugin in GET /workspace/apps.
type WorkspaceAppItem struct {
	PluginID           string                       `json:"plugin_id"`
	ID                 string                       `json:"id"`
	Name               string                       `json:"name,omitempty"`
	Publisher          string                       `json:"publisher,omitempty"`
	Description        string                       `json:"description,omitempty"`
	Version            string                       `json:"version"`
	Icon               string                       `json:"icon,omitempty"`
	IconURL            string                       `json:"icon_url,omitempty"`
	Connected          bool                         `json:"connected"`
	AddedToWorkspace   bool                         `json:"added_to_workspace"`
	Provides           []string                     `json:"provides"`
	DelegatedScopes    []string                     `json:"delegated_scopes"`
	GrantedScopes      []string                     `json:"granted_scopes"`
	NeedsConsent       bool                         `json:"needs_consent"`
	SettingsTab        string                       `json:"settings_tab,omitempty"`
	UserSettingsSchema json.RawMessage              `json:"user_settings_schema,omitempty"`
	RenderMode         string                       `json:"render_mode,omitempty"`
	Entry              string                       `json:"entry,omitempty"`
	ConsoleMenus       []plugin.ConsoleMenuManifest `json:"console_menus,omitempty"`
	// Unsigned 标记自建的声明式应用（local.*，无签名）；render_mode 此时为 "declarative"，
	// 由前端经 /mailbox/apps/:id/{views,query,actions} 渲染（M2-B）。
	Unsigned bool `json:"unsigned,omitempty"`
}

// WorkspacePluginsHandler serves W5 plugin visibility policy management (console)
// and workspace app discovery/delegated scope grants (mailbox).
type WorkspacePluginsHandler struct {
	PlatformPool *db.Pool
	PluginStore  WorkspacePluginCatalogStore
	AccessStore  plugin.WorkspaceAccessStore
}

type pgWorkspacePluginCatalogStore struct {
	pgPluginResolver
}

func (h *WorkspacePluginsHandler) catalogStore() WorkspacePluginCatalogStore {
	if h != nil && h.PluginStore != nil {
		return h.PluginStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgWorkspacePluginCatalogStore{
			pgPluginResolver: pgPluginResolver{
				pool:  h.PlatformPool,
				store: plugin.NewPGStore(h.PlatformPool.Pool),
			},
		}
	}
	return nil
}

func (h *WorkspacePluginsHandler) accessStore() plugin.WorkspaceAccessStore {
	if h != nil && h.AccessStore != nil {
		return h.AccessStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
	}
	return nil
}

// RegisterConsoleRoutes mounts /plugins/:id/visibility onto the console router group.
func (h *WorkspacePluginsHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/apps/builtin/:builtin_id/visibility", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.GetVisibility)
	r.PUT("/apps/builtin/:builtin_id/visibility", middleware.RequirePermission(rbac.PermPluginsWrite), h.PutVisibility)
	r.GET("/plugins/:id/visibility", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.GetVisibility)
	r.PUT("/plugins/:id/visibility", middleware.RequirePermission(rbac.PermPluginsWrite), h.PutVisibility)
}

// RegisterMailboxRoutes mounts /workspace/apps* onto the mailbox router group.
func (h *WorkspacePluginsHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/workspace/apps", h.ListWorkspaceApps)
	r.GET("/workspace/builtin-apps", h.ListBuiltinApps)
	r.POST("/workspace/apps/:plugin_id/grant", h.GrantWorkspaceApp)
	r.DELETE("/workspace/apps/:plugin_id/grant", h.RevokeWorkspaceApp)
}

// ListBuiltinApps returns the core applications enabled for this mailbox.
func (h *WorkspacePluginsHandler) ListBuiltinApps(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	access := h.appPolicyStore()
	if access == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	domain, depts, groups, err := access.ResolveMailboxAudience(c.Request.Context(), sess.TenantID, sess.MailboxID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	var apps []plugin.BuiltinApp
	for _, app := range plugin.BuiltinApps() {
		policy, err := access.GetAppPolicy(c.Request.Context(), plugin.AppBuiltin, app.ID)
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			return
		}
		if plugin.IsPluginVisibleToMailbox(policy, domain, depts, groups) {
			apps = append(apps, app)
		}
	}
	c.JSON(http.StatusOK, gin.H{"apps": apps})
}

// GetVisibility handles GET /plugins/:id/visibility.
func (h *WorkspacePluginsHandler) GetVisibility(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	builtin := strings.TrimSpace(c.Param("builtin_id"))
	pluginID := strings.TrimSpace(c.Param("id"))
	if builtin != "" {
		pluginID = builtin
	}
	if pluginID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "plugin id is required"})
		return
	}
	catalog := h.catalogStore()
	access := h.accessStore()
	if catalog == nil || access == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if builtin != "" {
		store := h.appPolicyStore()
		if store == nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			return
		}
		p, err := store.GetAppPolicy(ctx, plugin.AppBuiltin, builtin)
		if err != nil {
			writePolicyError(c, err)
			return
		}
		c.JSON(http.StatusOK, p)
		return
	}
	if _, err := catalog.GetPlugin(ctx, pluginID); err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load plugin"})
		return
	}

	policy, err := access.GetVisibilityPolicy(ctx, pluginID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load visibility policy"})
		return
	}
	c.JSON(http.StatusOK, policy)
}

// PutVisibility handles PUT /plugins/:id/visibility.
func (h *WorkspacePluginsHandler) PutVisibility(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	builtin := strings.TrimSpace(c.Param("builtin_id"))
	pluginID := strings.TrimSpace(c.Param("id"))
	if builtin != "" {
		pluginID = builtin
	}
	if pluginID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "plugin id is required"})
		return
	}

	var req plugin.VisibilityPolicy
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	mode := strings.TrimSpace(req.VisibilityMode)
	if !plugin.IsValidVisibilityMode(mode) {
		c.JSON(http.StatusBadRequest, gin.H{"error": plugin.ErrInvalidVisibilityMode.Error()})
		return
	}

	catalog := h.catalogStore()
	access := h.accessStore()
	if catalog == nil || access == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	req.PluginID = pluginID
	req.VisibilityMode = mode
	if builtin != "" {
		store := h.appPolicyStore()
		if store == nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			return
		}
		p, err := store.SetAppPolicy(ctx, plugin.AppBuiltin, req)
		if err != nil {
			writePolicyError(c, err)
			return
		}
		c.JSON(http.StatusOK, p)
		return
	}
	if _, err := catalog.GetPlugin(ctx, pluginID); err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load plugin"})
		return
	}

	saved, err := access.SetVisibilityPolicy(ctx, req)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save visibility policy"})
		return
	}
	c.JSON(http.StatusOK, saved)
}

func (h *WorkspacePluginsHandler) appPolicyStore() *plugin.PGWorkspaceAccessStore {
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
}

func writePolicyError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, plugin.ErrImmutableApp):
		authError(c, http.StatusConflict, "APP_ALWAYS_ENABLED")
	case errors.Is(err, plugin.ErrPluginNotFound):
		authError(c, http.StatusNotFound, "NOT_FOUND")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}

// ListWorkspaceApps handles GET /workspace/apps.
func (h *WorkspacePluginsHandler) ListWorkspaceApps(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	catalog := h.catalogStore()
	access := h.accessStore()
	if catalog == nil || access == nil {
		c.JSON(http.StatusOK, gin.H{"apps": []WorkspaceAppItem{}})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, deptIDs, groupIDs, err := catalog.ResolveMailboxOrgContext(ctx, sess.TenantID, sess.MailboxID, sess.Address)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"apps": []WorkspaceAppItem{}})
		return
	}

	records, err := catalog.ListPlugins(ctx)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"apps": []WorkspaceAppItem{}})
		return
	}

	grants, err := access.ListMailboxGrants(ctx, sess.TenantID, sess.MailboxID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load mailbox grants"})
		return
	}
	grantByPlugin := make(map[string]plugin.MailboxPluginGrant, len(grants))
	for _, g := range grants {
		grantByPlugin[g.PluginID] = g
	}

	apps := make([]WorkspaceAppItem, 0, len(records))
	for _, rec := range records {
		if !isPluginRunningAndEnabled(rec) {
			continue
		}
		allowedDomain, domainErr := catalog.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
		if domainErr != nil || !allowedDomain {
			continue
		}
		policy, polErr := access.GetVisibilityPolicy(ctx, rec.ID)
		if polErr != nil || !plugin.IsPluginVisibleToMailbox(policy, domainID, deptIDs, groupIDs) {
			continue
		}

		provides := slices.Clone(rec.Manifest.Provides)
		if provides == nil {
			provides = []string{}
		}
		delegated := slices.Clone(rec.Manifest.DelegatedScopes)
		if delegated == nil {
			delegated = []string{}
		}

		grant, hasGrant := grantByPlugin[rec.ID]
		activeGrant := hasGrant && grant.RevokedAt == nil && grant.AddedToWorkspace
		grantedScopes := []string{}
		if activeGrant && len(grant.GrantedScopes) > 0 {
			grantedScopes = slices.Clone(grant.GrantedScopes)
		}

		needsConsent := false
		if len(delegated) > 0 {
			if !activeGrant {
				needsConsent = true
			} else {
				for _, scope := range delegated {
					if !slices.Contains(grantedScopes, scope) {
						needsConsent = true
						break
					}
				}
			}
		}

		renderMode := ""
		settingsTab := ""
		if rec.Manifest.Providers != nil {
			for _, action := range rec.Manifest.Providers.UIActions {
				if action.Point == "settings.tabs" {
					settingsTab = action.ID
					break
				}
			}
		}
		entry := ""
		if rec.Manifest.Providers != nil && len(rec.Manifest.Providers.Navigation) > 0 {
			entry = rec.Manifest.Providers.Navigation[0].Page
			renderMode = "iframe"
		}
		unsigned := false
		if rec.Manifest.IsDeclarative() {
			renderMode, unsigned = "declarative", true
		}
		icon, iconURL := resolveWorkspaceAppIcon(rec)
		apps = append(apps, WorkspaceAppItem{
			PluginID:           rec.ID,
			ID:                 rec.ID,
			Name:               rec.Manifest.Name,
			Publisher:          rec.Manifest.Publisher,
			Description:        rec.Manifest.Description,
			Version:            rec.Version,
			Icon:               icon,
			IconURL:            iconURL,
			Connected:          activeGrant,
			AddedToWorkspace:   activeGrant,
			Provides:           provides,
			DelegatedScopes:    delegated,
			GrantedScopes:      grantedScopes,
			NeedsConsent:       needsConsent,
			SettingsTab:        settingsTab,
			UserSettingsSchema: rec.Manifest.UserSettingsSchema,
			RenderMode:         renderMode,
			Entry:              entry,
			ConsoleMenus:       slices.Clone(rec.Manifest.ConsoleMenus),
			Unsigned:           unsigned,
		})
	}

	c.JSON(http.StatusOK, gin.H{"apps": apps})
}

// GrantWorkspaceApp handles POST /workspace/apps/:plugin_id/grant.
func (h *WorkspacePluginsHandler) GrantWorkspaceApp(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if pluginID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "plugin_id is required"})
		return
	}

	var req struct {
		Scopes          []string `json:"scopes"`
		DelegatedScopes []string `json:"delegated_scopes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	if req.Scopes == nil && req.DelegatedScopes != nil {
		req.Scopes = req.DelegatedScopes
	}

	catalog := h.catalogStore()
	access := h.accessStore()
	if catalog == nil || access == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := catalog.GetPlugin(ctx, pluginID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load plugin"})
		return
	}
	if !isPluginRunningAndEnabled(rec) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}

	domainID, deptIDs, groupIDs, err := catalog.ResolveMailboxOrgContext(ctx, sess.TenantID, sess.MailboxID, sess.Address)
	if err != nil {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	allowedDomain, domainErr := catalog.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
	if domainErr != nil || !allowedDomain {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	policy, polErr := access.GetVisibilityPolicy(ctx, rec.ID)
	if polErr != nil || !plugin.IsPluginVisibleToMailbox(policy, domainID, deptIDs, groupIDs) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}

	allowedScopes := make([]string, 0, len(rec.Manifest.DelegatedScopes))
	for _, s := range rec.Manifest.DelegatedScopes {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && slices.Contains(rec.ApprovedScopes, trimmed) && !slices.Contains(allowedScopes, trimmed) {
			allowedScopes = append(allowedScopes, trimmed)
		}
	}

	var dedupedScopes []string
	if req.Scopes == nil {
		dedupedScopes = slices.Clone(allowedScopes)
	} else {
		dedupedScopes = make([]string, 0, len(req.Scopes))
		seen := make(map[string]struct{}, len(req.Scopes))
		for _, s := range req.Scopes {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" {
				continue
			}
			if !slices.Contains(allowedScopes, trimmed) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "requested scope is not allowed by plugin delegated_scopes and approved_scopes"})
				return
			}
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				dedupedScopes = append(dedupedScopes, trimmed)
			}
		}
	}

	grant, err := access.GrantScopes(ctx, sess.TenantID, sess.MailboxID, rec.ID, dedupedScopes)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to record grant"})
		return
	}
	recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, sess.TenantID, 0, "workspace.app.grant", "plugin", rec.ID, gin.H{
		"outcome":        "succeeded",
		"mailbox_id":     sess.MailboxID,
		"granted_scopes": grant.GrantedScopes,
	})
	c.JSON(http.StatusOK, gin.H{
		"grant":              grant,
		"added_to_workspace": grant.AddedToWorkspace,
	})
}

// RevokeWorkspaceApp handles DELETE /workspace/apps/:plugin_id/grant.
func (h *WorkspacePluginsHandler) RevokeWorkspaceApp(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if pluginID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "plugin_id is required"})
		return
	}

	access := h.accessStore()
	if access == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if err := access.RevokeGrant(ctx, sess.TenantID, sess.MailboxID, pluginID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to revoke grant"})
		return
	}
	recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, sess.TenantID, 0, "workspace.app.revoke", "plugin", pluginID, gin.H{
		"outcome":    "succeeded",
		"mailbox_id": sess.MailboxID,
	})
	c.JSON(http.StatusOK, gin.H{
		"plugin_id":          pluginID,
		"added_to_workspace": false,
		"revoked":            true,
	})
}

func isPluginRunningAndEnabled(rec plugin.PluginRecord) bool {
	if !rec.Enabled {
		return false
	}
	if rec.Status == "" {
		return true
	}
	return rec.Status == plugin.StatusRunning || (rec.Status == plugin.StatusPendingReapproval && rec.ActiveVersion != "" && rec.ApprovedByOperator)
}

func resolveWorkspaceAppIcon(rec plugin.PluginRecord) (icon string, iconURL string) {
	candidates := make([]string, 0, 2)
	if v := strings.TrimSpace(rec.Manifest.Icon); v != "" {
		candidates = append(candidates, v)
	}
	if rec.Manifest.Providers != nil && len(rec.Manifest.Providers.Navigation) > 0 {
		if v := strings.TrimSpace(rec.Manifest.Providers.Navigation[0].Icon); v != "" {
			candidates = append(candidates, v)
		}
	}

	version := strings.TrimSpace(rec.ActiveVersion)
	if version == "" {
		version = strings.TrimSpace(rec.Version)
	}
	digestTag := extDigestTag(rec.ImageDigest, nil)
	canBuildURL := pluginSlugPattern.MatchString(rec.ID) && isValidExtVersion(version) && isValidExtDigestTag(digestTag)

	for _, raw := range candidates {
		if cleanPath, ok := cleanWorkspaceIconAssetPath(raw); ok {
			if iconURL == "" && canBuildURL {
				iconURL = "/_ext/plugins/" + rec.ID + "/" + version + "/" + digestTag + "/" + cleanPath
			}
			continue
		}
		if icon == "" && isWorkspaceIconToken(raw) {
			icon = raw
		}
	}
	return icon, iconURL
}

func cleanWorkspaceIconAssetPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "://") || strings.ContainsRune(s, '\\') || strings.ContainsRune(s, '\x00') || strings.HasPrefix(s, "/") {
		return "", false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	switch strings.ToLower(path.Ext(s)) {
	case ".svg", ".png", ".webp", ".jpg", ".jpeg":
	default:
		return "", false
	}
	return sanitizeExtAssetPath(s)
}

func isWorkspaceIconToken(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 64 {
		return false
	}
	for i, r := range s {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i == 0 {
			if !isAlphaNum {
				return false
			}
			continue
		}
		if !isAlphaNum && r != '-' && r != '_' {
			return false
		}
	}
	return true
}
