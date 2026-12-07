package theme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
)

const maxCachedThemeArchives = 64

// Theme asset runtime sentinel errors.
var (
	ErrInvalidAssetPath = errors.New("theme: invalid asset path")
	ErrAssetNotFound    = errors.New("theme: asset not found")
)

type themeAssetCacheKey struct {
	themeID string
	version string
	digest  string
}

type cachedThemeArchive struct {
	manifest   ThemeManifest
	entryRel   string
	distFiles  map[string][]byte
	previewPNG []byte
}

var themeArchiveCache = struct {
	mu      sync.RWMutex
	entries map[themeAssetCacheKey]*cachedThemeArchive
	order   []themeAssetCacheKey
}{
	entries: make(map[themeAssetCacheKey]*cachedThemeArchive),
}

// BuildAppThemeCSP constructs the strict Content-Security-Policy header for an
// app theme, reusing BuildThemeCSP and ensuring frame-src 'self' is present
// while forbidding unsafe-eval and undeclared origins.
func BuildAppThemeCSP(m ThemeManifest) string {
	base := BuildThemeCSP(m)
	if !strings.Contains(base, "frame-src ") {
		if strings.Contains(base, "; frame-ancestors ") {
			base = strings.Replace(base, "; frame-ancestors ", "; frame-src 'self'; frame-ancestors ", 1)
		} else {
			base += "; frame-src 'self'"
		}
	}
	return base
}

// LoadThemeAsset loads a static or SPA route asset from the unpacked .urtheme
// archive for (themeID, version), caching dist/ and preview.png in memory by
// (themeID, version, digest). Empty or extensionless paths resolve to the
// manifest entry (defaulting to dist/index.html).
func (s *Service) LoadThemeAsset(ctx context.Context, themeID, version, assetPath string) (content []byte, contentType string, etag string, err error) {
	if s == nil || s.store == nil {
		return nil, "", "", ErrNilStore
	}
	themeID = strings.TrimSpace(themeID)
	if themeID == "" || IsBuiltinThemeID(themeID) {
		return nil, "", "", ErrThemeNotFound
	}

	cleaned, err := sanitizeAssetRequestPath(assetPath)
	if err != nil {
		return nil, "", "", err
	}

	cached, err := s.loadCachedArchive(ctx, themeID, version)
	if err != nil {
		return nil, "", "", err
	}

	targetRel := resolveThemeDistPath(cached, cleaned)
	if targetRel == "" {
		return nil, "", "", ErrAssetNotFound
	}

	data, ok := cached.distFiles[targetRel]
	if !ok {
		return nil, "", "", ErrAssetNotFound
	}

	return slices.Clone(data), detectThemeAssetContentType(targetRel, data), computeThemeAssetETag(data), nil
}

// LoadThemePreviewPNG returns preview.png bytes from the .urtheme archive for
// (themeID, version), using the in-memory archive cache.
func (s *Service) LoadThemePreviewPNG(ctx context.Context, themeID, version string) ([]byte, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	themeID = strings.TrimSpace(themeID)
	if themeID == "" {
		return nil, ErrThemeNotFound
	}
	if b, ok := GetBuiltinTheme(themeID); ok {
		if len(b.PreviewPNG) == 0 {
			return nil, ErrAssetNotFound
		}
		return slices.Clone(b.PreviewPNG), nil
	}

	cached, err := s.loadCachedArchive(ctx, themeID, version)
	if err != nil {
		return nil, err
	}
	if len(cached.previewPNG) == 0 {
		return nil, ErrAssetNotFound
	}
	return slices.Clone(cached.previewPNG), nil
}

func (s *Service) loadCachedArchive(ctx context.Context, themeID, version string) (*cachedThemeArchive, error) {
	version = strings.TrimSpace(version)
	if version == "" {
		rec, err := s.store.GetTheme(ctx, themeID)
		if err != nil {
			return nil, err
		}
		version = strings.TrimSpace(rec.ActiveVersion)
		if version == "" {
			return nil, ErrPackageNotFound
		}
	}

	pkg, err := s.store.GetThemePackage(ctx, themeID, version)
	if err != nil {
		return nil, err
	}
	if len(pkg.PackageBytes) == 0 {
		return nil, ErrPackageNotFound
	}

	digest := strings.TrimSpace(pkg.Digest)
	if digest == "" {
		sum := sha256.Sum256(pkg.PackageBytes)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	}
	key := themeAssetCacheKey{
		themeID: themeID,
		version: version,
		digest:  digest,
	}

	themeArchiveCache.mu.RLock()
	if hit, ok := themeArchiveCache.entries[key]; ok {
		themeArchiveCache.mu.RUnlock()
		return hit, nil
	}
	themeArchiveCache.mu.RUnlock()

	unpacked, err := UnpackThemeArchive(pkg.PackageBytes)
	if err != nil {
		return nil, err
	}

	entryRel := strings.TrimPrefix(strings.TrimSpace(unpacked.Manifest.Entry), "dist/")
	if entryRel == "" {
		entryRel = "index.html"
	}

	distCopy := make(map[string][]byte, len(unpacked.DistFiles))
	for k, v := range unpacked.DistFiles {
		distCopy[k] = slices.Clone(v)
	}
	entry := &cachedThemeArchive{
		manifest:   unpacked.Manifest,
		entryRel:   entryRel,
		distFiles:  distCopy,
		previewPNG: slices.Clone(unpacked.PreviewPNG),
	}

	themeArchiveCache.mu.Lock()
	if existing, ok := themeArchiveCache.entries[key]; ok {
		themeArchiveCache.mu.Unlock()
		return existing, nil
	}
	if len(themeArchiveCache.order) >= maxCachedThemeArchives {
		evict := themeArchiveCache.order[0]
		themeArchiveCache.order = themeArchiveCache.order[1:]
		delete(themeArchiveCache.entries, evict)
	}
	themeArchiveCache.entries[key] = entry
	themeArchiveCache.order = append(themeArchiveCache.order, key)
	themeArchiveCache.mu.Unlock()

	return entry, nil
}

func sanitizeAssetRequestPath(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\\") {
		return "", ErrInvalidAssetPath
	}
	trimmed := strings.TrimLeft(raw, "/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return "", ErrInvalidAssetPath
		}
		if decoded, err := url.PathUnescape(seg); err == nil {
			if decoded == ".." || strings.ContainsAny(decoded, "\\\x00/") {
				return "", ErrInvalidAssetPath
			}
		}
	}
	cleaned := strings.TrimPrefix(path.Clean("/"+trimmed), "/")
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", ErrInvalidAssetPath
	}
	return cleaned, nil
}

func resolveThemeDistPath(cached *cachedThemeArchive, cleaned string) string {
	if cached == nil {
		return ""
	}
	if cleaned == "" || cleaned == "." || cleaned == "dist" {
		return cached.entryRel
	}
	if _, ok := cached.distFiles[cleaned]; ok {
		return cleaned
	}
	if strings.HasPrefix(cleaned, "dist/") {
		stripped := strings.TrimPrefix(cleaned, "dist/")
		if stripped == "" {
			return cached.entryRel
		}
		if _, ok := cached.distFiles[stripped]; ok {
			return stripped
		}
		cleaned = stripped
	}
	if path.Ext(cleaned) == "" {
		return cached.entryRel
	}
	return ""
}

func detectThemeAssetContentType(rel string, data []byte) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json", ".map":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".wasm":
		return "application/wasm"
	case ".txt":
		return "text/plain; charset=utf-8"
	}
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		return ct
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

func computeThemeAssetETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}
