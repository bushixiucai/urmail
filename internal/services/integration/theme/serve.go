package theme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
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
	assetFiles map[string][]byte
	distFiles  map[string][]byte
	i18nFiles  map[string][]byte
	tokensJSON []byte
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

// LoadThemeAsset loads a static asset (CSS, font, image) from the unpacked
// .urtheme archive for (themeID, version), caching assets, tokens, and
// preview.png in memory by (themeID, version, digest).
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
	if cleaned == "" || cleaned == "." {
		return nil, "", "", ErrInvalidAssetPath
	}

	switch strings.ToLower(path.Ext(cleaned)) {
	case ".js", ".mjs", ".cjs", ".wasm", ".html", ".htm", ".svg":
		return nil, "", "", ErrInvalidAssetPath
	}

	if rec, rErr := s.store.GetTheme(ctx, themeID); rErr == nil {
		if rec.Status == StatusDisabledIncompatible {
			return nil, "", "", ErrThemeNotFound
		}
	}

	cached, err := s.loadCachedArchive(ctx, themeID, version)
	if err != nil {
		return nil, "", "", err
	}

	targetRel, data := resolveThemeAssetData(cached, cleaned)
	if targetRel == "" {
		return nil, "", "", ErrAssetNotFound
	}
	if strings.EqualFold(path.Ext(targetRel), ".css") {
		if cssErr := SanitizeThemeCSS(data); cssErr != nil {
			return nil, "", "", ErrInvalidAssetPath
		}
	}

	return slices.Clone(data), detectThemeAssetContentType(targetRel, data), computeThemeAssetETag(data), nil
}

// LoadThemeI18nFile loads a single locale JSON file from the theme's i18n/ directory
// backed by themeArchiveCache.
func (s *Service) LoadThemeI18nFile(ctx context.Context, themeID, version, filename string) ([]byte, bool, error) {
	if s == nil || s.store == nil {
		return nil, false, ErrNilStore
	}
	cached, err := s.loadCachedArchive(ctx, themeID, version)
	if err != nil {
		return nil, false, err
	}
	if cached == nil || len(cached.i18nFiles) == 0 {
		return nil, false, nil
	}
	if raw, ok := cached.i18nFiles[filename]; ok {
		return slices.Clone(raw), true, nil
	}
	return nil, false, nil
}

// ListThemeStylesheets returns the ordered list of CSS stylesheet asset paths
// declared by the theme manifest (or discovered in assets/ and dist/ if none
// are explicitly declared), backed by themeArchiveCache.
func (s *Service) ListThemeStylesheets(ctx context.Context, themeID, version string) ([]string, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	themeID = strings.TrimSpace(themeID)
	if themeID == "" {
		return nil, ErrThemeNotFound
	}
	if IsBuiltinThemeID(themeID) {
		return nil, nil
	}

	cached, err := s.loadCachedArchive(ctx, themeID, version)
	if err != nil {
		return nil, err
	}
	if len(cached.manifest.Stylesheets) > 0 {
		return slices.Clone(cached.manifest.Stylesheets), nil
	}

	var out []string
	for rel := range cached.assetFiles {
		if strings.EqualFold(path.Ext(rel), ".css") {
			out = append(out, "assets/"+rel)
		}
	}
	for rel := range cached.distFiles {
		if strings.EqualFold(path.Ext(rel), ".css") {
			out = append(out, "dist/"+rel)
		}
	}
	sort.Strings(out)
	return out, nil
}

