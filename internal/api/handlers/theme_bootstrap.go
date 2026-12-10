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
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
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
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/store"
)

// ThemeDomainResolver abstracts mailbox and public host domain lookups.
type ThemeDomainResolver interface {
	ResolveMailboxDomain(ctx context.Context, mailboxID int64, address string) (domainID int64, domainName string, err error)
	ResolveDomainByHost(ctx context.Context, hostOrDomain string) (domainID int64, domainName string, err error)
}

// ThemeBrandResolver abstracts safe public brand lookups for login-skin responses.
type ThemeBrandResolver interface {
	ResolvePublicBrand(ctx context.Context, host string) (PublicBrand, error)
}

// BootstrapThemePayload extends theme.ResolvedTheme with resolved package stylesheet URLs.
type BootstrapThemePayload struct {
	theme.ResolvedTheme
	Stylesheets []string `json:"stylesheets"`
}

// PublicLoginSkin represents the sanitized theme tokens and metadata returned on public login routes.
type PublicLoginSkin struct {
	ID        string          `json:"id"`
	Version   string          `json:"version"`
	Tokens    json.RawMessage `json:"tokens"`
	Fallback  bool            `json:"fallback"`
	CSPHeader string          `json:"csp_header"`
}

// UserChoiceThemeItem describes an allowlisted skin theme selectable by mailbox users.
type UserChoiceThemeItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PluginThemeConfigFilter applies the "theme.config.plugins" filter hook to compute
// the plugin layer of the 4-layer theme configuration merge.
type PluginThemeConfigFilter func(ctx context.Context, base theme.ThemeOptionsPayload, domainID int64, themeID string) (theme.ThemeOptionsPayload, error)

