package pluginhost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func buildTestURPlugWithUI(t *testing.T, pluginID string, wasmBytes []byte, uiFiles map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	writeEntry := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}

	manifestJSON := []byte(`{"schema_version":4,"kind":"plugin","id":"` + pluginID + `","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0","host_abi":"^2.0.0","host_api":"^1.0.0","urmail_version":"^1.0.0"},"scopes":[],"events":[],"config_schema":{"type":"object"}}`)
	writeEntry("manifest.json", manifestJSON)
	writeEntry("plugin.wasm", wasmBytes)
	for rel, data := range uiFiles {
		writeEntry("ui/"+rel, data)
	}

	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestPluginRuntime_GetUIFile(t *testing.T) {
	rt := &PluginRuntime{
		uiFiles: map[string]StaticFile{
			"index.html":          NewStaticFile("index.html", []byte("<h1>Root</h1>")),
			"assets/app.js":       NewStaticFile("assets/app.js", []byte("console.log('ui');")),
			"settings/index.html": NewStaticFile("settings/index.html", []byte("<h1>Settings</h1>")),
		},
	}

	if f, ok := rt.GetUIFile(""); !ok || string(f.Content) != "<h1>Root</h1>" {
		t.Fatalf("expected root index.html for empty path, got ok=%v content=%q", ok, f.Content)
	}
	if f, ok := rt.GetUIFile("/"); !ok || string(f.Content) != "<h1>Root</h1>" {
		t.Fatalf("expected root index.html for /, got ok=%v content=%q", ok, f.Content)
	}
	if f, ok := rt.GetUIFile("settings/"); !ok || string(f.Content) != "<h1>Settings</h1>" {
		t.Fatalf("expected settings/index.html for directory, got ok=%v content=%q", ok, f.Content)
	}
	if f, ok := rt.GetUIFile("assets/app.js"); !ok || string(f.Content) != "console.log('ui');" {
		t.Fatalf("expected assets/app.js, got ok=%v content=%q", ok, f.Content)
	}
	if f, ok := rt.GetUIFile("ui/index.html"); !ok || string(f.Content) != "<h1>Root</h1>" {
		t.Fatalf("expected ui/index.html to normalize to index.html, got ok=%v content=%q", ok, f.Content)
	}
	if f, ok := rt.GetUIFile("ui/assets/app.js"); !ok || string(f.Content) != "console.log('ui');" {
		t.Fatalf("expected ui/assets/app.js to normalize to assets/app.js, got ok=%v content=%q", ok, f.Content)
	}
	if f, ok := rt.GetUIFile("ui/"); !ok || string(f.Content) != "<h1>Root</h1>" {
		t.Fatalf("expected ui/ to normalize to index.html, got ok=%v content=%q", ok, f.Content)
	}
	if _, ok := rt.GetUIFile("assets/missing.js"); ok {
		t.Fatal("expected missing.js to return false")
	}

	for _, bad := range []string{"../secret", "assets/../../secret", `assets\..\secret`, "a/\x00/b"} {
		if _, ok := rt.GetUIFile(bad); ok {
			t.Fatalf("expected traversal path %q to be rejected", bad)
		}
	}
}