// LoadThemeTokensJSON returns the raw tokens.json bytes from the .urtheme
// archive for (themeID, version), using themeArchiveCache.
func (s *Service) LoadThemeTokensJSON(ctx context.Context, themeID, version string) ([]byte, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	themeID = strings.TrimSpace(themeID)
	if themeID == "" {
		return nil, ErrThemeNotFound
	}
	if b, ok := GetBuiltinTheme(themeID); ok {
		return slices.Clone(b.TokensJSON), nil
	}

	cached, err := s.loadCachedArchive(ctx, themeID, version)
	if err != nil {
		return nil, err
	}
	return slices.Clone(cached.tokensJSON), nil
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

// LoadThemeI18n returns the filtered i18n locale dictionaries (filename -> key -> value)
// from the active .urtheme archive for themeID, using themeArchiveCache.
// Only keys prefixed with "theme." are included so themes cannot overwrite core keys.
func (s *Service) LoadThemeI18n(ctx context.Context, themeID string) (map[string]map[string]string, error) {
	if s == nil || s.store == nil {
		return nil, ErrNilStore
	}
	themeID = strings.TrimSpace(themeID)
	if themeID == "" {
		return nil, ErrThemeNotFound
	}
	if IsBuiltinThemeID(themeID) {
		return map[string]map[string]string{}, nil
	}

	cached, err := s.loadCachedArchive(ctx, themeID, "")
	if err != nil {
		return nil, err
	}
	return extractThemeI18nDicts(cached.i18nFiles), nil
}

// ExtractThemeI18nFromArchive unpacks a .urtheme archive and returns its
// i18n/<locale>.json dictionaries filtered to keys prefixed with "theme.".
func ExtractThemeI18nFromArchive(pkgBytes []byte) map[string]map[string]string {
	out := make(map[string]map[string]string)
	if len(pkgBytes) == 0 {
		return out
	}
	arc, err := UnpackThemeArchive(pkgBytes)
	if err != nil {
		return out
	}
	return extractThemeI18nDicts(arc.I18nFiles)
}

func extractThemeI18nDicts(i18nFiles map[string][]byte) map[string]map[string]string {
	out := make(map[string]map[string]string)
	for filename, data := range i18nFiles {
		var dict map[string]string
		if err := json.Unmarshal(data, &dict); err != nil || len(dict) == 0 {
			continue
		}
		filtered := make(map[string]string)
		for k, v := range dict {
			if strings.HasPrefix(k, "theme.") {
				filtered[k] = v
			}
		}
		if len(filtered) > 0 {
			out[filename] = filtered
		}
	}
	return out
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

	assetCopy := make(map[string][]byte, len(unpacked.AssetFiles))
	for k, v := range unpacked.AssetFiles {
		assetCopy[k] = slices.Clone(v)
	}
	distCopy := make(map[string][]byte, len(unpacked.DistFiles))
	for k, v := range unpacked.DistFiles {
		distCopy[k] = slices.Clone(v)
	}
	i18nCopy := make(map[string][]byte, len(unpacked.I18nFiles))
	for k, v := range unpacked.I18nFiles {
		i18nCopy[k] = slices.Clone(v)
	}
	entry := &cachedThemeArchive{
		manifest:   unpacked.Manifest,
		assetFiles: assetCopy,
		distFiles:  distCopy,
		i18nFiles:  i18nCopy,
		tokensJSON: slices.Clone(unpacked.TokensJSON),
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

func resolveThemeAssetData(cached *cachedThemeArchive, cleaned string) (string, []byte) {
	if cached == nil || cleaned == "" || cleaned == "." {
		return "", nil
	}
	if strings.HasPrefix(cleaned, "assets/") {
		rel := strings.TrimPrefix(cleaned, "assets/")
		if data, ok := cached.assetFiles[rel]; ok {
			return rel, data
		}
		return "", nil
	}
	if strings.HasPrefix(cleaned, "dist/") {
		rel := strings.TrimPrefix(cleaned, "dist/")
		if data, ok := cached.distFiles[rel]; ok {
			return rel, data
		}
		return "", nil
	}
	if data, ok := cached.assetFiles[cleaned]; ok {
		return cleaned, data
	}
	if data, ok := cached.distFiles[cleaned]; ok {
		return cleaned, data
	}
	return "", nil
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
