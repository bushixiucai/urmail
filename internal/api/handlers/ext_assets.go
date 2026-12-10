package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// ExtPluginAssetInfo holds the metadata needed to authorize /_ext/plugins/*
// requests. It deliberately carries no package bytes: the package is only loaded
// (GetExtPluginPackage) after the URL digest matched and the request passed every
// authorization check.
type ExtPluginAssetInfo struct {
	ID                     string
	Version                string
	Digest                 string // stored package digest ("sha256:<hex>"); derived from the bytes when absent
	Enabled                bool
	Status                 string
	SignatureVerified      bool
	ESMAuthorized          bool
	ESMAuthorizedPublisher string
	Publisher              string
	PublisherRevoked       bool
}

// ExtThemeAssetInfo holds the metadata needed to authorize /_ext/themes/* requests
// (no package bytes, see ExtPluginAssetInfo).
type ExtThemeAssetInfo struct {
	ID                     string
	Version                string
	Digest                 string // stored package digest ("sha256:<hex>")
	Active                 bool
	Status                 string
	SignatureVerified      bool
	ESMAuthorized          bool
	ESMAuthorizedPublisher string
	ESMRenderMode          string
	Publisher              string
	PublisherRevoked       bool
	// Manifest is the stored manifest of the requested package version; it is
	// used to re-evaluate core compatibility at delivery time. ManifestOK is
	// false when it could not be decoded (the theme is then not delivered).
	Manifest   theme.ThemeManifest
	ManifestOK bool
}

// ExtAssetStore abstracts loading installed, signature-verified plugin and theme packages.
//
// GetExtPluginAsset / GetExtThemeAsset are the cheap metadata queries run on every
// request: they must not read package bytes. GetExtPluginPackage / GetExtThemePackage
// load the bytes of exactly the package whose resolved digest equals digest (the value
// returned in the metadata), and return the matching *NotFound error otherwise.
type ExtAssetStore interface {
	GetExtPluginAsset(ctx context.Context, pluginID, version string) (ExtPluginAssetInfo, error)
	GetExtThemeAsset(ctx context.Context, themeID, version string) (ExtThemeAssetInfo, error)
	GetExtPluginPackage(ctx context.Context, pluginID, version, digest string) ([]byte, error)
	GetExtThemePackage(ctx context.Context, themeID, version, digest string) ([]byte, error)
}

// ExtAssetsHandler serves ESM/CSS assets under /_ext/plugins/<id>/<version>/<digest>/* and
// /_ext/themes/<id>/<version>/<digest>/*. The digest segment is validated against the
// stored package; every request re-checks enablement, signature, ESM authorization,
// publisher trust and recovery mode, so revocation takes effect immediately even though
// the (digest-addressed) bytes themselves are immutable.
type ExtAssetsHandler struct {
	PlatformPool *db.Pool
	Store        ExtAssetStore
	// Recovery overrides the PostgreSQL-backed global recovery state (tests).
	Recovery ExtRecoveryProvider
	// CoreVersion is the running core version used to re-evaluate theme compatibility.
	CoreVersion string

	recovery recoveryHolder
	// cache holds unpacked packages by (kind, id, version, digest); it never
	// stores authorization results. misses throttles clients whose URLs do not
	// match any stored package.
	cache  extPackageCache
	misses extMissLimiter
}

func (h *ExtAssetsHandler) store() ExtAssetStore {
	if h != nil && h.Store != nil {
		return h.Store
	}
	if h != nil && h.PlatformPool != nil && h.PlatformPool.Pool != nil {
		return &pgExtAssetStore{pool: h.PlatformPool}
	}
	return nil
}

func (h *ExtAssetsHandler) recoveryProvider() ExtRecoveryProvider {
	if h == nil {
		return nil
	}
	return h.recovery.get(h.Recovery, h.PlatformPool)
}

// extError writes an uncacheable error response.
func extError(c *gin.Context, status int, code string) {
	extNoStore(c)
	authError(c, status, code)
}

// extPreflight validates the URL shape shared by plugin and theme asset routes.
type extRequest struct {
	id, version, digest, relPath string
	contentType                  string
	isESM                        bool
}

