package theme

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"testing"
)

func TestPackUnpackAndVerifyThemeSignature(t *testing.T) {
	pubB64, privKey, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	manifestRaw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "nordic-clean",
		"name": "Nordic Clean",
		"version": "1.0.0",
		"publisher": "urmail-official",
		"compatibility": {
			"webmail_api": "^1.0.0"
		},
		"stylesheets": ["assets/theme.css"]
	}`)

	archiveBytes, digest, sigB64, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		AssetFiles: map[string][]byte{
			"theme.css":         []byte("[data-urmail-skin=\"active\"] { background: #fff; }"),
			"fonts/inter.woff2": []byte("wOF2data"),
			"images/bg.png":     []byte("\x89PNG\r\n\x1a\n"),
		},
		DistFiles: map[string][]byte{
			"legacy.css": []byte("[data-urmail-skin=\"active\"] { --legacy: 1; }"),
		},
		TokensJSON: []byte(`{"light":{"--brand-primary":"#2563eb"},"dark":{}}`),
		PreviewPNG: []byte("\x89PNG\r\n\x1a\n"),
	}, privKey)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	if digest == "" || sigB64 == "" {
		t.Fatal("expected non-empty digest and signature")
	}

	unpacked, err := UnpackThemeArchive(archiveBytes)
	if err != nil {
		t.Fatalf("UnpackThemeArchive: %v", err)
	}
	if unpacked.Digest != digest {
		t.Fatalf("digest mismatch: got %s, want %s", unpacked.Digest, digest)
	}
	if unpacked.Manifest.ID != "nordic-clean" {
		t.Fatalf("unexpected manifest: %+v", unpacked.Manifest)
	}
	if string(unpacked.AssetFiles["theme.css"]) != "[data-urmail-skin=\"active\"] { background: #fff; }" {
		t.Fatalf("unexpected asset theme.css: %q", unpacked.AssetFiles["theme.css"])
	}
	if string(unpacked.DistFiles["legacy.css"]) != "[data-urmail-skin=\"active\"] { --legacy: 1; }" {
		t.Fatalf("unexpected dist legacy.css: %q", unpacked.DistFiles["legacy.css"])
	}
	if string(unpacked.TokensJSON) != `{"light":{"--brand-primary":"#2563eb"},"dark":{}}` {
		t.Fatalf("unexpected tokens.json: %q", unpacked.TokensJSON)
	}
	if len(unpacked.PreviewPNG) == 0 {
		t.Fatal("expected non-empty preview.png")
	}
	if err := VerifyThemeSignature(unpacked, pubB64); err != nil {
		t.Fatalf("VerifyThemeSignature: %v", err)
	}

	// Tampered digest fails verification.
	unpacked.Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if err := VerifyThemeSignature(unpacked, pubB64); !errors.Is(err, ErrPackageSignatureInvalid) {
		t.Fatalf("expected ErrPackageSignatureInvalid for tampered digest, got %v", err)
	}

	// Wrong public key fails verification.
	otherPub, _, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	unpacked.Digest = digest
	if err := VerifyThemeSignature(unpacked, otherPub); !errors.Is(err, ErrPackageSignatureInvalid) {
		t.Fatalf("expected ErrPackageSignatureInvalid for wrong key, got %v", err)
	}
}

func TestSkinSecurityRedline_PackAndUnpack(t *testing.T) {
	skinManifest := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "safe-skin",
		"version": "1.0.0",
		"compatibility": { "webmail_api": "^1.0.0" }
	}`)

	// Valid skin theme with CSS/image/font assets, tokens.json, preview.png succeeds.
	validBytes, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: skinManifest,
		TokensJSON:  []byte(`{"light":{"--um-ground":"#fff"},"dark":{}}`),
		PreviewPNG:  []byte("\x89PNG\r\n\x1a\n"),
		DistFiles: map[string][]byte{
			"theme.css":        []byte("[data-urmail-skin=\"active\"] { --bg: #fff; }"),
			"assets/logo.png":  []byte("\x89PNG\r\n\x1a\n"),
			"fonts/inter.woff": []byte("wOFF"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("expected valid skin archive to pack: %v", err)
	}
	if _, err := UnpackThemeArchive(validBytes); err != nil {
		t.Fatalf("expected valid skin archive to unpack: %v", err)
	}

	forbiddenCases := map[string]map[string][]byte{
		".js":          {"evil.js": []byte("alert(1)")},
		".cjs":         {"evil.cjs": []byte("module.exports = 1;")},
		".wasm":        {"mod.wasm": []byte("\x00asm\x01\x00\x00\x00")},
		"svg <script>": {"logo.svg": []byte(`<svg><SCRIPT>alert(1)</SCRIPT></svg>`)},
		"css <script>": {"theme.css": []byte(`body{} <script>alert(1)</script>`)},
		"html":         {"index.html": []byte(`<div>hi</div>`)},
	}

	for name, distFiles := range forbiddenCases {
		t.Run("pack rejects "+name, func(t *testing.T) {
			_, _, _, err := PackThemeArchive(ThemeArchive{
				ManifestRaw: skinManifest,
				DistFiles:   distFiles,
			}, nil)
			if !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("PackThemeArchive %s: expected ErrInvalidPackage, got %v", name, err)
			}
		})

		t.Run("unpack rejects "+name, func(t *testing.T) {
			rawTar := buildRawThemeTarGz(t, map[string][]byte{
				"manifest.json": skinManifest,
			}, distFiles)
			_, err := UnpackThemeArchive(rawTar)
			if !errors.Is(err, ErrInvalidPackage) {
				t.Fatalf("UnpackThemeArchive %s: expected ErrInvalidPackage, got %v", name, err)
			}
		})
	}

	t.Run("unpack rejects unexpected top-level file", func(t *testing.T) {
		rawTar := buildRawThemeTarGz(t, map[string][]byte{
			"manifest.json": skinManifest,
			"plugin.wasm":   []byte("\x00asm"),
		}, nil)
		if _, err := UnpackThemeArchive(rawTar); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("expected ErrInvalidPackage for unexpected top-level entry, got %v", err)
		}
	})
}

