package handlers

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainSettings "github.com/bushixiucai/urmail/internal/domain/settings"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/store"
)

const defaultPluginUICSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"

// ThemePluginStore abstracts plugin and capability queries needed by ThemeBootstrapHandler.
type ThemePluginStore interface {
	ListPlugins(ctx context.Context) ([]plugin.PluginRecord, error)
	GetPlugin(ctx context.Context, pluginID string) (plugin.PluginRecord, error)
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
	ListCapabilityProviders(ctx context.Context, capability string, domainID int64) ([]plugin.CapabilityProviderRecord, error)
}

// ThemeDomainResolver abstracts mailbox and public host domain lookups.
type ThemeDomainResolver interface {
	ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (domainID int64, domainName string, err error)
	ResolveDomainByHost(ctx context.Context, hostOrDomain string) (domainID int64, domainName string, err error)
}

// ThemeBrandResolver abstracts safe public brand lookups for login-skin responses.
type ThemeBrandResolver interface {
	ResolvePublicBrand(ctx context.Context, host string) (PublicBrand, error)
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

// PublicLoginSkin represents the sanitized theme tokens and metadata returned on public login routes.
type PublicLoginSkin struct {
	ID        string          `json:"id"`
	ThemeType string          `json:"theme_type"`
	Version   string          `json:"version"`
	Tokens    json.RawMessage `json:"tokens"`
	Fallback  bool            `json:"fallback"`
	CSPHeader string          `json:"csp_header"`
}

// UserChoiceThemeItem describes an allowlisted skin theme selectable by mailbox users.
type UserChoiceThemeItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ThemeType string `json:"theme_type"`
}

// ThemeBootstrapHandler serves theme bootstrap metadata, public login skin tokens,
// and the /_plugin-ui/ proxy to urmail-plugin-host.
type ThemeBootstrapHandler struct {
	PlatformPool      *db.Pool
	Themes            *theme.Service
	ThemeStore        theme.Store
	AppearanceStore   theme.AppearanceStore
	SettingsStore     MailboxSelfSettingsStore
	PluginStore       ThemePluginStore
	AccessStore       plugin.WorkspaceAccessStore
	DomainResolver    ThemeDomainResolver
	BrandResolver     ThemeBrandResolver
	PluginHostBaseURL string
	HTTPClient        *http.Client
	AppName           string
	PrimaryHost       string
	CoreVersion       string
	SigningKey        []byte
}

