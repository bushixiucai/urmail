// Package external implements external mail providers (Generic IMAP/SMTP,
// Gmail API, Microsoft Graph), envelope credential encryption, and BYO OAuth
// management for linked external mail accounts.
package external

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/hkdf"
)

const (
	// CredentialHKDFInfo is the HKDF info domain separator used to derive the
	// AES-256-GCM key for external mail credentials from master.key.
	CredentialHKDFInfo = "urmail-external-credentials"

	// EnvelopeVersionV1 identifies the v1 AES-256-GCM envelope format:
	// [1-byte version][12-byte nonce][ciphertext + 16-byte GCM tag].
	EnvelopeVersionV1 byte = 1

	derivedKeyLen = 32
)

var (
	// ErrInvalidMasterKey is returned when the master key is empty or invalid.
	ErrInvalidMasterKey = errors.New("external: invalid master key")
	// ErrInvalidCiphertext is returned when an encrypted envelope is malformed or truncated.
	ErrInvalidCiphertext = errors.New("external: invalid encrypted envelope")
	// ErrUnsupportedEnvelopeVersion is returned when an envelope carries an unknown version byte.
	ErrUnsupportedEnvelopeVersion = errors.New("external: unsupported envelope version")
	// ErrDecryptFailed is returned when AES-GCM authentication or decryption fails.
	ErrDecryptFailed = errors.New("external: failed to decrypt envelope")
)

// EnvelopeCipher encrypts and decrypts external OAuth tokens and IMAP/SMTP
// credentials using AES-256-GCM with a key derived via HKDF-SHA256 from
// master.key.
type EnvelopeCipher struct {
	aead cipher.AEAD
}

// NewEnvelopeCipher derives a 256-bit AES-GCM key from masterKey using
// HKDF-SHA256 with CredentialHKDFInfo and returns a ready EnvelopeCipher.
func NewEnvelopeCipher(masterKey []byte) (*EnvelopeCipher, error) {
	if len(masterKey) == 0 {
		return nil, ErrInvalidMasterKey
	}
	reader := hkdf.New(sha256.New, masterKey, nil, []byte(CredentialHKDFInfo))
	derived := make([]byte, derivedKeyLen)
	if _, err := io.ReadFull(reader, derived); err != nil {
		return nil, fmt.Errorf("derive credential key: %w", err)
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, fmt.Errorf("create aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create gcm: %w", err)
	}
	return &EnvelopeCipher{aead: aead}, nil
}

// LoadEnvelopeCipher reads a master key from path (accepting either a raw
// key such as a 32-byte binary key or an RSA private key PEM) and constructs
// an EnvelopeCipher.
func LoadEnvelopeCipher(masterKeyPath string) (*EnvelopeCipher, error) {
	raw, err := os.ReadFile(masterKeyPath) //nolint:gosec // Trusted operator master.key path.
	if err != nil {
		return nil, fmt.Errorf("read master key: %w", err)
	}
	if len(raw) == 0 {
		return nil, ErrInvalidMasterKey
	}
	if block, _ := pem.Decode(raw); block != nil {
		var der []byte
		if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
			der = x509.MarshalPKCS1PrivateKey(key)
		} else if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			rsaKey, ok := parsed.(*rsa.PrivateKey)
			if !ok {
				return nil, fmt.Errorf("%w: PEM key is not RSA", ErrInvalidMasterKey)
			}
			der = x509.MarshalPKCS1PrivateKey(rsaKey)
		} else {
			return nil, fmt.Errorf("%w: parse PEM key: %w", ErrInvalidMasterKey, err)
		}
		sum := sha256.Sum256(der)
		return NewEnvelopeCipher(sum[:])
	}
	return NewEnvelopeCipher(raw)
}

// SealSecret encrypts plaintext with optional associated data aad and returns
// the versioned binary envelope suitable for BYTEA persistence.
func (c *EnvelopeCipher) SealSecret(plaintext, aad []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, ErrInvalidMasterKey
	}
	nonceSize := c.aead.NonceSize()
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	out := make([]byte, 1+nonceSize, 1+nonceSize+len(plaintext)+c.aead.Overhead())
	out[0] = EnvelopeVersionV1
	copy(out[1:], nonce)
	return c.aead.Seal(out, nonce, plaintext, aad), nil
}

// OpenSecret authenticates and decrypts a versioned binary envelope using aad.
func (c *EnvelopeCipher) OpenSecret(sealed, aad []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, ErrInvalidMasterKey
	}
	nonceSize := c.aead.NonceSize()
	if len(sealed) < 1+nonceSize+c.aead.Overhead() {
		return nil, ErrInvalidCiphertext
	}
	if sealed[0] != EnvelopeVersionV1 {
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedEnvelopeVersion, sealed[0])
	}
	nonce := sealed[1 : 1+nonceSize]
	ciphertext := sealed[1+nonceSize:]
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDecryptFailed, err)
	}
	return plaintext, nil
}

// SealJSON marshals v to JSON and encrypts it with aad.
func (c *EnvelopeCipher) SealJSON(v any, aad []byte) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal secret payload: %w", err)
	}
	return c.SealSecret(raw, aad)
}

// OpenJSON decrypts sealed with aad and unmarshals the JSON into dst.
func (c *EnvelopeCipher) OpenJSON(sealed, aad []byte, dst any) error {
	raw, err := c.OpenSecret(sealed, aad)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("unmarshal secret payload: %w", err)
	}
	return nil
}

// SealSecret is a convenience helper that derives a cipher from masterKey and
// seals plaintext with aad.
func SealSecret(masterKey, plaintext, aad []byte) ([]byte, error) {
	c, err := NewEnvelopeCipher(masterKey)
	if err != nil {
		return nil, err
	}
	return c.SealSecret(plaintext, aad)
}

// OpenSecret is a convenience helper that derives a cipher from masterKey and
// opens sealed with aad.
func OpenSecret(masterKey, sealed, aad []byte) ([]byte, error) {
	c, err := NewEnvelopeCipher(masterKey)
	if err != nil {
		return nil, err
	}
	return c.OpenSecret(sealed, aad)
}