func TestVerifyThemeSignatureUnsignedAndOfficialKey(t *testing.T) {
	manifestRaw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "unsigned-skin",
		"version": "1.0.0",
		"compatibility": { "webmail_api": "^1.0.0" }
	}`)
	archiveBytes, _, sig, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		TokensJSON:  []byte(`{"light":{"--um-ground":"#000"},"dark":{}}`),
	}, nil)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	if sig != "" {
		t.Fatalf("expected empty signature, got %q", sig)
	}
	unpacked, err := UnpackThemeArchive(archiveBytes)
	if err != nil {
		t.Fatalf("UnpackThemeArchive: %v", err)
	}
	if err := VerifyThemeSignature(unpacked, OfficialPublicKeyB64); !errors.Is(err, ErrPackageUnsigned) {
		t.Fatalf("expected ErrPackageUnsigned, got %v", err)
	}

	raw, err := base64.StdEncoding.DecodeString(OfficialPublicKeyB64)
	if err != nil {
		t.Fatalf("decode OfficialPublicKeyB64: %v", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		t.Fatalf("expected %d bytes, got %d", ed25519.PublicKeySize, len(raw))
	}
}

func TestCompleteThemeRejectsScriptsAndWasm(t *testing.T) {
	manifestRaw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "no-scripts",
		"version": "1.0.0",
		"compatibility": {"webmail_api": "^1.0.0"}
	}`)

	for _, tc := range []struct {
		name string
		path string
		data []byte
	}{
		{name: "js", path: "assets/evil.js", data: []byte("alert(1)")},
		{name: "mjs", path: "assets/evil.mjs", data: []byte("export default 1")},
		{name: "cjs", path: "dist/evil.cjs", data: []byte("module.exports = 1")},
		{name: "wasm", path: "assets/evil.wasm", data: []byte("\x00asm")},
		{name: "script tag in css", path: "assets/evil.css", data: []byte("/* <script>alert(1)</script> */")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildRawThemeTarGz(t, map[string][]byte{
				"manifest.json": manifestRaw,
				tc.path:         tc.data,
			}, nil)
			if _, err := UnpackThemeArchive(raw); !errors.Is(err, ErrSkinScriptForbidden) {
				t.Fatalf("expected ErrSkinScriptForbidden for %s, got %v", tc.name, err)
			}
		})
	}
}

