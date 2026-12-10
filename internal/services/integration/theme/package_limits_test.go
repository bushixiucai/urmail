package theme

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"strings"
	"testing"
)

const limitsManifest = `{"schema_version":2,"kind":"theme","id":"limits-theme","name":"Limits","version":"1.0.0","publisher":"urmail-official","compatibility":{"webmail_api":"^1.0.0"},"frontend":{"entry":"dist/theme.mjs"}}`

// rawTarGz builds an archive without any of PackThemeArchive's validation.
func rawTarGz(t *testing.T, entries map[string][]byte, order []string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, name := range order {
		data := entries[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUnpackThemeArchiveRejectsTooManyFiles(t *testing.T) {
	entries := map[string][]byte{"manifest.json": []byte(limitsManifest)}
	order := []string{"manifest.json"}
	for i := 0; i < maxArchiveFiles; i++ {
		name := fmt.Sprintf("assets/f%04d.css", i)
		entries[name] = []byte(`[data-urmail-skin="active"] a{color:red}`)
		order = append(order, name)
	}
	_, err := UnpackThemeArchive(rawTarGz(t, entries, order))
	if err == nil || !errors.Is(err, ErrInvalidPackage) || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("expected file-count rejection, got %v", err)
	}
}

func TestUnpackThemeArchiveRejectsCompressionBomb(t *testing.T) {
	bomb := bytes.Repeat([]byte(" "), 8<<20)
	entries := map[string][]byte{"manifest.json": []byte(limitsManifest), "assets/bomb.css": bomb}
	_, err := UnpackThemeArchive(rawTarGz(t, entries, []string{"manifest.json", "assets/bomb.css"}))
	if err == nil || !strings.Contains(err.Error(), "compression ratio") {
		t.Fatalf("expected compression ratio rejection, got %v", err)
	}
}

func TestCheckArchiveRatioSkipsTinyArchives(t *testing.T) {
	if err := checkArchiveRatio(10, 500<<10); err != nil {
		t.Fatalf("archives below the floor must not trip the ratio check: %v", err)
	}
	if err := checkArchiveRatio(1<<20, 50<<20); err != nil {
		t.Fatalf("ratio 50:1 must pass: %v", err)
	}
	if err := checkArchiveRatio(1<<20, 101<<20); err == nil {
		t.Fatal("ratio above 100:1 must fail")
	}
}

func TestValidateAssetMagic(t *testing.T) {
	good := map[string][]byte{
		".png":   []byte("\x89PNG\r\n\x1a\nrest"),
		".jpg":   {0xFF, 0xD8, 0xFF, 0xE0, 0},
		".jpeg":  {0xFF, 0xD8, 0xFF, 0xE0, 0},
		".gif":   []byte("GIF89a...."),
		".webp":  []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
		".avif":  []byte("\x00\x00\x00\x18ftypavif\x00\x00"),
		".ico":   {0, 0, 1, 0, 1, 0},
		".woff":  []byte("wOFF...."),
		".woff2": []byte("wOF2...."),
		".ttf":   {0, 1, 0, 0, 0},
		".otf":   []byte("OTTO...."),
		".css":   []byte(`[data-urmail-skin="active"] a{}`),
	}
	for ext, data := range good {
		if err := validateAssetMagic("assets/x"+ext, ext, data); err != nil {
			t.Errorf("%s: expected accept, got %v", ext, err)
		}
	}
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	html := []byte("<!DOCTYPE html><html></html>")
	for _, ext := range []string{".png", ".jpg", ".gif", ".webp", ".avif", ".ico", ".woff", ".woff2", ".ttf", ".otf", ".eot", ".css"} {
		for name, data := range map[string][]byte{"svg": svg, "html": html, "empty": nil, "text": []byte("hello world, not an asset")} {
			if ext == ".css" && (name == "empty" || name == "text") {
				continue // plain text is structurally valid CSS magic; SanitizeThemeCSS judges content
			}
			if err := validateAssetMagic("assets/x"+ext, ext, data); err == nil {
				t.Errorf("%s disguised as %s must be rejected", name, ext)
			}
		}
	}
	if err := validateAssetMagic("assets/x.css", ".css", []byte{0xff, 0xfe, 'a'}); err == nil {
		t.Error("non UTF-8 css must be rejected")
	}
	if err := validateAssetMagic("assets/x.css", ".css", []byte("a{}\x00")); err == nil {
		t.Error("css with NUL must be rejected")
	}
}

func TestPackThemeArchiveRejectsDisguisedAssets(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	for _, name := range []string{"img.png", "font.woff2", "icon.ico", "photo.webp"} {
		_, _, _, err := PackThemeArchive(ThemeArchive{
			ManifestRaw: []byte(limitsManifest),
			AssetFiles:  map[string][]byte{name: svg},
		}, nil)
		if err == nil {
			t.Errorf("%s with svg content must be rejected", name)
		}
	}
	_, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: []byte(limitsManifest),
		PreviewPNG:  svg,
	}, nil)
	if err == nil {
		t.Error("preview.png with svg content must be rejected")
	}
}

