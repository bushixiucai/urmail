package theme

import (
	"bytes"
	"image/png"
	"testing"
)

func TestBuiltinThemeRegistry(t *testing.T) {
	themes := BuiltinThemes()
	if len(themes) != 1 {
		t.Fatalf("expected 1 builtin theme, got %d", len(themes))
	}
	if !IsBuiltinThemeID(BuiltinDefaultID) {
		t.Fatalf("expected %q to be a builtin theme ID", BuiltinDefaultID)
	}
	if !IsBuiltinThemeID(BuiltinHighContrastID) {
		t.Fatalf("expected %q to be a builtin theme ID", BuiltinHighContrastID)
	}
	if IsBuiltinThemeID("custom-theme") {
		t.Fatal("expected custom-theme not to be a builtin theme ID")
	}

	def, ok := GetBuiltinTheme(BuiltinDefaultID)
	if !ok {
		t.Fatalf("expected GetBuiltinTheme(%q) to succeed", BuiltinDefaultID)
	}
	if def.ID != BuiltinDefaultID {
		t.Fatalf("unexpected builtin def: %+v", def)
	}
	if string(def.TokensJSON) != `{"light":{},"dark":{}}` {
		t.Fatalf("expected normalized empty tokens for builtin-default, got %s", string(def.TokensJSON))
	}
	if len(def.StyleVariations) != 3 {
		t.Fatalf("expected 3 builtin style variations, got %d", len(def.StyleVariations))
	}
	if BuiltinDefaultOptions().StyleVariation != "warm-paper" {
		t.Fatalf("unexpected default style variation: %+v", BuiltinDefaultOptions())
	}

	// Mutating returned slice/bytes must not affect registry.
	themes[0].TokensJSON[0] = 'X'
	def2, ok := GetBuiltinTheme(BuiltinDefaultID)
	if !ok || string(def2.TokensJSON) != `{"light":{},"dark":{}}` {
		t.Fatalf("registry mutated via returned slice: %s", string(def2.TokensJSON))
	}

	cfg, err := png.DecodeConfig(bytes.NewReader(def.PreviewPNG))
	if err != nil {
		t.Fatalf("decode preview PNG for %s: %v", def.ID, err)
	}
	if cfg.Width != 800 || cfg.Height != 500 {
		t.Fatalf("unexpected preview dimensions for %s: %dx%d", def.ID, cfg.Width, cfg.Height)
	}
}

func TestNormalizeThemeID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: " builtin-default ", want: BuiltinDefaultID},
		{in: "builtin-default", want: BuiltinDefaultID},
		{in: "", want: ""},
	}
	for _, tc := range cases {
		if got := NormalizeThemeID(tc.in); got != tc.want {
			t.Errorf("NormalizeThemeID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
