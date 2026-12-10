// Package web embeds the compiled single-page application.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

//go:embed all:dist
var distFS embed.FS

// FS returns the embedded frontend file system rooted at the build output.
func FS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return distFS
	}
	return sub
}

// Handler serves the embedded assets.
func Handler() http.Handler {
	return http.FileServer(http.FS(FS()))
}

// AssetHandler serves the embedded static assets.
//
// It is mounted under /assets/ so that the bundler's file names, which carry
// a content hash, are served with their real content type.
// AssetHandler serves the embedded static assets.
func AssetHandler() http.Handler {
	return AssetHandlerFromFS(FS())
}

// AssetHandlerFromFS serves a static asset tree with the FE-001 cache
// contract applied per file (see the caller in api router wiring).
func AssetHandlerFromFS(fsys fs.FS) http.Handler {
	sub, err := fs.Sub(fsys, "assets")
	if err != nil {
		return http.NotFoundHandler()
	}
	h := http.StripPrefix("/assets/", http.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w = &assetCacheWriter{ResponseWriter: w, path: r.URL.Path}
		serveAsset(w, r, sub)
	})))
	return h
}

// serveAsset serves one asset with a content validator and conditional
// request support: the validator is a WEAK entity tag over the exact file
// bytes (`W/"<sha256hex>"` — weak, so a compressed representation delivered
// by a front proxy under the same URL shares the validator instead of
// misusing a strong one across encodings; the proxy keeps its
// Vary: Accept-Encoding). On an If-None-Match hit the response is an EMPTY
// 304 whose Cache-Control/ETag headers are the same the matching 200 would
// carry (the writer applies the name-based policy to 304 as well); on a miss
// the request falls through to the file server for a 200 with the correct
// bytes. Files that cannot be opened/read, directories, and non-GET/HEAD
// requests keep the previous behavior untouched.
func serveAsset(w http.ResponseWriter, r *http.Request, sub fs.FS) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.FileServer(http.FS(sub)).ServeHTTP(w, r)
		return
	}
	etag, ok := assetETag(sub, r.URL.Path)
	if !ok {
		http.FileServer(http.FS(sub)).ServeHTTP(w, r)
		return
	}
	w.Header().Set("ETag", etag)
	if ifNoneMatchSatisfied(r.Header.Get("If-None-Match"), etag) {
		// RFC 7232 §4.1: the 304 response must not carry a body; the writer
		// applies the same Cache-Control policy the matching 200 would have
		// carried, and the validator is repeated.
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.FileServer(http.FS(sub)).ServeHTTP(w, r)
}

// assetETag computes the weak content validator for an existing regular
// file. Directories and unreadable entries report not-ok so the request
// keeps the stock file-server behavior.
func assetETag(sub fs.FS, name string) (string, bool) {
	if !fs.ValidPath(name) {
		return "", false
	}
	f, err := sub.Open(name)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return "", false
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256(data)
	return `W/"` + hex.EncodeToString(sum[:]) + `"`, true
}

// ifNoneMatchSatisfied implements RFC 7232 §3.2 weak comparison for
// If-None-Match: `*` matches any existing representation; each list element
// is compared by its opaque part, so a client may echo the validator with
// or without the W/ prefix.
func ifNoneMatchSatisfied(header, etag string) bool {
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
	for _, part := range strings.Split(header, ",") {
		if opaque(part) == current {
			return true
		}
	}
	return false
}

// assetCacheWriter applies the FE-001 cache policy at WriteHeader time,
// AFTER the inner handler's own header manipulation (Go's http.Error on a
// miss clears pre-set headers — an interceptor set before ServeHTTP would
// be wiped). Positive-only: a long-term immutable policy lands ONLY on a
// 200 whose file name carries the bundler content hash; every other
// outcome (404/misses, non-hashed names) gets an explicit no-cache so a
// deploy/rollback window never caches a missing or wrong file for a year.
type assetCacheWriter struct {
	http.ResponseWriter
	done bool
	path string
}