func parseExtRequest(c *gin.Context, idParam string, idPattern interface{ MatchString(string) bool }, invalidIDCode string) (extRequest, bool) {
	var r extRequest
	r.id = strings.TrimSpace(c.Param(idParam))
	if !idPattern.MatchString(r.id) {
		extError(c, http.StatusBadRequest, invalidIDCode)
		return r, false
	}
	r.version = strings.TrimSpace(c.Param("version"))
	if !isValidExtVersion(r.version) {
		extError(c, http.StatusBadRequest, "INVALID_VERSION")
		return r, false
	}
	r.digest = strings.ToLower(strings.TrimSpace(c.Param("digest")))
	if !isValidExtDigestTag(r.digest) {
		extError(c, http.StatusBadRequest, "INVALID_DIGEST")
		return r, false
	}
	relPath, ok := sanitizeExtAssetPath(c.Param("filepath"))
	if !ok {
		extError(c, http.StatusBadRequest, "INVALID_PATH")
		return r, false
	}
	r.relPath = relPath
	var mimeOK bool
	r.contentType, r.isESM, mimeOK = strictExtAssetMIME(relPath)
	if !mimeOK {
		extError(c, http.StatusForbidden, "UNSUPPORTED_EXT_ASSET")
		return r, false
	}
	return r, true
}

// clientBlocked refuses a client that exhausted its digest-miss budget before
// any database work is done.
func (h *ExtAssetsHandler) clientBlocked(c *gin.Context) bool {
	wait, blocked := h.misses.blocked(c.ClientIP())
	if !blocked {
		return false
	}
	secs := int(math.Ceil(wait.Seconds()))
	if secs < 1 {
		secs = 1
	}
	c.Header("Retry-After", strconv.Itoa(secs))
	extError(c, http.StatusTooManyRequests, "EXT_RATE_LIMITED")
	return true
}

// missed charges the client for a URL that matched no stored package and
// answers 404. Requests that match a package are never charged.
func (h *ExtAssetsHandler) missed(c *gin.Context, code string) {
	h.misses.record(c.ClientIP())
	extError(c, http.StatusNotFound, code)
}

// packageFiles returns the unpacked package for key, loading and unpacking it
// at most once per (kind, id, version, digest) while it stays in the LRU. It is
// only called after the URL digest matched the store and the request passed
// every authorization check.
func (h *ExtAssetsHandler) packageFiles(c *gin.Context, key extPkgKey, loadBytes func() ([]byte, error), build func([]byte) *extPackageFiles) (*extPackageFiles, bool) {
	files, err := h.cache.get(key, func() (*extPackageFiles, error) {
		pkg, err := loadBytes()
		if err != nil {
			return nil, err
		}
		return build(pkg), nil
	})
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) || errors.Is(err, theme.ErrThemeNotFound) || errors.Is(err, theme.ErrPackageNotFound) {
			// The package changed or disappeared between the metadata and package reads.
			h.missed(c, "EXT_DIGEST_MISMATCH")
			return nil, false
		}
		extError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return nil, false
	}
	return files, true
}