func TestServer_PluginUIServeAndSecurityHeaders(t *testing.T) {
	ctx := context.Background()
	wasmBytes := buildTestWasm(t, "package main\nfunc main() {}\n")
	pkgBytes := buildTestURPlugWithUI(t, "ui-demo", wasmBytes, map[string][]byte{
		"index.html":          []byte("<!doctype html><html><body>Plugin UI</body></html>"),
		"assets/panel.js":     []byte("window.parent.postMessage({type:'ready'}, '*');"),
		"assets/style.css":    []byte("body { color: #111; }"),
		"settings/index.html": []byte("<div>Settings Panel</div>"),
	})

	manager := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	t.Cleanup(func() { manager.Close(context.Background()) })

	if err := manager.LoadOrUpdate(ctx, PluginSpec{
		PluginID:     "ui-demo",
		Version:      "1.0.0",
		Enabled:      true,
		PackageBytes: pkgBytes,
	}); err != nil {
		t.Fatalf("LoadOrUpdate: %v", err)
	}

	srv := NewServer(manager, ServerConfig{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	wantCSP := "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'; object-src 'none'; base-uri 'none'; form-action 'none'"
	assertSecurityHeaders := func(t *testing.T, h http.Header) {
		t.Helper()
		if got := h.Get("Content-Security-Policy"); got != wantCSP {
			t.Fatalf("Content-Security-Policy = %q, want %q", got, wantCSP)
		}
		if got := h.Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
			t.Fatalf("Cross-Origin-Resource-Policy = %q, want same-origin", got)
		}
		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := h.Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
		}
	}

	t.Run("GET /_plugin-ui/{plugin_id} serves index.html", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/_plugin-ui/ui-demo", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
		if !strings.Contains(rec.Body.String(), "Plugin UI") {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
	})

	t.Run("GET /_plugin-ui/{plugin_id}/ serves index.html", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/_plugin-ui/ui-demo/", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
		if !strings.Contains(rec.Body.String(), "Plugin UI") {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
	})

	t.Run("GET /_plugin-ui/{plugin_id}/assets/panel.js serves asset and ETag", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/_plugin-ui/ui-demo/assets/panel.js", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
		if !strings.Contains(rec.Body.String(), "postMessage") {
			t.Fatalf("unexpected js body: %q", rec.Body.String())
		}

		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatal("expected ETag header")
		}
		req304 := httptest.NewRequestWithContext(ctx, http.MethodGet, "/_plugin-ui/ui-demo/assets/panel.js", nil)
		req304.Header.Set("If-None-Match", etag)
		rec304 := httptest.NewRecorder()
		srv.ServeHTTP(rec304, req304)
		if rec304.Code != http.StatusNotModified {
			t.Fatalf("status with If-None-Match = %d, want 304", rec304.Code)
		}
		assertSecurityHeaders(t, rec304.Header())
	})

	t.Run("GET directory falls back to subdirectory index.html", func(t *testing.T) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/_plugin-ui/ui-demo/settings/", nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		assertSecurityHeaders(t, rec.Header())
		if !strings.Contains(rec.Body.String(), "Settings Panel") {
			t.Fatalf("unexpected body: %q", rec.Body.String())
		}
	})

	t.Run("missing file and unknown plugin return 404", func(t *testing.T) {
		for _, target := range []string{"/_plugin-ui/ui-demo/missing.js", "/_plugin-ui/unknown/index.html"} {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s: status = %d, want 404", target, rec.Code)
			}
		}
	})

	t.Run("path traversal is rejected with 400", func(t *testing.T) {
		for _, target := range []string{
			"/_plugin-ui/ui-demo/../secret.txt",
			"/_plugin-ui/ui-demo/assets/../../secret.txt",
			"/_plugin-ui/ui-demo/%2e%2e/secret.txt",
		} {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, want 400", target, rec.Code)
			}
		}
	})
}

func TestSanitizePluginHTTPHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	ct := sanitizePluginHTTPHeaders(map[string]string{
		"Content-Type":                "application/xhtml+xml; charset=utf-8",
		"Set-Cookie":                  "a=b",
		"Location":                    "https://evil.example",
		"Access-Control-Allow-Origin": "*",
		"ETag":                        `"v1"`,
	}, rec.Header().Set)

	if ct != "application/octet-stream" {
		t.Fatalf("expected coerced Content-Type=application/octet-stream, got %q", ct)
	}
	if got := rec.Header().Get("Content-Disposition"); got != "attachment" {
		t.Fatalf("expected Content-Disposition=attachment, got %q", got)
	}
	if got := rec.Header().Get("Set-Cookie"); got != "" || rec.Header().Get("Location") != "" || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("forbidden headers leaked: %+v", rec.Header())
	}
	if got := rec.Header().Get("ETag"); got != `"v1"` {
		t.Fatalf("expected allowlisted ETag, got %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected nosniff, got %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("expected sandbox CSP, got %q", got)
	}
}

