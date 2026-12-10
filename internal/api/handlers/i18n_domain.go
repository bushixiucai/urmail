package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/i18n"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// PluginI18nAllowlist checks whether a plugin is permitted for a given domain.
type PluginI18nAllowlist interface {
	IsPluginAllowedForDomain(ctx context.Context, pluginID string, domainID int64) (bool, error)
}

// I18nDomainHandler serves symmetric textdomain i18n endpoints for core, plugins, and themes.
type I18nDomainHandler struct {
	PlatformPool               *db.Pool
	Messages                   *i18n.Store
	PluginReader               PluginPackageReader
	PluginAllowlist            PluginI18nAllowlist
	DomainResolver             ThemeDomainResolver
	ThemeStore                 theme.Store
	AuthSessionChecker         func(c *gin.Context) bool
	PublicLoginPluginAllowlist func(ctx context.Context, rec plugin.PluginRecord) bool
}

func (h *I18nDomainHandler) pluginReader() PluginPackageReader {
	if h != nil && h.PluginReader != nil {
		return h.PluginReader
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *I18nDomainHandler) pluginAllowlist() PluginI18nAllowlist {
	if h != nil && h.PluginAllowlist != nil {
		return h.PluginAllowlist
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return plugin.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

func (h *I18nDomainHandler) domainResolver() ThemeDomainResolver {
	if h != nil && h.DomainResolver != nil {
		return h.DomainResolver
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgThemeDomainResolver{pool: h.PlatformPool}
	}
	return nil
}

func (h *I18nDomainHandler) themeStore() theme.Store {
	if h != nil && h.ThemeStore != nil {
		return h.ThemeStore
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return theme.NewPGStore(h.PlatformPool.Pool)
	}
	return nil
}

// GetCoreI18n handles GET /api/v1/i18n/core/:locale.
func (h *I18nDomainHandler) GetCoreI18n(c *gin.Context) {
	locale := strings.TrimSpace(c.Param("locale"))
	if locale == "" {
		locale = i18n.DefaultLocale
	}
	if !pluginLocalePattern.MatchString(locale) {
		authError(c, http.StatusBadRequest, "INVALID_LOCALE")
		return
	}
	if h == nil || h.Messages == nil {
		authError(c, http.StatusServiceUnavailable, "I18N_UNAVAILABLE")
		return
	}

	rawMap := h.Messages.Raw(locale)
	if rawMap == nil {
		rawMap = map[string]string{}
	}
	body, err := json.Marshal(rawMap)
	if err != nil {
		authError(c, http.StatusInternalServerError, "I18N_ENCODE_ERROR")
		return
	}
	serveJSONWithETag(c, body, "public, max-age=300")
}

// GetPluginI18n handles GET /api/v1/i18n/plugins/:plugin_id/:locale.
// It enforces domain/public /login allowlist or authenticated user access,
// reads i18n/<locale>.json from the active .urplug archive, and supports ETag / 304.
func (h *I18nDomainHandler) GetPluginI18n(c *gin.Context) {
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

	reader := h.pluginReader()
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
	if !rec.Enabled || rec.Status == plugin.StatusDisabledIncompatible {
		authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
		return
	}

	if !h.authorizePluginI18nRequest(ctx, c, rec) {
		authError(c, http.StatusForbidden, "PLUGIN_I18N_FORBIDDEN")
		return
	}

	activeVer := strings.TrimSpace(rec.ActiveVersion)
	if activeVer == "" {
		activeVer = strings.TrimSpace(rec.Version)
	}
	pkg, err := reader.GetPackage(ctx, rec.ID, activeVer)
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

	serveJSONWithETag(c, rawJSON, "public, max-age=300")
}

// GetThemeI18n handles GET /api/v1/i18n/themes/:theme_id/:locale.
// It reads i18n/<locale>.json from the active .urtheme archive and supports ETag / 304.
func (h *I18nDomainHandler) GetThemeI18n(c *gin.Context) {
	themeID := strings.TrimSpace(c.Param("theme_id"))
	if !pluginSlugPattern.MatchString(themeID) {
		authError(c, http.StatusBadRequest, "INVALID_THEME_ID")
		return
	}
	locale := strings.TrimSpace(c.Param("locale"))
	if !pluginLocalePattern.MatchString(locale) {
		authError(c, http.StatusBadRequest, "INVALID_LOCALE")
		return
	}

	if theme.IsBuiltinThemeID(themeID) {
		serveJSONWithETag(c, []byte("{}"), "public, max-age=300")
		return
	}

	tStore := h.themeStore()
	if tStore == nil {
		authError(c, http.StatusServiceUnavailable, "THEME_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := tStore.GetTheme(ctx, themeID)
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) {
			authError(c, http.StatusNotFound, "THEME_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "THEME_STORE_UNAVAILABLE")
		return
	}
	if rec.Status == theme.StatusDisabledIncompatible {
		authError(c, http.StatusNotFound, "THEME_NOT_FOUND")
		return
	}

	activeVer := strings.TrimSpace(rec.ActiveVersion)
	if activeVer == "" {
		activeVer = strings.TrimSpace(rec.Manifest.Version)
	}
	tSvc := theme.NewService(tStore)
	var (
		rawJSON []byte
		found   bool
	)
	for _, candidate := range []string{locale + ".json", strings.ToLower(locale) + ".json"} {
		if b, ok, lErr := tSvc.LoadThemeI18nFile(ctx, rec.ID, activeVer, candidate); lErr == nil && ok {
			rawJSON, found = b, true
			break
		}
	}
	if !found && locale != "en" {
		if b, ok, lErr := tSvc.LoadThemeI18nFile(ctx, rec.ID, activeVer, "en.json"); lErr == nil && ok {
			rawJSON, found = b, true
			c.Header("X-Urmail-I18n-Fallback", "en")
		}
	}
	if !found {
		pkg, err := tStore.GetThemePackage(ctx, rec.ID, activeVer)
		if err != nil {
			if errors.Is(err, theme.ErrPackageNotFound) || errors.Is(err, theme.ErrThemeNotFound) {
				authError(c, http.StatusNotFound, "THEME_NOT_FOUND")
				return
			}
			authError(c, http.StatusServiceUnavailable, "THEME_STORE_UNAVAILABLE")
			return
		}
		archive, err := theme.UnpackThemeArchive(pkg.PackageBytes)
		if err != nil {
			authError(c, http.StatusInternalServerError, "THEME_PACKAGE_INVALID")
			return
		}
		rawJSON, found = lookupPluginI18nFile(archive.I18nFiles, locale)
		if !found {
			rawJSON, found = lookupPluginI18nFile(archive.I18nFiles, "en")
			if found {
				c.Header("X-Urmail-I18n-Fallback", "en")
			}
		}
	}
	if !found || len(rawJSON) == 0 {
		rawJSON = []byte("{}")
	}

	serveJSONWithETag(c, rawJSON, "public, max-age=300")
}

func (h *I18nDomainHandler) authorizePluginI18nRequest(ctx context.Context, c *gin.Context, rec plugin.PluginRecord) bool {
	if uid, ok := middleware.GetUserID(c); ok && uid > 0 {
		return true
	}

	if sess, ok := middleware.GetMailboxSession(c); ok && sess.MailboxID > 0 {
		if allowlist := h.pluginAllowlist(); allowlist != nil {
			var domainID int64
			if resolver := h.domainResolver(); resolver != nil {
				domainID, _, _ = resolver.ResolveMailboxDomain(ctx, sess.MailboxID, sess.Address)
			}
			allowed, err := allowlist.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
			return err == nil && allowed
		}
		return true
	}

	if h != nil && h.AuthSessionChecker != nil && h.AuthSessionChecker(c) {
		return true
	}

	// Unauthenticated /login context: enforce both public /login allowlist and domain allowlist.
	if h != nil && h.PublicLoginPluginAllowlist != nil {
		if !h.PublicLoginPluginAllowlist(ctx, rec) {
			return false
		}
	} else if !isPluginPublicLoginAllowed(rec) {
		return false
	}

	if allowlist := h.pluginAllowlist(); allowlist != nil {
		var domainID int64
		if resolver := h.domainResolver(); resolver != nil {
			rawHost := strings.TrimSpace(c.Query("domain"))
			if rawHost == "" {
				rawHost = c.Request.Host
			}
			domainID, _, _ = resolver.ResolveDomainByHost(ctx, rawHost)
		}
		allowed, err := allowlist.IsPluginAllowedForDomain(ctx, rec.ID, domainID)
		return err == nil && allowed
	}
	return true
}

func isPluginPublicLoginAllowed(rec plugin.PluginRecord) bool {
	for _, cap := range rec.Manifest.Provides {
		if strings.HasPrefix(cap, "auth.") || strings.HasPrefix(cap, "approval.") {
			return true
		}
	}
	for _, r := range rec.Manifest.Routes {
		if r.Auth == plugin.RouteAuthPublic {
			return true
		}
	}
	for _, h := range rec.Manifest.Hooks {
		if strings.HasPrefix(h.Stage, "auth.") || strings.HasPrefix(h.Stage, "approval.") {
			return true
		}
	}
	return false
}

func serveJSONWithETag(c *gin.Context, body []byte, cacheControl string) {
	sum := sha256.Sum256(body)
	etag := `"sha256:` + hex.EncodeToString(sum[:]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", cacheControl)
	c.Header("X-Content-Type-Options", "nosniff")
	if match := strings.TrimSpace(c.GetHeader("If-None-Match")); match == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}
