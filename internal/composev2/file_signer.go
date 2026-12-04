package composev2

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Release signatures use Ed25519ctx so a signed preflight receipt cannot
// authorize release, even if both documents contain identical bytes.
const releaseSignatureContext = "urmail/composev2/release/v1"

// FileSigner holds an existing local signing identity. Keys are never created.
type FileSigner struct {
	key ed25519.PrivateKey
}

// OpenFileSigner opens a root-owned 0600 key beneath trusted directories.
// Resolve each component relative to the last opened directory so ownership
// and permissions are checked on the same inodes used for the read.
func OpenFileSigner(path string) (*FileSigner, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errors.New("compose signing key requires a clean absolute file path")
	}
	root, err := unix.Open("/", unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(root) }()
	return openFileSignerAt(root, strings.TrimPrefix(path, "/"), 0)
}

// The caller owns parent and has established it as the trusted path root.
func openFileSignerAt(parent int, relative string, owner uint32) (*FileSigner, error) {
	dir, err := unix.FcntlInt(uintptr(parent), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(dir) }()
	parts := strings.Split(relative, "/")
	for _, part := range parts[:len(parts)-1] {
		next, err := unix.Openat(dir, part, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, err
		}
		_ = unix.Close(dir)
		dir = next
		var stat unix.Stat_t
		if err := unix.Fstat(dir, &stat); err != nil {
			return nil, err
		}
		if stat.Uid != owner || stat.Mode&0o022 != 0 {
			return nil, errors.New("untrusted compose signing key directory")
		}
	}
	fd, err := unix.Openat(dir, parts[len(parts)-1], unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "compose-signing-key")
	defer func() { _ = file.Close() }()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	if stat.Uid != owner || stat.Mode != unix.S_IFREG|0o600 || stat.Nlink != 1 {
		return nil, errors.New("compose signing key requires a private, singly linked regular file")
	}
	// Match the existing release key format (hex seed + public half, with
	// an optional line ending), bounding the read even if the file changes.
	const maxSize = ed25519.PrivateKeySize*2 + 2
	raw, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	defer clear(raw)
	if err != nil {
		return nil, err
	}
	encoded := bytes.TrimSpace(raw)
	if len(raw) > maxSize || len(encoded) != ed25519.PrivateKeySize*2 {
		return nil, errors.New("invalid compose signing key length")
	}
	key := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
	if _, err := hex.Decode(key, encoded); err != nil {
		clear(key)
		return nil, errors.New("invalid compose signing key encoding")
	}
	derived := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	defer clear(derived)
	if !key.Equal(derived) {
		clear(key)
		return nil, errors.New("compose signing key public half does not match its seed")
	}
	return &FileSigner{key: key}, nil
}

// String keeps the private key out of ordinary diagnostics.
func (FileSigner) String() string { return "Compose file signer" }

// GoString keeps the private key out of %#v diagnostics.
func (FileSigner) GoString() string { return "Compose file signer" }

// PublicKey returns a copy suitable for VerifyReceipt and VerifyReleaseSignature.
func (s *FileSigner) PublicKey() ed25519.PublicKey {
	if s == nil || len(s.key) != ed25519.PrivateKeySize {
		return nil
	}
	return s.key.Public().(ed25519.PublicKey)
}

// Sign implements ReceiptSigner using the existing plain Ed25519 receipt
// format. Only the canonical preflight document may use this signing mode.
func (s *FileSigner) Sign(payload []byte) ([]byte, error) {
	if s == nil || len(s.key) != ed25519.PrivateKeySize {
		return nil, ErrSignerUnwired
	}
	var receipt PreflightReceipt
	if err := json.Unmarshal(payload, &receipt); err != nil || receipt.Version != 1 {
		return nil, errors.New("expected a version 1 compose preflight receipt")
	}
	canonical, err := receiptJSONBytes(receipt)
	if err != nil || !bytes.Equal(payload, canonical) {
		return nil, errors.New("expected canonical compose preflight receipt bytes")
	}
	return hex.AppendEncode(nil, ed25519.Sign(s.key, payload)), nil
}

// SignRelease signs final release evidence in the release-only context.
// Evidence validation belongs to the caller before it authorizes signing.
func (s *FileSigner) SignRelease(payload []byte) ([]byte, error) {
	if s == nil || len(s.key) != ed25519.PrivateKeySize {
		return nil, ErrSignerUnwired
	}
	if len(payload) == 0 {
		return nil, errors.New("missing compose release evidence")
	}
	sig, err := s.key.Sign(nil, payload, &ed25519.Options{Context: releaseSignatureContext})
	if err != nil {
		return nil, err
	}
	return hex.AppendEncode(nil, sig), nil
}

// VerifyReleaseSignature authenticates the exact release evidence bytes.
func VerifyReleaseSignature(pub ed25519.PublicKey, payload, sigHex []byte) error {
	if len(pub) != ed25519.PublicKeySize || len(payload) == 0 || len(sigHex) != 2*ed25519.SignatureSize {
		return ErrWrongSignature
	}
	var sig [ed25519.SignatureSize]byte
	if _, err := hex.Decode(sig[:], sigHex); err != nil {
		return ErrWrongSignature
	}
	if err := ed25519.VerifyWithOptions(pub, payload, sig[:], &ed25519.Options{Context: releaseSignatureContext}); err != nil {
		return ErrWrongSignature
	}
	return nil
}
