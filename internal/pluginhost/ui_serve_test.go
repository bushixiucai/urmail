package pluginhost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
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

	manifestJSON := []byte(`{"schema_version":3,"kind":"plugin","id":"` + pluginID + `","version":"1.0.0","compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","urmail_version":"^1.0.0"},"scopes":[],"events":[],"config_schema":{"type":"object"}}`)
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