func (w *assetCacheWriter) WriteHeader(code int) {
	if w.done {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.done = true
	switch {
	// 304 for a hashed name carries the SAME long-term policy the matching
	// 200 would have carried (acceptance E1: ETag/cache headers ride along);
	// errors and non-hashed names keep explicit revalidation.
	case (code == http.StatusOK || code == http.StatusNotModified) && hashedAssetName(w.path):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	default:
		// Errors and non-hashed names: explicit revalidation (fail-closed
		// against negative caching during deploy/rollback windows).
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *assetCacheWriter) Write(b []byte) (int, error) {
	if !w.done {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *assetCacheWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// hashedAssetName reports whether the bundler emitted a content-hash file
// name, derived POSITIVELY from the trusted build output rules of this
// repository (the QA-audited web/dist manifest: every one of the 77 hashed
// assets carries an EXACTLY-8-char Vite hash token over the base64url
// alphabet [A-Za-z0-9_-], in mixed case, immediately after an explicit
// '-'/'_' separator — index-D32O1jMU.js, ai-budget-summary-DL-_cyYX.js
// ('-'/'_' inside the hash), account-security-section-WPbLUOBZ.js (a random
// draw can be all letters, no digit)). The name is a fingerprint iff the
// 8 chars right before the extension satisfy that alphabet, mix entropy
// (a digit, or upper+lower case), and sit right after such a separator with
// a non-empty base name. Split-point enumeration is deliberately NOT used:
// ordinary date-suffixed files (contact-avatar-20261129.js — a 15-char
// letters+digits tail would satisfy any enumerating heuristic) resolve to
// their fixed last-8 token "20261129", which is digit-only and rejected, so
// they keep no-cache. Anything ambiguous or non-conforming (longer/shorter
// tokens, no separator, pure words, all-caps codes, pure digits,
// language-code payloads) is a boundary finding: it stays no-cache by the
// fail-closed contract and is surfaced by TestU182DistSweep.
func hashedAssetName(name string) bool {
	name = name[strings.LastIndexByte(name, '/')+1:]
	dot := strings.LastIndexByte(name, '.')
	base := name[:dot]
	// hash token = the EXACTLY-8 chars before the extension (this build's
	// trusted output rule), preceded by an explicit separator, with a
	// non-empty base name left of the separator.
	if len(base) < 9 {
		return false
	}
	sepIdx := len(base) - 9
	if base[sepIdx] != '-' && base[sepIdx] != '_' {
		return false
	}
	if strings.TrimSpace(base[:sepIdx]) == "" {
		return false
	}
	hash := base[sepIdx+1:]
	if len(hash) != 8 {
		return false
	}
	var hasLetter, hasDigit, hasUpper, hasLower bool
	for _, r := range hash {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'z':
			hasLetter, hasLower = true, true
		case r >= 'A' && r <= 'Z':
			hasLetter, hasUpper = true, true
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return hasLetter && (hasDigit || (hasUpper && hasLower))
}

// ServeIndex writes index.html for a client-side route.
func ServeIndex(c *gin.Context) {
	// FE-001: the SPA entry must always revalidate — its hashed asset URLs
	// change per build, so a long-term-cached entry would reference stale
	// asset hashes and break the cached shell.
	c.Header("Cache-Control", "no-cache")
	c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; connect-src 'self'; frame-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'self'")
	index, err := distFS.ReadFile("dist/index.html")
	if err != nil {
		c.String(http.StatusServiceUnavailable, "frontend is not built")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", index)
}

// IsAssetPath reports whether a request path points at a static asset rather
// than a client-side route.
func IsAssetPath(path string) bool {
	return strings.HasPrefix(path, "/assets/") ||
		strings.HasPrefix(path, "/favicon") ||
		strings.HasPrefix(path, "/static/")
}
