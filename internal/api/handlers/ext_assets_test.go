package handlers

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func buildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("tar WriteHeader(%s): %v", name, err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("tar Write(%s): %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}
	return buf.Bytes()
}

// fakeExtAssetStore counts metadata and package reads so tests can prove that
// requests whose digest does not match never read package bytes.
type fakeExtAssetStore struct {
	plugins map[string]ExtPluginAssetInfo
	themes  map[string]ExtThemeAssetInfo
	// pkg / themePkg are the bytes returned for any package read.
	pkg      []byte
	themePkg []byte
	// pkgErr, when set, is returned by the package reads.
	pkgErr error

	mu         sync.Mutex
	metaReads  int
	pkgReads   int
	lastDigest string // digest handed to the last package read
}

func (f *fakeExtAssetStore) counts() (meta, pkg int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.metaReads, f.pkgReads
}

func (f *fakeExtAssetStore) GetExtPluginAsset(_ context.Context, pluginID, version string) (ExtPluginAssetInfo, error) {
	f.mu.Lock()
	f.metaReads++
	f.mu.Unlock()
	info, ok := f.plugins[pluginID+"@"+version]
	if !ok {
		return ExtPluginAssetInfo{}, plugin.ErrPluginNotFound
	}
	return info, nil
}

func (f *fakeExtAssetStore) GetExtThemeAsset(_ context.Context, themeID, version string) (ExtThemeAssetInfo, error) {
	f.mu.Lock()
	f.metaReads++
	f.mu.Unlock()
	info, ok := f.themes[themeID+"@"+version]
	if !ok {
		return ExtThemeAssetInfo{}, theme.ErrThemeNotFound
	}
	return info, nil
}

func (f *fakeExtAssetStore) GetExtPluginPackage(_ context.Context, _, _, digest string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pkgReads++
	f.lastDigest = digest
	return f.pkg, f.pkgErr
}

func (f *fakeExtAssetStore) GetExtThemePackage(_ context.Context, _, _, digest string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pkgReads++
	f.lastDigest = digest
	return f.themePkg, f.pkgErr
}

const (
	testExtDigest    = "sha256:abababababababababababababababababababababababababababababababab"
	testExtDigestTag = "abababababababab"
)

func newExtPluginRouter(h *ExtAssetsHandler) *gin.Engine {
	r := gin.New()
	_ = r.SetTrustedProxies(nil) // client IP = RemoteAddr
	r.GET("/_ext/plugins/:plugin_id/:version/:digest/*filepath", h.GetPluginAsset)
	r.GET("/_ext/themes/:theme_id/:version/:digest/*filepath", h.GetThemeAsset)
	return r
}

func extGet(r *gin.Engine, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func basePluginInfo(id string) ExtPluginAssetInfo {
	return ExtPluginAssetInfo{
		ID: id, Version: "1.2.0", Digest: testExtDigest,
		Enabled: true, Status: plugin.StatusRunning,
		SignatureVerified: true,
	}
}

func TestExtAssetsHandler_StaticPluginChecks(t *testing.T) {
	gin.SetMode(gin.TestMode)

	plugBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			SchemaVersion: 4,
			Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0"},
			ID:            "my-plugin",
			Name:          "My Plugin",
			Version:       "1.2.0",
			ConfigSchema:  json.RawMessage(`{"type":"object"}`),
		},
		WasmBytes: []byte("wasm"),
		StaticFiles: map[string][]byte{
			"dist/index.mjs": []byte("export default { id: 'my-plugin' };"),
			"dist/style.css": []byte(".my-plugin { color: red; }"),
			"dist/evil.html": []byte("<script>alert(1)</script>"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}

	mk := func(id string, mut func(*ExtPluginAssetInfo)) ExtPluginAssetInfo {
		info := basePluginInfo(id)
		if mut != nil {
			mut(&info)
		}
		return info
	}
	st := &fakeExtAssetStore{
		plugins: map[string]ExtPluginAssetInfo{
			"my-plugin@1.2.0":       mk("my-plugin", nil),
			"unsigned-plugin@1.2.0": mk("unsigned-plugin", func(i *ExtPluginAssetInfo) { i.SignatureVerified = false }),
			"disabled-plugin@1.2.0": mk("disabled-plugin", func(i *ExtPluginAssetInfo) { i.Enabled = false; i.Status = plugin.StatusStopped }),
			"revoked-plugin@1.2.0":  mk("revoked-plugin", func(i *ExtPluginAssetInfo) { i.PublisherRevoked = true }),
			"incompat-plugin@1.2.0": mk("incompat-plugin", func(i *ExtPluginAssetInfo) { i.Status = plugin.StatusDisabledIncompatible }),
			"newerver-plugin@1.2.0": mk("newerver-plugin", func(i *ExtPluginAssetInfo) { i.Version = "1.3.0" }),
		},
		pkg: plugBytes,
	}

	h := &ExtAssetsHandler{Store: st}
	r := newExtPluginRouter(h)
	base := func(id string) string { return "/_ext/plugins/" + id + "/1.2.0/" + testExtDigestTag }

	// Digest-addressed CSS is served with strict headers.
	w := extGet(r, base("my-plugin")+"/dist/style.css")
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	if nosniff := w.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("unexpected X-Content-Type-Options: %q", nosniff)
	}
	// Conditional request revalidates to 304 (authorization is still evaluated first).
	if w304 := extGet(r, base("my-plugin")+"/dist/style.css", "If-None-Match", w.Header().Get("ETag")); w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching ETag, got %d", w304.Code)
	}

	denied := map[string]int{
		"unsigned-plugin": http.StatusForbidden,
		"disabled-plugin": http.StatusForbidden,
		"revoked-plugin":  http.StatusForbidden, // publisher revoked at runtime
		"incompat-plugin": http.StatusForbidden,
		"newerver-plugin": http.StatusNotFound, // URL version is not the stored version
		"ghost-plugin":    http.StatusNotFound,
	}
	for id, want := range denied {
		w := extGet(r, base(id)+"/dist/style.css")
		if w.Code != want {
			t.Errorf("%s: expected %d, got %d (%s)", id, want, w.Code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: error responses must be no-store, got %q", id, cc)
		}
	}

	// Digest handling: wrong digest -> 404, malformed digest -> 400, both no-store.
	if w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/0000000000000000/dist/style.css"); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected no-store 404 for digest mismatch, got %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	if w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/XYZ/dist/style.css"); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed digest, got %d", w.Code)
	}
	// Uppercase digest is normalized.
	if w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/"+strings.ToUpper(testExtDigestTag)+"/dist/style.css"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 for uppercase digest tag, got %d", w.Code)
	}

	if w := extGet(r, base("my-plugin")+"/dist/index.mjs"); w.Code != http.StatusForbidden {
		t.Fatalf("executable plugin asset must be denied, got %d", w.Code)
	}

	// Path traversal -> 400.
	if w := extGet(r, base("my-plugin")+"/dist/../../etc/passwd"); w.Code != http.StatusBadRequest && w.Code != http.StatusNotFound {
		t.Fatalf("expected 400/404 for path traversal, got %d", w.Code)
	}
	// Disallowed .html extension -> 403.
	if w := extGet(r, base("my-plugin")+"/dist/evil.html"); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for .html asset, got %d", w.Code)
	}
	// The pre-digest URL shape no longer exists.
	if w := extGet(r, "/_ext/plugins/my-plugin/1.2.0/dist/style.css"); w.Code == http.StatusOK {
		t.Fatalf("legacy URL without digest must not be served, got %d", w.Code)
	}
}

