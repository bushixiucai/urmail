package plugin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	// OfficialPublisher is the publisher identifier for built-in/official urMail plugins.
	OfficialPublisher = "urmail-official"

	// OfficialPublicKeyB64 is the built-in Ed25519 public key (Base64) for verifying
	// official urMail .urplug packages.
	OfficialPublicKeyB64 = "RqJggYE8qjuWH+U+s2BDbM/njdu+53cYUXcSOEdssTg="

	maxArchiveEntryBytes = 32 << 20 // 32 MiB per entry
	maxArchiveTotalBytes = 64 << 20 // 64 MiB total uncompressed
)

// Plugin package parsing and signature verification sentinel errors.
var (
	ErrInvalidPackage          = errors.New("plugin: invalid .urplug package")
	ErrPackageSignatureInvalid = errors.New("plugin: package signature verification failed")
	ErrPackageUnsigned         = errors.New("plugin: package is unsigned")
	ErrUntrustedPublisher      = errors.New("plugin: untrusted publisher")
	// ErrRemoteOfficialOnly 表示清单声明了远程服务（remote.service@1），但未经官方密钥验签。
	ErrRemoteOfficialOnly = errors.New("plugin: remote services are only available to officially signed applications")
)

// PackageArchive represents the unpacked contents of a .urplug tar.gz archive.
type PackageArchive struct {
	Manifest    Manifest
	ManifestRaw []byte
	WasmBytes   []byte
	StaticFiles map[string][]byte // relative paths under static/ (e.g. "index.html")
	UIFiles     map[string][]byte // relative paths under ui/ (e.g. "index.html")
	DistFiles   map[string][]byte // relative paths under dist/ (e.g. "index.mjs")
	AssetFiles  map[string][]byte // relative paths under assets/ (e.g. "icon.svg")
	I18nFiles   map[string][]byte // relative paths under i18n/ (e.g. "en.json")
	Signature   string            // base64-encoded Ed25519 signature over Digest
	Digest      string            // canonical "sha256:<hex>" tree digest
}

// GeneratePublisherKeypair generates a fresh Ed25519 keypair for signing .urplug packages.
func GeneratePublisherKeypair() (pubB64 string, priv ed25519.PrivateKey, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, fmt.Errorf("plugin: generate ed25519 keypair: %w", err)
	}
	return base64.StdEncoding.EncodeToString(pub), priv, nil
}

