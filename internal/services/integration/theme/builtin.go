package theme

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
)

//go:embed builtin/vellum/preview.png
var vellumPreviewPNG []byte

// BuiltinThemeDef describes a built-in theme shipped with urMail.
type BuiltinThemeDef struct {
	ID             string
	Manifest       ThemeManifest
	TokensJSON     []byte
	PreviewPNG     []byte
	DefaultOptions json.RawMessage
}

var builtinThemeRegistry = []BuiltinThemeDef{
	{
		ID:         BuiltinVellumID,
		Manifest:   BuiltinVellumManifest(),
		TokensJSON: []byte(`{"light":{},"dark":{}}`),
		PreviewPNG: vellumPreviewPNG,
	},
}

// BuiltinThemes returns a copy of all registered built-in theme definitions.
func BuiltinThemes() []BuiltinThemeDef {
	out := make([]BuiltinThemeDef, len(builtinThemeRegistry))
	for i, b := range builtinThemeRegistry {
		out[i] = cloneBuiltinThemeDef(b)
	}
	return out
}

// GetBuiltinTheme looks up a built-in theme definition by ID.
// Accepts "builtin-vellum" as a read-side compatibility alias for BuiltinDefaultID.
func GetBuiltinTheme(id string) (BuiltinThemeDef, bool) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "builtin-vellum" {
		trimmed = BuiltinDefaultID
	}
	for _, b := range builtinThemeRegistry {
		if b.ID == trimmed {
			return cloneBuiltinThemeDef(b), true
		}
	}
	return BuiltinThemeDef{}, false
}

// IsBuiltinThemeID reports whether id belongs to a registered built-in theme.
func IsBuiltinThemeID(id string) bool {
	_, ok := GetBuiltinTheme(id)
	return ok
}

func cloneBuiltinThemeDef(b BuiltinThemeDef) BuiltinThemeDef {
	b.TokensJSON = slices.Clone(b.TokensJSON)
	b.PreviewPNG = slices.Clone(b.PreviewPNG)
	b.DefaultOptions = slices.Clone(b.DefaultOptions)
	return b
}
