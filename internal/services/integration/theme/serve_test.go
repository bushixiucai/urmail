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
		"img-src 'self' data: blob: https:",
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
		ThemeType:     ThemeTypeTheme,
		ID:            "nordic-theme",
		Name:          "Nordic Theme",
		Version:       "1.0.0",
		Publisher:     "acme",
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
		Stylesheets: []string{"assets/theme.css"},
	}
	previewBytes := []byte("\x89PNG\r\n\x1a\npreviewdata")
	rawV1, _, _, err := PackThemeArchive(ThemeArchive{
		Manifest: manifest,
		AssetFiles: map[string][]byte{
			"theme.css":         []byte("body { color: #111; }"),
			"fonts/inter.woff2": []byte("woff2font"),
			"images/logo.png":   []byte("\x89PNG\r\n\x1a\nlogo"),
		},
		DistFiles: map[string][]byte{
			"legacy.css": []byte(":root { --legacy: 1; }"),
		},
		TokensJSON: []byte(`{"light":{"--bg":"#fff"},"dark":{"--bg":"#111"}}`),
		PreviewPNG: previewBytes,
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive v1: %v", err)
	}

	svc := NewService(store)
	if _, err := svc.InstallPackage(ctx, rawV1, true); err != nil {
		t.Fatalf("InstallPackage v1: %v", err)
	}

	t.Run("lists declared stylesheets and tokens via cache", func(t *testing.T) {
		sheets, err := svc.ListThemeStylesheets(ctx, "nordic-theme", "1.0.0")
		if err != nil {
			t.Fatalf("ListThemeStylesheets: %v", err)
		}
		if len(sheets) != 1 || sheets[0] != "assets/theme.css" {
			t.Fatalf("unexpected stylesheets: %v", sheets)
		}
		toks, err := svc.LoadThemeTokensJSON(ctx, "nordic-theme", "1.0.0")
		if err != nil || !strings.Contains(string(toks), `"--bg":"#fff"`) {
			t.Fatalf("LoadThemeTokensJSON = %q, err=%v", string(toks), err)
		}
	})

	t.Run("resolves static assets with MIME type and ETag", func(t *testing.T) {
		css, cssCT, etag, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", "theme.css")
		if err != nil {
			t.Fatalf("LoadThemeAsset css: %v", err)
		}
		if string(css) != "body { color: #111; }" || !strings.HasPrefix(cssCT, "text/css") {
			t.Fatalf("unexpected css response: %q / %q", string(css), cssCT)
		}
		sum := sha256.Sum256(css)
		wantETag := `"` + hex.EncodeToString(sum[:16]) + `"`
		if etag != wantETag {
			t.Fatalf("etag = %q, want %q", etag, wantETag)
		}

		font, fontCT, _, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", "/assets/fonts/inter.woff2")
		if err != nil {
			t.Fatalf("LoadThemeAsset font: %v", err)
		}
		if string(font) != "woff2font" || fontCT != "font/woff2" {
			t.Fatalf("unexpected font response: %q / %q", string(font), fontCT)
		}

		legacyCSS, legacyCT, _, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", "dist/legacy.css")
		if err != nil {
			t.Fatalf("LoadThemeAsset legacy css: %v", err)
		}
		if string(legacyCSS) != ":root { --legacy: 1; }" || !strings.HasPrefix(legacyCT, "text/css") {
			t.Fatalf("unexpected legacy css response: %q / %q", string(legacyCSS), legacyCT)
		}
	})

	t.Run("rejects path traversal, empty path, and missing assets", func(t *testing.T) {
		for _, bad := range []string{"", "/", "../secret.txt", "assets/../../etc/passwd", "%2e%2e/secret.txt", "assets\\theme.css", "a\x00b"} {
			if _, _, _, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", bad); !errors.Is(err, ErrInvalidAssetPath) {
				t.Fatalf("LoadThemeAsset(%q) expected ErrInvalidAssetPath, got %v", bad, err)
			}
		}
		if _, _, _, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", "assets/missing.css"); !errors.Is(err, ErrAssetNotFound) {
			t.Fatalf("expected ErrAssetNotFound for missing.css, got %v", err)
		}
	})

	t.Run("loads preview.png and handles empty version fallback", func(t *testing.T) {
		got, err := svc.LoadThemePreviewPNG(ctx, "nordic-theme", "")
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
	})

	t.Run("caches unpacked assets by (themeID, version, digest) and refreshes on new digest", func(t *testing.T) {
		// Mutate package bytes in store with the SAME digest vs NEW digest to prove cache keying.
		pkgRec, err := store.GetThemePackage(ctx, "nordic-theme", "1.0.0")
		if err != nil {
			t.Fatalf("GetThemePackage: %v", err)
		}
		// Corrupt stored bytes while keeping old digest -> cache hit still serves unpacked entry.
		pkgCorrupt := pkgRec
		pkgCorrupt.PackageBytes = []byte("not-a-tar-gz")
		if _, err := store.SaveThemePackage(ctx, pkgCorrupt, "1.0.0"); err != nil {
			t.Fatalf("SaveThemePackage corrupt: %v", err)
		}
		cachedCSS, _, _, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", "assets/theme.css")
		if err != nil || string(cachedCSS) != "body { color: #111; }" {
			t.Fatalf("expected cache hit on matching (themeID, version, digest), got %q err=%v", string(cachedCSS), err)
		}

		// Now save valid new content with a NEW digest under same (themeID, version) -> cache miss loads new bytes.
		rawV1Updated, newDigest, _, err := PackThemeArchive(ThemeArchive{
			Manifest: manifest,
			AssetFiles: map[string][]byte{
				"theme.css": []byte("body { color: #222; }"),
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
		newCSS, _, _, err := svc.LoadThemeAsset(ctx, "nordic-theme", "1.0.0", "assets/theme.css")
		if err != nil || string(newCSS) != "body { color: #222; }" {
			t.Fatalf("expected updated asset for new digest, got %q err=%v", string(newCSS), err)
		}
		if _, err := svc.LoadThemePreviewPNG(ctx, "nordic-theme", "1.0.0"); !errors.Is(err, ErrAssetNotFound) {
			t.Fatalf("expected ErrAssetNotFound when updated package has no preview.png, got %v", err)
		}
	})

	_ = buildTestAppThemeArchive
}

func TestLoadThemeI18nAndFilterCoreKeys(t *testing.T) {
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
		ThemeType:     ThemeTypeSkin,
		ID:            "frost",
		Name:          "Frost",
		Version:       "1.0.0",
		Publisher:     "acme",
		Compatibility: &ThemeCompatibilityManifest{
			WebmailAPI:    "^1.0.0",
			UrmailVersion: "^1.0.0",
		},
	}
	rawPkg, _, _, err := PackThemeArchive(ThemeArchive{
		Manifest: manifest,
		DistFiles: map[string][]byte{
			"theme.css": []byte(":root { --bg: #fff; }"),
		},
		I18nFiles: map[string][]byte{
			"zh-CN.json": []byte(`{"theme.frost.name":"极简霜白","status.active":"HACKED"}`),
			"en.json":    []byte(`{"theme.frost.name":"Frost","theme.frost.description":"Clean light skin"}`),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}

	svc := NewService(store)
	svc.SetCoreVersion("1.0.0")
	if _, err := svc.InstallPackage(ctx, rawPkg, false); err != nil {
		t.Fatalf("InstallPackage: %v", err)
	}

	dicts, err := svc.LoadThemeI18n(ctx, "frost")
	if err != nil {
		t.Fatalf("LoadThemeI18n: %v", err)
	}
	if dicts["zh-CN.json"]["theme.frost.name"] != "极简霜白" {
		t.Fatalf("unexpected zh-CN theme.frost.name: %q", dicts["zh-CN.json"]["theme.frost.name"])
	}
	if _, leaked := dicts["zh-CN.json"]["status.active"]; leaked {
		t.Fatalf("expected non-theme.* key to be filtered out")
	}
	if dicts["en.json"]["theme.frost.description"] != "Clean light skin" {
		t.Fatalf("unexpected en theme.frost.description: %q", dicts["en.json"]["theme.frost.description"])
	}

	extracted := ExtractThemeI18nFromArchive(rawPkg)
	if _, leaked := extracted["zh-CN.json"]["status.active"]; leaked {
		t.Fatalf("ExtractThemeI18nFromArchive must filter non-theme.* keys")
	}
}
