package handlers

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

// ExtPluginAssetInfo holds metadata and package bytes needed to serve /_ext/plugins/* assets.
type ExtPluginAssetInfo struct {
	ID                string
	Version           string
	Enabled           bool
	Status            string
	SignatureVerified bool
	ESMAuthorized     bool
	PackageBytes      []byte
}

// ExtThemeAssetInfo holds metadata and package bytes needed to serve /_ext/themes/* assets.
type ExtThemeAssetInfo struct {
	ID                string
	Version           string
	Active            bool
	Status            string
	SignatureVerified bool
	ESMAuthorized     bool
	PackageBytes      []byte
}

// ExtAssetStore abstracts loading installed, signature-verified plugin and theme packages.
type ExtAssetStore interface {
	GetExtPluginAsset(ctx context.Context, pluginID, version string) (ExtPluginAssetInfo, error)
	GetExtThemeAsset(ctx context.Context, themeID, version string) (ExtThemeAssetInfo, error)
}

// ExtAssetsHandler serves immutable ESM/CSS assets under /_ext/plugins/* and /_ext/themes/*.
type ExtAssetsHandler struct {
	PlatformPool *db.Pool
	Store        ExtAssetStore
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

// GetPluginAsset handles GET /_ext/plugins/:plugin_id/:version/*filepath.
func (h *ExtAssetsHandler) GetPluginAsset(c *gin.Context) {
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}
	version := strings.TrimSpace(c.Param("version"))
	if !isValidExtVersion(version) {
		authError(c, http.StatusBadRequest, "INVALID_VERSION")
		return
	}
	relPath, ok := sanitizeExtAssetPath(c.Param("filepath"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PATH")
		return
	}
	contentType, isESM, mimeOK := strictExtAssetMIME(relPath)
	if !mimeOK {
		authError(c, http.StatusForbidden, "UNSUPPORTED_EXT_ASSET")
		return
	}

	st := h.store()
	if st == nil {
		authError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	info, err := st.GetExtPluginAsset(ctx, pluginID, version)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}
	if !info.Enabled || info.Status == plugin.StatusDisabledIncompatible {
		authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
		return
	}
	if info.Version != "" && info.Version != version {
		authError(c, http.StatusNotFound, "PLUGIN_VERSION_MISMATCH")
		return
	}
	if !info.SignatureVerified {
		authError(c, http.StatusForbidden, "EXT_SIGNATURE_REQUIRED")
		return
	}
	if isESM && !info.ESMAuthorized {
		authError(c, http.StatusForbidden, "EXT_ESM_NOT_AUTHORIZED")
		return
	}

	data, err := readPluginExtAssetBytes(info.PackageBytes, relPath)
	if err != nil {
		authError(c, http.StatusNotFound, "EXT_ASSET_NOT_FOUND")
		return
	}
	serveImmutableExtAsset(c, contentType, data)
}

// GetThemeAsset handles GET /_ext/themes/:theme_id/:version/*filepath.
func (h *ExtAssetsHandler) GetThemeAsset(c *gin.Context) {
	themeID := strings.TrimSpace(c.Param("theme_id"))
	if !pluginSlugPattern.MatchString(themeID) {
		authError(c, http.StatusBadRequest, "INVALID_THEME_ID")
		return
	}
	version := strings.TrimSpace(c.Param("version"))
	if !isValidExtVersion(version) {
		authError(c, http.StatusBadRequest, "INVALID_VERSION")
		return
	}
	relPath, ok := sanitizeExtAssetPath(c.Param("filepath"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PATH")
		return
	}
	contentType, isESM, mimeOK := strictExtAssetMIME(relPath)
	if !mimeOK {
		authError(c, http.StatusForbidden, "UNSUPPORTED_EXT_ASSET")
		return
	}

	st := h.store()
	if st == nil {
		authError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	info, err := st.GetExtThemeAsset(ctx, themeID, version)
	if err != nil {
		if errors.Is(err, theme.ErrThemeNotFound) || errors.Is(err, theme.ErrPackageNotFound) {
			authError(c, http.StatusNotFound, "THEME_NOT_FOUND")
			return
		}
		authError(c, http.StatusServiceUnavailable, "EXT_STORE_UNAVAILABLE")
		return
	}
	if !info.Active || info.Status == theme.StatusDisabledIncompatible {
		authError(c, http.StatusNotFound, "THEME_NOT_FOUND")
		return
	}
	if info.Version != "" && info.Version != version {
		authError(c, http.StatusNotFound, "THEME_VERSION_MISMATCH")
		return
	}
	if !info.SignatureVerified {
		authError(c, http.StatusForbidden, "EXT_SIGNATURE_REQUIRED")
		return
	}
	if isESM && !info.ESMAuthorized {
		authError(c, http.StatusForbidden, "EXT_ESM_NOT_AUTHORIZED")
		return
	}

	data, err := readThemeExtAssetBytes(info.PackageBytes, relPath)
	if err != nil {
		authError(c, http.StatusNotFound, "EXT_ASSET_NOT_FOUND")
		return
	}
	serveImmutableExtAsset(c, contentType, data)
}

func serveImmutableExtAsset(c *gin.Context, contentType string, data []byte) {
	sum := sha256.Sum256(data)
	etag := `"sha256:` + hex.EncodeToString(sum[:]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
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

func readPluginExtAssetBytes(pkgBytes []byte, relPath string) ([]byte, error) {
	if len(pkgBytes) == 0 {
		return nil, errors.New("empty package")
	}
	archive, err := plugin.UnpackArchive(pkgBytes)
	if err == nil {
		if strings.HasPrefix(relPath, "dist/") {
			if data, ok := archive.DistFiles[strings.TrimPrefix(relPath, "dist/")]; ok {
				return data, nil
			}
		}
		if data, ok := archive.DistFiles[relPath]; ok {
			return data, nil
		}
		if data, ok := archive.StaticFiles[relPath]; ok {
			return data, nil
		}
		if strings.HasPrefix(relPath, "static/") {
			if data, ok := archive.StaticFiles[strings.TrimPrefix(relPath, "static/")]; ok {
				return data, nil
			}
		}
		if data, ok := archive.UIFiles[relPath]; ok {
			return data, nil
		}
		if strings.HasPrefix(relPath, "ui/") {
			if data, ok := archive.UIFiles[strings.TrimPrefix(relPath, "ui/")]; ok {
				return data, nil
			}
		}
	}
	// Fallback: inspect tar.gz entries directly for dist/* or exact relative path.
	return readArchiveEntry(pkgBytes, relPath)
}

func readThemeExtAssetBytes(pkgBytes []byte, relPath string) ([]byte, error) {
	if len(pkgBytes) == 0 {
		return nil, errors.New("empty package")
	}
	unpacked, err := theme.UnpackThemeArchive(pkgBytes)
	if err == nil {
		if strings.HasPrefix(relPath, "dist/") {
			if data, ok := unpacked.DistFiles[strings.TrimPrefix(relPath, "dist/")]; ok {
				return data, nil
			}
		}
		if strings.HasPrefix(relPath, "assets/") {
			if data, ok := unpacked.AssetFiles[strings.TrimPrefix(relPath, "assets/")]; ok {
				return data, nil
			}
		}
		if data, ok := unpacked.DistFiles[relPath]; ok {
			return data, nil
		}
		if data, ok := unpacked.AssetFiles[relPath]; ok {
			return data, nil
		}
	}
	if data, fallbackErr := readArchiveEntry(pkgBytes, relPath); fallbackErr == nil {
		return data, nil
	}
	return nil, theme.ErrAssetNotFound
}

func readArchiveEntry(pkgBytes []byte, target string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(pkgBytes))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if name == target && hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, 16<<20))
		}
	}
	return nil, errors.New("asset not found")
}