func (h *ThemeBootstrapHandler) accessStore() plugin.WorkspaceAccessStore {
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

func (h *ThemeBootstrapHandler) settingsStore() MailboxSelfSettingsStore {
	if h == nil {
		return nil
	}
	if h.SettingsStore != nil {
		return h.SettingsStore
	}
	if h.PlatformPool != nil {
		return StoreMailboxSelfSettings{Pool: h.PlatformPool}
	}
	return nil
}

func (h *ThemeBootstrapHandler) appearanceStore() theme.AppearanceStore {
	if h == nil {
		return nil
	}
	if h.AppearanceStore != nil {
		return h.AppearanceStore
	}
	if h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return theme.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *ThemeBootstrapHandler) resolveAppearance(ctx context.Context, domainID int64, themeID string) (theme.SiteIdentity, theme.ThemeOptionsPayload, gin.H) {
	aStore := h.appearanceStore()
	_, tStore := h.themeServiceAndStore()
	identity, ucEnabled, ucThemeIDs := resolveAppearanceConfig(ctx, aStore, domainID)
	var manifestOpts theme.ThemeOptionsPayload
	if tStore != nil && themeID != "" {
		if rec, err := tStore.GetTheme(ctx, themeID); err == nil {
			manifestOpts = rec.Manifest.DefaultOptionsPayload()
		}
	}
	options := resolveThemeOptionsWithManifest(ctx, aStore, domainID, themeID, manifestOpts)
	return identity, options, gin.H{
		"enabled":   ucEnabled,
		"theme_ids": ucThemeIDs,
	}
}

func resolveAppearanceConfig(ctx context.Context, aStore theme.AppearanceStore, domainID int64) (theme.SiteIdentity, bool, []string) {
	if aStore == nil {
		return theme.SiteIdentity{}, false, []string{}
	}

	var platformSettings, domainSettings theme.AppearanceSettingsRecord
	if ps, err := aStore.GetAppearanceSettings(ctx, theme.ScopePlatform, nil); err == nil {
		platformSettings = ps
	}
	if domainID > 0 {
		if ds, err := aStore.GetAppearanceSettings(ctx, theme.ScopeDomain, &domainID); err == nil {
			domainSettings = ds
		}
	}

	identity := theme.MergeSiteIdentity(platformSettings.Identity, domainSettings.Identity)

	ucEnabled := platformSettings.UserChoiceEnabled
	ucThemeIDs := platformSettings.UserChoiceThemeIDs
	if domainID > 0 && domainSettings.Scope == theme.ScopeDomain && (domainSettings.UserChoiceEnabled || len(domainSettings.UserChoiceThemeIDs) > 0) {
		ucEnabled = domainSettings.UserChoiceEnabled
		ucThemeIDs = domainSettings.UserChoiceThemeIDs
	}
	if ucThemeIDs == nil {
		ucThemeIDs = []string{}
	}
	return identity, ucEnabled, ucThemeIDs
}

func resolveThemeOptions(ctx context.Context, aStore theme.AppearanceStore, domainID int64, themeID string) theme.ThemeOptionsPayload {
	return resolveThemeOptionsWithManifest(ctx, aStore, domainID, themeID, theme.ThemeOptionsPayload{})
}

func resolveThemeOptionsWithManifest(ctx context.Context, aStore theme.AppearanceStore, domainID int64, themeID string, manifestOpts theme.ThemeOptionsPayload) theme.ThemeOptionsPayload {
	var platformOpts, domainOpts theme.ThemeOptionsRecord
	if aStore != nil && themeID != "" {
		if po, err := aStore.GetThemeOptions(ctx, theme.ScopePlatform, nil, themeID); err == nil {
			platformOpts = po
		}
		if domainID > 0 {
			if do, err := aStore.GetThemeOptions(ctx, theme.ScopeDomain, &domainID, themeID); err == nil {
				domainOpts = do
			}
		}
	}
	var baseOpts theme.ThemeOptionsPayload
	if b, ok := theme.GetBuiltinTheme(themeID); ok && len(b.DefaultOptions) > 0 {
		_ = json.Unmarshal(b.DefaultOptions, &baseOpts)
	}
	return theme.MergeThemeOptions(baseOpts, manifestOpts, platformOpts.Options, domainOpts.Options)
}

func (h *ThemeBootstrapHandler) themeServiceAndStore() (*theme.Service, theme.Store) {
	if h == nil {
		return nil, nil
	}
	tStore := h.ThemeStore
	if tStore == nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		tStore = theme.NewPGStore(h.PlatformPool.Pool)
	}
	tSvc := h.Themes
	if tSvc == nil && tStore != nil {
		tSvc = theme.NewService(tStore)
		if strings.TrimSpace(h.CoreVersion) != "" {
			tSvc.SetCoreVersion(h.CoreVersion)
		}
	}
	return tSvc, tStore
}

func (h *ThemeBootstrapHandler) pluginStore() ThemePluginStore {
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

func (h *ThemeBootstrapHandler) domainResolver() ThemeDomainResolver {
	if h != nil && h.DomainResolver != nil {
		return h.DomainResolver
	}
	var pool *db.Pool
	if h != nil {
		pool = h.PlatformPool
	}
	return &pgThemeDomainResolver{pool: pool}
}

func (h *ThemeBootstrapHandler) brandResolver() ThemeBrandResolver {
	if h != nil && h.BrandResolver != nil {
		return h.BrandResolver
	}
	var pool *db.Pool
	var appName, primaryHost string
	if h != nil {
		pool = h.PlatformPool
		appName = h.AppName
		primaryHost = h.PrimaryHost
	}
	return &pgThemeBrandResolver{
		pool:        pool,
		appName:     appName,
		primaryHost: primaryHost,
	}
}

func (h *ThemeBootstrapHandler) pluginHostBaseURL() string {
	if h != nil && strings.TrimSpace(h.PluginHostBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(h.PluginHostBaseURL), "/")
	}
	return defaultBridgePluginHostURL
}

