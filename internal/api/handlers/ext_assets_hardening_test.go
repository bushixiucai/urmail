package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func extGetFrom(r *gin.Engine, remoteIP, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = remoteIP + ":4321"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func hardeningPluginStore(t *testing.T) (*fakeExtAssetStore, *ExtAssetsHandler, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	pkg := buildTestTarGz(t, map[string][]byte{
		"dist/index.mjs": []byte("export default 1;"),
		"dist/style.css": []byte(".x{}"),
	})
	st := &fakeExtAssetStore{
		plugins: map[string]ExtPluginAssetInfo{"my-plugin@1.2.0": basePluginInfo("my-plugin")},
		pkg:     pkg,
	}
	h := &ExtAssetsHandler{Store: st, Recovery: staticRecoveryProvider(false)}
	return st, h, newExtPluginRouter(h)
}

const hardeningPluginURL = "/_ext/plugins/my-plugin/1.2.0/" + testExtDigestTag + "/dist/index.mjs"

// A URL whose digest does not match the stored package must be answered from the
// metadata query alone: package_bytes is never read, nothing is unpacked.
func TestExtAssets_DigestMismatchNeverReadsPackage(t *testing.T) {
	st, h, r := hardeningPluginStore(t)
	// Generous budget so the loop exercises the lookup path, not the limiter.
	h.misses.perMinute = 100000

	for i := 0; i < 50; i++ {
		digest := fmt.Sprintf("%016x", 0xdead00000000+i)
		w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/"+digest+"/dist/index.mjs")
		if w.Code != http.StatusNotFound {
			t.Fatalf("random digest %s: expected 404, got %d", digest, w.Code)
		}
	}
	// Unknown plugin and stale version are metadata-only misses as well.
	if w := extGet(r, "/_ext/plugins/ghost/1.2.0/"+testExtDigestTag+"/dist/index.mjs"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin: %d", w.Code)
	}
	if w := extGet(r, "/_ext/plugins/my-plugin/9.9.9/"+testExtDigestTag+"/dist/index.mjs"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown version: %d", w.Code)
	}
	if _, pkgReads := st.counts(); pkgReads != 0 {
		t.Fatalf("package bytes were read %d times for non-matching URLs", pkgReads)
	}

	// Same guarantee for themes.
	themeSt := &fakeExtAssetStore{themes: map[string]ExtThemeAssetInfo{"frost@3.0.0": {
		ID: "frost", Version: "3.0.0", Digest: testExtDigest, Active: true, Status: theme.StatusRunning,
		SignatureVerified: true, Manifest: themeExtManifest(1), ManifestOK: true,
	}}, themePkg: []byte("never-read")}
	th := &ExtAssetsHandler{Store: themeSt, CoreVersion: "1.0.0", Recovery: staticRecoveryProvider(false)}
	th.misses.perMinute = 100000
	tr := newExtPluginRouter(th)
	for i := 0; i < 20; i++ {
		if w := extGet(tr, fmt.Sprintf("/_ext/themes/frost/3.0.0/%016x/assets/theme.css", 0xbeef0000+i)); w.Code != http.StatusNotFound {
			t.Fatalf("theme random digest: %d", w.Code)
		}
	}
	if _, pkgReads := themeSt.counts(); pkgReads != 0 {
		t.Fatalf("theme package bytes were read %d times for non-matching URLs", pkgReads)
	}
}

// A matching digest reads and unpacks the package once; later requests (any file,
// any client) are served from the LRU. The digest handed to the package read is the
// one the metadata query validated.
func TestExtAssets_PackageCacheHit(t *testing.T) {
	st, _, r := hardeningPluginStore(t)
	for i := 0; i < 5; i++ {
		if w := extGet(r, hardeningPluginURL); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	if w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/"+testExtDigestTag+"/dist/style.css"); w.Code != http.StatusOK {
		t.Fatalf("sibling file: %d", w.Code)
	}
	meta, pkg := st.counts()
	if pkg != 1 {
		t.Fatalf("package must be loaded once, got %d reads", pkg)
	}
	if meta != 6 {
		t.Fatalf("metadata must be re-read on every request, got %d reads for 6 requests", meta)
	}
	if st.lastDigest != testExtDigest {
		t.Fatalf("package read must be pinned to the validated digest, got %q", st.lastDigest)
	}
	// A missing file in a cached package is a plain 404 and does not reload.
	if w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/"+testExtDigestTag+"/dist/missing.mjs"); w.Code != http.StatusNotFound {
		t.Fatalf("missing file: %d", w.Code)
	}
	if _, pkg := st.counts(); pkg != 1 {
		t.Fatalf("missing file must not reload the package, reads=%d", pkg)
	}
}