func TestExtAssetsHandler_RecoveryModeBlocksEverything(t *testing.T) {
	gin.SetMode(gin.TestMode)
	plugBytes := buildTestTarGz(t, map[string][]byte{"dist/style.css": []byte(".test { color: red }")})
	st := &fakeExtAssetStore{plugins: map[string]ExtPluginAssetInfo{"my-plugin@1.2.0": basePluginInfo("my-plugin")}, pkg: plugBytes}

	h := &ExtAssetsHandler{Store: st, Recovery: staticRecoveryProvider(true)}
	r := newExtPluginRouter(h)
	for _, target := range []string{
		"/_ext/plugins/my-plugin/1.2.0/" + testExtDigestTag + "/dist/style.css",
		"/_ext/themes/frost/3.0.0/" + testExtDigestTag + "/assets/theme.css",
	} {
		w := extGet(r, target)
		if w.Code != http.StatusForbidden || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: expected no-store 403 under recovery, got %d %q", target, w.Code, w.Header().Get("Cache-Control"))
		}
	}

	h.Recovery = staticRecoveryProvider(false)
	if w := extGet(newExtPluginRouter(h), "/_ext/plugins/my-plugin/1.2.0/"+testExtDigestTag+"/dist/style.css"); w.Code != http.StatusOK {
		t.Fatalf("expected 200 once recovery is off, got %d", w.Code)
	}
}