func buildRawThemeTarGz(t *testing.T, rootEntries, distEntries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	writeOne := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("write header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write body %s: %v", name, err)
		}
	}
	for k, v := range rootEntries {
		writeOne(k, v)
	}
	for k, v := range distEntries {
		writeOne("dist/"+k, v)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func TestPackUnpackThemeI18nFiles(t *testing.T) {
	manifestRaw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"id": "frost",
		"name": "Frost",
		"version": "1.0.0",
		"compatibility": { "webmail_api": "^1.0.0" }
	}`)

	archiveBytes, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		DistFiles: map[string][]byte{
			"theme.css": []byte("[data-urmail-skin=\"active\"] { --bg: #f8fafc; }"),
		},
		I18nFiles: map[string][]byte{
			"en.json":    []byte(`{"theme.frost.name":"Frost"}`),
			"zh-CN.json": []byte(`{"theme.frost.name":"极简霜白"}`),
		},
	}, nil)
	if err != nil {
		t.Fatalf("PackThemeArchive with i18n: %v", err)
	}

	unpacked, err := UnpackThemeArchive(archiveBytes)
	if err != nil {
		t.Fatalf("UnpackThemeArchive: %v", err)
	}
	if string(unpacked.I18nFiles["en.json"]) != `{"theme.frost.name":"Frost"}` {
		t.Fatalf("unexpected en.json: %q", unpacked.I18nFiles["en.json"])
	}
	if string(unpacked.I18nFiles["zh-CN.json"]) != `{"theme.frost.name":"极简霜白"}` {
		t.Fatalf("unexpected zh-CN.json: %q", unpacked.I18nFiles["zh-CN.json"])
	}

	if _, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		I18nFiles: map[string][]byte{
			"en.txt": []byte("invalid"),
		},
	}, nil); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("expected ErrInvalidPackage for non-json i18n file, got %v", err)
	}
}

func TestThemePackageEnforcesCSSGlobalNamespace(t *testing.T) {
	manifestRaw := []byte(`{"schema_version":2,"kind":"theme","id":"nordic-clean","name":"Nordic Clean","version":"1.0.0","publisher":"urmail-official","compatibility":{"webmail_api":"^1.0.0"},"stylesheets":["assets/theme.css"]}`)
	const scope = `[data-urmail-skin="active"] a { animation: %s 1s }`
	bad := []byte(scope + ` @keyframes spin { from { opacity: 0 } to { opacity: 1 } }`)
	good := []byte(scope + ` @keyframes nordic-clean-spin { from { opacity: 0 } to { opacity: 1 } }`)

	// Install-time packing rejects the unprefixed name and accepts the prefixed one.
	_, _, _, err := PackThemeArchive(ThemeArchive{ManifestRaw: manifestRaw, AssetFiles: map[string][]byte{"theme.css": bad}}, nil)
	if !errors.Is(err, ErrThemeCSS) {
		t.Fatalf("expected ErrThemeCSS for unprefixed @keyframes, got %v", err)
	}
	raw, _, _, err := PackThemeArchive(ThemeArchive{ManifestRaw: manifestRaw, AssetFiles: map[string][]byte{"theme.css": good}}, nil)
	if err != nil {
		t.Fatalf("prefixed @keyframes must be accepted: %v", err)
	}
	if _, err := UnpackThemeArchive(raw); err != nil {
		t.Fatalf("unpack of prefixed package: %v", err)
	}

	// A hand-built archive that bypasses PackThemeArchive is caught on unpack.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range map[string][]byte{"manifest.json": manifestRaw, "assets/theme.css": bad} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := UnpackThemeArchive(buf.Bytes()); !errors.Is(err, ErrThemeCSS) {
		t.Fatalf("unpack must reject unprefixed @keyframes, got %v", err)
	}
}
