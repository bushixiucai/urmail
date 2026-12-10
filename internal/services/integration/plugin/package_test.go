package plugin

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"testing"
)

func TestPackUnpackAndVerifySignature(t *testing.T) {
	pubB64, privKey, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	manifestRaw := []byte(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, 
		"id": "demo-plugin",
		"name": "Demo Plugin",
		"version": "1.0.0",
		"publisher": "urmail-official",
		"scopes": ["ops:read"],
		"events": ["message.received.v1"],
		"config_schema": { "type": "object", "properties": {} }
	}`)

	archiveBytes, digest, sigB64, err := PackArchive(PackageArchive{
		ManifestRaw: manifestRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
		StaticFiles: map[string][]byte{
			"index.html": []byte("<h1>Hello</h1>"),
		},
		UIFiles: map[string][]byte{
			"index.html": []byte("<div>Plugin UI</div>"),
		},
		I18nFiles: map[string][]byte{
			"en.json":    []byte(`{"hello":"Hello"}`),
			"zh-CN.json": []byte(`{"hello":"你好"}`),
		},
	}, privKey)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if digest == "" || sigB64 == "" {
		t.Fatalf("expected non-empty digest and signature")
	}

	unpacked, err := UnpackArchive(archiveBytes)
	if err != nil {
		t.Fatalf("UnpackArchive: %v", err)
	}
	if unpacked.Digest != digest {
		t.Fatalf("digest mismatch: got %s, want %s", unpacked.Digest, digest)
	}
	if unpacked.Manifest.ID != "demo-plugin" || unpacked.Manifest.Version != "1.0.0" {
		t.Fatalf("unexpected manifest: %+v", unpacked.Manifest)
	}
	if string(unpacked.StaticFiles["index.html"]) != "<h1>Hello</h1>" {
		t.Fatalf("unexpected static file: %q", unpacked.StaticFiles["index.html"])
	}
	if string(unpacked.UIFiles["index.html"]) != "<div>Plugin UI</div>" {
		t.Fatalf("unexpected ui file: %q", unpacked.UIFiles["index.html"])
	}
	if string(unpacked.I18nFiles["en.json"]) != `{"hello":"Hello"}` {
		t.Fatalf("unexpected i18n file: %q", unpacked.I18nFiles["en.json"])
	}

	if err := VerifyArchiveSignature(unpacked, pubB64); err != nil {
		t.Fatalf("VerifyArchiveSignature: %v", err)
	}

	// Tampered content must fail signature verification.
	unpacked.Digest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if err := VerifyArchiveSignature(unpacked, pubB64); !errors.Is(err, ErrPackageSignatureInvalid) {
		t.Fatalf("expected ErrPackageSignatureInvalid for tampered digest, got %v", err)
	}

	// Wrong public key must fail verification.
	otherPub, _, err := GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}
	unpacked.Digest = digest
	if err := VerifyArchiveSignature(unpacked, otherPub); !errors.Is(err, ErrPackageSignatureInvalid) {
		t.Fatalf("expected ErrPackageSignatureInvalid for wrong key, got %v", err)
	}
}

func TestUnpackUnsignedArchive(t *testing.T) {
	manifestRaw := []byte(`{"schema_version": 4, "compatibility": {"core_sdk": "^2.0.0"}, "id":"unsigned-p","version":"0.1.0","scopes":[],"events":[],"config_schema":{}}`)
	archiveBytes, _, sig, err := PackArchive(PackageArchive{
		ManifestRaw: manifestRaw,
		WasmBytes:   []byte("\x00asm\x01\x00\x00\x00"),
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if sig != "" {
		t.Fatalf("expected empty signature, got %q", sig)
	}
	unpacked, err := UnpackArchive(archiveBytes)
	if err != nil {
		t.Fatalf("UnpackArchive: %v", err)
	}
	if err := VerifyArchiveSignature(unpacked, OfficialPublicKeyB64); !errors.Is(err, ErrPackageUnsigned) {
		t.Fatalf("expected ErrPackageUnsigned, got %v", err)
	}
}

func TestOfficialPublicKeyConstantValid(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(OfficialPublicKeyB64)
	if err != nil {
		t.Fatalf("decode OfficialPublicKeyB64: %v", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		t.Fatalf("expected %d bytes, got %d", ed25519.PublicKeySize, len(raw))
	}
}
