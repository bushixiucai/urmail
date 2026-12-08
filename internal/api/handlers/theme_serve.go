package handlers

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/web"
)

const (
	// ThemePreviewCookieName is the HttpOnly, SameSite=Lax, HMAC-signed cookie
	// scoping an admin's single-session theme sandbox preview exclusively to /webmail.
	ThemePreviewCookieName = "urmail_theme_preview"

	// ThemeFallbackHeader is set to "1" when /webmail falls back from a broken,
	// incompatible, or bypassed (?fallback_theme=1) app theme to built-in Vellum.
	ThemeFallbackHeader = "X-Urmail-Theme-Fallback"

	themePreviewTTL = 30 * time.Minute
)

type themePreviewTokenPayload struct {
	ThemeID string `json:"tid"`
	UserID  int64  `json:"uid,omitempty"`
	Exp     int64  `json:"exp"`
	Nonce   string `json:"n"`
}

// ThemeServeHandler serves type=app Webmail SPA themes on /webmail/* with strict
// CSP headers, Vellum fallback, and admin single-session sandbox preview (D-E05, D-E16).
type ThemeServeHandler struct {
	PlatformPool   *db.Pool
	Themes         *theme.Service
	ThemeStore     theme.Store
	DomainResolver ThemeDomainResolver
	SigningKey     []byte
	CoreVersion    string

	ephemeralKeyOnce sync.Once
	ephemeralKey     []byte
}

func (h *ThemeServeHandler) themeServiceAndStore() (*theme.Service, theme.Store) {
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

func (h *ThemeServeHandler) domainResolver() ThemeDomainResolver {
	if h != nil && h.DomainResolver != nil {
		return h.DomainResolver
	}
	var pool *db.Pool
	if h != nil {
		pool = h.PlatformPool
	}
	return &pgThemeDomainResolver{pool: pool}
}

func (h *ThemeServeHandler) previewHMACKey() []byte {
	if h != nil && len(h.SigningKey) > 0 {
		sum := sha256.Sum256(append([]byte("urmail-theme-preview-key:"), h.SigningKey...))
		return sum[:]
	}
	if h == nil {
		return nil
	}
	h.ephemeralKeyOnce.Do(func() {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			h.ephemeralKey = buf
		}
	})
	return h.ephemeralKey
}

// WrapWebmail passes through to the built-in Vellum SPA handler on /workspace/*
// without replacing the SPA shell.
func (h *ThemeServeHandler) WrapWebmail(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if next != nil {
			next(c)
			return
		}
		web.ServeIndex(c)
	}
}

// ServeThemeAsset handles GET /api/v1/themes/:id/assets/*filepath, serving
// CSS, font, and image assets from themeArchiveCache.
func (h *ThemeServeHandler) ServeThemeAsset(c *gin.Context) {
	themeID := strings.TrimSpace(c.Param("id"))
	if themeID == "" || hasPluginUIPathTraversal(themeID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID", "message": "error.INVALID_PARAMS"}})
		return
	}

	assetPath := c.Param("filepath")
	if strings.Trim(assetPath, "/") == "" ||
		hasPluginUIPathTraversal(assetPath) ||
		hasPluginUIPathTraversal(c.Request.URL.RawPath) ||
		hasPluginUIPathTraversal(c.Request.RequestURI) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PATH", "message": "error.INVALID_PATH"}})
		return
	}

	tSvc, _ := h.themeServiceAndStore()
	if tSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "THEME_UNAVAILABLE", "message": "error.SERVICE_UNAVAILABLE"}})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := tSvc.GetTheme(ctx, themeID)
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "THEME_NOT_FOUND", "message": "error.NOT_FOUND"}})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "error.INTERNAL_ERROR"}})
		return
	}

	content, contentType, etag, err := tSvc.LoadThemeAsset(ctx, rec.ID, rec.ActiveVersion, assetPath)
	if errors.Is(err, theme.ErrInvalidAssetPath) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PATH", "message": "error.INVALID_PATH"}})
		return
	}
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) || errors.Is(err, theme.ErrPackageNotFound) || errors.Is(err, theme.ErrAssetNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "ASSET_NOT_FOUND", "message": "error.NOT_FOUND"}})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "error.INTERNAL_ERROR"}})
		return
	}

	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "public, max-age=3600")
	if etag != "" {
		c.Header("ETag", etag)
		if themeETagMatches(c.Request.Header.Get("If-None-Match"), etag) {
			c.AbortWithStatus(http.StatusNotModified)
			return
		}
	}
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Type", contentType)
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, contentType, content)
}

