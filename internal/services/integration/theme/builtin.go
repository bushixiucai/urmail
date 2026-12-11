// Package theme provides built-in urMail theme definitions, CSS design token
// sanitization/merging, and appearance settings persistence.
package theme

import (
	_ "embed"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
)

//go:embed builtin/default/preview.png
var defaultPreviewPNG []byte

// Built-in theme IDs and appearance scope constants.
const (
	BuiltinDefaultID      = "builtin-default"
	BuiltinHighContrastID = "builtin-high-contrast"

	ScopePlatform = "platform"
	ScopeDomain   = "domain"
)

// Theme and appearance store sentinel errors.
var (
	ErrNilStore      = errors.New("theme: nil store")
	ErrThemeNotFound = errors.New("theme: theme not found")
	ErrInvalidScope  = errors.New("theme: invalid assignment scope")
	ErrInvalidTokens = errors.New("theme: invalid tokens")
)

// OptionSchema describes the JSON-Schema-style property map for theme custom options.
type OptionSchema struct {
	Properties map[string]map[string]any `json:"properties,omitempty"`
}

// StyleVariation declares a named style preset (palette/tokens/defaults) for the built-in theme.
type StyleVariation struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	NameI18n       map[string]string `json:"name_i18n,omitempty"`
	Description    string            `json:"description,omitempty"`
	Tokens         ThemeTokens       `json:"tokens"`
	DefaultOptions map[string]any    `json:"default_options,omitempty"`
	Swatches       []string          `json:"swatches,omitempty"`
}

// ResolvedTheme represents the effective built-in theme resolved for a domain or platform,
// including design tokens, default options, fallback indicator, and CSP header.
type ResolvedTheme struct {
	ID             string          `json:"id"`
	Version        string          `json:"version"`
	Tokens         json.RawMessage `json:"tokens,omitempty"`
	DefaultOptions json.RawMessage `json:"default_options,omitempty"`
	Fallback       bool            `json:"fallback"`
	CSPHeader      string          `json:"csp_header"`
}

// BuiltinThemeDef describes a built-in theme shipped with urMail.
type BuiltinThemeDef struct {
	ID              string
	Name            string
	Version         string
	Description     string
	TokensJSON      []byte
	PreviewPNG      []byte
	DefaultOptions  ThemeOptionsPayload
	StyleVariations []StyleVariation
}

// NormalizeThemeID trims surrounding whitespace from a theme ID.
func NormalizeThemeID(id string) string {
	return strings.TrimSpace(id)
}

// IsBuiltinThemeID reports whether id belongs to a built-in theme.
func IsBuiltinThemeID(id string) bool {
	switch NormalizeThemeID(id) {
	case BuiltinDefaultID, BuiltinHighContrastID:
		return true
	default:
		return false
	}
}

// BuiltinDefaultConfigSchema returns the custom option schema for builtin-default.
func BuiltinDefaultConfigSchema() OptionSchema {
	return OptionSchema{}
}

// BuiltinDefaultOptions returns the default ThemeOptionsPayload for builtin-default.
func BuiltinDefaultOptions() ThemeOptionsPayload {
	return ThemeOptionsPayload{
		StyleVariation: "warm-paper",
	}
}

// BuiltinDefaultTokens returns the base ThemeTokens for builtin-default.
func BuiltinDefaultTokens() ThemeTokens {
	return ThemeTokens{
		Light: map[string]string{},
		Dark:  map[string]string{},
	}
}

