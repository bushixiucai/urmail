package theme

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed builtin/frost/manifest.json
var frostManifestJSON []byte

//go:embed builtin/frost/tokens.json
var frostTokensJSON []byte

//go:embed builtin/frost/preview.png
var frostPreviewPNG []byte

//go:embed builtin/vellum/preview.png
var vellumPreviewPNG []byte

var frostDefaultOptions = json.RawMessage(`{"radius":"sharp","font_stack":"sans","color_mode_default":"system","density_default":"compact","layout":{"sidebar":"floating","list_row":"two_line","reading_pane":"card","compose":"dock","topbar":"standalone"}}`)

// BuiltinThemeDef describes a built-in theme shipped with urMail.
type BuiltinThemeDef struct {
	ID             string
	Manifest       ThemeManifest
	TokensJSON     []byte
	PreviewPNG     []byte
	DefaultOptions json.RawMessage
}

func mustParseBuiltinManifest(raw []byte) ThemeManifest {
	m, err := ParseThemeManifest(raw)
	if err != nil {
		panic(fmt.Sprintf("theme: invalid embedded builtin manifest: %v", err))
	}
	return m
}

var builtinThemeRegistry = []BuiltinThemeDef{
	{
		ID:         BuiltinVellumID,
		Manifest:   BuiltinVellumManifest(),
		TokensJSON: []byte(`{"light":{},"dark":{}}`),
		PreviewPNG: vellumPreviewPNG,
	},
	{
		ID:             BuiltinFrostID,
		Manifest:       mustParseBuiltinManifest(frostManifestJSON),
		TokensJSON:     NormalizeThemeTokensJSON(frostTokensJSON),
		PreviewPNG:     frostPreviewPNG,
		DefaultOptions: frostDefaultOptions,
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
func GetBuiltinTheme(id string) (BuiltinThemeDef, bool) {
	trimmed := strings.TrimSpace(id)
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