// ServeWebmailAppTheme handles /webmail/* requests according to D-E05 and D-E16.
func (h *ThemeServeHandler) ServeWebmailAppTheme(c *gin.Context, next gin.HandlerFunc) {
	callNext := func(fallback bool) {
		if fallback {
			c.Header(ThemeFallbackHeader, "1")
		}
		if next != nil {
			next(c)
			return
		}
		web.ServeIndex(c)
	}

	reqPath := c.Request.URL.Path
	if !isWorkspaceThemeServePath(reqPath) {
		callNext(false)
		return
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		callNext(false)
		return
	}

	subPath := strings.TrimPrefix(strings.TrimPrefix(reqPath, "/workspace"), "/")
	if hasPluginUIPathTraversal(subPath) || hasPluginUIPathTraversal(c.Request.URL.RawPath) || hasPluginUIPathTraversal(c.Request.RequestURI) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PATH", "message": "error.INVALID_PATH"}})
		return
	}

	if c.Query("fallback_theme") == "1" || strings.EqualFold(c.Query("fallback_theme"), "true") {
		callNext(true)
		return
	}

	tSvc, tStore := h.themeServiceAndStore()
	if tSvc == nil || tStore == nil {
		callNext(false)
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})

	var (
		rec       theme.ThemeRecord
		isPreview bool
	)

	if rawCookie, err := c.Cookie(ThemePreviewCookieName); err == nil && strings.TrimSpace(rawCookie) != "" {
		if previewThemeID, ok := h.verifyPreviewCookie(rawCookie); ok {
			isPreview = true
			if theme.IsBuiltinThemeID(previewThemeID) {
				callNext(false)
				return
			}
			fetched, getErr := tSvc.GetTheme(ctx, previewThemeID)
			if getErr != nil {
				callNext(true)
				return
			}
			rec = fetched
		}
	}

	if !isPreview {
		rawHost := strings.TrimSpace(c.Query("domain"))
		if rawHost == "" {
			rawHost = c.Request.Host
		}
		domainID, _, _ := h.domainResolver().ResolveDomainByHost(ctx, rawHost)

		assign, ok, err := resolveActiveThemeAssignment(ctx, tStore, domainID)
		if err != nil || !ok || assign.ThemeID == "" || theme.IsBuiltinThemeID(assign.ThemeID) {
			callNext(false)
			return
		}
		fetched, getErr := tSvc.GetTheme(ctx, assign.ThemeID)
		if getErr != nil {
			callNext(true)
			return
		}
		rec = fetched
	}

	if rec.ThemeType != theme.ThemeTypeApp {
		// Skin themes and builtin-vellum render through the built-in Vellum SPA shell.
		callNext(false)
		return
	}

	if rec.Status == theme.StatusDisabledIncompatible ||
		(!rec.IsBuiltin && !contracts.EvaluateTheme(tSvc.CoreContracts(), rec.Manifest.EffectiveCompatibility()).Compatible) {
		callNext(true)
		return
	}

	content, contentType, etag, err := tSvc.LoadThemeAsset(ctx, rec.ID, rec.ActiveVersion, subPath)
	if errors.Is(err, theme.ErrInvalidAssetPath) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_PATH", "message": "error.INVALID_PATH"}})
		return
	}
	if err != nil {
		callNext(true)
		return
	}

	c.Header("Content-Security-Policy", theme.BuildAppThemeCSP(rec.Manifest))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "same-origin")
	c.Header("Cross-Origin-Resource-Policy", "same-origin")
	if etag != "" {
		c.Header("ETag", etag)
	}
	switch {
	case isPreview:
		c.Header("Cache-Control", "no-store")
	case strings.HasPrefix(contentType, "text/html"):
		c.Header("Cache-Control", "no-cache")
	default:
		c.Header("Cache-Control", "public, max-age=3600, must-revalidate")
	}

	if !isPreview && etag != "" && themeETagMatches(c.Request.Header.Get("If-None-Match"), etag) {
		c.AbortWithStatus(http.StatusNotModified)
		return
	}
	if c.Request.Method == http.MethodHead {
		c.Header("Content-Type", contentType)
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, contentType, content)
}

// GetThemePreviewPNG handles GET /api/v1/console/themes/:id/preview.png.
func (h *ThemeServeHandler) GetThemePreviewPNG(c *gin.Context) {
	themeID := strings.TrimSpace(c.Param("id"))
	if themeID == "" || hasPluginUIPathTraversal(themeID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID", "message": "error.INVALID_PARAMS"}})
		return
	}

	tSvc, _ := h.themeServiceAndStore()
	if tSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "THEME_UNAVAILABLE", "message": "error.SERVICE_UNAVAILABLE"}})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := tSvc.GetTheme(ctx, themeID)
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "THEME_NOT_FOUND", "message": "error.NOT_FOUND"}})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "error.INTERNAL_ERROR"}})
		return
	}

	pngBytes, err := tSvc.LoadThemePreviewPNG(ctx, rec.ID, rec.ActiveVersion)
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) || errors.Is(err, theme.ErrPackageNotFound) || errors.Is(err, theme.ErrAssetNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "PREVIEW_NOT_FOUND", "message": "error.NOT_FOUND"}})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "error.INTERNAL_ERROR"}})
		return
	}

	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, max-age=300")
	c.Data(http.StatusOK, "image/png", pngBytes)
}

