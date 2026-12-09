package handlers

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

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

type fakeExtAssetStore struct {
	plugins map[string]ExtPluginAssetInfo
	themes  map[string]ExtThemeAssetInfo
}

func (f *fakeExtAssetStore) GetExtPluginAsset(_ context.Context, pluginID, version string) (ExtPluginAssetInfo, error) {
	info, ok := f.plugins[pluginID+"@"+version]
	if !ok {
		return ExtPluginAssetInfo{}, plugin.ErrPluginNotFound
	}
	return info, nil
}

func (f *fakeExtAssetStore) GetExtThemeAsset(_ context.Context, themeID, version string) (ExtThemeAssetInfo, error) {
	info, ok := f.themes[themeID+"@"+version]
	if !ok {
		return ExtThemeAssetInfo{}, theme.ErrThemeNotFound
	}
	return info, nil
}

func TestExtAssetsHandler_PluginESMAndSecurityChecks(t *testing.T) {
	gin.SetMode(gin.TestMode)

	plugBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest: plugin.Manifest{
			ID:           "my-plugin",
			Name:         "My Plugin",
			Version:      "1.2.0",
			ConfigSchema: json.RawMessage(`{"type":"object"}`),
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

	st := &fakeExtAssetStore{
		plugins: map[string]ExtPluginAssetInfo{
			"my-plugin@1.2.0": {
				ID:                "my-plugin",
				Version:           "1.2.0",
				Enabled:           true,
				Status:            plugin.StatusRunning,
				SignatureVerified: true,
				ESMAuthorized:     true,
				PackageBytes:      plugBytes,
			},
			"unauth-plugin@1.0.0": {
				ID:                "unauth-plugin",
				Version:           "1.0.0",
				Enabled:           true,
				Status:            plugin.StatusRunning,
				SignatureVerified: true,
				ESMAuthorized:     false,
				PackageBytes:      plugBytes,
			},
			"unsigned-plugin@1.0.0": {
				ID:                "unsigned-plugin",
				Version:           "1.0.0",
				Enabled:           true,
				Status:            plugin.StatusRunning,
				SignatureVerified: false,
				ESMAuthorized:     true,
				PackageBytes:      plugBytes,
			},
			"disabled-plugin@1.0.0": {
				ID:                "disabled-plugin",
				Version:           "1.0.0",
				Enabled:           false,
				Status:            plugin.StatusStopped,
				SignatureVerified: true,
				ESMAuthorized:     true,
				PackageBytes:      plugBytes,
			},
		},
	}

	h := &ExtAssetsHandler{Store: st}
	r := gin.New()
	r.GET("/_ext/plugins/:plugin_id/:version/*filepath", h.GetPluginAsset)

	// 1. Authorized ESM .mjs -> 200 with strict headers.
	req := httptest.NewRequest(http.MethodGet, "/_ext/plugins/my-plugin/1.2.0/dist/index.mjs", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/javascript; charset=utf-8" {
		t.Fatalf("unexpected Content-Type: %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	if nosniff := w.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("unexpected X-Content-Type-Options: %q", nosniff)
	}

	// 2. Unauthorized ESM -> 403.
	reqUnauth := httptest.NewRequest(http.MethodGet, "/_ext/plugins/unauth-plugin/1.0.0/dist/index.mjs", nil)
	wUnauth := httptest.NewRecorder()
	r.ServeHTTP(wUnauth, reqUnauth)
	if wUnauth.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized ESM, got %d", wUnauth.Code)
	}

	// 3. Unsigned -> 403.
	reqUnsigned := httptest.NewRequest(http.MethodGet, "/_ext/plugins/unsigned-plugin/1.0.0/dist/index.mjs", nil)
	wUnsigned := httptest.NewRecorder()
	r.ServeHTTP(wUnsigned, reqUnsigned)
	if wUnsigned.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unsigned plugin, got %d", wUnsigned.Code)
	}

	// 4. Disabled -> 404.
	reqDisabled := httptest.NewRequest(http.MethodGet, "/_ext/plugins/disabled-plugin/1.0.0/dist/index.mjs", nil)
	wDisabled := httptest.NewRecorder()
	r.ServeHTTP(wDisabled, reqDisabled)
	if wDisabled.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for disabled plugin, got %d", wDisabled.Code)
	}

	// 5. Path traversal -> 400.
	reqTrav := httptest.NewRequest(http.MethodGet, "/_ext/plugins/my-plugin/1.2.0/dist/../../etc/passwd", nil)
	wTrav := httptest.NewRecorder()
	r.ServeHTTP(wTrav, reqTrav)
	if wTrav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal, got %d", wTrav.Code)
	}

	// 6. Disallowed .html extension -> 403.
	reqHTML := httptest.NewRequest(http.MethodGet, "/_ext/plugins/my-plugin/1.2.0/dist/evil.html", nil)
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	if wHTML.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for .html asset, got %d", wHTML.Code)
	}
}

