package web

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// pm-u182-cache-recognition: the production bundler emits base64url-style
// hashes over [A-Za-z0-9_-] in mixed case, and the hash token itself may
// contain '-' or '_'. The earlier lowercase-hex + last-hyphen heuristic
// rejected every real production name (REPORT.md ⚠️ entry: real transport
// served hashed assets with Cache-Control: no-cache). Positives below are
// REAL names from the QA-audited build output (web/dist/assets, 77 files,
// same dist as the transport test); negatives pin the conservative boundary
// so variable non-fingerprint files keep revalidation.
func TestHashedAssetNameRealBuildNames(t *testing.T) {
	positives := []string{
		"index-D32O1jMU.js",                    // real SPA entry reference (dist/index.html)
		"vendor-react-CkSI8U6P.js",             // real SPA entry reference
		"index-CunQ6FMh.css",                   // real SPA entry reference
		"account-security-section-WPbLUOBZ.js", // REPORT.md real transport sample
		"ai-budget-summary-DL-_cyYX.js",        // REPORT.md real sample: '-' and '_' inside hash
		"arrow-down-Bi4-gMIO.js",               // hyphen inside the hash token
		"app_9f8e7d6c.js",                      // underscore separator before hash
		"vendor-a1B2-C3d4E5.js",                // hyphen inside hash, mixed case
		"app-9f2c1a77.js",                      // legacy lowercase-hex names stay valid
	}
	for _, n := range positives {
		if !hashedAssetName(n) {
			t.Fatalf("hashedAssetName(%q) = false, want true (real bundler name)", n)
		}
	}
	negatives := []string{
		"i18n/zh-CN.json",         // variable locale payload, language code only
		"langpack-de-DE.json",     // same class
		"readme.txt",              // no hash segment
		"index.html",              // SPA entry
		"report20241231.css",      // date-named variable file (no separator before run)
		"icon-4f3eab.woff2",       // too short to be a fingerprint
		"manifest.json",           // bundler metadata
		"9f8e7d6c.js",             // hash-like base with no separator/base at all
		"assets/sub/de-DE-abc.js", // short trailing token after a real separator
	}
	for _, n := range negatives {
		if hashedAssetName(n) {
			t.Fatalf("hashedAssetName(%q) = true, want false (variable non-fingerprint name)", n)
		}
	}
}

// TestAssetHandlerRealDistCacheHeaders serves the REAL embedded dist (the
// same build output the transport test exercised) through the real handler
// and measures the actual same-origin response headers: the two
// REPORT-flagged hashed names must now carry the immutable policy while the
// SPA entry keeps no-cache, and the conditional-request face is measured
// as-is (Last-Modified/If-Modified-Since via http.FileServer).
func TestAssetHandlerRealDistCacheHeaders(t *testing.T) {
	// Source-only checkouts (dist/ is gitignored; only dist/.gitkeep is
	// tracked) carry no build output: this test skips instead of failing and
	// runs whenever a QA-audited dist is injected into internal/web/dist —
	// the evidence package holds a verified run against the real 77-asset
	// build (U182-CACHE-SRC-FIX-EVIDENCE.md).
	if _, err := fs.Stat(distFS, "dist/index.html"); err != nil {
		t.Skip("real dist not present in source checkout (dist/ is build output); inject the QA build to run this test")
	}
	h := AssetHandler()
	for _, name := range []string{
		"index-D32O1jMU.js",
		"vendor-react-CkSI8U6P.js",
		"ai-budget-summary-DL-_cyYX.js",
		"arrow-down-Bi4-gMIO.js",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/"+name, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("real asset %s = %d, want 200 (real dist missing?)", name, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Fatalf("real asset %s Cache-Control = %q, want immutable policy", name, cc)
		}
	}
	// conditional request face, measured as-is on the real dist
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/index-D32O1jMU.js", nil))
	lm := rec.Header().Get("Last-Modified")
	rec2 := httptest.NewRecorder()
	cond := httptest.NewRequest(http.MethodGet, "/assets/index-D32O1jMU.js", nil)
	if lm != "" {
		cond.Header.Set("If-Modified-Since", lm)
	}
	h.ServeHTTP(rec2, cond)
	t.Logf("asset conditional face: Last-Modified=%q second-status=%d (embed FS carries zero modtime → no validator is the documented as-is state; i18n face owns ETag/304 contract)", lm, rec2.Code)

	gin.SetMode(gin.ReleaseMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	ServeIndex(c)
	if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("real dist SPA entry Cache-Control = %q, want no-cache", cc)
	}
}

// TestU182DistSweep is the full-coverage quick screen (no sampling
// extrapolation): classify EVERY file of an injected build's assets/
// directory with hashedAssetName and report matched/unmatched names.
// Unmatched names are reported, not hidden — they keep no-cache by the
// fail-closed contract and are a boundary finding for QA/PM, never a
// reason to loosen the heuristic blindly. Skips without U182_DIST_DIR
// (the verified run lives in the evidence package).
func TestU182DistSweep(t *testing.T) {
	dir := os.Getenv("U182_DIST_DIR")
	if dir == "" {
		t.Skip("U182_DIST_DIR not set; inject the QA-audited dist to sweep")
	}
	out := os.Getenv("U182_SWEEP_OUT")
	entries, err := os.ReadDir(filepath.Join(dir, "assets"))
	if err != nil {
		t.Fatalf("read assets: %v", err)
	}
	matched, unmatched := 0, 0
	var report strings.Builder
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		verdict := hashedAssetName(e.Name())
		if verdict {
			matched++
		} else {
			unmatched++
		}
		report.WriteString(fmt.Sprintf("%s\tmatched=%v\n", e.Name(), verdict))
	}
	report.WriteString(fmt.Sprintf("SWEEP: total=%d matched=%d unmatched=%d\n", matched+unmatched, matched, unmatched))
	t.Logf("%s", report.String())
	if out != "" {
		if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
			t.Fatalf("write sweep report: %v", err)
		}
	}
}