// CreatePreviewSession handles POST /api/v1/console/themes/:id/preview-session.
// It validates the theme and sets an HttpOnly, SameSite=Lax, HMAC-signed cookie
// scoped exclusively to /webmail for 30 minutes for the current admin session.
func (h *ThemeServeHandler) CreatePreviewSession(c *gin.Context) {
	themeID := strings.TrimSpace(c.Param("id"))
	if themeID == "" || hasPluginUIPathTraversal(themeID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_ID", "message": "error.INVALID_PARAMS"}})
		return
	}

	tSvc, _ := h.themeServiceAndStore()
	if tSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "THEME_UNAVAILABLE", "message": "error.SERVICE_UNAVAILABLE"}})
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	themeType := theme.ThemeTypeTheme
	if b, ok := theme.GetBuiltinTheme(themeID); ok {
		if b.Manifest.ThemeType != "" {
			themeType = b.Manifest.ThemeType
		}
	} else {
		rec, err := tSvc.GetTheme(ctx, themeID)
		if err != nil {
			if errors.Is(err, theme.ErrThemeNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "THEME_NOT_FOUND", "message": "error.NOT_FOUND"}})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "error.INTERNAL_ERROR"}})
			return
		}
		if rec.Status == theme.StatusDisabledIncompatible ||
			(!rec.IsBuiltin && !contracts.EvaluateTheme(tSvc.CoreContracts(), rec.Manifest.EffectiveCompatibility()).Compatible) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": gin.H{"code": "THEME_INCOMPATIBLE", "message": "error.THEME_INCOMPATIBLE"}})
			return
		}
		if rec.ThemeType != "" && rec.ThemeType != theme.ThemeTypeSkin {
			themeType = rec.ThemeType
		}
	}

	userID, _ := middleware.GetUserID(c)
	cookieVal, expiresAt, err := h.signPreviewCookie(themeID, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "INTERNAL_ERROR", "message": "error.INTERNAL_ERROR"}})
		return
	}

	//nolint:gosec // G124: Secure tracks request TLS; cookie is HttpOnly, SameSite=Lax, and scoped to /.
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     ThemePreviewCookieName,
		Value:    cookieVal,
		Path:     "/",
		MaxAge:   int(themePreviewTTL.Seconds()),
		Secure:   middleware.IsHTTPSRequest(c),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	c.JSON(http.StatusOK, gin.H{
		"theme_id":    themeID,
		"theme_type":  themeType,
		"preview_url": "/workspace/?preview_theme=" + themeID,
		"expires_at":  expiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *ThemeServeHandler) signPreviewCookie(themeID string, userID int64) (string, time.Time, error) {
	key := h.previewHMACKey()
	if len(key) == 0 {
		return "", time.Time{}, errors.New("preview signing key unavailable")
	}
	nonceBytes := make([]byte, 8)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", time.Time{}, err
	}
	now := time.Now().UTC()
	expiresAt := now.Add(themePreviewTTL)
	payload := themePreviewTokenPayload{
		ThemeID: themeID,
		UserID:  userID,
		Exp:     expiresAt.Unix(),
		Nonce:   hex.EncodeToString(nonceBytes),
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", time.Time{}, err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(rawJSON)
	sig := computePreviewTokenMAC(key, payloadB64)
	return payloadB64 + "." + base64.RawURLEncoding.EncodeToString(sig), expiresAt, nil
}

func (h *ThemeServeHandler) verifyPreviewCookie(raw string) (string, bool) {
	key := h.previewHMACKey()
	if len(key) == 0 {
		return "", false
	}
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(sigBytes) != sha256.Size {
		return "", false
	}
	expectedMAC := computePreviewTokenMAC(key, parts[0])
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

func computePreviewTokenMAC(key []byte, payloadB64 string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("urmail-theme-preview-v1:" + payloadB64))
	return mac.Sum(nil)
}

func resolveActiveThemeAssignment(ctx context.Context, tStore theme.Store, domainID int64) (theme.ThemeAssignmentRecord, bool, error) {
	if domainID > 0 {
		assign, err := tStore.GetThemeAssignment(ctx, theme.ScopeDomain, &domainID)
		if err == nil {
			return assign, true, nil
		}
		if !errors.Is(err, theme.ErrThemeNotFound) {
			return theme.ThemeAssignmentRecord{}, false, err
		}
	}
	assign, err := tStore.GetThemeAssignment(ctx, theme.ScopePlatform, nil)
	if err == nil {
		return assign, true, nil
	}
	if errors.Is(err, theme.ErrThemeNotFound) {
		return theme.ThemeAssignmentRecord{}, false, nil
	}
	return theme.ThemeAssignmentRecord{}, false, err
}

func isWorkspaceThemeServePath(p string) bool {
	if strings.HasPrefix(p, "/console") ||
		strings.HasPrefix(p, "/login") ||
		strings.HasPrefix(p, "/api/") ||
		strings.HasPrefix(p, "/_plugin-ui/") {
		return false
	}
	return p == "/workspace" || strings.HasPrefix(p, "/workspace/")
}

func themeETagMatches(header, etag string) bool {
	header = strings.TrimSpace(header)
	if header == "" {
		return false
	}
	if header == "*" {
		return true
	}
	opaque := func(v string) string {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "W/")
		return strings.Trim(v, `"`)
	}
	current := opaque(etag)
	for _, candidate := range strings.Split(header, ",") {
		if opaque(candidate) == current {
			return true
		}
	}
	return false
}
