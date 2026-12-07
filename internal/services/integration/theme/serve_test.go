package theme

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func buildTestAppThemeArchive(t *testing.T, id, version, entry string, distFiles map[string][]byte, previewPNG []byte) ([]byte, string) {
	t.Helper()
	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	_ = pubB64
	if entry == "" {
		entry = "dist/index.html"
	}
	manifest := ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     ThemeTypeApp,
		ID:            id,
		Name:          "Test App Theme",
		Version:       version,
		Publisher:     OfficialPublisher,
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
		Entry:         entry,
		CSPConnectSrc: []string{"https://cdn.example.test"},
	}
	raw, digest, _, err := PackThemeArchive(ThemeArchive{
		Manifest:   manifest,
		DistFiles:  distFiles,
		PreviewPNG: previewPNG,
		TokensJSON: []byte(`{"--accent":"#112233"}`),
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	return raw, digest
}

func TestBuildAppThemeCSP(t *testing.T) {
	m := ThemeManifest{
		CSPConnectSrc: []string{"https://api.example.test", "javascript:alert(1)", "*"},
	}
	csp := BuildAppThemeCSP(m)
	if strings.Contains(csp, "unsafe-eval") {
		t.Fatalf("CSP must forbid unsafe-eval: %s", csp)
	}
	for _, want := range []string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:",
		"font-src 'self' data:",
		"connect-src 'self' https://api.example.test;",
		"frame-src 'self'",
		"object-src 'none'",
		"base-uri 'self'",
	} {
		if !strings.Contains(csp, want) {
			t.Fatalf("expected CSP to contain %q, got %s", want, csp)
		}
	}
	if strings.Contains(csp, "javascript:") {
		t.Fatalf("CSP must not contain invalid origin: %s", csp)
	}
}