func TestExtAssetsHandler_ThemeCSSAndESM(t *testing.T) {
	gin.SetMode(gin.TestMode)

	themeBytes := buildTestTarGz(t, map[string][]byte{
		"manifest.json": []byte(`{
			"schema_version": 2,
			"kind": "theme",
			"theme_type": "theme",
			"id": "frost",
			"name": "Frost",
			"version": "3.0.0",
			"compatibility": { "webmail_api": "^1.0.0" },
			"frontend": { "entry": "dist/theme.mjs" },
			"stylesheets": ["assets/theme.css"]
		}`),
		"tokens.json":      []byte(`{"light":{"--um-bg-ground":"#ffffff"}}`),
		"assets/theme.css": []byte(":root { --um-bg-ground: #ffffff; }"),
		"dist/theme.mjs":   []byte("export default { id: 'frost' };"),
	})

	st := &fakeExtAssetStore{
		themes: map[string]ExtThemeAssetInfo{
			"frost@3.0.0": {
				ID:                "frost",
				Version:           "3.0.0",
				Active:            true,
				Status:            theme.StatusRunning,
				SignatureVerified: true,
				ESMAuthorized:     false,
				PackageBytes:      themeBytes,
			},
		},
	}

	h := &ExtAssetsHandler{Store: st}
	r := gin.New()
	r.GET("/_ext/themes/:theme_id/:version/*filepath", h.GetThemeAsset)

	// 1. Active theme CSS allowed even when esm_authorized = false.
	reqCSS := httptest.NewRequest(http.MethodGet, "/_ext/themes/frost/3.0.0/assets/theme.css", nil)
	wCSS := httptest.NewRecorder()
	r.ServeHTTP(wCSS, reqCSS)
	if wCSS.Code != http.StatusOK {
		t.Fatalf("expected 200 for theme CSS, got %d body=%s", wCSS.Code, wCSS.Body.String())
	}
	if ct := wCSS.Header().Get("Content-Type"); ct != "text/css; charset=utf-8" {
		t.Fatalf("unexpected CSS Content-Type: %q", ct)
	}

	// 2. Theme .mjs blocked when esm_authorized = false.
	reqESMBlocked := httptest.NewRequest(http.MethodGet, "/_ext/themes/frost/3.0.0/dist/theme.mjs", nil)
	wESMBlocked := httptest.NewRecorder()
	r.ServeHTTP(wESMBlocked, reqESMBlocked)
	if wESMBlocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for theme ESM without esm_authorized, got %d", wESMBlocked.Code)
	}

	// 3. Theme .mjs allowed once esm_authorized = true.
	info := st.themes["frost@3.0.0"]
	info.ESMAuthorized = true
	st.themes["frost@3.0.0"] = info

	reqESMOK := httptest.NewRequest(http.MethodGet, "/_ext/themes/frost/3.0.0/dist/theme.mjs", nil)
	wESMOK := httptest.NewRecorder()
	r.ServeHTTP(wESMOK, reqESMOK)
	if wESMOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for authorized theme ESM, got %d body=%s", wESMOK.Code, wESMOK.Body.String())
	}
	if ct := wESMOK.Header().Get("Content-Type"); ct != "application/javascript; charset=utf-8" {
		t.Fatalf("unexpected JS Content-Type: %q", ct)
	}
}
