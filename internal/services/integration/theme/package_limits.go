package theme

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// maxArchiveFiles bounds the number of regular files in a .urtheme archive.
	maxArchiveFiles = 512
	// maxArchiveCompressionRatio bounds uncompressed/compressed size (zip-bomb guard).
	maxArchiveCompressionRatio = 100
	// archiveRatioFloor is the uncompressed size below which the ratio check is
	// skipped, so tiny, highly compressible archives are not false positives.
	archiveRatioFloor = 1 << 20
	// maxModuleBytes bounds a single ESM entry module.
	maxModuleBytes = 8 << 20
)

// checkArchiveRatio enforces the compression-ratio limit for an archive with
// the given compressed size after totalUncompressed bytes were consumed.
func checkArchiveRatio(compressed int, totalUncompressed int64) error {
	if totalUncompressed <= archiveRatioFloor || compressed <= 0 {
		return nil
	}
	if totalUncompressed/int64(compressed) > maxArchiveCompressionRatio {
		return fmt.Errorf("%w: archive compression ratio exceeds %d:1", ErrInvalidPackage, maxArchiveCompressionRatio)
	}
	return nil
}

func hasPrefixAt(data []byte, off int, sig string) bool {
	return len(data) >= off+len(sig) && string(data[off:off+len(sig)]) == sig
}

// validateAssetMagic verifies that the file content matches its extension so
// that SVG/HTML/script payloads cannot hide behind an image or font name.
func validateAssetMagic(archivePath, ext string, data []byte) error {
	bad := func(want string) error {
		return fmt.Errorf("%w: %q does not look like a valid %s file (content/extension mismatch)", ErrInvalidPackage, archivePath, want)
	}
	switch ext {
	case ".png":
		if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			return bad("PNG")
		}
	case ".jpg", ".jpeg":
		if !bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}) {
			return bad("JPEG")
		}
	case ".gif":
		if !bytes.HasPrefix(data, []byte("GIF87a")) && !bytes.HasPrefix(data, []byte("GIF89a")) {
			return bad("GIF")
		}
	case ".webp":
		if !hasPrefixAt(data, 0, "RIFF") || !hasPrefixAt(data, 8, "WEBP") {
			return bad("WebP")
		}
	case ".avif":
		if !hasPrefixAt(data, 4, "ftyp") || (!hasPrefixAt(data, 8, "avif") && !hasPrefixAt(data, 8, "avis")) {
			return bad("AVIF")
		}
	case ".ico":
		if !bytes.HasPrefix(data, []byte{0, 0, 1, 0}) && !bytes.HasPrefix(data, []byte{0, 0, 2, 0}) {
			return bad("ICO")
		}
	case ".woff":
		if !bytes.HasPrefix(data, []byte("wOFF")) {
			return bad("WOFF")
		}
	case ".woff2":
		if !bytes.HasPrefix(data, []byte("wOF2")) {
			return bad("WOFF2")
		}
	case ".ttf":
		if !bytes.HasPrefix(data, []byte{0, 1, 0, 0}) && !bytes.HasPrefix(data, []byte("true")) {
			return bad("TrueType")
		}
	case ".otf":
		if !bytes.HasPrefix(data, []byte("OTTO")) {
			return bad("OpenType")
		}
	case ".eot":
		if len(data) < 36 || data[34] != 0x4C || data[35] != 0x50 {
			return bad("EOT")
		}
	case ".css":
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return bad("CSS")
		}
		head := bytes.TrimLeft(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), " \t\r\n")
		if bytes.HasPrefix(head, []byte("<")) {
			return bad("CSS")
		}
		return nil
	}
	// Defense in depth: nothing that sniffs as markup may pass as a binary asset.
	head := bytes.ToLower(bytes.TrimLeft(data[:min(len(data), 512)], " \t\r\n\xef\xbb\xbf"))
	for _, marker := range []string{"<svg", "<!doctype", "<html", "<?xml", "<script", "<body", "<iframe"} {
		if bytes.HasPrefix(head, []byte(marker)) {
			return fmt.Errorf("%w: %q looks like markup, not a %s asset", ErrSkinScriptForbidden, archivePath, ext)
		}
	}
	return nil
}

var (
	moduleStaticImportRe  = regexp.MustCompile(`(?:^|[^\w$.])(?:import|export)\s*(?:[\w$*{},\s]*?\s*from\s*)?(["'])([^"'\n]+)["']`)
	moduleDynamicImportRe = regexp.MustCompile("import\\s*\\(\\s*([\"'`])([^\"'`\\n]+)[\"'`]")
	moduleForbiddenCalls  = []string{"importscripts(", "serviceworker.register("}
)

// moduleSpecifierAllowed reports whether an ESM specifier stays inside the
// package or refers to a bare runtime-provided module (resolved by the host
// import map).
func moduleSpecifierAllowed(spec string) bool {
	s := strings.ToLower(strings.TrimSpace(spec))
	switch {
	case s == "":
		return false
	case strings.HasPrefix(s, "//"), strings.HasPrefix(s, "/"), strings.HasPrefix(s, "\\"):
		return false
	case strings.HasPrefix(s, "./"), strings.HasPrefix(s, "../"):
		for _, seg := range strings.Split(s, "/") {
			if seg == ".." {
				return false
			}
		}
		return true
	}
	// Anything with a scheme (http:, https:, data:, blob:, javascript:, file:, ws:, node:...) is external.
	if i := strings.Index(s, ":"); i > 0 && !strings.ContainsAny(s[:i], "/@") {
		return false
	}
	return true
}

// validateModuleSource applies the extra static checks for dist/*.mjs entry
// modules: UTF-8 text, no NUL bytes, no markup, and no imports of external
// resources or scheme-based specifiers.
func validateModuleSource(archivePath string, data []byte) error {
	if len(data) > maxModuleBytes {
		return fmt.Errorf("%w: module %q exceeds %d bytes", ErrInvalidPackage, archivePath, maxModuleBytes)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return fmt.Errorf("%w: module %q must be UTF-8 text without NUL bytes", ErrInvalidPackage, archivePath)
	}
	lower := bytes.ToLower(data)
	if bytes.Contains(lower, []byte("<script")) || bytes.Contains(lower, []byte("</script")) {
		return fmt.Errorf("%w: <script> tag found in %q", ErrSkinScriptForbidden, archivePath)
	}
	head := bytes.TrimLeft(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), " \t\r\n")
	if bytes.HasPrefix(head, []byte("<")) {
		return fmt.Errorf("%w: module %q looks like markup", ErrSkinScriptForbidden, archivePath)
	}
	for _, call := range moduleForbiddenCalls {
		if bytes.Contains(lower, []byte(call)) {
			return fmt.Errorf("%w: %s is forbidden in module %q", ErrSkinScriptForbidden, strings.TrimSuffix(call, "("), archivePath)
		}
	}
	for _, m := range moduleStaticImportRe.FindAllSubmatch(data, -1) {
		if !moduleSpecifierAllowed(string(m[2])) {
			return fmt.Errorf("%w: module %q imports forbidden specifier %q", ErrSkinScriptForbidden, archivePath, m[2])
		}
	}
	for _, m := range moduleDynamicImportRe.FindAllSubmatch(data, -1) {
		if !moduleSpecifierAllowed(string(m[2])) {
			return fmt.Errorf("%w: module %q dynamically imports forbidden specifier %q", ErrSkinScriptForbidden, archivePath, m[2])
		}
	}
	return nil
}
