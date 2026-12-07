package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	domainSettings "github.com/bushixiucai/urmail/internal/domain/settings"
	"github.com/bushixiucai/urmail/internal/mail/validation"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
	"github.com/bushixiucai/urmail/internal/store"
)

// BrandingStore separates public visual lookups from platform-only mutations.
type BrandingStore interface {
	PlatformPublicThemeSettings(context.Context, int64) ([]store.PlatformPublicThemeSettingsRow, error)
	PublicBrandByHost(context.Context, string) (store.PublicBrandByHostRow, error)
	PublicBrandBySlug(context.Context, string) (store.PublicBrandBySlugRow, error)
	PlatformManagedBrands(context.Context) ([]store.PlatformManagedBrandsRow, error)
	PlatformSaveBrand(context.Context, store.PlatformSaveBrandParams) (store.PlatformSaveBrandRow, error)
	PlatformListBrandHosts(context.Context) ([]store.PlatformListBrandHostsRow, error)
	PlatformBindBrandHost(context.Context, store.PlatformBindBrandHostParams) (store.PlatformBindBrandHostRow, error)
	PlatformUnbindBrandHost(context.Context, string) (int64, error)
	PlatformSetBrandStatus(context.Context, store.PlatformSetBrandStatusParams) (int64, error)
	PlatformDeleteBrand(context.Context, int64) (int64, error)
	PlatformResetBrandTheme(context.Context, int64) (int64, error)
}

// BrandingHandler resolves visual branding and manages authorized host bindings.
type BrandingHandler struct {
	Store           BrandingStore
	Pool            *db.Pool
	AppearanceStore theme.AppearanceStore
	PrimaryHost     string
	AppName         string
	Reconcile       ReconcileTrigger

	// PublicReads serves the public branding reads on the slice runtime
	// (SQLite, application-layer tenant binding). nil on the PG engine,
	// where Store + platform scope remain the read path.
	PublicReads PublicBrandReads
}

// PublicBrandReads is the public branding read surface (host / link /
// default-slug lookups and the theme override entries).
type PublicBrandReads interface {
	PublicBrandByHost(context.Context, string) (store.PublicBrandByHostRow, error)
	PublicBrandBySlug(context.Context, string) (store.PublicBrandBySlugRow, error)
	PlatformPublicThemeSettings(context.Context, int64) ([]store.PlatformPublicThemeSettingsRow, error)
}

// NewBrandingHandler wires the platform-scoped branding store.
func NewBrandingHandler(s BrandingStore) *BrandingHandler {
	if queries, ok := s.(*store.Queries); ok && queries == nil {
		s = nil
	}
	return &BrandingHandler{Store: s}
}

// PublicBrand is deliberately independent of the persisted row: no settings,
// tenant IDs, credentials, host inventory or arbitrary theme keys are exposed.
type PublicBrand struct {
	Slug         string            `json:"slug"`
	Name         string            `json:"name"`
	MailHost     string            `json:"mail_host,omitempty"`
	Theme        map[string]string `json:"theme"`
	LogoURL      *string           `json:"logo_url"`
	FaviconURL   *string           `json:"favicon_url"`
	PrimaryColor *string           `json:"primary_color"`
}

