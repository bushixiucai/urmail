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
func AssetHandler() http.Handler {
	sub, err := fs.Sub(distFS, "dist/assets")
	if err != nil {
		return http.NotFoundHandler()
	}
	h := http.StripPrefix("/assets/", http.FileServer(http.FS(sub)))
	// FE-001: bundler file names carry a content hash — immutable assets
	// cache for a year without revalidation, eliminating round-trips for
	// the heaviest bundles (~800KB vendor JS was the cold-load long tail).
	// The header is applied at WriteHeader time (after the inner handler's
	// own header manipulation — http.Error on a miss would otherwise clear
	// pre-set headers), so both hits and misses carry the policy.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w = &assetCacheWriter{ResponseWriter: w}
		h.ServeHTTP(w, r)
	})
}

// assetCacheWriter pins the immutable asset cache policy at WriteHeader
// time, surviving inner-handler header resets (e.g. http.Error on misses).
type assetCacheWriter struct {
	http.ResponseWriter
	done bool
}

func (w *assetCacheWriter) WriteHeader(code int) {
	if !w.done {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.done = true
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
