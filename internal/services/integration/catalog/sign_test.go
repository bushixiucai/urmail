package catalog

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

func TestSignAndVerifyIndex(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	rawIndex := []byte(`{"schema_version":1,"publisher":"urmail-official","plugins":[{"id":"telegram-bot","name":"Telegram Bot","kind":"plugin","publisher":"urmail-official"}]}`)

	sigB64, err := SignIndex(rawIndex, priv)
	if err != nil {
		t.Fatalf("SignIndex: %v", err)
	}
	if sigB64 == "" {
		t.Fatal("expected non-empty signature")
	}

	if err := VerifyIndex(rawIndex, sigB64, pubB64); err != nil {
		t.Fatalf("VerifyIndex valid: %v", err)
	}

	// Tampered index must be rejected.
	tampered := []byte(`{"schema_version":1,"publisher":"urmail-official","plugins":[{"id":"evil-plugin","name":"Telegram Bot","kind":"plugin","publisher":"urmail-official"}]}`)
	if err := VerifyIndex(tampered, sigB64, pubB64); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for tampered index, got %v", err)
	}

	// Wrong public key must be rejected.
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate other keypair: %v", err)
	}
	otherPubB64 := base64.StdEncoding.EncodeToString(otherPub)
	if err := VerifyIndex(rawIndex, sigB64, otherPubB64); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for wrong key, got %v", err)
	}
}

func TestSignAndVerifyIndexErrors(t *testing.T) {
	if _, err := SignIndex([]byte("{}"), ed25519.PrivateKey("short")); !errors.Is(err, ErrInvalidPrivateKey) {
		t.Fatalf("expected ErrInvalidPrivateKey, got %v", err)
	}
	if err := VerifyIndex([]byte("{}"), "sig", "not-valid-key"); !errors.Is(err, ErrInvalidPublicKey) {
		t.Fatalf("expected ErrInvalidPublicKey, got %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate keypair: %v", err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	if err := VerifyIndex([]byte("{}"), "not-valid-sig", pubB64); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}
}