// Public resolves authorized host branding before link or default branding.
func (h *BrandingHandler) Public(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	defaultName := "urMail"
	if h.AppName != "" {
		defaultName = h.AppName
	}
	fallback := PublicBrand{Slug: "default", Name: defaultName, MailHost: h.PrimaryHost, Theme: map[string]string{}}
	// brand174 fix: dual-nil guard — the SQLite/slice runtime carries Store=nil
	// with PublicReads set (router wires public reads there), so falling back to
	// the hardcoded default on Store==nil alone would make the whole public
	// brand read path dead code there. PG engine keeps Store!=nil and behaves
	// exactly as before; dual-nil still returns the hardcoded fallback.
	if h.Store == nil && h.PublicReads == nil {
		h.overlayPlatformAppearance(c.Request.Context(), &fallback)
		c.JSON(http.StatusOK, gin.H{"brand": fallback, "source": "default"})
		return
	}
	// PublicBrandByHost/BySlug are registered platform-scoped reads; this
	// public route is the trusted entry, so bind the scope once.
	var q PublicBrandReads
	switch {
	case h.PublicReads != nil:
		// slice runtime: SQLite public reads with application-layer tenant
		// binding (pm-be-brand174-sqlite-public-read).
		q = h.PublicReads
	case h.Store != nil:
		// PG engine: platform store behind the mailbox-scope transaction.
		// brand174-503 fix: the scoped querier enforces the platform scope in
		// the context (method_scopes.json registers PublicBrandByHost/BySlug/
		// PlatformPublicThemeSettings as platform), and no tenant middleware
		// runs on this public route, so the draft's unbound request context
		// failed isolation with ErrPlatformScopeRequired and surfaced as 503
		// DB_ERROR on every request. This route is the trusted entry the
		// comment above already declares: bind the platform scope once here.
		// Fail-closed semantics are unchanged — real database faults still
		// surface as 503 below.
		c.Request = c.Request.WithContext(isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform}))
		q = requestStore(c, h.Store)
	default:
		h.overlayPlatformAppearance(c.Request.Context(), &fallback)
		c.JSON(http.StatusOK, gin.H{"brand": fallback, "source": "default"})
		return
	}
	var row store.PublicBrandBySlugRow
	var found bool
	source := "default"
	if host, ok := normalizeBrandHost(c.Request.Host); ok {
		byHost, err := q.PublicBrandByHost(c.Request.Context(), host)
		if err == nil {
			row = store.PublicBrandBySlugRow(byHost)
			found = true
			source = "host"
		} else if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}
	if !found {
		slug := c.Query("brand")
		if slug != "" && slugPattern.MatchString(slug) {
			var err error
			row, err = q.PublicBrandBySlug(c.Request.Context(), slug)
			if err == nil {
				found = true
				source = "link"
			} else if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
				authError(c, http.StatusServiceUnavailable, "DB_ERROR")
				return
			}
		}
	}
	if !found {
		var err error
		row, err = q.PublicBrandBySlug(c.Request.Context(), "default")
		if err == nil {
			found = true
		} else if !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, sql.ErrNoRows) {
			authError(c, http.StatusServiceUnavailable, "DB_ERROR")
			return
		}
	}
	if !found {
		h.overlayPlatformAppearance(c.Request.Context(), &fallback)
		c.JSON(http.StatusOK, gin.H{"brand": fallback, "source": "default"})
		return
	}
	rows, err := q.PlatformPublicThemeSettings(c.Request.Context(), row.ID)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	entries := make([]domainSettings.SettingEntry, 0, len(rows))
	for _, setting := range rows {
		entries = append(entries, domainSettings.SettingEntry{Scope: domainSettings.Scope(setting.Scope), ScopeID: setting.ScopeID, Key: setting.Key, Value: setting.Value})
	}
	effective, err := domainSettings.BuildEffectiveTheme(domainSettings.BrandThemeSource{BrandID: row.ID, BrandSlug: row.Slug, Theme: row.Theme, PrimaryColor: textPtr(row.PrimaryColor)}, entries)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "DB_ERROR")
		return
	}
	theme, _ := sanitizeBrandTheme(effective.Theme)
	primary := effective.PrimaryColor
	if primary != nil && !validBrandThemeValue("primary", *primary) {
		primary = nil
	}
	out := PublicBrand{Slug: row.Slug, Name: row.Name, MailHost: h.PrimaryHost, Theme: theme, LogoURL: safeVisualURL(row.LogoUrl.String), FaviconURL: safeVisualURL(row.FaviconUrl.String), PrimaryColor: primary}
	h.overlayPlatformAppearance(c.Request.Context(), &out)
	c.JSON(http.StatusOK, gin.H{"brand": out, "source": source})
}

func (h *BrandingHandler) overlayPlatformAppearance(ctx context.Context, brand *PublicBrand) {
	if h == nil || brand == nil {
		return
	}
	aStore := h.AppearanceStore
	if aStore == nil && h.Pool != nil && h.Pool.Pool != nil {
		aStore = theme.NewPGStore(h.Pool.Pool)
	}
	if aStore == nil {
		return
	}
	pctx := isolation.WithScope(ctx, isolation.ScopeContext{Scope: isolation.ScopePlatform})
	settings, err := aStore.GetAppearanceSettings(pctx, theme.ScopePlatform, nil)
	if err != nil {
		return
	}
	if name := strings.TrimSpace(settings.Identity.SiteName); name != "" {
		brand.Name = name
	}
	if logo := strings.TrimSpace(settings.Identity.LogoURL); logo != "" {
		brand.LogoURL = &logo
	} else if sha := strings.TrimSpace(settings.Identity.LogoAssetSHA256); sha != "" {
		u := "/api/v1/appearance/assets/" + sha
		brand.LogoURL = &u
	}
	if fav := strings.TrimSpace(settings.Identity.FaviconURL); fav != "" {
		brand.FaviconURL = &fav
	} else if sha := strings.TrimSpace(settings.Identity.FaviconAssetSHA); sha != "" {
		u := "/api/v1/appearance/assets/" + sha
		brand.FaviconURL = &u
	}
	if primary := strings.TrimSpace(settings.Identity.PrimaryColorLight); primary != "" {
		brand.PrimaryColor = &primary
	}
}

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var colorPattern = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
var radiusPattern = regexp.MustCompile(`^\d{1,4}(\.\d{1,3})?(px|rem|em|%)?$`)

