package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// FE-001 cache contract: content-hashed assets cache long-term immutable;
// the SPA entry always revalidates (no-cache) so a cached entry can never
// reference stale asset hashes.
func TestAssetHandlerCacheHeaders(t *testing.T) {
	h := AssetHandler()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/app-abc123.js", nil)
	h.ServeHTTP(rec, req)
	cc := rec.Header().Get("Cache-Control")
	if !strings.Contains(cc, "max-age=31536000") || !strings.Contains(cc, "immutable") {
		t.Fatalf("asset Cache-Control = %q, want immutable long-term (even on misses)", cc)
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
