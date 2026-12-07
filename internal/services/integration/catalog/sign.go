package catalog

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// Signature verification sentinel errors.
var (
	ErrInvalidPrivateKey = errors.New("catalog: invalid ed25519 private key")
	ErrInvalidPublicKey  = errors.New("catalog: invalid ed25519 public key")
	ErrInvalidSignature  = errors.New("catalog: index signature verification failed")
)

func canonicalIndexDigest(rawIndex []byte) string {
	sum := sha256.Sum256(rawIndex)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// SignIndex signs the canonical "sha256:<hex>" digest of rawIndex using privKey
// and returns the Base64-encoded Ed25519 signature.
func SignIndex(rawIndex []byte, privKey ed25519.PrivateKey) (string, error) {
	if len(privKey) != ed25519.PrivateKeySize {
		return "", ErrInvalidPrivateKey
	}
	digest := canonicalIndexDigest(rawIndex)
	sig := ed25519.Sign(privKey, []byte(digest))
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyIndex verifies sigB64 against the canonical "sha256:<hex>" digest of rawIndex
// using the Base64-encoded Ed25519 public key pubKeyB64.
func VerifyIndex(rawIndex []byte, sigB64, pubKeyB64 string) error {
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: malformed base64 or length", ErrInvalidPublicKey)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed signature encoding", ErrInvalidSignature)
	}
	digest := canonicalIndexDigest(rawIndex)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(digest), sigBytes) {
		return ErrInvalidSignature
	}
	return nil
}
