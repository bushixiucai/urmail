package theme

import (
	"errors"
	"strings"
	"testing"
)

func TestParseThemeTokens_EmptyAndNull(t *testing.T) {
	cases := [][]byte{
		nil,
		[]byte(""),
		[]byte("   "),
		[]byte("null"),
		[]byte("{}"),
	}
	for _, raw := range cases {
		tok, err := ParseThemeTokens(raw)
		if err != nil {
			t.Fatalf("ParseThemeTokens(%q) unexpected error: %v", string(raw), err)
		}
		if len(tok.Light) != 0 || len(tok.Dark) != 0 {
			t.Fatalf("expected empty maps for %q, got %+v", string(raw), tok)
		}
		norm, err := tok.MarshalNormalized()
		if err != nil {
			t.Fatalf("MarshalNormalized error: %v", err)
		}
		if string(norm) != `{"light":{},"dark":{}}` {
			t.Fatalf("expected empty normalized JSON, got %s", string(norm))
		}
	}
}

func TestParseThemeTokens_NestedAndLegacy(t *testing.T) {
	nested := []byte(`{
		"light": {
			"--um-ground": " #ffffff ",
			"--brand-accent": "#2563eb",
			"--vellum-legacy": "#f8fafc",
			"--z-index": "999",
			"--tw-bg": "#000000"
		},
		"dark": {
			"--um-ground": "#0f172a",
			"--brand-accent": "#60a5fa"
		},
		"extra": {"ignored": true}
	}`)
	tok, err := ParseThemeTokens(nested)
	if err != nil {
		t.Fatalf("ParseThemeTokens nested error: %v", err)
	}
	if tok.Light["--um-ground"] != "#ffffff" || tok.Light["--brand-accent"] != "#2563eb" {
		t.Fatalf("unexpected light tokens: %+v", tok.Light)
	}
	if _, ok := tok.Light["--vellum-legacy"]; ok {
		t.Fatal("expected removed --vellum-legacy to be dropped")
	}
	if _, ok := tok.Light["--z-index"]; ok {
		t.Fatal("expected non-whitelisted --z-index to be dropped")
	}
	if _, ok := tok.Light["--tw-bg"]; ok {
		t.Fatal("expected non-whitelisted --tw-bg to be dropped")
	}
	if tok.Dark["--um-ground"] != "#0f172a" || tok.Dark["--brand-accent"] != "#60a5fa" {
		t.Fatalf("unexpected dark tokens: %+v", tok.Dark)
	}

	legacy := []byte(`{"--um-ground":"#fafafa","--brand-primary":"#111827","--bad-key":"1"}`)
	tokLegacy, err := ParseThemeTokens(legacy)
	if err != nil {
		t.Fatalf("ParseThemeTokens legacy error: %v", err)
	}
	if tokLegacy.Light["--um-ground"] != "#fafafa" || tokLegacy.Light["--brand-primary"] != "#111827" {
		t.Fatalf("unexpected legacy light tokens: %+v", tokLegacy.Light)
	}
	if _, ok := tokLegacy.Light["--bad-key"]; ok {
		t.Fatal("expected --bad-key to be dropped")
	}
	if len(tokLegacy.Dark) != 0 {
		t.Fatalf("expected empty dark tokens for legacy flat map, got %+v", tokLegacy.Dark)
	}
}

func TestParseThemeTokens_ValueSafety(t *testing.T) {
	unsafe := []byte(`{
		"light": {
			"--um-empty": "   ",
			"--um-long": "` + strings.Repeat("a", 257) + `",
			"--um-brace1": "red { color: blue }",
			"--um-brace2": "red }",
			"--um-semi": "#fff; color: red",
			"--um-lt": "<script>",
			"--um-gt": "1 > 0",
			"--um-url": "URL(https://evil.example/x.png)",
			"--um-import": "@ImPoRt url(x)",
			"--um-expr": "EXPRESSION(alert(1))",
			"--um-ok": "rgb(15, 23, 42)"
		}
	}`)
	tok, err := ParseThemeTokens(unsafe)
	if err != nil {
		t.Fatalf("ParseThemeTokens error: %v", err)
	}
	if len(tok.Light) != 1 || tok.Light["--um-ok"] != "rgb(15, 23, 42)" {
		t.Fatalf("expected only --um-ok to survive sanitization, got %+v", tok.Light)
	}
}

func TestParseThemeTokens_AcceptsUMNamespace(t *testing.T) {
	raw := []byte(`{
		"light": {
			"--um-bg-ground": "#ffffff",
			"--um-ext-ai-accent": "#3b82f6",
			"--vellum-legacy": "#f8fafc",
			"--brand-primary": "#2563eb",
			"--other-invalid": "1"
		},
		"dark": {
			"--um-bg-ground": "#0f172a"
		}
	}`)
	tok, err := ParseThemeTokens(raw)
	if err != nil {
		t.Fatalf("ParseThemeTokens error: %v", err)
	}
	if tok.Light["--um-bg-ground"] != "#ffffff" || tok.Light["--um-ext-ai-accent"] != "#3b82f6" {
		t.Fatalf("expected --um-* tokens to be accepted, got %+v", tok.Light)
	}
	if _, ok := tok.Light["--vellum-legacy"]; ok {
		t.Fatal("expected --vellum-legacy to be dropped")
	}
	if tok.Light["--brand-primary"] != "#2563eb" {
		t.Fatalf("expected --brand-* tokens to remain accepted, got %+v", tok.Light)
	}
	if _, ok := tok.Light["--other-invalid"]; ok {
		t.Fatal("expected --other-invalid to be dropped")
	}
	if tok.Dark["--um-bg-ground"] != "#0f172a" {
		t.Fatalf("unexpected dark --um-bg-ground: %+v", tok.Dark)
	}
}

func TestParseThemeTokens_InvalidStructures(t *testing.T) {
	invalid := [][]byte{
		[]byte(`{invalid`),
		[]byte(`["--vellum-ground"]`),
		[]byte(`"string"`),
		[]byte(`123`),
		[]byte(`{"--vellum-ground": 123}`),
		[]byte(`{"light": ["--vellum-ground"]}`),
		[]byte(`{"dark": {"--vellum-ground": 42}}`),
	}
	for _, raw := range invalid {
		if _, err := ParseThemeTokens(raw); !errors.Is(err, ErrInvalidPackage) {
			t.Fatalf("expected ErrInvalidPackage for %q, got %v", string(raw), err)
		}
	}
}
