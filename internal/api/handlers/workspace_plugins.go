package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
	PluginID           string                         `json:"plugin_id"`
	ID                 string                         `json:"id"`
	Name               string                         `json:"name,omitempty"`
	Publisher          string                         `json:"publisher,omitempty"`
	Description        string                         `json:"description,omitempty"`
	Version            string                         `json:"version"`
	Connected          bool                           `json:"connected"`
	AddedToWorkspace   bool                           `json:"added_to_workspace"`
	Provides           []string                       `json:"provides"`
	UISlots            json.RawMessage                `json:"ui_slots"`
	DelegatedScopes    []string                       `json:"delegated_scopes"`
	GrantedScopes      []string                       `json:"granted_scopes"`
	NeedsConsent       bool                           `json:"needs_consent"`
	UserSettingsSchema json.RawMessage                `json:"user_settings_schema,omitempty"`
	NavPlacement       string                         `json:"nav_placement,omitempty"`
	RenderMode         string                         `json:"render_mode,omitempty"`
	Entry              string                         `json:"entry,omitempty"`
	ConsoleMenus       []plugin.ConsoleMenuManifest   `json:"console_menus,omitempty"`
	CommandActions     []plugin.CommandActionManifest `json:"command_actions,omitempty"`
	HomeWidgets        []plugin.HomeWidgetManifest    `json:"home_widgets,omitempty"`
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

func (s *pgWorkspacePluginCatalogStore) ResolveMailboxOrgContext(ctx context.Context, tenantID, mailboxID int64, address string) (int64, []int64, []int64, error) {
	domainID, _, err := s.ResolveMailboxDomain(ctx, mailboxID, address)
	if err != nil {
		return 0, nil, nil, err
	}
	if s.pool == nil || s.pool.Pool == nil || mailboxID <= 0 {
		return domainID, []int64{}, []int64{}, nil
	}

	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	deptIDs := make([]int64, 0)
	deptRows, err := s.pool.Query(pctx,
		`SELECT dm.department_id
		   FROM identity.department_members dm
		   JOIN identity.departments d ON d.id = dm.department_id
		  WHERE d.tenant_id = $1 AND dm.mailbox_id = $2
		  ORDER BY dm.department_id ASC`,
		tenantID, mailboxID,
	)
	if err == nil {
		defer deptRows.Close()
		for deptRows.Next() {
			var id int64
			if scanErr := deptRows.Scan(&id); scanErr == nil && id > 0 {
				deptIDs = append(deptIDs, id)
			}
		}
	}

	groupIDs := make([]int64, 0)
	groupRows, err := s.pool.Query(pctx,
		`SELECT gm.group_id
		   FROM identity.group_members gm
		   JOIN identity.groups g ON g.id = gm.group_id
		  WHERE g.tenant_id = $1 AND gm.mailbox_id = $2
		  ORDER BY gm.group_id ASC`,
		tenantID, mailboxID,
	)
	if err == nil {
		defer groupRows.Close()
		for groupRows.Next() {
			var id int64
			if scanErr := groupRows.Scan(&id); scanErr == nil && id > 0 {
				groupIDs = append(groupIDs, id)
			}
		}
	}

	return domainID, deptIDs, groupIDs, nil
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
	r.GET("/plugins/:id/visibility", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.GetVisibility)
	r.PUT("/plugins/:id/visibility", middleware.RequirePermission(rbac.PermPluginsWrite), h.PutVisibility)
}

// RegisterMailboxRoutes mounts /workspace/apps* onto the mailbox router group.
func (h *WorkspacePluginsHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/workspace/apps", h.ListWorkspaceApps)
	r.POST("/workspace/apps/:plugin_id/grant", h.GrantWorkspaceApp)
	r.DELETE("/workspace/apps/:plugin_id/grant", h.RevokeWorkspaceApp)
}

