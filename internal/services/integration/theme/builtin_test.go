package theme

import (
	"context"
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