// BuiltinDefaultStyleVariations returns a cloned slice of the built-in style variations.
func BuiltinDefaultStyleVariations() []StyleVariation {
	raw := []StyleVariation{
		{
			ID:          "warm-paper",
			Name:        "Vellum Editorial",
			NameI18n:    map[string]string{"zh-CN": "暖纸墨韵 Vellum Editorial", "en": "Vellum Editorial"},
			Description: "Warm vellum paper and near-black ink; hairline rules, one quiet accent",
			Tokens: ThemeTokens{
				Light: map[string]string{
					"--um-ground":        "#f9f7f3",
					"--um-surface":       "#ffffff",
					"--um-surface-muted": "#f2efe9",
					"--um-border":        "rgba(28, 25, 23, 0.08)",
					"--um-ink":           "#1c1917",
					"--um-ink-secondary": "#57534e",
					"--um-sidebar":       "#f4f1ea",
					"--um-nav-active":    "#eae5db",
					"--brand-primary":    "#2563eb",
				},
				Dark: map[string]string{
					"--um-ground":        "#161513",
					"--um-surface":       "#1d1b18",
					"--um-surface-muted": "#25221e",
					"--um-border":        "rgba(237, 234, 228, 0.08)",
					"--um-ink":           "#edeae4",
					"--um-ink-secondary": "#b8b2a7",
					"--um-sidebar":       "#12110f",
					"--um-nav-active":    "#2a2722",
					"--brand-primary":    "#60a5fa",
				},
			},
			Swatches: []string{"#f9f7f3", "#1c1917", "#2563eb"},
		},
		{
			ID:          "inkstone",
			Name:        "Inkstone",
			NameI18n:    map[string]string{"zh-CN": "砚台玄青", "en": "Inkstone"},
			Description: "Cool graphite neutrals paired with indigo accent",
			Tokens: ThemeTokens{
				Light: map[string]string{
					"--um-ground":        "#f5f6f8",
					"--um-surface":       "#ffffff",
					"--um-surface-muted": "#eceef2",
					"--um-border":        "#dfe3ea",
					"--um-ink":           "#111827",
					"--um-ink-secondary": "#4b5563",
					"--brand-primary":    "#4f46e5",
				},
				Dark: map[string]string{
					"--um-ground":        "#0f1117",
					"--um-surface":       "#161922",
					"--um-surface-muted": "#1e222e",
					"--um-border":        "#2a2f3d",
					"--um-ink":           "#f3f4f6",
					"--um-ink-secondary": "#9ca3af",
					"--brand-primary":    "#818cf8",
				},
			},
			Swatches: []string{"#f5f6f8", "#111827", "#4f46e5"},
		},
		{
			ID:          "mist-blue",
			Name:        "Mist Blue",
			NameI18n:    map[string]string{"zh-CN": "雾蓝晴岚", "en": "Mist Blue"},
			Description: "Soft slate-blue atmosphere for calm focus",
			Tokens: ThemeTokens{
				Light: map[string]string{
					"--um-ground":        "#f3f7fa",
					"--um-surface":       "#ffffff",
					"--um-surface-muted": "#e8f0f6",
					"--um-border":        "#d6e3ee",
					"--um-ink":           "#0f172a",
					"--um-ink-secondary": "#475569",
					"--brand-primary":    "#0284c7",
				},
				Dark: map[string]string{
					"--um-ground":        "#0b1219",
					"--um-surface":       "#111b26",
					"--um-surface-muted": "#182534",
					"--um-border":        "#233548",
					"--um-ink":           "#f1f5f9",
					"--um-ink-secondary": "#94a3b8",
					"--brand-primary":    "#38bdf8",
				},
			},
			Swatches: []string{"#f3f7fa", "#0f172a", "#0284c7"},
		},
	}
	return raw
}

// BuiltinThemes returns a copy of all registered built-in theme definitions.
func BuiltinThemes() []BuiltinThemeDef {
	return []BuiltinThemeDef{
		{
			ID:              BuiltinDefaultID,
			Name:            "Default",
			Version:         "1.0.0",
			Description:     "Built-in urMail default webmail theme",
			TokensJSON:      []byte(`{"light":{},"dark":{}}`),
			PreviewPNG:      slices.Clone(defaultPreviewPNG),
			DefaultOptions:  BuiltinDefaultOptions(),
			StyleVariations: BuiltinDefaultStyleVariations(),
		},
	}
}

// GetBuiltinTheme looks up a built-in theme definition by ID.
func GetBuiltinTheme(id string) (BuiltinThemeDef, bool) {
	trimmed := NormalizeThemeID(id)
	for _, b := range BuiltinThemes() {
		if b.ID == trimmed {
			return cloneBuiltinThemeDef(b), true
		}
	}
	return BuiltinThemeDef{}, false
}

func cloneBuiltinThemeDef(b BuiltinThemeDef) BuiltinThemeDef {
	b.TokensJSON = slices.Clone(b.TokensJSON)
	b.PreviewPNG = slices.Clone(b.PreviewPNG)
	if len(b.StyleVariations) > 0 {
		cloned := make([]StyleVariation, len(b.StyleVariations))
		for i, v := range b.StyleVariations {
			v.NameI18n = maps.Clone(v.NameI18n)
			v.Tokens.Light = maps.Clone(v.Tokens.Light)
			v.Tokens.Dark = maps.Clone(v.Tokens.Dark)
			v.DefaultOptions = maps.Clone(v.DefaultOptions)
			v.Swatches = slices.Clone(v.Swatches)
			cloned[i] = v
		}
		b.StyleVariations = cloned
	}
	return b
}