// The cache stores package content only. Disabling, de-authorizing, revoking or
// unassigning takes effect on the very next request even though the bytes are cached,
// and restoring the state serves from the same cache entry.
func TestExtAssets_RevocationIsImmediateDespiteCache(t *testing.T) {
	st, _, r := hardeningPluginStore(t)
	if w := extGet(r, hardeningPluginURL); w.Code != http.StatusOK {
		t.Fatalf("warm-up: %d", w.Code)
	}
	revokers := map[string]func(*ExtPluginAssetInfo){
		"disabled":          func(i *ExtPluginAssetInfo) { i.Enabled = false },
		"esm deauthorized":  func(i *ExtPluginAssetInfo) { i.ESMAuthorized = false },
		"publisher revoked": func(i *ExtPluginAssetInfo) { i.PublisherRevoked = true },
		"publisher changed": func(i *ExtPluginAssetInfo) { i.Publisher = "someone-else" },
		"signature lost":    func(i *ExtPluginAssetInfo) { i.SignatureVerified = false },
		"incompatible":      func(i *ExtPluginAssetInfo) { i.Status = plugin.StatusDisabledIncompatible },
		"version rolled":    func(i *ExtPluginAssetInfo) { i.Version = "1.3.0" },
		"digest replaced": func(i *ExtPluginAssetInfo) {
			i.Digest = "sha256:cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
		},
	}
	for name, mut := range revokers {
		good := st.plugins["my-plugin@1.2.0"]
		bad := good
		mut(&bad)
		st.plugins["my-plugin@1.2.0"] = bad
		if w := extGet(r, hardeningPluginURL); w.Code == http.StatusOK {
			t.Errorf("%s: cached package must not be served after revocation", name)
		}
		st.plugins["my-plugin@1.2.0"] = good
		if w := extGet(r, hardeningPluginURL); w.Code != http.StatusOK {
			t.Errorf("%s: restored state must serve again, got %d", name, w.Code)
		}
	}
	if _, pkg := st.counts(); pkg != 1 {
		t.Fatalf("revocation round-trips must reuse the cached package, reads=%d", pkg)
	}

	// Theme: unassigning (Active=false) is immediate as well, and so is a CSS verdict
	// that is memoized with the package.
	themeBytes := buildTestTarGz(t, map[string][]byte{
		"manifest.json":    []byte(`{"schema_version":2,"kind":"theme","id":"frost","name":"Frost","version":"3.0.0","compatibility":{"webmail_api":"^1.0.0"},"stylesheets":["assets/theme.css"]}`),
		"assets/theme.css": []byte(`[data-urmail-skin="active"] { --um-bg-ground: #fff; }`),
	})
	good := ExtThemeAssetInfo{ID: "frost", Version: "3.0.0", Digest: testExtDigest, Active: true, Status: theme.StatusRunning,
		SignatureVerified: true, Manifest: themeExtManifest(1), ManifestOK: true}
	tst := &fakeExtAssetStore{themes: map[string]ExtThemeAssetInfo{"frost@3.0.0": good}, themePkg: themeBytes}
	tr := newExtPluginRouter(&ExtAssetsHandler{Store: tst, CoreVersion: "1.0.0", Recovery: staticRecoveryProvider(false)})
	cssURL := "/_ext/themes/frost/3.0.0/" + testExtDigestTag + "/assets/theme.css"
	if w := extGet(tr, cssURL); w.Code != http.StatusOK {
		t.Fatalf("theme warm-up: %d %s", w.Code, w.Body.String())
	}
	unassigned := good
	unassigned.Active = false
	tst.themes["frost@3.0.0"] = unassigned
	if w := extGet(tr, cssURL); w.Code != http.StatusForbidden {
		t.Fatalf("unassigned theme must be refused immediately, got %d", w.Code)
	}
	tst.themes["frost@3.0.0"] = good
	if w := extGet(tr, cssURL); w.Code != http.StatusOK {
		t.Fatalf("reassigned theme must serve again, got %d", w.Code)
	}
	if _, pkg := tst.counts(); pkg != 1 {
		t.Fatalf("theme package must be loaded once, reads=%d", pkg)
	}
}

// Global recovery mode wins over a warm cache.
func TestExtAssets_RecoveryModeBeatsCache(t *testing.T) {
	_, h, r := hardeningPluginStore(t)
	if w := extGet(r, hardeningPluginURL); w.Code != http.StatusOK {
		t.Fatalf("warm-up: %d", w.Code)
	}
	h.Recovery = staticRecoveryProvider(true)
	if w := extGet(r, hardeningPluginURL); w.Code != http.StatusForbidden {
		t.Fatalf("recovery must block cached content, got %d", w.Code)
	}
}

