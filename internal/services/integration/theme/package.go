package theme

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
	// OfficialPublisher is the publisher identifier for built-in/official urMail themes.
	OfficialPublisher = "urmail-official"

	// OfficialPublicKeyB64 is the built-in Ed25519 public key (Base64) for verifying
	// official urMail .urtheme packages.
	OfficialPublicKeyB64 = "RqJggYE8qjuWH+U+s2BDbM/njdu+53cYUXcSOEdssTg="

	maxArchiveEntryBytes = 32 << 20 // 32 MiB per entry
	maxArchiveTotalBytes = 64 << 20 // 64 MiB total uncompressed
)

// Theme package parsing and signature verification sentinel errors.
var (
	ErrInvalidPackage          = errors.New("theme: invalid .urtheme package")
	ErrPackageSignatureInvalid = errors.New("theme: package signature verification failed")
	ErrPackageUnsigned         = errors.New("theme: package is unsigned")
	ErrUntrustedPublisher      = errors.New("theme: untrusted publisher")
	ErrSkinScriptForbidden     = fmt.Errorf("%w: theme assets forbid JavaScript, WASM, and <script> content", ErrInvalidPackage)
)

var allowedSkinAssetExts = map[string]struct{}{
	".css":   {},
	".png":   {},
	".jpg":   {},
	".jpeg":  {},
	".webp":  {},
	".gif":   {},
	".ico":   {},
	".avif":  {},
	".woff":  {},
	".woff2": {},
	".ttf":   {},
	".otf":   {},
	".eot":   {},
}

// ThemeArchive represents the unpacked contents of a .urtheme tar.gz archive.
type ThemeArchive struct { //nolint:revive // public API type name specified by theme contract
	Manifest    ThemeManifest
	ManifestRaw []byte
	AssetFiles  map[string][]byte // relative paths under assets/ (e.g. "theme.css", "fonts/inter.woff2")
	DistFiles   map[string][]byte // relative paths under dist/ (e.g. "index.mjs")
	I18nFiles   map[string][]byte // relative paths under i18n/ (e.g. "en.json", "zh-CN.json")
	TokensJSON  []byte
	PreviewPNG  []byte
	Signature   string // base64-encoded Ed25519 signature over Digest
	Digest      string // canonical "sha256:<hex>" tree digest
}

// GeneratePublisherKeypair generates a fresh Ed25519 keypair for signing .urtheme packages.
func GeneratePublisherKeypair() (pubB64 string, priv ed25519.PrivateKey, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, fmt.Errorf("theme: generate ed25519 keypair: %w", err)
	}
	return base64.StdEncoding.EncodeToString(pub), priv, nil
}

