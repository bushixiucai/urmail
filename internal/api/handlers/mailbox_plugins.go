package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"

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

// PluginPackageReader abstracts reading an installed plugin record and its active .urplug archive.
type PluginPackageReader interface {
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
	GetPackage(ctx context.Context, pluginID, version string) (plugin.PackageRecord, error)
}

var pluginLocalePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)

// MailboxPluginsHandler serves generic plugin discovery for authenticated Webmail sessions.
type MailboxPluginsHandler struct {
	PlatformPool  *db.Pool
	PluginStore   MailboxPluginDiscoveryStore
	AccessStore   plugin.WorkspaceAccessStore
	PackageReader PluginPackageReader
}

func (h *MailboxPluginsHandler) packageReader() PluginPackageReader {
	if h != nil && h.PackageReader != nil {
		return h.PackageReader
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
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

// GetPluginI18n serves GET /api/v1/mailbox/plugins/:plugin_id/i18n/:locale
// and GET /api/v1/console/plugins/:plugin_id/i18n/:locale by unpacking
// i18n/<locale>.json (falling back to i18n/en.json) from the active .urplug archive.
func (h *MailboxPluginsHandler) GetPluginI18n(c *gin.Context) {
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}
	locale := strings.TrimSpace(c.Param("locale"))
	if !pluginLocalePattern.MatchString(locale) {
		authError(c, http.StatusBadRequest, "INVALID_LOCALE")
		return
	}
	reader := h.packageReader()
	if reader == nil {
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := reader.GetPlugin(ctx, pluginID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}
	if _, isMailbox := middleware.GetMailboxSession(c); isMailbox {
		if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
	}

	pkg, err := reader.GetPackage(ctx, rec.ID, rec.Version)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "PLUGIN_HOST_UNAVAILABLE")
		return
	}

	archive, err := plugin.UnpackArchive(pkg.PackageBytes)
	if err != nil {
		authError(c, http.StatusInternalServerError, "PLUGIN_PACKAGE_INVALID")
		return
	}

	rawJSON, found := lookupPluginI18nFile(archive.I18nFiles, locale)
	if !found {
		rawJSON, found = lookupPluginI18nFile(archive.I18nFiles, "en")
		if found {
			c.Header("X-Urmail-I18n-Fallback", "en")
		}
	}
	if !found || len(rawJSON) == 0 {
		rawJSON = []byte("{}")
	}

	c.Header("Cache-Control", "public, max-age=300")
	c.Data(http.StatusOK, "application/json; charset=utf-8", rawJSON)
}

func lookupPluginI18nFile(files map[string][]byte, locale string) ([]byte, bool) {
	if len(files) == 0 || locale == "" {
		return nil, false
	}
	target := locale + ".json"
	if data, ok := files[target]; ok {
		return data, true
	}
	for name, data := range files {
		if strings.EqualFold(name, target) {
			return data, true
		}
	}
	return nil, false
}