func themeExtManifest(uiContract int) theme.ThemeManifest {
	return theme.ThemeManifest{
		SchemaVersion: 2, Kind: "theme", ID: "frost", Version: "3.0.0", Publisher: "studio",
		Compatibility: &theme.ThemeCompatibilityManifest{WebmailAPI: "^1.0.0", UrmailVersion: "*", UIContract: uiContract},
		Frontend:      &theme.ThemeFrontendManifest{Entry: "dist/theme.mjs"},
		Stylesheets:   []string{"assets/theme.css"},
	}
}

func TestExtAssetsHandler_ThemeStaticChecks(t *testing.T) {
	gin.SetMode(gin.TestMode)

	themeBytes := buildTestTarGz(t, map[string][]byte{
		"manifest.json": []byte(`{
			"schema_version": 2,
			"kind": "theme",
			"id": "frost",
			"name": "Frost",
			"version": "3.0.0",
			"compatibility": { "webmail_api": "^1.0.0" },
			"frontend": { "entry": "dist/theme.mjs" },
			"stylesheets": ["assets/theme.css"]
		}`),
		"tokens.json":      []byte(`{"light":{"--um-bg-ground":"#ffffff"}}`),
		"assets/theme.css": []byte(`[data-urmail-skin="active"] { --um-bg-ground: #ffffff; }`),
		"dist/theme.mjs":   []byte("export default { id: 'frost' };"),
	})

	mk := func(mut func(*ExtThemeAssetInfo)) ExtThemeAssetInfo {
		info := ExtThemeAssetInfo{
			ID: "frost", Version: "3.0.0", Digest: testExtDigest,
			Active: true, Status: theme.StatusRunning, SignatureVerified: true,
			Manifest: themeExtManifest(1), ManifestOK: true,
		}
		if mut != nil {
			mut(&info)
		}
		return info
	}
	st := &fakeExtAssetStore{themes: map[string]ExtThemeAssetInfo{"frost@3.0.0": mk(nil)}, themePkg: themeBytes}

	h := &ExtAssetsHandler{Store: st, CoreVersion: "1.0.0"}
	r := newExtPluginRouter(h)
	cssURL := "/_ext/themes/frost/3.0.0/" + testExtDigestTag + "/assets/theme.css"
	esmURL := "/_ext/themes/frost/3.0.0/" + testExtDigestTag + "/dist/theme.mjs"

	// Active theme CSS is deliverable.
	wCSS := extGet(r, cssURL)
	if wCSS.Code != http.StatusOK {
		t.Fatalf("expected 200 for theme CSS, got %d body=%s", wCSS.Code, wCSS.Body.String())
	}
	if ct := wCSS.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("unexpected CSS Content-Type: %q", ct)
	}

	if w := extGet(r, esmURL); w.Code != http.StatusForbidden {
		t.Fatalf("executable theme asset must be denied, got %d", w.Code)
	}

	cases := map[string]func(*ExtThemeAssetInfo){
		"unassigned (inactive)": func(i *ExtThemeAssetInfo) { i.Active = false },
		"disabled_incompatible": func(i *ExtThemeAssetInfo) { i.Status = theme.StatusDisabledIncompatible },
		"disabled_corrupt":      func(i *ExtThemeAssetInfo) { i.Status = theme.StatusDisabledCorrupt },
		"newer ui_contract": func(i *ExtThemeAssetInfo) {
			i.Manifest = themeExtManifest(contracts.CurrentUIContract + 1)
		},
		"undecodable manifest": func(i *ExtThemeAssetInfo) { i.ManifestOK = false },
		"publisher revoked":    func(i *ExtThemeAssetInfo) { i.PublisherRevoked = true },
		"unsigned":             func(i *ExtThemeAssetInfo) { i.SignatureVerified = false },
	}
	for name, mut := range cases {
		st.themes["frost@3.0.0"] = mk(mut)
		targets := []string{cssURL, esmURL}
		for _, target := range targets {
			w := extGet(r, target)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s: %s expected 403, got %d", name, target, w.Code)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s: %s must be no-store, got %q", name, target, w.Header().Get("Cache-Control"))
			}
		}
	}

	// Digest mismatch is a 404 even for an otherwise valid request.
	st.themes["frost@3.0.0"] = mk(nil)
	if w := extGet(r, "/_ext/themes/frost/3.0.0/ffffffffffffffff/assets/theme.css"); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for digest mismatch, got %d", w.Code)
	}
}