// GetPluginAsset handles GET /_ext/plugins/:plugin_id/:version/:digest/*filepath.
//
// Order of work (cheapest first): URL shape, client miss budget, recovery mode,
// metadata-only query validating version and digest (a mismatch never touches
// package_bytes), live authorization checks, and only then the package content
// from the LRU cache or the database.
func (h *ExtAssetsHandler) GetPluginAsset(c *gin.Context) {
	req, ok := parseExtRequest(c, "plugin_id", pluginSlugPattern, "INVALID_PLUGIN_ID")
	if !ok {
		return
	}
	if h.clientBlocked(c) {
		return
	}
	if rec := h.recoveryProvider(); rec != nil && rec.RecoveryActive(c.Request.Context()) {
		extError(c, http.StatusForbidden, "EXT_RECOVERY_MODE")
		return
	}

	st := h.store()
	if st == nil {
		extError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	info, err := st.GetExtPluginAsset(ctx, req.id, req.version)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			h.missed(c, "PLUGIN_NOT_FOUND")
			return
		}
		extError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}
	if info.Version != "" && info.Version != req.version {
		h.missed(c, "PLUGIN_VERSION_MISMATCH")
		return
	}
	if extDigestTag(info.Digest, nil) != req.digest {
		h.missed(c, "EXT_DIGEST_MISMATCH")
		return
	}
	if !info.Enabled || info.Status == plugin.StatusDisabledIncompatible {
		extError(c, http.StatusForbidden, "EXT_DISABLED")
		return
	}
	if !info.SignatureVerified {
		extError(c, http.StatusForbidden, "EXT_SIGNATURE_REQUIRED")
		return
	}
	if info.PublisherRevoked {
		extError(c, http.StatusForbidden, "EXT_PUBLISHER_REVOKED")
		return
	}
	if req.isESM && !esmAuthStillValid(info.ESMAuthorized, info.ESMAuthorizedPublisher, info.Publisher, "esm") {
		extError(c, http.StatusForbidden, "EXT_ESM_NOT_AUTHORIZED")
		return
	}

	files, ok := h.packageFiles(c, extPkgKey{kind: "plugin", id: req.id, version: req.version, digest: req.digest},
		func() ([]byte, error) { return st.GetExtPluginPackage(ctx, req.id, req.version, info.Digest) },
		buildPluginExtFiles)
	if !ok {
		return
	}
	data, found := files.lookup(req.relPath)
	if !found {
		extError(c, http.StatusNotFound, "EXT_ASSET_NOT_FOUND")
		return
	}
	serveImmutableExtAsset(c, req.contentType, data)
}

// GetThemeAsset handles GET /_ext/themes/:theme_id/:version/:digest/*filepath.
// It follows the same cheap-first order as GetPluginAsset.
func (h *ExtAssetsHandler) GetThemeAsset(c *gin.Context) {
	req, ok := parseExtRequest(c, "theme_id", pluginSlugPattern, "INVALID_THEME_ID")
	if !ok {
		return
	}
	if h.clientBlocked(c) {
		return
	}
	if rec := h.recoveryProvider(); rec != nil && rec.RecoveryActive(c.Request.Context()) {
		extError(c, http.StatusForbidden, "EXT_RECOVERY_MODE")
		return
	}

	st := h.store()
	if st == nil {
		extError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	info, err := st.GetExtThemeAsset(ctx, req.id, req.version)
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) || errors.Is(err, theme.ErrPackageNotFound) {
			h.missed(c, "THEME_NOT_FOUND")
			return
		}
		extError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}
	if info.Version != "" && info.Version != req.version {
		h.missed(c, "THEME_VERSION_MISMATCH")
		return
	}
	if extDigestTag(info.Digest, nil) != req.digest {
		h.missed(c, "EXT_DIGEST_MISMATCH")
		return
	}
	if !info.Active || !h.themeDeliverable(info) {
		extError(c, http.StatusForbidden, "EXT_DISABLED")
		return
	}
	if !info.SignatureVerified {
		extError(c, http.StatusForbidden, "EXT_SIGNATURE_REQUIRED")
		return
	}
	if info.PublisherRevoked {
		extError(c, http.StatusForbidden, "EXT_PUBLISHER_REVOKED")
		return
	}
	if req.isESM && !esmAuthStillValid(info.ESMAuthorized, info.ESMAuthorizedPublisher, info.Publisher, "esm") {
		extError(c, http.StatusForbidden, "EXT_ESM_NOT_AUTHORIZED")
		return
	}

	files, ok := h.packageFiles(c, extPkgKey{kind: "theme", id: req.id, version: req.version, digest: req.digest},
		func() ([]byte, error) { return st.GetExtThemePackage(ctx, req.id, req.version, info.Digest) },
		buildThemeExtFiles)
	if !ok {
		return
	}
	data, found := files.lookup(req.relPath)
	if !found {
		extError(c, http.StatusNotFound, "EXT_ASSET_NOT_FOUND")
		return
	}
	if strings.EqualFold(path.Ext(req.relPath), ".css") {
		// Same gatekeeper as at install time: the stored bytes may predate it.
		// The verdict is memoized with the cached package content (it depends
		// only on the immutable bytes and theme id, never on authorization).
		themeID := req.id
		if !files.cssAccepted(req.relPath, data, func(b []byte) error { return theme.SanitizeThemeCSSForTheme(b, themeID) }) {
			extError(c, http.StatusForbidden, "EXT_CSS_REJECTED")
			return
		}
	}
	serveImmutableExtAsset(c, req.contentType, data)
}

