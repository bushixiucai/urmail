package theme

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"testing"
)

func TestBuiltinThemeRegistry(t *testing.T) {
	themes := BuiltinThemes()
	if len(themes) == 0 {
		t.Fatal("expected at least one builtin theme")
	}
	if !IsBuiltinThemeID(BuiltinVellumID) {
		t.Fatalf("expected %q to be a builtin theme ID", BuiltinVellumID)
	}
	if !IsBuiltinThemeID(BuiltinFrostID) {
		t.Fatalf("expected %q to be a builtin theme ID", BuiltinFrostID)
	}
	if IsBuiltinThemeID("custom-theme") {
		t.Fatal("expected custom-theme not to be a builtin theme ID")
	}

	vellum, ok := GetBuiltinTheme(BuiltinVellumID)
	if !ok {
		t.Fatalf("expected GetBuiltinTheme(%q) to succeed", BuiltinVellumID)
	}
	if vellum.ID != BuiltinVellumID || vellum.Manifest.ID != BuiltinVellumID {
		t.Fatalf("unexpected vellum builtin def: %+v", vellum)
	}
	if string(vellum.TokensJSON) != `{"light":{},"dark":{}}` {
		t.Fatalf("expected normalized empty tokens for builtin-vellum, got %s", string(vellum.TokensJSON))
	}

	// Mutating returned slice/bytes must not affect registry.
	themes[0].TokensJSON[0] = 'X'
	vellum2, ok := GetBuiltinTheme(BuiltinVellumID)
	if !ok || string(vellum2.TokensJSON) != `{"light":{},"dark":{}}` {
		t.Fatalf("registry mutated via returned slice: %s", string(vellum2.TokensJSON))
	}

	frost, ok := GetBuiltinTheme(BuiltinFrostID)
	if !ok {
		t.Fatalf("expected GetBuiltinTheme(%q) to succeed", BuiltinFrostID)
	}
	if frost.ID != BuiltinFrostID || frost.Manifest.ID != BuiltinFrostID {
		t.Fatalf("unexpected frost builtin def: %+v", frost)
	}
	if frost.Manifest.Compatibility == nil || frost.Manifest.Compatibility.WebmailAPI != "^1.1.0" {
		t.Fatalf("unexpected frost compatibility: %+v", frost.Manifest.Compatibility)
	}
	parsedTokens, err := ParseThemeTokens(frost.TokensJSON)
	if err != nil {
		t.Fatalf("ParseThemeTokens(frost): %v", err)
	}
	if parsedTokens.Light["--brand-primary"] != "#0284c7" || parsedTokens.Dark["--brand-primary"] != "#38bdf8" {
		t.Fatalf("unexpected frost tokens: light=%q dark=%q", parsedTokens.Light["--brand-primary"], parsedTokens.Dark["--brand-primary"])
	}
	if len(parsedTokens.Light) != 17 || len(parsedTokens.Dark) != 17 {
		t.Fatalf("expected 17 light and 17 dark tokens for frost, got %d light, %d dark", len(parsedTokens.Light), len(parsedTokens.Dark))
	}
	var opts ThemeOptionsPayload
	if err := json.Unmarshal(frost.DefaultOptions, &opts); err != nil {
		t.Fatalf("unmarshal frost DefaultOptions: %v", err)
	}
	if opts.Radius != "sharp" || opts.FontStack != "sans" || opts.DensityDefault != "compact" || opts.Layout.Sidebar != "floating" {
		t.Fatalf("unexpected frost DefaultOptions: %+v", opts)
	}
	for _, b := range []BuiltinThemeDef{vellum, frost} {
		cfg, err := png.DecodeConfig(bytes.NewReader(b.PreviewPNG))
		if err != nil {
			t.Fatalf("decode preview PNG for %s: %v", b.ID, err)
		}
		if cfg.Width != 800 || cfg.Height != 500 {
			t.Fatalf("unexpected preview dimensions for %s: %dx%d", b.ID, cfg.Width, cfg.Height)
		}
	}
}

func TestServiceEnsureBuiltinThemes(t *testing.T) {
	store := newMemoryThemeStore()
	svc := NewService(store)
	ctx := context.Background()

	if err := svc.EnsureBuiltinThemes(ctx); err != nil {
		t.Fatalf("EnsureBuiltinThemes: %v", err)
	}

	for _, b := range BuiltinThemes() {
		rec, err := svc.GetTheme(ctx, b.ID)
		if err != nil {
			t.Fatalf("GetTheme(%q): %v", b.ID, err)
		}
		if !rec.IsBuiltin || rec.Status != StatusRunning {
			t.Fatalf("unexpected builtin theme record %q: %+v", b.ID, rec)
		}
	}
}
