package plugin

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// MaskedPasswordValue is the sentinel placeholder returned to UI clients
	// for configured `"format": "password"` config fields.
	MaskedPasswordValue = "********"
)

// Plugin config encryption sentinel errors.
var (
	ErrMissingConfigPepper = errors.New("plugin: missing config encryption key")
	ErrDecryptConfigFailed = errors.New("plugin: failed to decrypt plugin config")
)

func deriveConfigKey(pepper string) ([]byte, error) {
	if strings.TrimSpace(pepper) == "" {
		return nil, ErrMissingConfigPepper
	}
	sum := sha256.Sum256([]byte("urmail-plugin-config-v2:" + pepper))
	return sum[:], nil
}

// EncryptPluginConfig encrypts a JSON config object using AES-256-GCM derived from pepper.
func EncryptPluginConfig(pepper string, plainJSON json.RawMessage) (string, error) {
	normalized, err := normalizeConfigObject(plainJSON)
	if err != nil {
		return "", err
	}
	key, err := deriveConfigKey(pepper)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("plugin: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("plugin: new gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("plugin: generate nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, normalized, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptPluginConfig decrypts an encrypted plugin config string back to a JSON object.
// An empty ciphertext returns `{}`.
func DecryptPluginConfig(pepper string, encrypted string) (json.RawMessage, error) {
	if strings.TrimSpace(encrypted) == "" {
		return json.RawMessage(`{}`), nil
	}
	key, err := deriveConfigKey(pepper)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encrypted))
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode: %w", ErrDecryptConfigFailed, err)
	}
	if plain, decErr := decryptAESGCM(key, raw); decErr == nil {
		return normalizeConfigObject(plain)
	}
	// Legacy fallback: earlier deployments sealed config_encrypted with raw sha256(pepper).
	legacyKey := sha256.Sum256([]byte(pepper))
	plain, legErr := decryptAESGCM(legacyKey[:], raw)
	if legErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecryptConfigFailed, legErr)
	}
	return normalizeConfigObject(plain)
}

func decryptAESGCM(key, raw []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("plugin: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("plugin: new gcm: %w", err)
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

type oauthClientSecretPayload struct {
	ClientSecret string `json:"client_secret"`
}

// EncryptOAuthClientSecret encrypts a per-plugin OAuth client secret using EncryptPluginConfig.
func EncryptOAuthClientSecret(pepper, clientSecret string) (string, error) {
	if strings.TrimSpace(clientSecret) == "" {
		return "", nil
	}
	raw, err := json.Marshal(oauthClientSecretPayload{ClientSecret: clientSecret}) //nolint:gosec // marshals secret into encrypted envelope payload
	if err != nil {
		return "", fmt.Errorf("plugin: marshal oauth client secret: %w", err)
	}
	return EncryptPluginConfig(pepper, raw)
}

// DecryptOAuthClientSecret decrypts an encrypted per-plugin OAuth client secret.
func DecryptOAuthClientSecret(pepper, encrypted string) (string, error) {
	if strings.TrimSpace(encrypted) == "" {
		return "", nil
	}
	plain, err := DecryptPluginConfig(pepper, encrypted)
	if err != nil {
		return "", err
	}
	var payload oauthClientSecretPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return "", fmt.Errorf("%w: unmarshal oauth client secret: %w", ErrDecryptConfigFailed, err)
	}
	return payload.ClientSecret, nil
}

// MaskConfigSecrets replaces non-empty `"format": "password"` fields in plainJSON
// with MaskedPasswordValue and returns a map of password field paths indicating
// whether each secret is currently configured.
func MaskConfigSecrets(schema json.RawMessage, plainJSON json.RawMessage) (json.RawMessage, map[string]bool, error) {
	normalized, err := normalizeConfigObject(plainJSON)
	if err != nil {
		return nil, nil, err
	}
	var cfg map[string]any
	if err := json.Unmarshal(normalized, &cfg); err != nil {
		return nil, nil, ErrInvalidConfig
	}

	pwdFields := ExtractPasswordFields(schema)
	configured := make(map[string]bool, len(pwdFields))
	for _, fieldPath := range pwdFields {
		val, ok := getNestedString(cfg, fieldPath)
		if ok && val != "" {
			configured[fieldPath] = true
			setNestedValue(cfg, fieldPath, MaskedPasswordValue)
		} else {
			configured[fieldPath] = false
		}
	}

	out, err := json.Marshal(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin: marshal masked config: %w", err)
	}
	return out, configured, nil
}

// MergeConfigSecrets merges an incoming config update with existingPlainJSON.
// Any `"format": "password"` field that is omitted, empty, or equal to
// MaskedPasswordValue preserves the existing secret from existingPlainJSON.
func MergeConfigSecrets(schema json.RawMessage, existingPlainJSON json.RawMessage, incomingJSON json.RawMessage) (json.RawMessage, error) {
	existingNorm, err := normalizeConfigObject(existingPlainJSON)
	if err != nil {
		return nil, err
	}
	incomingNorm, err := normalizeConfigObject(incomingJSON)
	if err != nil {
		return nil, err
	}

	var existing map[string]any
	if err := json.Unmarshal(existingNorm, &existing); err != nil {
		return nil, ErrInvalidConfig
	}
	var incoming map[string]any
	if err := json.Unmarshal(incomingNorm, &incoming); err != nil {
		return nil, ErrInvalidConfig
	}

	for _, fieldPath := range ExtractPasswordFields(schema) {
		inVal, hasIn := getNestedString(incoming, fieldPath)
		if !hasIn || inVal == "" || inVal == MaskedPasswordValue {
			if oldVal, hasOld := getNestedString(existing, fieldPath); hasOld && oldVal != "" {
				setNestedValue(incoming, fieldPath, oldVal)
			} else if hasIn && inVal == MaskedPasswordValue {
				deleteNestedValue(incoming, fieldPath)
			}
		}
	}

	out, err := json.Marshal(incoming)
	if err != nil {
		return nil, fmt.Errorf("plugin: marshal merged config: %w", err)
	}
	return bytes.TrimSpace(out), nil
}

func getNestedString(root map[string]any, dotPath string) (string, bool) {
	parts := strings.Split(dotPath, ".")
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok || next == nil {
			return "", false
		}
		cur = next
	}
	s, ok := cur[parts[len(parts)-1]].(string)
	return s, ok
}

func setNestedValue(root map[string]any, dotPath string, val any) {
	parts := strings.Split(dotPath, ".")
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok || next == nil {
			next = make(map[string]any)
			cur[parts[i]] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = val
}

func deleteNestedValue(root map[string]any, dotPath string) {
	parts := strings.Split(dotPath, ".")
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		next, ok := cur[parts[i]].(map[string]any)
		if !ok || next == nil {
			return
		}
		cur = next
	}
	delete(cur, parts[len(parts)-1])
}