// themeDeliverable re-evaluates whether a stored theme may be delivered:
// not disabled (incompatible/corrupt) and compatible with the running core
// (including the UI contract).
func (h *ExtAssetsHandler) themeDeliverable(info ExtThemeAssetInfo) bool {
	if !info.ManifestOK {
		return false
	}
	svc := theme.NewService(nil)
	if h != nil && strings.TrimSpace(h.CoreVersion) != "" {
		svc.SetCoreVersion(h.CoreVersion)
	}
	return svc.ThemeDeliverable(theme.ThemeRecord{ID: info.ID, Status: info.Status, Manifest: info.Manifest})
}

// serveImmutableExtAsset writes a 200 for a digest-addressed asset. Only these
// responses are cacheable as immutable; the digest in the URL guarantees the
// bytes never change for a given URL. Authorization is still re-checked on
// every request that reaches the server.
func serveImmutableExtAsset(c *gin.Context, contentType string, data []byte) {
	sum := sha256.Sum256(data)
	etag := `"sha256:` + hex.EncodeToString(sum[:]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cross-Origin-Resource-Policy", "same-origin")
	if match := strings.TrimSpace(c.GetHeader("If-None-Match")); match == etag {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, contentType, data)
}

func isValidExtVersion(version string) bool {
	if version == "" || len(version) > 64 {
		return false
	}
	if strings.Contains(version, "/") || strings.Contains(version, "\\") || strings.Contains(version, "..") {
		return false
	}
	return true
}

func sanitizeExtAssetPath(raw string) (string, bool) {
	if raw == "" || strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') {
		return "", false
	}
	for _, seg := range strings.Split(strings.TrimPrefix(raw, "/"), "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := path.Clean("/" + raw)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", false
	}
	return cleaned, true
}

func strictExtAssetMIME(relPath string) (contentType string, isESM bool, ok bool) {
	switch strings.ToLower(path.Ext(relPath)) {
	case ".mjs", ".js":
		return "application/javascript; charset=utf-8", true, true
	case ".css":
		return "text/css; charset=utf-8", false, true
	default:
		return "", false, false
	}
}

type pgExtAssetStore struct {
	pool *db.Pool
}

// extPackageDigestSQL returns a SQL expression yielding the canonical
// "sha256:<hex>" package digest of the package row aliased as alias. It mirrors
// extDigestTag: the stored digest when well-formed, otherwise the sha256 of the
// package bytes (CASE only evaluates the fallback branch when needed, so the
// bytes are not read for well-formed rows).
func extPackageDigestSQL(alias string) string {
	stored := "lower(btrim(COALESCE(" + alias + ".digest, '')))"
	return `(CASE WHEN ` + stored + ` ~ '^(sha256:)?[0-9a-f]{64}$'
		              THEN ` + stored + `
		              ELSE 'sha256:' || encode(sha256(` + alias + `.package_bytes), 'hex') END)`
}

// GetExtPluginAsset is the metadata-only query: it never selects package_bytes.
func (s *pgExtAssetStore) GetExtPluginAsset(ctx context.Context, pluginID, version string) (ExtPluginAssetInfo, error) {
	var info ExtPluginAssetInfo
	var sig string
	err := s.pool.QueryRow(ctx,
		`SELECT p.id,
		        COALESCE(NULLIF(p.active_version, ''), p.version),
		        `+extPackageDigestSQL("pkg")+`,
		        p.enabled,
		        COALESCE(p.status, ''),
		        COALESCE(p.esm_authorized, false),
		        COALESCE(p.esm_authorized_publisher, ''),
		        COALESCE(p.publisher, ''),
		        `+extPublisherRevokedSQL("COALESCE(p.publisher, '')")+` AS publisher_revoked,
		        COALESCE(pkg.signature, '')
		   FROM integration.plugins p
		   JOIN integration.plugin_packages pkg
		     ON pkg.plugin_id = p.id
		    AND pkg.version = $2
		  WHERE p.id = $1`,
		pluginID, version,
	).Scan(&info.ID, &info.Version, &info.Digest, &info.Enabled, &info.Status, &info.ESMAuthorized,
		&info.ESMAuthorizedPublisher, &info.Publisher, &info.PublisherRevoked, &sig)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExtPluginAssetInfo{}, plugin.ErrPluginNotFound
	}
	if err != nil {
		return ExtPluginAssetInfo{}, err
	}
	info.SignatureVerified = strings.TrimSpace(sig) != ""
	return info, nil
}