func (h *ThemeBootstrapHandler) httpClient() *http.Client {
	if h != nil && h.HTTPClient != nil {
		return h.HTTPClient
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// GetMailboxBootstrap handles GET /api/v1/mailbox/theme/bootstrap.
// It resolves the mailbox's domain theme (with ?fallback_theme=1 and ?preview_theme=<id>
// support) and returns enabled, compatible, domain-scoped plugin UI slots and capabilities.
func (h *ThemeBootstrapHandler) GetMailboxBootstrap(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, deptIDs, groupIDs, _ := resolveMailboxOrgContextFromResolver(ctx, h.domainResolver(), sess.TenantID, sess.MailboxID, sess.Address)

	forceFallback := c.Query("fallback_theme") == "1" || strings.EqualFold(c.Query("fallback_theme"), "true")
	previewThemeID := strings.TrimSpace(c.Query("preview_theme"))
	if previewThemeID != "" {
		rawCookie, err := c.Cookie(ThemePreviewCookieName)
		if err != nil {
			previewThemeID = ""
		} else if verifiedThemeID, ok := h.verifyPreviewCookie(rawCookie); !ok || verifiedThemeID != previewThemeID {
			previewThemeID = ""
		}
	}

	resolved := h.resolveMailboxTheme(ctx, domainID, forceFallback, previewThemeID)

	uiSlots := make([]ThemeBootstrapUISlot, 0)
	homeWidgets := make([]gin.H, 0)
	commandActions := make([]gin.H, 0)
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
					homeWidgets = append(homeWidgets, gin.H{
						"plugin_id":        rec.ID,
						"id":               hw.ID,
						"title_key":        hw.TitleKey,
						"icon":             hw.Icon,
						"size":             hw.Size,
						"kind":             hw.Kind,
						"rpc_path":         hw.RPCPath,
						"iframe_url":       hw.IframeURL,
						"path":             hw.Path,
						"granted":          granted,
						"consent_required": consentRequired,
					})
				}
				for _, ca := range rec.Manifest.CommandActions {
					commandActions = append(commandActions, gin.H{
						"plugin_id":        rec.ID,
						"id":               ca.ID,
						"label_key":        ca.LabelKey,
						"keywords":         ca.Keywords,
						"icon":             ca.Icon,
						"shortcut":         ca.Shortcut,
						"action":           ca.Action,
						"route":            ca.Route,
						"rpc_method":       ca.RPCMethod,
						"rpc_path":         ca.RPCPath,
						"granted":          granted,
						"consent_required": consentRequired,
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

	var userPrefs theme.UserAppearancePrefs
	if sStore := h.settingsStore(); sStore != nil {
		if settings, err := sStore.Settings(ctx, sess.TenantID, sess.MailboxID); err == nil {
			userPrefs = extractAppearancePrefs(settings.Preferences)
		}
	}

	aStore := h.appearanceStore()
	tSvc, tStore := h.themeServiceAndStore()
	identity, ucEnabled, ucThemeIDs := resolveAppearanceConfig(ctx, aStore, domainID)

	selectedThemeID := ""
	if !forceFallback && previewThemeID == "" && ucEnabled && userPrefs.ThemeID != "" && slices.Contains(ucThemeIDs, userPrefs.ThemeID) {
		if rec, ok := resolveCompatibleThemeRecord(ctx, tSvc, userPrefs.ThemeID); ok && effectiveThemeType(rec) == theme.ThemeTypeSkin {
			resolved = buildResolvedThemeFromRecord(ctx, tStore, rec)
			selectedThemeID = userPrefs.ThemeID
		}
	}

	resolvedManifest := resolveThemeManifest(ctx, tStore, resolved.ID)
	var manifestOpts theme.ThemeOptionsPayload
	if len(resolved.DefaultOptions) > 0 {
		_ = json.Unmarshal(resolved.DefaultOptions, &manifestOpts)
	} else {
		manifestOpts = resolvedManifest.DefaultOptionsPayload()
	}
	options := resolveThemeOptionsWithManifest(ctx, aStore, domainID, resolved.ID, manifestOpts)
	mergedTokens, activeVariation := theme.MergeAndResolveTokens(resolved.Tokens, resolvedManifest, options, identity)
	resolved.Tokens = mergedTokens

	allowedThemes := resolveAllowedSkinThemes(ctx, tSvc, ucThemeIDs)
	userChoice := gin.H{
		"enabled":           ucEnabled,
		"theme_ids":         ucThemeIDs,
		"allowed_theme_ids": ucThemeIDs,
		"allowed_themes":    allowedThemes,
		"selected_theme_id": selectedThemeID,
	}

	c.JSON(http.StatusOK, gin.H{
		"theme":                  resolved,
		"identity":               identity,
		"options":                options,
		"style_variations":       resolvedManifest.StyleVariations,
		"token_bindings":         resolvedManifest.TokenBindings,
		"active_style_variation": activeVariation,
		"user_choice":            userChoice,
		"user_preferences":       userPrefs,
		"ui_slots":               uiSlots,
		"home_widgets":           homeWidgets,
		"command_actions":        commandActions,
		"capabilities":           capabilities,
	})
}

func (h *ThemeBootstrapHandler) resolveMailboxTheme(ctx context.Context, domainID int64, forceFallback bool, previewThemeID string) theme.ResolvedTheme {
	tSvc, tStore := h.themeServiceAndStore()
	if tSvc == nil {
		return builtinFallbackResolvedTheme(true)
	}
	if forceFallback {
		resolved, err := tSvc.ResolveThemeForDomain(ctx, domainID, true)
		if err != nil {
			return builtinFallbackResolvedTheme(true)
		}
		return ensureResolvedThemeDefaults(resolved)
	}
	if previewThemeID != "" {
		if resolved, ok := h.resolvePreviewTheme(ctx, tSvc, tStore, previewThemeID); ok {
			return resolved
		}
		resolved, err := tSvc.ResolveThemeForDomain(ctx, domainID, true)
		if err != nil {
			return builtinFallbackResolvedTheme(true)
		}
		return ensureResolvedThemeDefaults(resolved)
	}
	resolved, err := tSvc.ResolveThemeForDomain(ctx, domainID, false)
	if err != nil {
		return builtinFallbackResolvedTheme(true)
	}
	return ensureResolvedThemeDefaults(resolved)
}

func (h *ThemeBootstrapHandler) resolvePreviewTheme(
	ctx context.Context,
	tSvc *theme.Service,
	tStore theme.Store,
	previewThemeID string,
) (theme.ResolvedTheme, bool) {
	rec, ok := resolveCompatibleThemeRecord(ctx, tSvc, previewThemeID)
	if !ok {
		return theme.ResolvedTheme{}, false
	}
	return buildResolvedThemeFromRecord(ctx, tStore, rec), true
}

func resolveCompatibleThemeRecord(ctx context.Context, tSvc *theme.Service, themeID string) (theme.ThemeRecord, bool) {
	var (
		rec theme.ThemeRecord
		err error
	)
	if b, ok := theme.GetBuiltinTheme(themeID); ok {
		if tSvc != nil {
			rec, err = tSvc.GetTheme(ctx, b.ID)
		} else {
			err = theme.ErrThemeNotFound
		}
		if err != nil {
			themeType := b.Manifest.ThemeType
			if themeType == "" {
				themeType = theme.ThemeTypeSkin
			}
			rec = theme.ThemeRecord{
				ID:            b.ID,
				ThemeType:     themeType,
				ActiveVersion: b.Manifest.Version,
				Publisher:     b.Manifest.Publisher,
				Manifest:      b.Manifest,
				IsBuiltin:     true,
				Status:        theme.StatusRunning,
			}
			err = nil
		}
	} else {
		if tSvc == nil {
			return theme.ThemeRecord{}, false
		}
		rec, err = tSvc.GetTheme(ctx, themeID)
	}
	if err != nil {
		return theme.ThemeRecord{}, false
	}
	if rec.Status == theme.StatusDisabledIncompatible {
		return theme.ThemeRecord{}, false
	}
	if !rec.IsBuiltin && tSvc != nil {
		report := contracts.EvaluateTheme(tSvc.CoreContracts(), rec.Manifest.EffectiveCompatibility())
		if !report.Compatible {
			return theme.ThemeRecord{}, false
		}
	}
	return rec, true
}

func effectiveThemeType(rec theme.ThemeRecord) string {
	if rec.ThemeType != "" {
		return rec.ThemeType
	}
	if rec.Manifest.ThemeType != "" {
		return rec.Manifest.ThemeType
	}
	return theme.ThemeTypeSkin
}

func buildResolvedThemeFromRecord(ctx context.Context, tStore theme.Store, rec theme.ThemeRecord) theme.ResolvedTheme {
	themeType := effectiveThemeType(rec)
	version := rec.ActiveVersion
	if version == "" {
		version = rec.Manifest.Version
	}
	if version == "" {
		version = "1.0.0"
	}

	var tokens json.RawMessage
	if b, ok := theme.GetBuiltinTheme(rec.ID); ok {
		tokens = theme.NormalizeThemeTokensJSON(b.TokensJSON)
	} else if rec.IsBuiltin {
		tokens = theme.NormalizeThemeTokensJSON(nil)
	} else {
		tokens = theme.NormalizeThemeTokensJSON(nil)
		if tStore != nil && rec.ActiveVersion != "" {
			if pkg, pkgErr := tStore.GetThemePackage(ctx, rec.ID, rec.ActiveVersion); pkgErr == nil && len(pkg.PackageBytes) > 0 {
				if unpacked, unpackErr := theme.UnpackThemeArchive(pkg.PackageBytes); unpackErr == nil && len(bytes.TrimSpace(unpacked.TokensJSON)) > 0 {
					tokens = theme.NormalizeThemeTokensJSON(unpacked.TokensJSON)
				}
			}
		}
	}

	cfg := json.RawMessage(`{}`)
	if trimmed := bytes.TrimSpace([]byte(rec.ConfigEncrypted)); len(trimmed) > 0 {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil && obj != nil {
			cfg = trimmed
		}
	}

	return theme.ResolvedTheme{
		ID:              rec.ID,
		ThemeType:       themeType,
		Version:         version,
		Tokens:          tokens,
		Config:          cfg,
		Fallback:        false,
		CSPHeader:       theme.BuildThemeCSP(rec.Manifest),
		WarningUntested: rec.WarningUntested,
	}
}

func resolveThemeManifest(ctx context.Context, tStore theme.Store, themeID string) theme.ThemeManifest {
	if b, ok := theme.GetBuiltinTheme(themeID); ok {
		return b.Manifest
	}
	if tStore != nil && themeID != "" {
		if rec, err := tStore.GetTheme(ctx, themeID); err == nil {
			return rec.Manifest
		}
	}
	return theme.BuiltinVellumManifest()
}

func resolveAllowedSkinThemes(ctx context.Context, tSvc *theme.Service, ucThemeIDs []string) []UserChoiceThemeItem {
	items := make([]UserChoiceThemeItem, 0, len(ucThemeIDs))
	for _, id := range ucThemeIDs {
		rec, ok := resolveCompatibleThemeRecord(ctx, tSvc, id)
		if !ok || effectiveThemeType(rec) != theme.ThemeTypeSkin {
			continue
		}
		name := strings.TrimSpace(rec.Manifest.Name)
		if name == "" {
			name = rec.ID
		}
		items = append(items, UserChoiceThemeItem{
			ID:        rec.ID,
			Name:      name,
			ThemeType: theme.ThemeTypeSkin,
		})
	}
	return items
}

// GetPublicLoginSkin handles GET /api/v1/themes/public/login-skin.
// It resolves the domain from ?domain= or the Host header, returning sanitized
// skin tokens and public brand metadata while never exposing theme config.
func (h *ThemeBootstrapHandler) GetPublicLoginSkin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})

	rawHost := strings.TrimSpace(c.Query("domain"))
	if rawHost == "" {
		rawHost = c.Request.Host
	}

	domainID, resolvedDomain, _ := h.domainResolver().ResolveDomainByHost(ctx, rawHost)

	var resolved theme.ResolvedTheme
	tSvc, _ := h.themeServiceAndStore()
	if tSvc != nil {
		r, err := tSvc.ResolveThemeForDomain(ctx, domainID, false)
		if err != nil {
			resolved = builtinFallbackResolvedTheme(true)
		} else {
			resolved = ensureResolvedThemeDefaults(r)
		}
	} else {
		resolved = builtinFallbackResolvedTheme(true)
	}

	// Login skin only applies skin tokens; app themes do not inject unverified scripts
	// onto the public login route and fall back to builtin-vellum skin tokens.
	if resolved.ThemeType != theme.ThemeTypeSkin {
		resolved = builtinFallbackResolvedTheme(true)
	}

	tokens := json.RawMessage(`{}`)
	if len(bytes.TrimSpace(resolved.Tokens)) > 0 {
		tokens = bytes.TrimSpace(resolved.Tokens)
	}

	brandHost := resolvedDomain
	if brandHost == "" {
		if norm, ok := normalizeBrandHost(c.Request.Host); ok {
			brandHost = norm
		}
	}
	brand, err := h.brandResolver().ResolvePublicBrand(ctx, brandHost)
	if err != nil {
		brand = defaultPublicBrand(h.AppName, h.PrimaryHost)
	}

	skin := PublicLoginSkin{
		ID:        resolved.ID,
		ThemeType: resolved.ThemeType,
		Version:   resolved.Version,
		Tokens:    tokens,
		Fallback:  resolved.Fallback,
		CSPHeader: resolved.CSPHeader,
	}

	identity, options, _ := h.resolveAppearance(ctx, domainID, resolved.ID)
	_, tStore := h.themeServiceAndStore()
	resolvedManifest := resolveThemeManifest(ctx, tStore, resolved.ID)
	mergedTokens, activeVariation := theme.MergeAndResolveTokens(tokens, resolvedManifest, options, identity)
	skin.Tokens = mergedTokens

	c.JSON(http.StatusOK, gin.H{
		"domain":                 resolvedDomain,
		"skin":                   skin,
		"tokens":                 mergedTokens,
		"style_variations":       resolvedManifest.StyleVariations,
		"token_bindings":         resolvedManifest.TokenBindings,
		"active_style_variation": activeVariation,
		"brand":                  brand,
		"identity":               identity,
		"login_background":       options.LoginBackground,
		"login_tagline":          options.LoginTagline,
		"options":                options,
	})
}

// ProxyPluginUI handles GET /_plugin-ui/:plugin_id and GET /_plugin-ui/:plugin_id/*path.
// It checks that the target plugin is enabled and not disabled_incompatible before proxying
// to <PluginHostBaseURL>/_plugin-ui/:plugin_id/*path and preserving strict UI security headers.
func (h *ThemeBootstrapHandler) ProxyPluginUI(c *gin.Context) {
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
	return "default-src 'none'; script-src " + origin + "/_plugin-ui/" + escapedID + "/ 'unsafe-inline'; style-src " + origin + "/_plugin-ui/" + escapedID + "/ " + origin + "/_plugin-sdk/ 'unsafe-inline'; img-src " + origin + "/_plugin-ui/" + escapedID + "/ data:; font-src " + origin + "/_plugin-ui/" + escapedID + "/ data:; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"
}

func (h *ThemeBootstrapHandler) verifyPreviewCookie(raw string) (string, bool) {
	if h == nil || len(h.SigningKey) == 0 {
		return "", false
	}
	keySum := sha256.Sum256(append([]byte("urmail-theme-preview-key:"), h.SigningKey...))
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(sigBytes) != sha256.Size {
		return "", false
	}
	expectedMAC := computePreviewTokenMAC(keySum[:], parts[0])
	if !hmac.Equal(sigBytes, expectedMAC) {
		return "", false
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	var payload themePreviewTokenPayload
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return "", false
	}
	if strings.TrimSpace(payload.ThemeID) == "" || payload.Exp <= time.Now().UTC().Unix() {
		return "", false
	}
	return payload.ThemeID, true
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

func builtinFallbackResolvedTheme(fallback bool) theme.ResolvedTheme {
	manifest := theme.BuiltinVellumManifest()
	return theme.ResolvedTheme{
		ID:        theme.BuiltinVellumID,
		ThemeType: theme.ThemeTypeSkin,
		Version:   manifest.Version,
		Tokens:    theme.NormalizeThemeTokensJSON(nil),
		Config:    json.RawMessage(`{}`),
		Fallback:  fallback,
		CSPHeader: theme.BuildThemeCSP(manifest),
	}
}

func ensureResolvedThemeDefaults(r theme.ResolvedTheme) theme.ResolvedTheme {
	if r.ID == "" {
		r.ID = theme.BuiltinVellumID
	}
	if r.ThemeType == "" {
		r.ThemeType = theme.ThemeTypeSkin
	}
	if r.Version == "" {
		r.Version = "1.0.0"
	}
	if len(bytes.TrimSpace(r.Tokens)) == 0 {
		r.Tokens = theme.NormalizeThemeTokensJSON(nil)
	}
	if len(bytes.TrimSpace(r.Config)) == 0 {
		r.Config = json.RawMessage(`{}`)
	}
	if r.CSPHeader == "" {
		r.CSPHeader = theme.BuildThemeCSP(theme.BuiltinVellumManifest())
	}
	return r
}

func defaultPublicBrand(appName, primaryHost string) PublicBrand {
	name := "urMail"
	if strings.TrimSpace(appName) != "" {
		name = strings.TrimSpace(appName)
	}
	return PublicBrand{
		Slug:     "default",
		Name:     name,
		MailHost: primaryHost,
		Theme:    map[string]string{},
	}
}

type pgThemeDomainResolver struct {
	pool *db.Pool
}

func (r *pgThemeDomainResolver) ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (int64, string, error) {
	fallbackDomain := domainFromEmail(address)
	if r == nil || r.pool == nil || r.pool.Pool == nil || mailboxID <= 0 {
		return 0, fallbackDomain, nil
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var domainID int64
	var fqdn string
	err := r.pool.QueryRow(pctx,
		`SELECT COALESCE(m.domain_id, 0), COALESCE(d.fqdn, '')
		   FROM public.mailboxes m
		   LEFT JOIN public.domains d ON d.id = m.domain_id
		  WHERE m.id = $1`,
		mailboxID,
	).Scan(&domainID, &fqdn)
	if err != nil {
		return 0, fallbackDomain, nil
	}
	if strings.TrimSpace(fqdn) == "" {
		fqdn = fallbackDomain
	}
	return domainID, strings.ToLower(strings.TrimSpace(fqdn)), nil
}

func (r *pgThemeDomainResolver) ResolveMailboxOrgContext(ctx context.Context, tenantID, mailboxID int64, address string) (int64, []int64, []int64, error) {
	if r == nil {
		return 0, []int64{}, []int64{}, nil
	}
	res := &pgPluginResolver{pool: r.pool}
	return res.ResolveMailboxOrgContext(ctx, tenantID, mailboxID, address)
}

func (r *pgThemeDomainResolver) ResolveDomainByHost(ctx context.Context, hostOrDomain string) (int64, string, error) {
	host := normalizeThemeHost(hostOrDomain)
	if host == "" {
		return 0, "", nil
	}
	if r == nil || r.pool == nil || r.pool.Pool == nil {
		return 0, host, nil
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var domainID int64
	var fqdn string
	err := r.pool.QueryRow(pctx,
		`SELECT id, fqdn
		   FROM public.domains
		  WHERE lower(fqdn) = $1 OR lower(COALESCE(mx_host, '')) = $1
		  ORDER BY CASE WHEN lower(fqdn) = $1 THEN 0 ELSE 1 END
		  LIMIT 1`,
		host,
	).Scan(&domainID, &fqdn)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
		return 0, host, nil
	}
	if err != nil {
		return 0, host, err
	}
	return domainID, strings.ToLower(strings.TrimSpace(fqdn)), nil
}

func normalizeThemeHost(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return ""
	}
	if value, _, err := net.SplitHostPort(host); err == nil {
		host = value
	} else if strings.Contains(host, ":") {
		return ""
	}
	host = strings.TrimSuffix(host, ".")
	if !validation.IsValidHostname(host) {
		return ""
	}
	return host
}

type pgThemeBrandResolver struct {
	pool        *db.Pool
	appName     string
	primaryHost string
}

func (r *pgThemeBrandResolver) ResolvePublicBrand(ctx context.Context, host string) (PublicBrand, error) {
	fallback := defaultPublicBrand(r.appName, r.primaryHost)
	if r == nil || r.pool == nil || r.pool.Pool == nil {
		return fallback, nil
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	q := store.New(r.pool.Pool)

	var (
		row   store.PublicBrandBySlugRow
		found bool
	)
	if normHost, ok := normalizeBrandHost(host); ok {
		byHost, err := q.PublicBrandByHost(pctx, normHost)
		if err == nil {
			row = store.PublicBrandBySlugRow(byHost)
			found = true
		} else if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
			return fallback, err
		}
	}
	if !found {
		byDefault, err := q.PublicBrandBySlug(pctx, "default")
		if err == nil {
			row = byDefault
			found = true
		} else if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
			return fallback, err
		}
	}
	if !found {
		return fallback, nil
	}

	rows, err := q.PlatformPublicThemeSettings(pctx, row.ID)
	if err != nil {
		return fallback, err
	}
	entries := make([]domainSettings.SettingEntry, 0, len(rows))
	for _, setting := range rows {
		entries = append(entries, domainSettings.SettingEntry{
			Scope:   domainSettings.Scope(setting.Scope),
			ScopeID: setting.ScopeID,
			Key:     setting.Key,
			Value:   setting.Value,
		})
	}
	effective, err := domainSettings.BuildEffectiveTheme(domainSettings.BrandThemeSource{
		BrandID:      row.ID,
		BrandSlug:    row.Slug,
		Theme:        row.Theme,
		PrimaryColor: textPtr(row.PrimaryColor),
	}, entries)
	if err != nil {
		return fallback, err
	}
	brandTheme, _ := sanitizeBrandTheme(effective.Theme)
	primary := effective.PrimaryColor
	if primary != nil && !validBrandThemeValue("primary", *primary) {
		primary = nil
	}
	return PublicBrand{
		Slug:         row.Slug,
		Name:         row.Name,
		MailHost:     r.primaryHost,
		Theme:        brandTheme,
		LogoURL:      safeVisualURL(row.LogoUrl.String),
		FaviconURL:   safeVisualURL(row.FaviconUrl.String),
		PrimaryColor: primary,
	}, nil
}