func TestLoadThemeAssetAndPreviewPNG(t *testing.T) {
	ctx := context.Background()
	store := newMemoryThemeStore()
	pubB64, priv, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	store.trustedPublishers["acme"] = TrustedPublisherRecord{
		Publisher:    "acme",
		PublicKeyB64: pubB64,
	}

	manifest := ThemeManifest{
		SchemaVersion: 1,
		Kind:          "theme",
		ThemeType:     ThemeTypeApp,
		ID:            "nordic-app",
		Name:          "Nordic App",
		Version:       "1.0.0",
		Publisher:     "acme",
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
		Entry: "dist/app.html",
	}
	previewBytes := []byte("\x89PNG\r\n\x1a\npreviewdata")
	rawV1, _, _, err := PackThemeArchive(ThemeArchive{
		Manifest: manifest,
		DistFiles: map[string][]byte{
			"app.html":       []byte("<!doctype html><html><body>Nordic v1</body></html>"),
			"assets/main.js": []byte("console.log('v1');"),
			"assets/app.css": []byte("body { color: #111; }"),
		},
		PreviewPNG: previewBytes,
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive v1: %v", err)
	}

	svc := NewService(store)
	if _, err := svc.InstallPackage(ctx, rawV1, false); err != nil {
		t.Fatalf("InstallPackage v1: %v", err)
	}

	t.Run("resolves empty, root, and extensionless SPA routes to manifest entry", func(t *testing.T) {
		for _, p := range []string{"", "/", "/login", "inbox", "settings/filters"} {
			content, ct, etag, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", p)
			if err != nil {
				t.Fatalf("LoadThemeAsset(%q) error: %v", p, err)
			}
			if string(content) != "<!doctype html><html><body>Nordic v1</body></html>" {
				t.Fatalf("LoadThemeAsset(%q) content = %q", p, string(content))
			}
			if !strings.HasPrefix(ct, "text/html") {
				t.Fatalf("LoadThemeAsset(%q) contentType = %q", p, ct)
			}
			if etag == "" {
				t.Fatalf("LoadThemeAsset(%q) returned empty etag", p)
			}
		}
	})

	t.Run("resolves static assets with MIME type and ETag", func(t *testing.T) {
		js, ct, etag, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", "/assets/main.js")
		if err != nil {
			t.Fatalf("LoadThemeAsset js: %v", err)
		}
		if string(js) != "console.log('v1');" {
			t.Fatalf("unexpected js: %q", string(js))
		}
		if !strings.Contains(ct, "javascript") {
			t.Fatalf("unexpected js contentType: %q", ct)
		}
		sum := sha256.Sum256(js)
		wantETag := `"` + hex.EncodeToString(sum[:16]) + `"`
		if etag != wantETag {
			t.Fatalf("etag = %q, want %q", etag, wantETag)
		}

		css, cssCT, _, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", "dist/assets/app.css")
		if err != nil {
			t.Fatalf("LoadThemeAsset css: %v", err)
		}
		if string(css) != "body { color: #111; }" || !strings.HasPrefix(cssCT, "text/css") {
			t.Fatalf("unexpected css response: %q / %q", string(css), cssCT)
		}
	})

	t.Run("rejects path traversal and missing extensioned assets", func(t *testing.T) {
		for _, bad := range []string{"../secret.txt", "assets/../../etc/passwd", "%2e%2e/secret.txt", "assets\\main.js", "a\x00b"} {
			if _, _, _, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", bad); !errors.Is(err, ErrInvalidAssetPath) {
				t.Fatalf("LoadThemeAsset(%q) expected ErrInvalidAssetPath, got %v", bad, err)
			}
		}
		if _, _, _, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", "assets/missing.js"); !errors.Is(err, ErrAssetNotFound) {
			t.Fatalf("expected ErrAssetNotFound for missing.js, got %v", err)
		}
	})

	t.Run("loads preview.png and handles empty version fallback", func(t *testing.T) {
		got, err := svc.LoadThemePreviewPNG(ctx, "nordic-app", "")
		if err != nil {
			t.Fatalf("LoadThemePreviewPNG: %v", err)
		}
		if string(got) != string(previewBytes) {
			t.Fatalf("preview bytes mismatch: %q", string(got))
		}
		vellumPreview, err := svc.LoadThemePreviewPNG(ctx, BuiltinVellumID, "1.0.0")
		if err != nil {
			t.Fatalf("LoadThemePreviewPNG(%q): %v", BuiltinVellumID, err)
		}
		if http.DetectContentType(vellumPreview) != "image/png" {
			t.Fatalf("expected image/png for %q, got %s", BuiltinVellumID, http.DetectContentType(vellumPreview))
		}
		frostPreview, err := svc.LoadThemePreviewPNG(ctx, BuiltinFrostID, "1.0.0")
		if err != nil {
			t.Fatalf("LoadThemePreviewPNG(%q): %v", BuiltinFrostID, err)
		}
		if http.DetectContentType(frostPreview) != "image/png" {
			t.Fatalf("expected image/png for %q, got %s", BuiltinFrostID, http.DetectContentType(frostPreview))
		}
	})

	t.Run("caches unpacked dist by (themeID, version, digest) and refreshes on new digest", func(t *testing.T) {
		// Mutate package bytes in store with the SAME digest vs NEW digest to prove cache keying.
		pkgRec, err := store.GetThemePackage(ctx, "nordic-app", "1.0.0")
		if err != nil {
			t.Fatalf("GetThemePackage: %v", err)
		}
		// Corrupt stored bytes while keeping old digest -> cache hit still serves unpacked entry.
		pkgCorrupt := pkgRec
		pkgCorrupt.PackageBytes = []byte("not-a-tar-gz")
		if _, err := store.SaveThemePackage(ctx, pkgCorrupt, "1.0.0"); err != nil {
			t.Fatalf("SaveThemePackage corrupt: %v", err)
		}
		cachedJS, _, _, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", "assets/main.js")
		if err != nil || string(cachedJS) != "console.log('v1');" {
			t.Fatalf("expected cache hit on matching (themeID, version, digest), got %q err=%v", string(cachedJS), err)
		}

		// Now save valid new content with a NEW digest under same (themeID, version) -> cache miss loads new bytes.
		rawV1Updated, newDigest, _, err := PackThemeArchive(ThemeArchive{
			Manifest: manifest,
			DistFiles: map[string][]byte{
				"app.html":       []byte("<!doctype html><html><body>Nordic v1-updated</body></html>"),
				"assets/main.js": []byte("console.log('v1-updated');"),
			},
		}, priv)
		if err != nil {
			t.Fatalf("PackThemeArchive updated: %v", err)
		}
		pkgUpdated := pkgRec
		pkgUpdated.Digest = newDigest
		pkgUpdated.PackageBytes = rawV1Updated
		if _, err := store.SaveThemePackage(ctx, pkgUpdated, "1.0.0"); err != nil {
			t.Fatalf("SaveThemePackage updated: %v", err)
		}
		newJS, _, _, err := svc.LoadThemeAsset(ctx, "nordic-app", "1.0.0", "assets/main.js")
		if err != nil || string(newJS) != "console.log('v1-updated');" {
			t.Fatalf("expected updated asset for new digest, got %q err=%v", string(newJS), err)
		}
		if _, err := svc.LoadThemePreviewPNG(ctx, "nordic-app", "1.0.0"); !errors.Is(err, ErrAssetNotFound) {
			t.Fatalf("expected ErrAssetNotFound when updated package has no preview.png, got %v", err)
		}
	})

	_ = buildTestAppThemeArchive
}