// PackArchive builds a deterministic .urplug tar.gz archive from pkg.
// If privKey is non-nil, it signs the canonical tree digest and embeds the `signature` entry.
func PackArchive(pkg PackageArchive, privKey ed25519.PrivateKey) (archiveBytes []byte, digest string, sigB64 string, err error) {
	manifestRaw := bytes.TrimSpace(pkg.ManifestRaw)
	if len(manifestRaw) == 0 {
		manifestRaw, err = json.Marshal(pkg.Manifest)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: marshal manifest: %w", ErrInvalidPackage, err)
		}
	}
	if _, err := ParseManifest(manifestRaw); err != nil {
		return nil, "", "", fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}
	if len(pkg.WasmBytes) == 0 {
		return nil, "", "", fmt.Errorf("%w: plugin.wasm is empty", ErrInvalidPackage)
	}

	entries := make(map[string][]byte, 2+len(pkg.StaticFiles)+len(pkg.UIFiles)+len(pkg.DistFiles)+len(pkg.AssetFiles)+len(pkg.I18nFiles))
	entries["manifest.json"] = manifestRaw
	entries["plugin.wasm"] = pkg.WasmBytes

	for rel, data := range pkg.StaticFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: static path %q: %w", ErrInvalidPackage, rel, err)
		}
		entries["static/"+cleanRel] = data
	}
	for rel, data := range pkg.UIFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: ui path %q: %w", ErrInvalidPackage, rel, err)
		}
		entries["ui/"+cleanRel] = data
	}
	for rel, data := range pkg.DistFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: dist path %q: %w", ErrInvalidPackage, rel, err)
		}
		entries["dist/"+cleanRel] = data
	}
	for rel, data := range pkg.AssetFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: assets path %q: %w", ErrInvalidPackage, rel, err)
		}
		entries["assets/"+cleanRel] = data
	}
	for rel, data := range pkg.I18nFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: i18n path %q: %w", ErrInvalidPackage, rel, err)
		}
		if !strings.HasSuffix(cleanRel, ".json") {
			return nil, "", "", fmt.Errorf("%w: i18n file %q must end with .json", ErrInvalidPackage, rel)
		}
		entries["i18n/"+cleanRel] = data
	}

	digest = computeCanonicalDigest(entries)
	sigB64 = strings.TrimSpace(pkg.Signature)
	if privKey != nil {
		if len(privKey) != ed25519.PrivateKeySize {
			return nil, "", "", fmt.Errorf("%w: invalid ed25519 private key size", ErrInvalidPackage)
		}
		sig := ed25519.Sign(privKey, []byte(digest))
		sigB64 = base64.StdEncoding.EncodeToString(sig)
	}

	names := make([]string, 0, len(entries)+1)
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	if sigB64 != "" {
		entries["signature"] = []byte(sigB64)
		names = append(names, "signature")
	}

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, name := range names {
		data := entries[name]
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, "", "", fmt.Errorf("%w: write tar header %s: %w", ErrInvalidPackage, name, err)
		}
		if _, err := tw.Write(data); err != nil {
			return nil, "", "", fmt.Errorf("%w: write tar body %s: %w", ErrInvalidPackage, name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", "", fmt.Errorf("%w: close tar: %w", ErrInvalidPackage, err)
	}
	if err := gw.Close(); err != nil {
		return nil, "", "", fmt.Errorf("%w: close gzip: %w", ErrInvalidPackage, err)
	}

	return buf.Bytes(), digest, sigB64, nil
}