// GetVisibility handles GET /plugins/:id/visibility.
func (h *WorkspacePluginsHandler) GetVisibility(c *gin.Context) {
	if !requireAllDomainsScope(c) {
		return
	}
	pluginID := strings.TrimSpace(c.Param("id"))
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
	pluginID := strings.TrimSpace(c.Param("id"))
	if pluginID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "plugin id is required"})
		return
	}

	var req struct {
		VisibilityMode string  `json:"visibility_mode" binding:"required"`
		DomainIDs      []int64 `json:"domain_ids"`
		DepartmentIDs  []int64 `json:"department_ids"`
		GroupIDs       []int64 `json:"group_ids"`
	}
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
	if _, err := catalog.GetPlugin(ctx, pluginID); err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load plugin"})
		return
	}

	saved, err := access.SetVisibilityPolicy(ctx, plugin.VisibilityPolicy{
		PluginID:       pluginID,
		VisibilityMode: mode,
		DomainIDs:      req.DomainIDs,
		DepartmentIDs:  req.DepartmentIDs,
		GroupIDs:       req.GroupIDs,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save visibility policy"})
		return
	}
	c.JSON(http.StatusOK, saved)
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
		uiSlots := json.RawMessage("[]")
		if len(rec.Manifest.UISlots) > 0 {
			if rawSlots, mErr := json.Marshal(rec.Manifest.UISlots); mErr == nil {
				uiSlots = rawSlots
			}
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
		if rec.Manifest.Frontend != nil && rec.Manifest.Frontend.RenderMode == "esm" && !hasWorkspaceAppIframeSlot(rec.Manifest.UISlots) {
			renderMode = "esm"
		}

		apps = append(apps, WorkspaceAppItem{
			PluginID:           rec.ID,
			ID:                 rec.ID,
			Name:               rec.Manifest.Name,
			Publisher:          rec.Manifest.Publisher,
			Description:        rec.Manifest.Description,
			Version:            rec.Version,
			Connected:          activeGrant,
			AddedToWorkspace:   activeGrant,
			Provides:           provides,
			UISlots:            uiSlots,
			DelegatedScopes:    delegated,
			GrantedScopes:      grantedScopes,
			NeedsConsent:       needsConsent,
			UserSettingsSchema: rec.Manifest.UserSettingsSchema,
			NavPlacement:       rec.Manifest.NavPlacement,
			RenderMode:         renderMode,
			ConsoleMenus:       slices.Clone(rec.Manifest.ConsoleMenus),
			CommandActions:     slices.Clone(rec.Manifest.CommandActions),
			HomeWidgets:        slices.Clone(rec.Manifest.HomeWidgets),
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
		c.JSON(http.StatusForbidden, gin.H{"error": "plugin is not enabled"})
		return
	}

	domainID, deptIDs, groupIDs, err := catalog.ResolveMailboxOrgContext(ctx, sess.TenantID, sess.MailboxID, sess.Address)
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "plugin is not visible to mailbox"})
		return
	}
	allowedDomain, domainErr := catalog.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
	if domainErr != nil || !allowedDomain {
		c.JSON(http.StatusForbidden, gin.H{"error": "plugin is not allowed for domain"})
		return
	}
	policy, polErr := access.GetVisibilityPolicy(ctx, rec.ID)
	if polErr != nil || !plugin.IsPluginVisibleToMailbox(policy, domainID, deptIDs, groupIDs) {
		c.JSON(http.StatusForbidden, gin.H{"error": "plugin is not visible to mailbox"})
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

func hasWorkspaceAppIframeSlot(slots []plugin.UISlotManifest) bool {
	for _, s := range slots {
		if s.Slot == "workspace.app@1" && s.Kind != "esm" {
			return true
		}
	}
	return false
}

func isPluginRunningAndEnabled(rec plugin.PluginRecord) bool {
	if !rec.Enabled {
		return false
	}
	if rec.Status == "" {
		return true
	}
	return rec.Status == plugin.StatusRunning
}