const namespaceTestPluginSource = `package main

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

//go:wasmexport handle_http
func handleHTTP() int32 {
	var req plugingo.HTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 400})
	}
	if strings.HasPrefix(req.Path, "/api/status/") {
		code, _ := strconv.Atoi(strings.TrimPrefix(req.Path, "/api/status/"))
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: code})
	}
	body, _ := json.Marshal(map[string]any{
		"path":      req.Path,
		"base_path": req.BasePath,
		"query":     req.Query,
		"headers":   req.Headers,
	})
	return plugingo.OutputJSON(plugingo.HTTPResponse{
		Status:  200,
		Headers: map[string]string{"Content-Type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(body),
	})
}

func main() {}
`

func TestServer_PluginNamespaceRoutingHeadersAndStaticSecurity(t *testing.T) {
	ctx := context.Background()
	wasmBytes := buildTestWasm(t, namespaceTestPluginSource)

	manager := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	t.Cleanup(func() { manager.Close(ctx) })

	load := func(id string, routes []RouteSpec) {
		t.Helper()
		manifest := ManifestV2{
			ID:      id,
			Version: "1.0.0",
			Wasm:    WasmConfig{MemoryMaxMB: 32, CallTimeoutMS: 2000, MaxInstances: 1},
			Routes:  routes,
		}
		pkg := buildTestURPlug(t, manifest, wasmBytes, map[string][]byte{
			"index.html": []byte("<h1>" + id + "</h1>"),
			"app.js":     []byte("console.log('" + id + "')"),
		})
		if err := manager.LoadOrUpdate(ctx, PluginSpec{PluginID: id, Version: "1.0.0", Enabled: true, PackageBytes: pkg}); err != nil {
			t.Fatalf("LoadOrUpdate %s: %v", id, err)
		}
	}
	load("ns-demo", []RouteSpec{
		{Path: "/app", Kind: "static", AllowedScriptOrigins: []string{"https://telegram.org", "bad origin;", "https://x.test'"}},
		{Kind: "http"}, // a route without a path (old path_prefix-only row) must be ignored, never match everything
		{Path: "/api", Kind: "http"},
	})
	load("other-demo", []RouteSpec{{Path: "/api", Kind: "http"}})

	srv := NewServer(manager, ServerConfig{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	do := func(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, method, target, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	t.Run("routes exist only inside the plugin namespace", func(t *testing.T) {
		for _, target := range []string{
			"/app/", "/api/echo", "/legacy", "/oauth/authorize", "/mcp", "/tg-app",
			"/_plugin/", "/_plugin/ns-demo-missing/api/echo",
			"/_plugin/Bad_ID/api/echo", "/_plugin/ns-demo/nope",
			// another plugin's id never exposes ns-demo's static route
			"/_plugin/other-demo/app/",
		} {
			if rec := do(http.MethodGet, target, nil); rec.Code != http.StatusNotFound && rec.Code != http.StatusMovedPermanently {
				t.Fatalf("%s: status = %d, want 404", target, rec.Code)
			}
		}
	})

	t.Run("http route receives relative path, base path and only allowlisted headers", func(t *testing.T) {
		rec := do(http.MethodGet, "/_plugin/ns-demo/api/echo?x=1", map[string]string{
			"Cookie":                   "urmail_session=secret",
			"Authorization":            "Bearer stolen",
			"X-Forwarded-For":          "1.2.3.4",
			"X-Forwarded-Host":         "evil.test",
			"X-Urmail-Mailbox-Id":      "999",
			"X-Urmail-Internal-Secret": "s3cret",
			"X-Real-Ip":                "1.2.3.4",
			"Proxy-Authorization":      "Basic abc",
			"Accept":                   "application/json",
			"accept-language":          "zh-CN",
			"User-Agent":               "ua/1",
			"X-Request-Id":             "rid-1",
			"If-None-Match":            `"v1"`,
			"If-Modified-Since":        "Wed, 21 Oct 2015 07:28:00 GMT",
			"Range":                    "bytes=0-9",
			"Origin":                   "https://app.example.test",
			"Referer":                  "https://app.example.test/x",
			"Content-Type":             "application/json",
			"X-Custom-Whatever-Header": "dropped",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var echo struct {
			Path     string            `json:"path"`
			BasePath string            `json:"base_path"`
			Query    string            `json:"query"`
			Headers  map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &echo); err != nil {
			t.Fatalf("decode echo: %v (%s)", err, rec.Body.String())
		}
		if echo.Path != "/api/echo" || echo.BasePath != "/_plugin/ns-demo" || echo.Query != "x=1" {
			t.Fatalf("unexpected path contract: %+v", echo)
		}
		want := []string{"Accept", "Accept-Language", "User-Agent", "X-Request-Id", "If-None-Match", "If-Modified-Since", "Range", "Origin", "Referer", "Content-Type"}
		for _, k := range want {
			if echo.Headers[k] == "" {
				t.Errorf("allowlisted header %s was dropped: %v", k, echo.Headers)
			}
		}
		for k := range echo.Headers {
			switch strings.ToLower(k) {
			case "cookie", "authorization", "proxy-authorization", "x-real-ip", "x-custom-whatever-header":
				t.Errorf("header %s must not be forwarded", k)
			}
			if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") || strings.HasPrefix(strings.ToLower(k), "x-urmail-") {
				t.Errorf("header %s must not be forwarded", k)
			}
		}
	})

	// Low-severity cleanup: the legacy path_prefix key is no longer read. A route
	// that declares no path must be ignored, not treated as a catch-all.
	t.Run("route without a path never matches any request", func(t *testing.T) {
		for _, target := range []string{
			"/_plugin/ns-demo/legacy/deep",
			"/_plugin/ns-demo/",
			"/_plugin/ns-demo",
			"/_plugin/ns-demo/anything/at/all",
		} {
			if rec := do(http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
				t.Fatalf("%s must be 404 (pathless route is ignored), got %d: %s", target, rec.Code, rec.Body.String())
			}
		}
		if _, ok := manager.MatchRoute("ns-demo", "/"); ok {
			t.Fatal("MatchRoute must not match a pathless route for /")
		}
		if _, ok := manager.MatchRoute("ns-demo", ""); ok {
			t.Fatal("MatchRoute must not match a pathless route for an empty path")
		}
	})

	t.Run("legacy path_prefix manifest key is not read", func(t *testing.T) {
		var m ManifestV2
		if err := json.Unmarshal([]byte(`{"id":"x","routes":[{"path_prefix":"/legacy","kind":"http"},{"path":" /ok ","kind":"http"}]}`), &m); err != nil {
			t.Fatal(err)
		}
		if got := m.Routes[0].RelPath(); got != "" {
			t.Fatalf("path_prefix must be ignored, RelPath = %q", got)
		}
		if got := m.Routes[1].RelPath(); got != "/ok" {
			t.Fatalf("path must be trimmed, RelPath = %q", got)
		}
	})

	t.Run("plugin cannot emit invalid http status codes", func(t *testing.T) {
		for _, tc := range []struct {
			target string
			want   int
		}{
			{"/_plugin/ns-demo/api/status/201", 201},
			{"/_plugin/ns-demo/api/status/1", http.StatusBadGateway},
			{"/_plugin/ns-demo/api/status/99", http.StatusBadGateway},
			{"/_plugin/ns-demo/api/status/101", http.StatusBadGateway},
			{"/_plugin/ns-demo/api/status/1000", http.StatusBadGateway},
			{"/_plugin/ns-demo/api/status/-5", http.StatusOK}, // <=0 means "unset"
		} {
			if rec := do(http.MethodGet, tc.target, nil); rec.Code != tc.want {
				t.Fatalf("%s: status = %d, want %d", tc.target, rec.Code, tc.want)
			}
		}
	})

	t.Run("static route sets hardened headers and revalidating cache", func(t *testing.T) {
		wantCSP := "default-src 'self'; script-src 'self' https://telegram.org; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'"
		check := func(t *testing.T, rec *httptest.ResponseRecorder) {
			t.Helper()
			h := rec.Header()
			if got := h.Get("Content-Security-Policy"); got != wantCSP {
				t.Fatalf("CSP = %q, want %q", got, wantCSP)
			}
			if strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors") || strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
				t.Fatalf("CSP must not carry frame-ancestors/sandbox: %q", h.Get("Content-Security-Policy"))
			}
			for k, v := range map[string]string{
				"X-Content-Type-Options":       "nosniff",
				"Referrer-Policy":              "no-referrer",
				"Cross-Origin-Resource-Policy": "same-origin",
				"Cache-Control":                "private, no-cache",
			} {
				if got := h.Get(k); got != v {
					t.Fatalf("%s = %q, want %q", k, got, v)
				}
			}
		}
		rec := do(http.MethodGet, "/_plugin/ns-demo/app/", nil)
		if rec.Code != http.StatusOK || rec.Body.String() != "<h1>ns-demo</h1>" {
			t.Fatalf("static index = (%d, %q)", rec.Code, rec.Body.String())
		}
		check(t, rec)
		etag := rec.Header().Get("ETag")
		if etag == "" {
			t.Fatal("expected ETag on static response")
		}
		rec304 := do(http.MethodGet, "/_plugin/ns-demo/app/app.js", nil)
		if rec304.Code != http.StatusOK {
			t.Fatalf("app.js status = %d", rec304.Code)
		}
		check(t, rec304)
		cond := do(http.MethodGet, "/_plugin/ns-demo/app/app.js", map[string]string{"If-None-Match": rec304.Header().Get("ETag")})
		if cond.Code != http.StatusNotModified {
			t.Fatalf("conditional status = %d, want 304", cond.Code)
		}
		check(t, cond) // 304s carry the security headers too
		if rec := do(http.MethodPost, "/_plugin/ns-demo/app/", nil); rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST to static = %d, want 405", rec.Code)
		}
	})

	t.Run("static CSP without extra origins", func(t *testing.T) {
		if got := staticCSP(nil); !strings.HasPrefix(got, "default-src 'self'; script-src 'self'; style-src") {
			t.Fatalf("unexpected CSP: %q", got)
		}
	})

	t.Run("encoded traversal inside the namespace is rejected", func(t *testing.T) {
		for _, target := range []string{
			"/_plugin/ns-demo/app/%2e%2e/%2e%2e/secret",
			"/_plugin/ns-demo/app/..%5csecret",
		} {
			if rec := do(http.MethodGet, target, nil); rec.Code != http.StatusBadRequest {
				t.Fatalf("%s: status = %d, want 400", target, rec.Code)
			}
		}
	})
}

func TestFlattenHeadersSplitKeepsOutboundResponseHeaders(t *testing.T) {
	// Outbound (host function) response headers still pass through verbatim,
	// including multi-value joins, unlike the inbound request allowlist.
	h := http.Header{}
	h.Add("Set-Cookie", "a=1")
	h.Add("Set-Cookie", "b=2")
	h.Set("Authorization", "kept-for-responses")
	got := flattenHeaders(h)
	if got["Set-Cookie"] != "a=1, b=2" || got["Authorization"] != "kept-for-responses" {
		t.Fatalf("flattenHeaders must not filter outbound response headers: %v", got)
	}
	if flattenPluginRequestHeaders(h) != nil {
		t.Fatalf("request allowlist must drop all of these headers, got %v", flattenPluginRequestHeaders(h))
	}
	if flattenPluginRequestHeaders(nil) != nil {
		t.Fatal("nil headers must map to nil")
	}
}