// UnpackArchive reads, validates, and extracts a .urplug tar.gz archive.
func UnpackArchive(raw []byte) (PackageArchive, error) {
	if len(raw) == 0 {
		return PackageArchive{}, fmt.Errorf("%w: empty archive", ErrInvalidPackage)
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return PackageArchive{}, fmt.Errorf("%w: invalid gzip: %w", ErrInvalidPackage, err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	entries := make(map[string][]byte)
	var totalBytes int64

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return PackageArchive{}, fmt.Errorf("%w: read tar: %w", ErrInvalidPackage, err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return PackageArchive{}, fmt.Errorf("%w: unsupported tar entry type for %q", ErrInvalidPackage, hdr.Name)
		}

		cleanName, err := sanitizeArchiveRelPath(strings.TrimPrefix(hdr.Name, "./"))
		if err != nil {
			return PackageArchive{}, fmt.Errorf("%w: invalid path %q: %w", ErrInvalidPackage, hdr.Name, err)
		}
		if _, dup := entries[cleanName]; dup {
			return PackageArchive{}, fmt.Errorf("%w: duplicate entry %q", ErrInvalidPackage, cleanName)
		}
		if hdr.Size < 0 || hdr.Size > maxArchiveEntryBytes {
			return PackageArchive{}, fmt.Errorf("%w: entry %q exceeds max size", ErrInvalidPackage, cleanName)
		}
		totalBytes += hdr.Size
		if totalBytes > maxArchiveTotalBytes {
			return PackageArchive{}, fmt.Errorf("%w: archive exceeds max uncompressed size", ErrInvalidPackage)
		}

		data, err := io.ReadAll(io.LimitReader(tr, maxArchiveEntryBytes+1))
		if err != nil {
			return PackageArchive{}, fmt.Errorf("%w: read entry %q: %w", ErrInvalidPackage, cleanName, err)
		}
		if int64(len(data)) > maxArchiveEntryBytes {
			return PackageArchive{}, fmt.Errorf("%w: entry %q exceeds max size", ErrInvalidPackage, cleanName)
		}

		switch {
		case cleanName == "manifest.json", cleanName == "plugin.wasm", cleanName == "signature":
		case strings.HasPrefix(cleanName, "static/") && len(cleanName) > len("static/"):
		case strings.HasPrefix(cleanName, "ui/") && len(cleanName) > len("ui/"):
		case strings.HasPrefix(cleanName, "dist/") && len(cleanName) > len("dist/"):
		case strings.HasPrefix(cleanName, "assets/") && len(cleanName) > len("assets/"):
		case strings.HasPrefix(cleanName, "i18n/") && strings.HasSuffix(cleanName, ".json") && len(cleanName) > len("i18n/.json"):
		default:
			return PackageArchive{}, fmt.Errorf("%w: unexpected entry %q", ErrInvalidPackage, cleanName)
		}

		entries[cleanName] = data
	}

	manifestRaw, ok := entries["manifest.json"]
	if !ok {
		return PackageArchive{}, fmt.Errorf("%w: missing manifest.json", ErrInvalidPackage)
	}
	wasmBytes, ok := entries["plugin.wasm"]
	if !ok || len(wasmBytes) == 0 {
		return PackageArchive{}, fmt.Errorf("%w: missing or empty plugin.wasm", ErrInvalidPackage)
	}

	manifest, err := ParseManifest(manifestRaw)
	if err != nil {
		return PackageArchive{}, fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}

	var sig string
	if sigRaw, hasSig := entries["signature"]; hasSig {
		sig = strings.TrimSpace(string(sigRaw))
		delete(entries, "signature")
	}

	digest := computeCanonicalDigest(entries)
	out := PackageArchive{
		Manifest:    manifest,
		ManifestRaw: manifestRaw,
		WasmBytes:   wasmBytes,
		StaticFiles: make(map[string][]byte),
		UIFiles:     make(map[string][]byte),
		DistFiles:   make(map[string][]byte),
		AssetFiles:  make(map[string][]byte),
		I18nFiles:   make(map[string][]byte),
		Signature:   sig,
		Digest:      digest,
	}
	for k, v := range entries {
		switch {
		case strings.HasPrefix(k, "static/"):
			out.StaticFiles[strings.TrimPrefix(k, "static/")] = v
		case strings.HasPrefix(k, "ui/"):
			out.UIFiles[strings.TrimPrefix(k, "ui/")] = v
		case strings.HasPrefix(k, "dist/"):
			out.DistFiles[strings.TrimPrefix(k, "dist/")] = v
		case strings.HasPrefix(k, "assets/"):
			out.AssetFiles[strings.TrimPrefix(k, "assets/")] = v
		case strings.HasPrefix(k, "i18n/"):
			out.I18nFiles[strings.TrimPrefix(k, "i18n/")] = v
		}
	}
	return out, nil
}

// VerifyArchiveSignature verifies pkg.Signature against pkg.Digest using the
// Base64-encoded Ed25519 public key.
func VerifyArchiveSignature(pkg PackageArchive, pubKeyB64 string) error {
	if strings.TrimSpace(pkg.Signature) == "" {
		return ErrPackageUnsigned
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid publisher public key", ErrPackageSignatureInvalid)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pkg.Signature))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return fmt.Errorf("%w: invalid signature encoding", ErrPackageSignatureInvalid)
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(pkg.Digest), sigBytes) {
		return ErrPackageSignatureInvalid
	}
	return nil
}

func computeCanonicalDigest(entries map[string][]byte) string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		if name == "signature" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	h := sha256.New()
	for _, name := range names {
		data := entries[name]
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strconv.Itoa(len(data))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func sanitizeArchiveRelPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, "/") {
		return "", errors.New("path must be relative")
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid path segment")
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("path escapes root")
	}
	return cleaned, nil
}
