package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

// FE-001 cache contract: content-hashed assets cache long-term immutable;
// the SPA entry always revalidates (no-cache) so a cached entry can never
// reference stale asset hashes.
func TestAssetHandlerCacheHeaders(t *testing.T) {
	fsys := fstest.MapFS{
		"assets/app-9f2c1a77.js":     &fstest.MapFile{Data: []byte("console.log(1)")},
		"assets/vendor-b31d9c44.css": &fstest.MapFile{Data: []byte("body{}")},
		"assets/readme.txt":          &fstest.MapFile{Data: []byte("not hashed")},
	}
	h := AssetHandlerFromFS(fsys)

	// real hit: content-hashed name, 200 -> immutable long-term
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app-9f2c1a77.js", nil))
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("hit Cache-Control = %q, want immutable", cc)
	}

	// miss: 404 -> explicit revalidation, never long cache
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/missing-9f2c1a77.js", nil))
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("miss = %d %q, want 404 without immutable", rec.Code, rec.Header().Get("Cache-Control"))
	}

	// non-hashed name: 200 -> explicit revalidation (no long cache)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/readme.txt", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("non-hashed = %d %q, want 200 without immutable", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

func TestServeIndexCacheHeader(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	ServeIndex(c)
	cc := w.Header().Get("Cache-Control")
	if cc != "no-cache" {
		t.Fatalf("SPA entry Cache-Control = %q, want no-cache", cc)
	}
}
