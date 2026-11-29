// Package web embeds the compiled single-page application.
package web

import (
	"embed"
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
		http.FileServer(http.FS(sub)).ServeHTTP(w, r)
	})))
	return h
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
	case code == http.StatusOK && hashedAssetName(w.path):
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

func (w *assetCacheWriter) requestPath() string {
	return w.path
}

func (w *assetCacheWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// hashedAssetName reports whether the bundler emitted a content-hash file
// name. Real Vite/Rollup hashes are 8+ chars over the base64url-style
// alphabet [A-Za-z0-9_-] in mixed case and may themselves contain '-' or '_'
// — and a random 8-char draw can be all letters with no digit at all
// (production samples from the actual build manifest:
// index-D32O1jMU.js, vendor-react-CkSI8U6P.js, ai-budget-summary-DL-_cyYX.js,
// account-security-section-WPbLUOBZ.js). The earlier lowercase-hex +
// last-hyphen heuristic rejected those real names (every hashed asset
// degraded to no-cache). Detection now scans each '-'/'_' split point and
// accepts when the tail segment before the extension is a full
// [A-Za-z0-9_-]+ run of >= 8 chars that carries letters AND entropy —
// entropy = contains a digit, or mixes upper and lower case. Pure words
// ("security", "rollback"), all-caps codes ("ROLLBACK"), pure digits
// ("20241231") and language codes ("zh-CN", "de-DE", always < 8 before any
// entropy anyway) never match and keep revalidation semantics.
func hashedAssetName(name string) bool {
	name = name[strings.LastIndexByte(name, '/')+1:]
	dot := strings.LastIndexByte(name, '.')
	if dot <= 1 {
		return false
	}
	validHash := func(s string) bool {
		if len(s) < 8 {
			return false
		}
		var hasLetter, hasDigit, hasUpper, hasLower bool
		for _, r := range s {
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
	for i := 1; i < dot; i++ {
		if name[i-1] != '-' && name[i-1] != '_' {
			continue
		}
		if validHash(name[i:dot]) {
			return true
		}
	}
	return false
}

// ServeIndex writes index.html for a client-side route.
func ServeIndex(c *gin.Context) {
	// FE-001: the SPA entry must always revalidate — its hashed asset URLs
	// change per build, so a long-term-cached entry would reference stale
	// asset hashes and break the cached shell.
	c.Header("Cache-Control", "no-cache")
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