// Package read failures: a store error is a 503 (and is not cached); a package that
// vanished between the metadata and the package read is a digest miss.
func TestExtAssets_PackageReadErrors(t *testing.T) {
	st, _, r := hardeningPluginStore(t)
	st.pkgErr = fmt.Errorf("db unavailable")
	if w := extGet(r, hardeningPluginURL); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("store failure: expected 503, got %d", w.Code)
	}
	st.pkgErr = plugin.ErrPluginNotFound
	if w := extGet(r, hardeningPluginURL); w.Code != http.StatusNotFound {
		t.Fatalf("vanished package: expected 404, got %d", w.Code)
	}
	st.pkgErr = nil
	if w := extGet(r, hardeningPluginURL); w.Code != http.StatusOK {
		t.Fatalf("errors must not be cached, got %d", w.Code)
	}
}

// Only digest-miss requests are charged: 60/min per client, matching requests are
// free, and an exhausted client is refused before any database work.
func TestExtAssets_MissRateLimit(t *testing.T) {
	st, h, r := hardeningPluginStore(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	h.misses.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	missURL := func(i int) string {
		return fmt.Sprintf("/_ext/plugins/my-plugin/1.2.0/%016x/dist/index.mjs", 0xabc000+i)
	}

	// Matching requests never consume budget, however many there are.
	for i := 0; i < 200; i++ {
		if w := extGetFrom(r, "198.51.100.7", hardeningPluginURL); w.Code != http.StatusOK {
			t.Fatalf("matching request %d: %d", i, w.Code)
		}
	}
	// The first 60 misses are plain 404s ...
	for i := 0; i < extMissPerMinute; i++ {
		if w := extGetFrom(r, "198.51.100.7", missURL(i)); w.Code != http.StatusNotFound {
			t.Fatalf("miss %d: expected 404, got %d", i, w.Code)
		}
	}
	metaBefore, _ := st.counts()
	// ... then the client is throttled before the store is queried.
	w := extGetFrom(r, "198.51.100.7", missURL(1000))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected no-store 429, got %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if ra, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || ra < 1 {
		t.Fatalf("Retry-After must be a positive integer, got %q", w.Header().Get("Retry-After"))
	}
	if w := extGetFrom(r, "198.51.100.7", hardeningPluginURL); w.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled client is refused until the bucket refills, got %d", w.Code)
	}
	if metaAfter, _ := st.counts(); metaAfter != metaBefore {
		t.Fatalf("throttled requests must not query the store (%d -> %d)", metaBefore, metaAfter)
	}
	// Other clients are unaffected.
	if w := extGetFrom(r, "203.0.113.9", hardeningPluginURL); w.Code != http.StatusOK {
		t.Fatalf("other client must be served, got %d", w.Code)
	}
	if w := extGetFrom(r, "203.0.113.9", missURL(1)); w.Code != http.StatusNotFound {
		t.Fatalf("other client miss must be a plain 404, got %d", w.Code)
	}
	// One token per second (60/min): after 2s the client may try again.
	advance(2 * time.Second)
	if w := extGetFrom(r, "198.51.100.7", hardeningPluginURL); w.Code != http.StatusOK {
		t.Fatalf("bucket must refill over time, got %d", w.Code)
	}
	// 400 / 403 shaped requests are not misses.
	for i := 0; i < 100; i++ {
		extGetFrom(r, "192.0.2.50", "/_ext/plugins/my-plugin/1.2.0/XYZ/dist/index.mjs")
	}
	if w := extGetFrom(r, "192.0.2.50", hardeningPluginURL); w.Code != http.StatusOK {
		t.Fatalf("malformed URLs must not be charged, got %d", w.Code)
	}
}

// The limiter table stays bounded.
func TestExtMissLimiter_BoundedTable(t *testing.T) {
	var l extMissLimiter
	for i := 0; i < extMissMaxClients+500; i++ {
		l.record(fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255))
	}
	l.mu.Lock()
	n := len(l.buckets)
	l.mu.Unlock()
	if n > extMissMaxClients {
		t.Fatalf("limiter table grew to %d entries", n)
	}
}