// GetExtPluginPackage loads the package bytes of (pluginID, version) iff its
// resolved digest equals digest, so the bytes always belong to the digest the
// metadata query validated.
func (s *pgExtAssetStore) GetExtPluginPackage(ctx context.Context, pluginID, version, digest string) ([]byte, error) {
	var pkg []byte
	err := s.pool.QueryRow(ctx,
		`SELECT pkg.package_bytes
		   FROM integration.plugin_packages pkg
		  WHERE pkg.plugin_id = $1
		    AND pkg.version = $2
		    AND `+extPackageDigestSQL("pkg")+` = $3`,
		pluginID, version, digest,
	).Scan(&pkg)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, plugin.ErrPluginNotFound
	}
	return pkg, err
}

// GetExtThemeAsset is the metadata-only query: it never selects package_bytes.
func (s *pgExtAssetStore) GetExtThemeAsset(ctx context.Context, themeID, version string) (ExtThemeAssetInfo, error) {
	var info ExtThemeAssetInfo
	var sig string
	var signatureVerified bool
	var manifestBytes []byte
	// is_active only reflects themes that are actually published (platform/domain
	// assignment) or selectable by users; a stale status='running' flag from an
	// earlier assignment must not keep the theme fetchable after it was unassigned.
	err := s.pool.QueryRow(ctx,
		`SELECT t.id,
		        t.active_version,
		        `+extPackageDigestSQL("pkg")+`,
		        COALESCE(t.status, ''),
		        COALESCE(t.esm_authorized, false),
		        COALESCE(t.esm_authorized_publisher, ''),
		        COALESCE(t.esm_render_mode, 'none'),
		        COALESCE(t.publisher, ''),
		        `+extPublisherRevokedSQL("COALESCE(t.publisher, '')")+` AS publisher_revoked,
		        COALESCE(pkg.signature, ''),
		        COALESCE(pkg.signature_verified, false),
		        pkg.manifest,
		        EXISTS (
		            SELECT 1 FROM integration.appearance_settings a
		             WHERE a.theme_id = t.id
		                OR (a.user_choice_enabled AND t.id = ANY(a.user_choice_theme_ids))
		        ) AS is_active
		   FROM integration.themes t
		   JOIN integration.theme_packages pkg
		     ON pkg.theme_id = t.id
		    AND pkg.version = $2
		  WHERE t.id = $1`,
		themeID, version,
	).Scan(&info.ID, &info.Version, &info.Digest, &info.Status, &info.ESMAuthorized, &info.ESMAuthorizedPublisher,
		&info.ESMRenderMode, &info.Publisher, &info.PublisherRevoked, &sig, &signatureVerified, &manifestBytes,
		&info.Active)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExtThemeAssetInfo{}, theme.ErrThemeNotFound
	}
	if err != nil {
		return ExtThemeAssetInfo{}, err
	}
	if len(manifestBytes) > 0 {
		if json.Unmarshal(manifestBytes, &info.Manifest) == nil {
			info.ManifestOK = true
		}
	}
	info.SignatureVerified = signatureVerified && strings.TrimSpace(sig) != ""
	return info, nil
}

// GetExtThemePackage loads the package bytes of (themeID, version) iff its
// resolved digest equals digest.
func (s *pgExtAssetStore) GetExtThemePackage(ctx context.Context, themeID, version, digest string) ([]byte, error) {
	var pkg []byte
	err := s.pool.QueryRow(ctx,
		`SELECT pkg.package_bytes
		   FROM integration.theme_packages pkg
		  WHERE pkg.theme_id = $1
		    AND pkg.version = $2
		    AND `+extPackageDigestSQL("pkg")+` = $3`,
		themeID, version, digest,
	).Scan(&pkg)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, theme.ErrThemeNotFound
	}
	return pkg, err
}