type pgExtAssetStore struct {
	pool *db.Pool
}

func (s *pgExtAssetStore) GetExtPluginAsset(ctx context.Context, pluginID, version string) (ExtPluginAssetInfo, error) {
	var info ExtPluginAssetInfo
	var sig string
	err := s.pool.QueryRow(ctx,
		`SELECT p.id,
		        COALESCE(NULLIF(p.active_version, ''), p.version),
		        p.enabled,
		        COALESCE(p.status, ''),
		        COALESCE(p.esm_authorized, false),
		        COALESCE(pkg.signature, ''),
		        pkg.package_bytes
		   FROM integration.plugins p
		   JOIN integration.plugin_packages pkg
		     ON pkg.plugin_id = p.id
		    AND pkg.version = $2
		  WHERE p.id = $1`,
		pluginID, version,
	).Scan(&info.ID, &info.Version, &info.Enabled, &info.Status, &info.ESMAuthorized, &sig, &info.PackageBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExtPluginAssetInfo{}, plugin.ErrPluginNotFound
	}
	if err != nil {
		return ExtPluginAssetInfo{}, err
	}
	info.SignatureVerified = strings.TrimSpace(sig) != ""
	return info, nil
}

func (s *pgExtAssetStore) GetExtThemeAsset(ctx context.Context, themeID, version string) (ExtThemeAssetInfo, error) {
	var info ExtThemeAssetInfo
	var sig string
	var signatureVerified bool
	err := s.pool.QueryRow(ctx,
		`SELECT t.id,
		        t.active_version,
		        COALESCE(t.status, ''),
		        COALESCE(t.esm_authorized, false),
		        COALESCE(pkg.signature, ''),
		        COALESCE(pkg.signature_verified, false),
		        pkg.package_bytes,
		        (EXISTS (
		            SELECT 1 FROM integration.appearance_settings a WHERE a.theme_id = t.id
		        ) OR t.status = 'running') AS is_active
		   FROM integration.themes t
		   JOIN integration.theme_packages pkg
		     ON pkg.theme_id = t.id
		    AND pkg.version = $2
		  WHERE t.id = $1`,
		themeID, version,
	).Scan(&info.ID, &info.Version, &info.Status, &info.ESMAuthorized, &sig, &signatureVerified, &info.PackageBytes, &info.Active)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExtThemeAssetInfo{}, theme.ErrThemeNotFound
	}
	if err != nil {
		return ExtThemeAssetInfo{}, err
	}
	info.SignatureVerified = signatureVerified && strings.TrimSpace(sig) != ""
	return info, nil
}