func normalizeBrandHost(raw string) (string, bool) {
	host := strings.ToLower(strings.TrimSpace(raw))
	if value, port, err := net.SplitHostPort(host); err == nil {
		if _, err = strconv.ParseUint(port, 10, 16); err != nil {
			return "", false
		}
		host = value
	} else if strings.Contains(host, ":") {
		return "", false
	}
	host = strings.TrimSuffix(host, ".")
	return host, validation.IsValidHostname(host)
}
func safeVisualURL(raw string) *string {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	return &raw
}
func validBrandThemeValue(key, value string) bool {
	if len(value) == 0 || len(value) > 32 {
		return false
	}
	if key == "radius" {
		return radiusPattern.MatchString(value)
	}
	switch key {
	case "primary", "secondary", "background", "foreground", "accent", "ring":
	default:
		return false
	}
	if colorPattern.MatchString(value) {
		return true
	}
	switch strings.ToLower(value) {
	case "transparent", "currentcolor", "white", "black", "red", "green", "blue", "orange", "yellow", "purple", "gray", "grey":
		return true
	}
	return false
}
func sanitizeBrandTheme(raw []byte) (map[string]string, bool) {
	clean := map[string]string{}
	if len(raw) == 0 {
		return clean, true
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil || values == nil {
		return clean, false
	}
	valid := true
	for key, rawValue := range values {
		var value string
		if json.Unmarshal(rawValue, &value) != nil || !validBrandThemeValue(key, value) {
			valid = false
			continue
		}
		clean[key] = value
	}
	return clean, valid
}

// ManagedBrand adds administrative status to the public visual fields.
type ManagedBrand struct {
	PublicBrand
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func managedBrand(row store.PlatformManagedBrandsRow) ManagedBrand {
	theme, _ := sanitizeBrandTheme(row.Theme)
	return ManagedBrand{PublicBrand: PublicBrand{Slug: row.Slug, Name: row.Name, Theme: theme, LogoURL: textPtr(row.LogoUrl), FaviconURL: textPtr(row.FaviconUrl), PrimaryColor: textPtr(row.PrimaryColor)}, ID: row.ID, Status: row.Status, CreatedAt: timeutil.FromMicro(row.CreatedAt)}
}

// List returns platform-managed brands without raw settings.
func (h *BrandingHandler) List(c *gin.Context) {
	rows, err := requestStore(c, h.Store).PlatformManagedBrands(platformCtx(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	out := make([]ManagedBrand, 0, len(rows))
	for _, row := range rows {
		out = append(out, managedBrand(row))
	}
	c.JSON(http.StatusOK, gin.H{"brands": out})
}

// Save validates and saves editable brand fields by slug.
func (h *BrandingHandler) Save(c *gin.Context) {
	var req struct {
		BrandInput
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || !slugPattern.MatchString(req.Slug) || strings.TrimSpace(req.Name) == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if req.Status == "" {
		req.Status = "active"
	}
	if (req.Status != "active" && req.Status != "disabled") || (req.Slug == "default" && req.Status != "active") {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	theme, valid := sanitizeBrandTheme(req.Theme)
	if !valid || (req.LogoURL != "" && safeVisualURL(req.LogoURL) == nil) || (req.FaviconURL != "" && safeVisualURL(req.FaviconURL) == nil) || (req.PrimaryColor != "" && !validBrandThemeValue("primary", req.PrimaryColor)) {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	encoded, _ := json.Marshal(theme)
	brand, err := requestStore(c, h.Store).PlatformSaveBrand(platformCtx(c), store.PlatformSaveBrandParams{Slug: req.Slug, Name: strings.TrimSpace(req.Name), Theme: encoded, LogoUrl: textOrNull(req.LogoURL), FaviconUrl: textOrNull(req.FaviconURL), PrimaryColor: textOrNull(req.PrimaryColor), Status: req.Status})
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"brand": managedBrand(store.PlatformManagedBrandsRow(brand))})
}

// Hosts lists authorized host mappings for platform administrators.
func (h *BrandingHandler) Hosts(c *gin.Context) {
	rows, err := requestStore(c, h.Store).PlatformListBrandHosts(platformCtx(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		out = append(out, gin.H{"hostname": r.Hostname, "brand_id": r.BrandID, "status": r.Status, "failure_reason": r.FailureReason, "verified_at": microTimePtr(r.VerifiedAt), "cert_issued_at": microTimePtr(r.CertIssuedAt), "activated_at": microTimePtr(r.ActivatedAt), "created_at": microTime(r.CreatedAt), "updated_at": microTime(r.UpdatedAt)})
	}
	c.JSON(http.StatusOK, gin.H{"hosts": out})
}

// BindHost authorizes a hostname for one active brand.
func (h *BrandingHandler) BindHost(c *gin.Context) {
	var req struct {
		Hostname string `json:"hostname" binding:"required"`
		BrandID  int64  `json:"brand_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	hostname, ok := normalizeBrandHost(req.Hostname)
	if !ok || strings.Contains(req.Hostname, ":") {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if hostname == h.PrimaryHost {
		authError(c, 409, "BRAND_HOST_CONFLICT")
		return
	}
	if q, ok := requestStore(c, h.Store).(interface {
		PlatformBrandHostReserved(context.Context, string) (bool, error)
	}); ok {
		reserved, err := q.PlatformBrandHostReserved(c.Request.Context(), hostname)
		if err != nil {
			authError(c, 503, "DB_ERROR")
			return
		}
		if reserved {
			authError(c, 409, "BRAND_HOST_CONFLICT")
			return
		}
	}
	host, err := requestStore(c, h.Store).PlatformBindBrandHost(platformCtx(c), store.PlatformBindBrandHostParams{Hostname: hostname, ID: req.BrandID})
	if errors.Is(err, pgx.ErrNoRows) {
		authError(c, http.StatusConflict, "BRAND_HOST_CONFLICT")
		return
	}
	if err != nil {
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"host": gin.H{"hostname": host.Hostname, "brand_id": host.BrandID, "created_at": microTime(host.CreatedAt), "status": host.Status, "failure_reason": host.FailureReason, "verified_at": microTimePtr(host.VerifiedAt), "cert_issued_at": microTimePtr(host.CertIssuedAt), "activated_at": microTimePtr(host.ActivatedAt), "updated_at": microTime(host.UpdatedAt)}})
}

// UnbindHost removes an existing hostname authorization.
func (h *BrandingHandler) UnbindHost(c *gin.Context) {
	host, ok := normalizeBrandHost(c.Param("hostname"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	affected, err := requestStore(c, h.Store).PlatformUnbindBrandHost(platformCtx(c), host)
	if err == nil && affected > 0 && h.Reconcile != nil {
		middleware.AfterCommit(c, func() { h.Reconcile.Trigger() })
	}
	brandMutationResult(c, affected, err)
}

// SetStatus enables or disables a non-default brand.
func (h *BrandingHandler) SetStatus(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Status string `json:"status"`
	}
	if err != nil || c.ShouldBindJSON(&req) != nil || (req.Status != "active" && req.Status != "disabled") {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	n, err := requestStore(c, h.Store).PlatformSetBrandStatus(platformCtx(c), store.PlatformSetBrandStatusParams{ID: id, Status: req.Status})
	brandMutationResult(c, n, err)
}

// Delete removes an unreferenced non-default brand.
func (h *BrandingHandler) Delete(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	n, err := requestStore(c, h.Store).PlatformDeleteBrand(platformCtx(c), id)
	brandMutationResult(c, n, err)
}

// ResetTheme clears a brand's visual fields and brand-level theme override.
func (h *BrandingHandler) ResetTheme(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	n, err := requestStore(c, h.Store).PlatformResetBrandTheme(platformCtx(c), id)
	brandMutationResult(c, n, err)
}

func brandMutationResult(c *gin.Context, n int64, err error) {
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			authError(c, http.StatusConflict, "CONFLICT")
			return
		}
		authError(c, http.StatusInternalServerError, "DB_ERROR")
		return
	}
	if n == 0 {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
