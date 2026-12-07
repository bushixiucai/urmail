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
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "app",
		"id": "nordic-clean",
		"name": "Nordic Clean",
		"version": "1.0.0",
		"publisher": "urmail-official",
		"compatibility": {
			"webmail_api": "^1.0.0",
			"theme_sdk": "^1.0.0"
		},
		"entry": "dist/index.html"
	}`)

	archiveBytes, digest, sigB64, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		DistFiles: map[string][]byte{
			"index.html":    []byte("<!doctype html><html><script src='/assets/app.js'></script></html>"),
			"assets/app.js": []byte("console.log('app theme');"),
		},
		TokensJSON: []byte(`{"primary":"#2563eb"}`),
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
	if unpacked.Manifest.ID != "nordic-clean" || unpacked.Manifest.ThemeType != ThemeTypeApp {
		t.Fatalf("unexpected manifest: %+v", unpacked.Manifest)
	}
	if string(unpacked.TokensJSON) != `{"primary":"#2563eb"}` {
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
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "safe-skin",
		"version": "1.0.0",
		"compatibility": { "webmail_api": "^1.0.0" }
	}`)

	// Valid skin theme with CSS/image/font assets, tokens.json, preview.png succeeds.
	validBytes, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: skinManifest,
		TokensJSON:  []byte(`{"bg":"#fff"}`),
		PreviewPNG:  []byte("\x89PNG\r\n\x1a\n"),
		DistFiles: map[string][]byte{
			"theme.css":        []byte(":root { --bg: #fff; }"),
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
		".mjs":         {"assets/evil.mjs": []byte("export default 1;")},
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
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "unsigned-skin",
		"version": "1.0.0",
		"compatibility": { "webmail_api": "^1.0.0" }
	}`)
	archiveBytes, _, sig, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: manifestRaw,
		TokensJSON:  []byte(`{"bg":"#000"}`),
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