// NewHTTPThemeConfigFilter creates a fail-open PluginThemeConfigFilter backed by
// urmail-plugin-host's /_internal/filters/theme.config.plugins endpoint.
func NewHTTPThemeConfigFilter(baseURL, secret string) PluginThemeConfigFilter {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	sec := strings.TrimSpace(secret)
	return func(ctx context.Context, base theme.ThemeOptionsPayload, domainID int64, themeID string) (theme.ThemeOptionsPayload, error) {
		payload, err := json.Marshal(map[string]any{
			"hook":          "theme.config.plugins",
			"initial_value": base,
			"context": map[string]any{
				"domain_id": domainID,
				"theme_id":  themeID,
			},
		})
		if err != nil {
			return base, nil
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, trimmed+"/_internal/filters/theme.config.plugins", bytes.NewReader(payload))
		if err != nil {
			return base, nil
		}
		req.Header.Set("Content-Type", "application/json")
		if sec != "" {
			req.Header.Set("X-Urmail-Internal-Secret", sec)
		}
		resp, err := client.Do(req)
		if err != nil {
			return base, nil
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return base, nil
		}
		var out struct {
			Value json.RawMessage `json:"value"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Value) == 0 {
			return base, nil
		}
		var merged theme.ThemeOptionsPayload
		if err := json.Unmarshal(out.Value, &merged); err != nil {
			return base, nil
		}
		return merged, nil
	}
}

// ThemeBootstrapHandler serves pure theme bootstrap metadata, public login skin tokens,
// and theme package static assets.
type ThemeBootstrapHandler struct {
	PlatformPool       *db.Pool
	Themes             *theme.Service
	ThemeStore         theme.Store
	AppearanceStore    theme.AppearanceStore
	SettingsStore      MailboxSelfSettingsStore
	DomainResolver     ThemeDomainResolver
	BrandResolver      ThemeBrandResolver
	PluginConfigFilter PluginThemeConfigFilter
	AppName            string
	PrimaryHost        string
	CoreVersion        string
	SigningKey         []byte
	// Recovery overrides the PostgreSQL-backed global recovery state (tests).
	Recovery ExtRecoveryProvider

	recovery recoveryHolder
}

// safeMode reports whether this request must receive default-only tokens:
// global recovery mode (urmailctl safe-mode) or an explicit ?safe_mode=1.
func (h *ThemeBootstrapHandler) safeMode(c *gin.Context) bool {
	var pool *db.Pool
	if h != nil {
		pool = h.PlatformPool
	}
	var provider ExtRecoveryProvider
	if h != nil {
		provider = h.recovery.get(h.Recovery, pool)
	}
	global, request := extRecoveryActive(c, provider)
	return global || request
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
	var filter PluginThemeConfigFilter
	if h != nil {
		filter = h.PluginConfigFilter
	}
	options := resolveThemeOptionsWithPluginFilter(ctx, aStore, domainID, themeID, manifestOpts, filter)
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
	return resolveThemeOptionsWithPluginFilter(ctx, aStore, domainID, themeID, manifestOpts, nil)
}

func resolveThemeOptionsWithPluginFilter(
	ctx context.Context,
	aStore theme.AppearanceStore,
	domainID int64,
	themeID string,
	manifestOpts theme.ThemeOptionsPayload,
	pluginFilter PluginThemeConfigFilter,
) theme.ThemeOptionsPayload {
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
	var pluginLayer theme.ThemeOptionsPayload
	if pluginFilter != nil {
		if filtered, err := pluginFilter(ctx, pluginLayer, domainID, themeID); err == nil {
			// Plugin output is untrusted: it goes through the same validation as admin
			// input (URL schemes, value shapes, size cap). A rejected payload is
			// dropped entirely rather than partially applied.
			if validated, vErr := theme.ValidateThemeOptions(filtered); vErr == nil {
				pluginLayer = validated
			}
		}
	}
	userLayer := theme.MergeThemeOptionLayers(platformOpts.Options, domainOpts.Options)
	return theme.MergeThemeConfig4Layer(baseOpts, pluginLayer, manifestOpts, userLayer)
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

// GetMailboxBootstrap handles GET /api/v1/mailbox/theme/bootstrap.
// It resolves the mailbox's domain theme (with ?fallback_theme=1 and ?preview_theme=<id>
// support) and returns pure theme metadata (tokens, stylesheets, layout, options, identity, user_choice).
func (h *ThemeBootstrapHandler) GetMailboxBootstrap(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	domainID, _, _ := h.domainResolver().ResolveMailboxDomain(ctx, sess.MailboxID, sess.Address)

	safeMode := h.safeMode(c)
	if safeMode {
		// Never cache a recovery response; it must not outlive the recovery window.
		c.Header("Cache-Control", "no-store")
	}
	forceFallback := safeMode || c.Query("fallback_theme") == "1" || strings.EqualFold(c.Query("fallback_theme"), "true")
	previewThemeID := theme.NormalizeThemeID(strings.TrimSpace(c.Query("preview_theme")))
	if safeMode {
		previewThemeID = ""
	}
	if previewThemeID != "" {
		rawCookie, err := c.Cookie(ThemePreviewCookieName)
		if err != nil {
			previewThemeID = ""
		} else if verifiedThemeID, ok := h.verifyPreviewCookie(rawCookie); !ok || verifiedThemeID != previewThemeID {
			previewThemeID = ""
		}
	}

	resolved := h.resolveMailboxTheme(ctx, domainID, forceFallback, previewThemeID)

	var userPrefs MailboxAppearancePrefs
	if sStore := h.settingsStore(); sStore != nil {
		if settings, err := sStore.Settings(ctx, sess.TenantID, sess.MailboxID); err == nil {
			userPrefs = extractMailboxAppearancePrefs(settings.Preferences)
		}
	}

	aStore := h.appearanceStore()
	tSvc, tStore := h.themeServiceAndStore()
	identity, ucEnabled, ucThemeIDs := resolveAppearanceConfig(ctx, aStore, domainID)

	selectedThemeID := ""
	userPrefThemeID := theme.NormalizeThemeID(userPrefs.ThemeID)
	if !forceFallback && previewThemeID == "" && ucEnabled && userPrefThemeID != "" && slices.Contains(normalizeThemeIDList(ucThemeIDs), userPrefThemeID) {
		if rec, ok := resolveCompatibleThemeRecord(ctx, tSvc, userPrefThemeID); ok {
			resolved = buildResolvedThemeFromRecord(ctx, tStore, rec)
			selectedThemeID = userPrefThemeID
		}
	}

	resolvedManifest := resolveThemeManifest(ctx, tStore, resolved.ID)
	var manifestOpts theme.ThemeOptionsPayload
	var options theme.ThemeOptionsPayload
	if len(resolved.DefaultOptions) > 0 {
		_ = json.Unmarshal(resolved.DefaultOptions, &manifestOpts)
	} else {
		manifestOpts = resolvedManifest.DefaultOptionsPayload()
	}
	pluginFilter := h.PluginConfigFilter
	if safeMode {
		// Recovery: no plugin layer, no stored options; only core defaults apply.
		pluginFilter = nil
		options = theme.ThemeOptionsPayload{}
	} else {
		options = resolveThemeOptionsWithPluginFilter(ctx, aStore, domainID, resolved.ID, manifestOpts, pluginFilter)
	}
	mergedTokens, activeVariation := theme.MergeAndResolveTokens(resolved.Tokens, resolvedManifest, options, identity)
	resolved.Tokens = mergedTokens

	stylesheets := []string{}
	if !safeMode {
		stylesheets = resolveThemeStylesheetURLsWithService(ctx, tSvc, tStore, resolved.ID, resolved.Version)
	}

	allowedThemes := resolveAllowedUserChoiceThemes(ctx, tSvc, ucThemeIDs)
	userChoice := gin.H{
		"enabled":           ucEnabled,
		"theme_ids":         ucThemeIDs,
		"allowed_theme_ids": ucThemeIDs,
		"allowed_themes":    allowedThemes,
		"selected_theme_id": selectedThemeID,
	}

	themePayload := BootstrapThemePayload{
		ResolvedTheme: resolved,
		Stylesheets:   stylesheets,
	}

	c.JSON(http.StatusOK, gin.H{
		"theme":                  themePayload,
		"identity":               identity,
		"options":                options,
		"layout":                 options.Layout,
		"login_skin":             gin.H{"login_background": options.LoginBackground, "login_tagline": options.LoginTagline},
		"style_variations":       resolvedManifest.StyleVariations,
		"token_bindings":         resolvedManifest.TokenBindings,
		"active_style_variation": activeVariation,
		"user_choice":            userChoice,
		"user_preferences":       userPrefs,
		"preview":                gin.H{"active": previewThemeID != "", "theme_id": previewThemeID},
		"safe_mode":              safeMode,
	})
}

// normalizeThemeIDList trims theme ids (no legacy alias rewriting; stored rows were migrated by 0210).
func normalizeThemeIDList(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, theme.NormalizeThemeID(id))
	}
	return out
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
			rec = theme.ThemeRecord{
				ID:            b.ID,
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
	if rec.Status == theme.StatusDisabledIncompatible || rec.Status == theme.StatusDisabledCorrupt {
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

func buildResolvedThemeFromRecord(ctx context.Context, tStore theme.Store, rec theme.ThemeRecord) theme.ResolvedTheme {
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
			tSvc := theme.NewService(tStore)
			if rawTok, tokErr := tSvc.LoadThemeTokensJSON(ctx, rec.ID, rec.ActiveVersion); tokErr == nil && len(bytes.TrimSpace(rawTok)) > 0 {
				tokens = theme.NormalizeThemeTokensJSON(rawTok)
			} else if pkg, pkgErr := tStore.GetThemePackage(ctx, rec.ID, rec.ActiveVersion); pkgErr == nil && len(pkg.PackageBytes) > 0 {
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
	return theme.BuiltinDefaultManifest()
}

func resolveAllowedUserChoiceThemes(ctx context.Context, tSvc *theme.Service, ucThemeIDs []string) []UserChoiceThemeItem {
	items := make([]UserChoiceThemeItem, 0, len(ucThemeIDs))
	for _, id := range ucThemeIDs {
		rec, ok := resolveCompatibleThemeRecord(ctx, tSvc, id)
		if !ok {
			continue
		}
		name := strings.TrimSpace(rec.Manifest.Name)
		if name == "" {
			name = rec.ID
		}
		items = append(items, UserChoiceThemeItem{
			ID:   rec.ID,
			Name: name,
		})
	}
	return items
}

func resolveThemeStylesheetURLsWithService(ctx context.Context, tSvc *theme.Service, tStore theme.Store, themeID, version string) []string {
	if tSvc != nil && themeID != "" && !theme.IsBuiltinThemeID(themeID) {
		if cssPaths, err := tSvc.ListThemeStylesheets(ctx, themeID, version); err == nil {
			escapedID := url.PathEscape(themeID)
			urls := make([]string, 0, len(cssPaths))
			for _, rel := range cssPaths {
				urls = append(urls, "/api/v1/themes/"+escapedID+"/assets/"+strings.TrimPrefix(rel, "/"))
			}
			return urls
		}
	}
	return resolveThemeStylesheetURLs(ctx, tStore, themeID, version)
}

func resolveThemeStylesheetURLs(ctx context.Context, tStore theme.Store, themeID, version string) []string {
	urls := make([]string, 0)
	if tStore == nil || themeID == "" || theme.IsBuiltinThemeID(themeID) {
		return urls
	}
	if version == "" {
		rec, err := tStore.GetTheme(ctx, themeID)
		if err != nil {
			return urls
		}
		version = rec.ActiveVersion
	}
	if version == "" {
		return urls
	}
	pkg, err := tStore.GetThemePackage(ctx, themeID, version)
	if err != nil || len(pkg.PackageBytes) == 0 {
		return urls
	}
	unpacked, err := theme.UnpackThemeArchive(pkg.PackageBytes)
	if err != nil {
		return urls
	}
	cssPaths := make([]string, 0)
	for rel := range unpacked.DistFiles {
		if strings.HasSuffix(strings.ToLower(rel), ".css") {
			cssPaths = append(cssPaths, rel)
		}
	}
	sort.Strings(cssPaths)
	escapedID := url.PathEscape(themeID)
	for _, rel := range cssPaths {
		urls = append(urls, "/api/v1/themes/"+escapedID+"/assets/"+strings.TrimPrefix(rel, "/"))
	}
	return urls
}

// GetThemeAsset handles GET /api/v1/themes/:id/assets/*filepath.
// It serves static assets (CSS, fonts, images) from an installed .urtheme package.
func (h *ThemeBootstrapHandler) GetThemeAsset(c *gin.Context) {
	themeID := strings.TrimSpace(c.Param("id"))
	assetPath := c.Param("filepath")

	tSvc, _ := h.themeServiceAndStore()
	if tSvc == nil {
		authError(c, http.StatusServiceUnavailable, "THEME_STORE_UNAVAILABLE")
		return
	}

	// Recovery mode: no theme package asset leaves the server.
	if h.safeMode(c) {
		c.Header("Cache-Control", "no-store")
		authError(c, http.StatusNotFound, "THEME_ASSET_NOT_FOUND")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	// Corrupt or contract-incompatible themes are never delivered.
	if rec, recErr := tSvc.GetTheme(ctx, themeID); recErr == nil && !tSvc.ThemeDeliverable(rec) {
		c.Header("Cache-Control", "no-store")
		authError(c, http.StatusNotFound, "THEME_ASSET_NOT_FOUND")
		return
	}
	content, contentType, etag, err := tSvc.LoadThemeAsset(ctx, themeID, "", assetPath)
	if err != nil {
		switch {
		case errors.Is(err, theme.ErrInvalidAssetPath):
			authError(c, http.StatusBadRequest, "INVALID_PATH")
		case errors.Is(err, theme.ErrThemeNotFound), errors.Is(err, theme.ErrAssetNotFound), errors.Is(err, theme.ErrPackageNotFound):
			authError(c, http.StatusNotFound, "THEME_ASSET_NOT_FOUND")
		default:
			authError(c, http.StatusServiceUnavailable, "THEME_STORE_UNAVAILABLE")
		}
		return
	}

	if etag != "" {
		c.Header("ETag", etag)
		if match := strings.TrimSpace(c.GetHeader("If-None-Match")); match == etag {
			c.Status(http.StatusNotModified)
			return
		}
	}
	c.Header("Cache-Control", "public, max-age=3600")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cross-Origin-Resource-Policy", "same-origin")
	c.Data(http.StatusOK, contentType, content)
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

	safeMode := h.safeMode(c)
	var resolved theme.ResolvedTheme
	tSvc, _ := h.themeServiceAndStore()
	if safeMode {
		// Recovery: the public login page only ever receives default tokens.
		resolved = builtinFallbackResolvedTheme(true)
	} else if tSvc != nil {
		r, err := tSvc.ResolveThemeForDomain(ctx, domainID, false)
		if err != nil {
			resolved = builtinFallbackResolvedTheme(true)
		} else {
			resolved = ensureResolvedThemeDefaults(r)
		}
	} else {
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
		Version:   resolved.Version,
		Tokens:    tokens,
		Fallback:  resolved.Fallback,
		CSPHeader: resolved.CSPHeader,
	}

	var identity theme.SiteIdentity
	var options theme.ThemeOptionsPayload
	if safeMode {
		// Skip the plugin filter and stored options entirely during recovery.
		identity, _, _ = resolveAppearanceConfig(ctx, h.appearanceStore(), domainID)
	} else {
		identity, options, _ = h.resolveAppearance(ctx, domainID, resolved.ID)
	}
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
		"safe_mode":              safeMode,
	})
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

func builtinFallbackResolvedTheme(fallback bool) theme.ResolvedTheme {
	manifest := theme.BuiltinDefaultManifest()
	return theme.ResolvedTheme{
		ID:        theme.BuiltinDefaultID,
		Version:   manifest.Version,
		Tokens:    theme.NormalizeThemeTokensJSON(nil),
		Config:    json.RawMessage(`{}`),
		Fallback:  fallback,
		CSPHeader: theme.BuildThemeCSP(manifest),
	}
}

func ensureResolvedThemeDefaults(r theme.ResolvedTheme) theme.ResolvedTheme {
	if r.ID == "" {
		r.ID = theme.BuiltinDefaultID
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
		r.CSPHeader = theme.BuildThemeCSP(theme.BuiltinDefaultManifest())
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