// PackThemeArchive builds a deterministic .urtheme tar.gz archive from pkg.
// If privKey is non-nil, it signs the canonical tree digest and embeds the `signature` entry.
func PackThemeArchive(pkg ThemeArchive, privKey ed25519.PrivateKey) (archiveBytes []byte, digest string, sigB64 string, err error) {
	manifestRaw := bytes.TrimSpace(pkg.ManifestRaw)
	if len(manifestRaw) == 0 {
		manifestRaw, err = json.Marshal(pkg.Manifest)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: marshal manifest: %w", ErrInvalidPackage, err)
		}
	}
	parsedManifest, err := ParseThemeManifest(manifestRaw)
	if err != nil {
		return nil, "", "", fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}
	themeID := parsedManifest.ID

	entries := make(map[string][]byte, 3+len(pkg.AssetFiles)+len(pkg.DistFiles)+len(pkg.I18nFiles))
	entries["manifest.json"] = manifestRaw

	if len(bytes.TrimSpace(pkg.TokensJSON)) > 0 {
		if err := validateTokensJSON(pkg.TokensJSON); err != nil {
			return nil, "", "", err
		}
		entries["tokens.json"] = pkg.TokensJSON
	}
	if len(pkg.PreviewPNG) > 0 {
		if err := validateAssetMagic("preview.png", ".png", pkg.PreviewPNG); err != nil {
			return nil, "", "", err
		}
		entries["preview.png"] = pkg.PreviewPNG
	}

	for rel, data := range pkg.AssetFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: assets path %q: %w", ErrInvalidPackage, rel, err)
		}
		if err := validateThemeAssetFileFor(themeID, "assets/"+cleanRel, data); err != nil {
			return nil, "", "", err
		}
		entries["assets/"+cleanRel] = data
	}

	for rel, data := range pkg.DistFiles {
		cleanRel, err := sanitizeArchiveRelPath(rel)
		if err != nil {
			return nil, "", "", fmt.Errorf("%w: dist path %q: %w", ErrInvalidPackage, rel, err)
		}
		if err := validateThemeDistFileFor(parsedManifest, "dist/"+cleanRel, data); err != nil {
			return nil, "", "", err
		}
		entries["dist/"+cleanRel] = data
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

	if len(entries) > maxArchiveFiles {
		return nil, "", "", fmt.Errorf("%w: package has more than %d files", ErrInvalidPackage, maxArchiveFiles)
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

// UnpackThemeArchive reads, validates, and extracts a .urtheme tar.gz archive.
func UnpackThemeArchive(raw []byte) (ThemeArchive, error) {
	if len(raw) == 0 {
		return ThemeArchive{}, fmt.Errorf("%w: empty archive", ErrInvalidPackage)
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return ThemeArchive{}, fmt.Errorf("%w: invalid gzip: %w", ErrInvalidPackage, err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	entries := make(map[string][]byte)
	var totalBytes int64
	fileCount := 0

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ThemeArchive{}, fmt.Errorf("%w: read tar: %w", ErrInvalidPackage, err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return ThemeArchive{}, fmt.Errorf("%w: unsupported tar entry type for %q", ErrInvalidPackage, hdr.Name)
		}
		fileCount++
		if fileCount > maxArchiveFiles {
			return ThemeArchive{}, fmt.Errorf("%w: archive has more than %d files", ErrInvalidPackage, maxArchiveFiles)
		}

		cleanName, err := sanitizeArchiveRelPath(strings.TrimPrefix(hdr.Name, "./"))
		if err != nil {
			return ThemeArchive{}, fmt.Errorf("%w: invalid path %q: %w", ErrInvalidPackage, hdr.Name, err)
		}
		if _, dup := entries[cleanName]; dup {
			return ThemeArchive{}, fmt.Errorf("%w: duplicate entry %q", ErrInvalidPackage, cleanName)
		}
		if hdr.Size < 0 || hdr.Size > maxArchiveEntryBytes {
			return ThemeArchive{}, fmt.Errorf("%w: entry %q exceeds max size", ErrInvalidPackage, cleanName)
		}
		totalBytes += hdr.Size
		if totalBytes > maxArchiveTotalBytes {
			return ThemeArchive{}, fmt.Errorf("%w: archive exceeds max uncompressed size", ErrInvalidPackage)
		}
		if err := checkArchiveRatio(len(raw), totalBytes); err != nil {
			return ThemeArchive{}, err
		}

		data, err := io.ReadAll(io.LimitReader(tr, maxArchiveEntryBytes+1))
		if err != nil {
			return ThemeArchive{}, fmt.Errorf("%w: read entry %q: %w", ErrInvalidPackage, cleanName, err)
		}
		if int64(len(data)) > maxArchiveEntryBytes {
			return ThemeArchive{}, fmt.Errorf("%w: entry %q exceeds max size", ErrInvalidPackage, cleanName)
		}

		switch {
		case cleanName == "manifest.json", cleanName == "tokens.json", cleanName == "preview.png", cleanName == "signature":
		case strings.HasPrefix(cleanName, "assets/") && len(cleanName) > len("assets/"):
		case strings.HasPrefix(cleanName, "dist/") && len(cleanName) > len("dist/"):
		case strings.HasPrefix(cleanName, "i18n/") && strings.HasSuffix(cleanName, ".json") && len(cleanName) > len("i18n/.json"):
		default:
			return ThemeArchive{}, fmt.Errorf("%w: unexpected entry %q", ErrInvalidPackage, cleanName)
		}

		entries[cleanName] = data
	}

	manifestRaw, ok := entries["manifest.json"]
	if !ok {
		return ThemeArchive{}, fmt.Errorf("%w: missing manifest.json", ErrInvalidPackage)
	}
	manifest, err := ParseThemeManifest(manifestRaw)
	if err != nil {
		return ThemeArchive{}, fmt.Errorf("%w: %w", ErrInvalidPackage, err)
	}

	if tokensRaw, hasTokens := entries["tokens.json"]; hasTokens && len(bytes.TrimSpace(tokensRaw)) > 0 {
		if err := validateTokensJSON(tokensRaw); err != nil {
			return ThemeArchive{}, err
		}
	}

	if preview, hasPreview := entries["preview.png"]; hasPreview {
		if err := validateAssetMagic("preview.png", ".png", preview); err != nil {
			return ThemeArchive{}, err
		}
	}

	var sig string
	if sigRaw, hasSig := entries["signature"]; hasSig {
		sig = strings.TrimSpace(string(sigRaw))
		delete(entries, "signature")
	}

	assetFiles := make(map[string][]byte)
	distFiles := make(map[string][]byte)
	i18nFiles := make(map[string][]byte)
	for k, v := range entries {
		switch {
		case strings.HasPrefix(k, "assets/"):
			rel := strings.TrimPrefix(k, "assets/")
			if err := validateThemeAssetFileFor(manifest.ID, k, v); err != nil {
				return ThemeArchive{}, err
			}
			assetFiles[rel] = v
		case strings.HasPrefix(k, "dist/"):
			rel := strings.TrimPrefix(k, "dist/")
			if err := validateThemeDistFileFor(manifest, k, v); err != nil {
				return ThemeArchive{}, err
			}
			distFiles[rel] = v
		case strings.HasPrefix(k, "i18n/"):
			var dict map[string]string
			if err := json.Unmarshal(v, &dict); err != nil {
				return ThemeArchive{}, fmt.Errorf("%w: invalid i18n JSON %q: %w", ErrInvalidPackage, k, err)
			}
			i18nFiles[strings.TrimPrefix(k, "i18n/")] = v
		}
	}

	digest := computeCanonicalDigest(entries)
	return ThemeArchive{
		Manifest:    manifest,
		ManifestRaw: manifestRaw,
		AssetFiles:  assetFiles,
		DistFiles:   distFiles,
		I18nFiles:   i18nFiles,
		TokensJSON:  entries["tokens.json"],
		PreviewPNG:  entries["preview.png"],
		Signature:   sig,
		Digest:      digest,
	}, nil
}

// VerifyThemeSignature verifies pkg.Signature against pkg.Digest using the
// Base64-encoded Ed25519 public key.
func VerifyThemeSignature(pkg ThemeArchive, pubKeyB64 string) error {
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

func validateTokensJSON(raw []byte) error {
	_, err := ParseThemeTokens(raw)
	return err
}

func validateThemeDistFileFor(manifest ThemeManifest, archivePath string, data []byte) error {
	ext := strings.ToLower(path.Ext(archivePath))
	if ext == ".mjs" && manifest.SchemaVersion != AppPlatformSchemaVersion {
		return validateModuleSource(archivePath, data)
	}
	return validateThemeAssetFileFor(manifest.ID, archivePath, data)
}

// validateThemeAssetFile validates an asset without a theme identity (no
// global-name namespace enforcement for stylesheets).
func validateThemeAssetFile(archivePath string, data []byte) error {
	return validateThemeAssetFileFor("", archivePath, data)
}

// validateThemeAssetFileFor validates a theme asset; stylesheets must also keep
// their @keyframes/@font-face names inside the namespace of theme themeID.
func validateThemeAssetFileFor(themeID, archivePath string, data []byte) error {
	ext := strings.ToLower(path.Ext(archivePath))
	switch ext {
	case ".js", ".mjs", ".cjs", ".wasm", ".svg", ".html", ".htm":
		return fmt.Errorf("%w: %q is not allowed in theme assets", ErrSkinScriptForbidden, archivePath)
	}
	if bytes.Contains(bytes.ToLower(data), []byte("<script")) {
		return fmt.Errorf("%w: <script> tag found in %q", ErrSkinScriptForbidden, archivePath)
	}
	if _, ok := allowedSkinAssetExts[ext]; !ok {
		return fmt.Errorf("%w: theme asset %q has disallowed extension %q (only CSS/image/font assets allowed)", ErrInvalidPackage, archivePath, ext)
	}
	if err := validateAssetMagic(archivePath, ext, data); err != nil {
		return err
	}
	if ext == ".css" {
		if err := SanitizeThemeCSSForTheme(data, themeID); err != nil {
			return err
		}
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