func TestExtPackageCache_LRUAndByteBound(t *testing.T) {
	files := func(n int) *extPackageFiles {
		return newExtPackageFiles(map[string][]byte{"dist/a.mjs": make([]byte, n)})
	}
	key := func(i int) extPkgKey { return extPkgKey{"plugin", "p", strconv.Itoa(i), "d"} }
	loads := map[int]int{}
	get := func(c *extPackageCache, i, size int) {
		t.Helper()
		if _, err := c.get(key(i), func() (*extPackageFiles, error) { loads[i]++; return files(size), nil }); err != nil {
			t.Fatal(err)
		}
	}

	// Entry-count bound with LRU order.
	c := &extPackageCache{maxEntries: 2, maxBytes: 1 << 20}
	get(c, 1, 10)
	get(c, 2, 10)
	get(c, 1, 10) // touch 1 => 2 is now the oldest
	get(c, 3, 10) // evicts 2
	if c.len() != 2 {
		t.Fatalf("expected 2 entries, got %d", c.len())
	}
	get(c, 1, 10)
	get(c, 2, 10) // reloaded
	if loads[1] != 1 || loads[2] != 2 || loads[3] != 1 {
		t.Fatalf("unexpected load counts %v", loads)
	}

	// Byte bound: total never exceeds maxBytes; an oversized package is served uncached.
	loads = map[int]int{}
	c = &extPackageCache{maxEntries: 100, maxBytes: 100}
	get(c, 1, 60)
	get(c, 2, 60) // 120 > 100 => evicts 1
	if c.len() != 1 || c.bytes > 100 {
		t.Fatalf("byte bound violated: entries=%d bytes=%d", c.len(), c.bytes)
	}
	get(c, 3, 500) // larger than the whole cache
	get(c, 3, 500)
	if loads[3] != 2 {
		t.Fatalf("oversized package must not be cached, loads=%d", loads[3])
	}
	if c.len() != 1 || c.bytes != 60 {
		t.Fatalf("oversized load must not evict the cache: entries=%d bytes=%d", c.len(), c.bytes)
	}

	// Defaults: zero value uses 64 entries / 64 MiB.
	var z extPackageCache
	get(&z, 1, 1)
	if z.maxEntries != 64 || z.maxBytes != 64<<20 {
		t.Fatalf("unexpected defaults %d/%d", z.maxEntries, z.maxBytes)
	}
}

// Concurrent misses for one key share a single load.
func TestExtPackageCache_ConcurrentMissLoadsOnce(t *testing.T) {
	var c extPackageCache
	var loads atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.get(extPkgKey{"theme", "t", "1", "d"}, func() (*extPackageFiles, error) {
				loads.Add(1)
				<-release
				return newExtPackageFiles(map[string][]byte{"a.css": []byte("x")}), nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Fatalf("expected a single shared load, got %d", n)
	}
}

// The stylesheet verdict is computed once per cached package and path.
func TestExtPackageFiles_CSSVerdictMemoized(t *testing.T) {
	f := newExtPackageFiles(map[string][]byte{"assets/theme.css": []byte("x")})
	calls := 0
	check := func([]byte) error { calls++; return fmt.Errorf("rejected") }
	for i := 0; i < 3; i++ {
		if f.cssAccepted("assets/theme.css", []byte("x"), check) {
			t.Fatal("verdict must be 'rejected'")
		}
	}
	if calls != 1 {
		t.Fatalf("CSS gatekeeper ran %d times, want 1", calls)
	}
}

// Lookup precedence matches the historical resolution order for plugin and theme packages.
func TestBuildExtFiles_ResolutionOrder(t *testing.T) {
	pkg := buildTestTarGz(t, map[string][]byte{
		"dist/index.mjs":   []byte("dist"),
		"static/logo.css":  []byte("static"),
		"ui/panel.css":     []byte("ui"),
		"other/raw.mjs":    []byte("raw"),
		"dist/data.wasm":   []byte("wasm-not-servable"),
		"manifest.json":    []byte(`{}`),
		"dist/nested/a.js": []byte("nested"),
	})
	f := buildPluginExtFiles(pkg)
	for path, want := range map[string]string{
		"dist/index.mjs":   "dist",
		"static/logo.css":  "static",
		"ui/panel.css":     "ui",
		"other/raw.mjs":    "raw",
		"dist/nested/a.js": "nested",
	} {
		if got, ok := f.lookup(path); !ok || string(got) != want {
			t.Errorf("plugin lookup %q = %q, %v; want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"dist/data.wasm", "manifest.json", "nope.js"} {
		if _, ok := f.lookup(path); ok {
			t.Errorf("%q must not be servable", path)
		}
	}

	tpkg := buildTestTarGz(t, map[string][]byte{
		"manifest.json":    []byte(`{"schema_version":2,"kind":"theme","id":"frost","name":"Frost","version":"3.0.0","compatibility":{"webmail_api":"^1.0.0"}}`),
		"assets/theme.css": []byte(`[data-urmail-skin="active"] { color: red }`),
		"dist/theme.mjs":   []byte("export default {}"),
	})
	tf := buildThemeExtFiles(tpkg)
	for _, path := range []string{"assets/theme.css", "dist/theme.mjs"} {
		if _, ok := tf.lookup(path); !ok {
			t.Errorf("theme lookup %q failed", path)
		}
	}
}
