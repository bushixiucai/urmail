package plugin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestEncryptDecryptPluginConfig(t *testing.T) {
	pepper := "super-secret-pepper-value"
	plain := json.RawMessage(`{"bot_token":"123:abc","mode":"webhook"}`)

	sealed, err := EncryptPluginConfig(pepper, plain)
	if err != nil {
		t.Fatalf("EncryptPluginConfig: %v", err)
	}
	if sealed == "" {
		t.Fatal("expected non-empty ciphertext")
	}

	decrypted, err := DecryptPluginConfig(pepper, sealed)
	if err != nil {
		t.Fatalf("DecryptPluginConfig: %v", err)
	}
	var got, want map[string]any
	if err := json.Unmarshal(decrypted, &got); err != nil {
		t.Fatalf("unmarshal decrypted: %v", err)
	}
	if err := json.Unmarshal(plain, &want); err != nil {
		t.Fatalf("unmarshal plain: %v", err)
	}
	if got["bot_token"] != want["bot_token"] || got["mode"] != want["mode"] {
		t.Fatalf("decrypted mismatch: got %v, want %v", got, want)
	}

	// Empty ciphertext decrypts to {}.
	empty, err := DecryptPluginConfig(pepper, "")
	if err != nil || string(empty) != `{}` {
		t.Fatalf("expected {}, got %s (err=%v)", empty, err)
	}

	// Wrong pepper fails.
	if _, err := DecryptPluginConfig("wrong-pepper", sealed); !errors.Is(err, ErrDecryptConfigFailed) {
		t.Fatalf("expected ErrDecryptConfigFailed, got %v", err)
	}
}

func TestDecryptPluginConfigLegacyFallback(t *testing.T) {
	pepper := "legacy-pepper-value"
	plain := json.RawMessage(`{"api_key":"sk-legacy","mode":"imap"}`)

	legacyKey := sha256.Sum256([]byte(pepper))
	block, err := aes.NewCipher(legacyKey[:])
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("NewGCM: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatalf("rand nonce: %v", err)
	}
	sealed := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, nil))

	got, err := DecryptPluginConfig(pepper, sealed)
	if err != nil {
		t.Fatalf("DecryptPluginConfig legacy fallback failed: %v", err)
	}
	var gotMap map[string]any
	if err := json.Unmarshal(got, &gotMap); err != nil {
		t.Fatalf("unmarshal decrypted: %v", err)
	}
	if gotMap["api_key"] != "sk-legacy" {
		t.Fatalf("api_key = %v, want sk-legacy", gotMap["api_key"])
	}
	if _, err := DecryptPluginConfig("wrong-pepper", sealed); !errors.Is(err, ErrDecryptConfigFailed) {
		t.Fatalf("expected ErrDecryptConfigFailed for wrong pepper, got %v", err)
	}
}

func TestMaskAndMergeConfigSecrets(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"bot_token": { "type": "string", "format": "password" },
			"mode": { "type": "string" },
			"auth": {
				"type": "object",
				"properties": {
					"client_secret": { "type": "string", "format": "password" }
				}
			}
		}
	}`)
	existing := json.RawMessage(`{"bot_token":"secret-1","mode":"webhook","auth":{"client_secret":"secret-2"}}`)

	masked, configured, err := MaskConfigSecrets(schema, existing)
	if err != nil {
		t.Fatalf("MaskConfigSecrets: %v", err)
	}
	if !configured["bot_token"] || !configured["auth.client_secret"] {
		t.Fatalf("expected both password fields configured, got %+v", configured)
	}
	var maskedMap map[string]any
	if err := json.Unmarshal(masked, &maskedMap); err != nil {
		t.Fatalf("unmarshal masked: %v", err)
	}
	if maskedMap["bot_token"] != MaskedPasswordValue {
		t.Fatalf("expected masked bot_token, got %v", maskedMap["bot_token"])
	}
	if authMap, ok := maskedMap["auth"].(map[string]any); !ok || authMap["client_secret"] != MaskedPasswordValue {
		t.Fatalf("expected masked auth.client_secret, got %v", maskedMap["auth"])
	}

	// Incoming update keeps masked bot_token, leaves auth.client_secret empty, and changes mode.
	incoming := json.RawMessage(`{"bot_token":"********","mode":"polling","auth":{"client_secret":""}}`)
	merged, err := MergeConfigSecrets(schema, existing, incoming)
	if err != nil {
		t.Fatalf("MergeConfigSecrets: %v", err)
	}
	var mergedMap map[string]any
	if err := json.Unmarshal(merged, &mergedMap); err != nil {
		t.Fatalf("unmarshal merged: %v", err)
	}
	if mergedMap["bot_token"] != "secret-1" {
		t.Fatalf("expected preserved bot_token, got %v", mergedMap["bot_token"])
	}
	if mergedMap["mode"] != "polling" {
		t.Fatalf("expected updated mode, got %v", mergedMap["mode"])
	}
	if authMap, ok := mergedMap["auth"].(map[string]any); !ok || authMap["client_secret"] != "secret-2" {
		t.Fatalf("expected preserved auth.client_secret, got %v", authMap["client_secret"])
	}

	// Incoming update explicitly rotates bot_token.
	rotate := json.RawMessage(`{"bot_token":"new-secret","mode":"polling"}`)
	merged2, err := MergeConfigSecrets(schema, existing, rotate)
	if err != nil {
		t.Fatalf("MergeConfigSecrets rotate: %v", err)
	}
	var merged2Map map[string]any
	_ = json.Unmarshal(merged2, &merged2Map)
	if merged2Map["bot_token"] != "new-secret" {
		t.Fatalf("expected rotated bot_token, got %v", merged2Map["bot_token"])
	}
}

func TestEncryptDecryptOAuthClientSecret(t *testing.T) {
	pepper := "oauth-secret-pepper"
	secret := "urs_super_secret_123"

	sealed, err := EncryptOAuthClientSecret(pepper, secret)
	if err != nil {
		t.Fatalf("EncryptOAuthClientSecret: %v", err)
	}
	if sealed == "" || sealed == secret {
		t.Fatalf("expected encrypted secret, got %q", sealed)
	}
	got, err := DecryptOAuthClientSecret(pepper, sealed)
	if err != nil {
		t.Fatalf("DecryptOAuthClientSecret: %v", err)
	}
	if got != secret {
		t.Fatalf("expected %q, got %q", secret, got)
	}

	empty, err := DecryptOAuthClientSecret(pepper, "")
	if err != nil || empty != "" {
		t.Fatalf("expected empty secret for empty input, got %q (err=%v)", empty, err)
	}

	if _, err := DecryptOAuthClientSecret("wrong-pepper", sealed); !errors.Is(err, ErrDecryptConfigFailed) {
		t.Fatalf("expected ErrDecryptConfigFailed, got %v", err)
	}
}
