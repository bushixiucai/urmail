package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainSettings "github.com/bushixiucai/urmail/internal/domain/settings"
	"github.com/bushixiucai/urmail/internal/mail/validation"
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

// BootstrapThemePayload extends theme.ResolvedTheme with resolved stylesheet URLs (empty for built-in theme).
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

// UserChoiceThemeItem describes a selectable built-in theme or accessibility supplement.
type UserChoiceThemeItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ThemeBootstrapHandler serves built-in theme bootstrap metadata and public login skin tokens.
type ThemeBootstrapHandler struct {
	PlatformPool    *db.Pool
	AppearanceStore theme.AppearanceStore
	SettingsStore   MailboxSelfSettingsStore
	DomainResolver  ThemeDomainResolver
	BrandResolver   ThemeBrandResolver
	AppName         string
	PrimaryHost     string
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
	if domainID > 0 && domainSettings.Scope == theme.ScopeDomain && !domainSettings.UserChoiceInherited {
		ucEnabled = domainSettings.UserChoiceEnabled
		ucThemeIDs = domainSettings.UserChoiceThemeIDs
	}
	if ucThemeIDs == nil {
		ucThemeIDs = []string{}
	}
	return identity, ucEnabled, ucThemeIDs
}

func resolveThemeOptions(ctx context.Context, aStore theme.AppearanceStore, domainID int64, themeID string) theme.ThemeOptionsPayload {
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
	baseOpts := theme.BuiltinDefaultOptions()
	return theme.MergeThemeOptionLayers(baseOpts, platformOpts.Options, domainOpts.Options)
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
// It resolves the built-in default theme with admin published identity/options/tokens
// and member preferences (mode, density, and built-in high-contrast supplement).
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

	resolved := builtinResolvedTheme(forceFallback)

	var userPrefs MailboxAppearancePrefs
	if sStore := h.settingsStore(); sStore != nil {
		if settings, err := sStore.Settings(ctx, sess.TenantID, sess.MailboxID); err == nil {
			userPrefs = extractMailboxAppearancePrefs(settings.Preferences)
		}
	}

	aStore := h.appearanceStore()
	identity, _, _ := resolveAppearanceConfig(ctx, aStore, domainID)

	var options theme.ThemeOptionsPayload
	if !safeMode {
		options = resolveThemeOptions(ctx, aStore, domainID, theme.BuiltinDefaultID)
	}
	variations := theme.BuiltinDefaultStyleVariations()
	mergedTokens, activeVariation := theme.MergeAndResolveTokens(resolved.Tokens, variations, options, identity)
	resolved.Tokens = mergedTokens

	allowedSupplements := []UserChoiceThemeItem{
		{ID: theme.BuiltinHighContrastID, Name: "High contrast"},
	}
	var supplements []string
	if !forceFallback {
		resolved.Tokens, supplements = applyBuiltinSupplements(resolved.Tokens, userPrefs.SupplementThemeIDs)
	}

	userChoice := gin.H{
		"enabled":                 false,
		"theme_ids":               []string{},
		"allowed_theme_ids":       []string{},
		"allowed_themes":          []UserChoiceThemeItem{},
		"selected_theme_id":       "",
		"allowed_supplements":     allowedSupplements,
		"selected_supplement_ids": supplements,
	}

	themePayload := BootstrapThemePayload{
		ResolvedTheme: resolved,
		Stylesheets:   []string{},
	}

	c.JSON(http.StatusOK, gin.H{
		"theme":                  themePayload,
		"identity":               identity,
		"options":                options,
		"layout":                 options.Layout,
		"login_skin":             gin.H{"login_background": options.LoginBackground, "login_tagline": options.LoginTagline},
		"style_variations":       variations,
		"active_style_variation": activeVariation,
		"user_choice":            userChoice,
		"user_preferences":       userPrefs,
		"preview":                gin.H{"active": false, "theme_id": ""},
		"safe_mode":              safeMode,
	})
}

func applyBuiltinSupplements(base json.RawMessage, requested []string) (json.RawMessage, []string) {
	if !slices.Contains(requested, theme.BuiltinHighContrastID) {
		return base, nil
	}
	tokens, err := theme.ParseThemeTokens(base)
	if err != nil {
		return base, nil
	}
	maps.Copy(tokens.Light, map[string]string{
		"--um-ground": "#ffffff", "--um-surface": "#ffffff", "--um-ink": "#000000",
		"--um-ink-secondary": "#202020", "--um-ink-muted": "#333333", "--um-border": "#4b4b4b",
		"--um-border-subtle": "#707070", "--um-border-strong": "#000000",
	})
	maps.Copy(tokens.Dark, map[string]string{
		"--um-ground": "#000000", "--um-surface": "#080808", "--um-ink": "#ffffff",
		"--um-ink-secondary": "#f0f0f0", "--um-ink-muted": "#d0d0d0", "--um-border": "#bcbcbc",
		"--um-border-subtle": "#969696", "--um-border-strong": "#ffffff",
	})
	merged, err := json.Marshal(tokens)
	if err != nil {
		return base, nil
	}
	return merged, []string{theme.BuiltinHighContrastID}
}

// GetPublicLoginSkin handles GET /api/v1/themes/public/login-skin.
// It resolves the domain from ?domain= or the Host header, returning sanitized
// built-in skin tokens and public brand/appearance metadata.
func (h *ThemeBootstrapHandler) GetPublicLoginSkin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})

	rawHost := strings.TrimSpace(c.Query("domain"))
	if rawHost == "" {
		rawHost = c.Request.Host
	}

	domainID, resolvedDomain, _ := h.domainResolver().ResolveDomainByHost(ctx, rawHost)

	safeMode := h.safeMode(c)
	resolved := builtinResolvedTheme(safeMode)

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

	aStore := h.appearanceStore()
	identity, _, _ := resolveAppearanceConfig(ctx, aStore, domainID)
	var options theme.ThemeOptionsPayload
	if !safeMode {
		options = resolveThemeOptions(ctx, aStore, domainID, theme.BuiltinDefaultID)
	}
	variations := theme.BuiltinDefaultStyleVariations()
	mergedTokens, activeVariation := theme.MergeAndResolveTokens(tokens, variations, options, identity)
	skin.Tokens = mergedTokens

	c.JSON(http.StatusOK, gin.H{
		"domain":                 resolvedDomain,
		"skin":                   skin,
		"tokens":                 mergedTokens,
		"style_variations":       variations,
		"active_style_variation": activeVariation,
		"brand":                  brand,
		"identity":               identity,
		"login_background":       options.LoginBackground,
		"login_tagline":          options.LoginTagline,
		"options":                options,
		"safe_mode":              safeMode,
	})
}

func builtinResolvedTheme(fallback bool) theme.ResolvedTheme {
	version := "1.0.0"
	var tokensJSON []byte
	var defaultOptsRaw json.RawMessage
	if def, ok := theme.GetBuiltinTheme(theme.BuiltinDefaultID); ok {
		if strings.TrimSpace(def.Version) != "" {
			version = def.Version
		}
		tokensJSON = def.TokensJSON
		if b, err := json.Marshal(def.DefaultOptions); err == nil {
			defaultOptsRaw = b
		}
	}
	return theme.ResolvedTheme{
		ID:             theme.BuiltinDefaultID,
		Version:        version,
		Tokens:         theme.NormalizeThemeTokensJSON(tokensJSON),
		DefaultOptions: defaultOptsRaw,
		Fallback:       fallback,
		CSPHeader:      "",
	}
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