func TestValidateModuleSource(t *testing.T) {
	good := []string{
		`import React from "react"; import {a} from "@urmail/sdk"; export default function(){}`,
		`import "./chunk.mjs"; export * from "./other.mjs";`,
		`const m = await import("./lazy.mjs");`,
		`export const x = 1;`,
	}
	for _, src := range good {
		if err := validateModuleSource("dist/theme.mjs", []byte(src)); err != nil {
			t.Errorf("expected accept for %q: %v", src, err)
		}
	}
	bad := map[string]string{
		"https import":     `import x from "https://evil.test/x.mjs";`,
		"http side effect": `import "http://evil.test/x.mjs";`,
		"protocol rel":     `import x from "//evil.test/x.mjs";`,
		"data import":      `import x from "data:text/javascript,alert(1)";`,
		"blob import":      `import x from "blob:https://x/y";`,
		"javascript":       `import x from "javascript:alert(1)";`,
		"export from":      `export * from "https://evil.test/x.mjs";`,
		"export named":     `export { a, b as c } from 'https://evil.test/x.mjs';`,
		"dynamic":          `import("https://evil.test/x.mjs")`,
		"dynamic spaced":   "import (\n 'https://evil.test/x.mjs')",
		"absolute":         `import x from "/api/v1/something.js";`,
		"traversal":        `import x from "./../../x.mjs";`,
		"node scheme":      `import fs from "node:fs";`,
		"multiline":        "import {\n a,\n b\n} from \"https://evil.test/x.mjs\";",
		"importScripts":    `importScripts("x.js")`,
		"script tag":       `const s = "<script>alert(1)</script>";`,
		"markup":           `<html></html>`,
		"nul":              "export const a = 1;\x00",
		"invalid utf8":     "export const a = '\xff';",
	}
	for name, src := range bad {
		if err := validateModuleSource("dist/theme.mjs", []byte(src)); err == nil {
			t.Errorf("%s: expected rejection for %q", name, src)
		}
	}
	if err := validateModuleSource("dist/theme.mjs", bytes.Repeat([]byte("a"), maxModuleBytes+1)); err == nil {
		t.Error("oversize module must be rejected")
	}
}

func TestPackThemeArchiveValidatesMjs(t *testing.T) {
	_, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: []byte(limitsManifest),
		DistFiles:   map[string][]byte{"theme.mjs": []byte(`import x from "https://evil.test/x.mjs";`)},
	}, nil)
	if err == nil || !errors.Is(err, ErrSkinScriptForbidden) {
		t.Fatalf("expected forbidden external import, got %v", err)
	}
	if _, _, _, err := PackThemeArchive(ThemeArchive{
		ManifestRaw: []byte(limitsManifest),
		DistFiles:   map[string][]byte{"theme.mjs": []byte(`export const ok = 1;`)},
	}, nil); err != nil {
		t.Fatalf("valid module must pack: %v", err)
	}
}