func TestExtAssetsHandler_ThemeCSSRevalidatedAtServeTime(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// A package stored before the scoped-CSS rule: the stylesheet is not scoped.
	themeBytes := buildTestTarGz(t, map[string][]byte{
		"manifest.json":    []byte(`{"schema_version":2,"kind":"theme","id":"frost","name":"Frost","version":"3.0.0","compatibility":{"webmail_api":"^1.0.0"},"stylesheets":["assets/theme.css"]}`),
		"assets/theme.css": []byte(`header { display: none }`),
	})
	st := &fakeExtAssetStore{themes: map[string]ExtThemeAssetInfo{"frost@3.0.0": {
		ID: "frost", Version: "3.0.0", Digest: testExtDigest, Active: true, Status: theme.StatusRunning,
		SignatureVerified: true, Manifest: themeExtManifest(1), ManifestOK: true,
	}}, themePkg: themeBytes}
	r := newExtPluginRouter(&ExtAssetsHandler{Store: st, CoreVersion: "1.0.0"})
	w := extGet(r, "/_ext/themes/frost/3.0.0/"+testExtDigestTag+"/assets/theme.css")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EXT_CSS_REJECTED") {
		t.Fatalf("unscoped stored CSS must be rejected at serve time, got %d %s", w.Code, w.Body.String())
	}
}

func TestExtDigestTag(t *testing.T) {
	if got := extDigestTag(testExtDigest, nil); got != testExtDigestTag {
		t.Fatalf("got %q", got)
	}
	if got := extDigestTag(strings.ToUpper(testExtDigest), nil); got != testExtDigestTag {
		t.Fatalf("uppercase digest must normalize, got %q", got)
	}
	if got := extDigestTag("", []byte("bytes")); len(got) != 16 {
		t.Fatalf("fallback must hash package bytes, got %q", got)
	}
	if got := extDigestTag("not-a-digest", nil); got != "" {
		t.Fatalf("no digest and no bytes must yield empty tag, got %q", got)
	}

}
