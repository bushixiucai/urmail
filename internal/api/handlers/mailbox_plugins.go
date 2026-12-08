package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// ActiveMailboxPlugin describes an enabled WASM plugin visible to Webmail extensions.
type ActiveMailboxPlugin struct {
	ID              string          `json:"id"`
	Version         string          `json:"version"`
	Provides        []string        `json:"provides"`
	UISlots         json.RawMessage `json:"ui_slots"`
	Granted         bool            `json:"granted"`
	ConsentRequired bool            `json:"consent_required"`
}

// MailboxPluginDiscoveryStore abstracts plugin discovery and domain-scope filtering.
type MailboxPluginDiscoveryStore interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
	ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error)
	ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (domainID int64, domainName string, err error)
}

// MailboxPluginsHandler serves generic plugin discovery for authenticated Webmail sessions.
type MailboxPluginsHandler struct {
	PlatformPool *db.Pool
	PluginStore  MailboxPluginDiscoveryStore
	AccessStore  plugin.WorkspaceAccessStore
}

func (h *MailboxPluginsHandler) accessStore() plugin.WorkspaceAccessStore {
	if h != nil && h.AccessStore != nil {
		return h.AccessStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGWorkspaceAccessStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *MailboxPluginsHandler) discoveryStore() MailboxPluginDiscoveryStore {
	if h != nil && h.PluginStore != nil {
		return h.PluginStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgPluginResolver{
			pool:  h.PlatformPool,
			store: plugin.NewPGStore(h.PlatformPool.Pool),
		}
	}
	return nil
}

// ListActive returns all currently enabled plugins and capabilities visible to the mailbox's domain.
func (h *MailboxPluginsHandler) ListActive(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	store := h.discoveryStore()
	if store == nil {
		c.JSON(http.StatusOK, gin.H{
			"plugins":      []ActiveMailboxPlugin{},
			"capabilities": map[string][]string{},
		})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, deptIDs, groupIDs, err := resolveMailboxOrgContextFromResolver(ctx, store, sess.TenantID, sess.MailboxID, sess.Address)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"plugins":      []ActiveMailboxPlugin{},
			"capabilities": map[string][]string{},
		})
		return
	}

	records, err := store.ListPlugins(ctx)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"plugins":      []ActiveMailboxPlugin{},
			"capabilities": map[string][]string{},
		})
		return
	}

	access := h.accessStore()
	grantByPlugin := make(map[string]plugin.MailboxPluginGrant)
	if access != nil {
		if grants, grantErr := access.ListMailboxGrants(ctx, sess.TenantID, sess.MailboxID); grantErr == nil {
			for _, g := range grants {
				grantByPlugin[g.PluginID] = g
			}
		}
	}

	plugins := make([]ActiveMailboxPlugin, 0, len(records))
	allowedIDs := make(map[string]bool, len(records))
	for _, rec := range records {
		if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
			continue
		}
		allowed, allowErr := store.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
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

		plugins = append(plugins, ActiveMailboxPlugin{
			ID:              rec.ID,
			Version:         rec.Version,
			Provides:        provides,
			UISlots:         uiSlots,
			Granted:         granted,
			ConsentRequired: consentRequired,
		})
	}

	capabilities := make(map[string][]string)
	if providers, provErr := store.ListCapabilityProviders(ctx, "", domainID); provErr == nil {
		for _, prov := range providers {
			if !prov.Enabled || !allowedIDs[prov.PluginID] {
				continue
			}
			capabilities[prov.Capability] = append(capabilities[prov.Capability], prov.PluginID)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"plugins":      plugins,
		"capabilities": capabilities,
	})
}
