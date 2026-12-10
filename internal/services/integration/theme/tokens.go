package theme

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var tokenNamePattern = regexp.MustCompile(`^--(um|brand)-[a-z0-9-]+$`)

// ThemeTokens holds normalized light and dark CSS custom property maps for a theme.
type ThemeTokens struct { //nolint:revive // public API type name specified by theme contract
	Light map[string]string `json:"light"`
	Dark  map[string]string `json:"dark"`
}

// ParseThemeTokens parses raw tokens.json bytes into a sanitized ThemeTokens struct.
//   - Empty, null, or "{}" inputs return empty Light and Dark maps with no error.
//   - If the top-level JSON object contains "light" or "dark", it is parsed as the
//     nested format {"light":{...},"dark":{...}}.
//   - Otherwise, it is parsed as a legacy flat map {"--vellum-...": "..."} into Light
//     with an empty Dark map.
//   - Non-whitelisted token names and unsafe values are dropped by SanitizeThemeTokens.
func ParseThemeTokens(raw []byte) (ThemeTokens, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return ThemeTokens{
			Light: map[string]string{},
			Dark:  map[string]string{},
		}, nil
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil || top == nil {
		return ThemeTokens{}, fmt.Errorf("%w: tokens.json must be a valid JSON object", ErrInvalidPackage)
	}

	_, hasLight := top["light"]
	_, hasDark := top["dark"]
	if hasLight || hasDark {
		out := ThemeTokens{
			Light: map[string]string{},
			Dark:  map[string]string{},
		}
		if rawLight, ok := top["light"]; ok {
			lt := bytes.TrimSpace(rawLight)
			if len(lt) > 0 && !bytes.Equal(lt, []byte("null")) {
				var m map[string]string
				if err := json.Unmarshal(lt, &m); err != nil || m == nil {
					return ThemeTokens{}, fmt.Errorf("%w: tokens.light must be a JSON string map", ErrInvalidPackage)
				}
				out.Light = m
			}
		}
		if rawDark, ok := top["dark"]; ok {
			dk := bytes.TrimSpace(rawDark)
			if len(dk) > 0 && !bytes.Equal(dk, []byte("null")) {
				var m map[string]string
				if err := json.Unmarshal(dk, &m); err != nil || m == nil {
					return ThemeTokens{}, fmt.Errorf("%w: tokens.dark must be a JSON string map", ErrInvalidPackage)
				}
				out.Dark = m
			}
		}
		return SanitizeThemeTokens(out), nil
	}

	var flat map[string]string
	if err := json.Unmarshal(trimmed, &flat); err != nil || flat == nil {
		return ThemeTokens{}, fmt.Errorf("%w: tokens.json must be a JSON string map", ErrInvalidPackage)
	}
	return SanitizeThemeTokens(ThemeTokens{
		Light: flat,
		Dark:  map[string]string{},
	}), nil
}

// SanitizeThemeTokens filters Light and Dark maps to only whitelisted token names
// (--um-*, --vellum-*, or --brand-*) with safe CSS property values (trimmed length 1..256,
// no '{', '}', ';', '<', '>', or case-insensitive 'url(', '@import', 'expression(').
func SanitizeThemeTokens(t ThemeTokens) ThemeTokens {
	return ThemeTokens{
		Light: sanitizeTokenMap(t.Light),
		Dark:  sanitizeTokenMap(t.Dark),
	}
}

func sanitizeTokenMap(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for k, v := range src {
		if !tokenNamePattern.MatchString(k) {
			continue
		}
		safeVal, ok := sanitizeTokenValue(v)
		if !ok {
			continue
		}
		out[k] = safeVal
	}
	return out
}

func sanitizeTokenValue(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 1 || len(trimmed) > 256 {
		return "", false
	}
	if strings.ContainsAny(trimmed, "{};<>\\") {
		return "", false
	}
	if strings.Contains(trimmed, "/*") || strings.Contains(trimmed, "*/") {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "url(") ||
		strings.Contains(lower, "@import") ||
		strings.Contains(lower, "expression(") ||
		strings.Contains(lower, "image-set(") {
		return "", false
	}
	if strings.Contains(lower, "var(") {
		for _, m := range cssVarRefPattern.FindAllStringSubmatch(trimmed, -1) {
			if len(m) >= 2 && !tokenNamePattern.MatchString(m[1]) {
				return "", false
			}
		}
	}
	return trimmed, true
}

var cssVarRefPattern = regexp.MustCompile(`(?i)var\(\s*(--[a-z0-9-]+)`)

// MarshalNormalized serializes t as canonical {"light":{...},"dark":{...}} JSON.
func (t ThemeTokens) MarshalNormalized() ([]byte, error) {
	norm := ThemeTokens{
		Light: t.Light,
		Dark:  t.Dark,
	}
	if norm.Light == nil {
		norm.Light = map[string]string{}
	}
	if norm.Dark == nil {
		norm.Dark = map[string]string{}
	}
	return json.Marshal(norm)
}

// NormalizeThemeTokensJSON parses and normalizes raw tokens JSON into canonical
// {"light":{...},"dark":{...}} JSON, falling back to empty normalized tokens on error.
func NormalizeThemeTokensJSON(raw []byte) json.RawMessage {
	parsed, err := ParseThemeTokens(raw)
	if err == nil {
		if b, mErr := parsed.MarshalNormalized(); mErr == nil {
			return b
		}
	}
	empty, _ := (ThemeTokens{}).MarshalNormalized()
	return empty
}

// MergeAndResolveTokens merges theme CSS tokens in precedence order:
// base tokens.json -> plugin layer tokens -> active style_variation tokens -> token_bindings derived from options.custom -> identity.primary_color_*.
// It returns the canonical {"light":{...},"dark":{...}} JSON and the resolved active style variation ID.
func MergeAndResolveTokens(baseTokensJSON []byte, manifest ThemeManifest, options ThemeOptionsPayload, identity SiteIdentity, pluginTokens ...ThemeTokens) (json.RawMessage, string) {
	merged, err := ParseThemeTokens(baseTokensJSON)
	if err != nil {
		merged = ThemeTokens{
			Light: map[string]string{},
			Dark:  map[string]string{},
		}
	}
	for _, pt := range pluginTokens {
		sanitized := SanitizeThemeTokens(pt)
		for k, val := range sanitized.Light {
			if strings.HasPrefix(k, "--um-ext-") {
				merged.Light[k] = val
			}
		}
		for k, val := range sanitized.Dark {
			if strings.HasPrefix(k, "--um-ext-") {
				merged.Dark[k] = val
			}
		}
	}

	activeVariation := strings.TrimSpace(options.StyleVariation)
	if activeVariation == "" && len(manifest.StyleVariations) > 0 {
		activeVariation = manifest.StyleVariations[0].ID
	}
	if activeVariation != "" {
		for _, v := range manifest.StyleVariations {
			if v.ID != activeVariation {
				continue
			}
			sanitized := SanitizeThemeTokens(v.Tokens)
			for k, val := range sanitized.Light {
				merged.Light[k] = val
			}
			for k, val := range sanitized.Dark {
				merged.Dark[k] = val
			}
			break
		}
	}

	if len(manifest.TokenBindings) > 0 && len(options.Custom) > 0 {
		for customKey, binding := range manifest.TokenBindings {
			rawVal, ok := options.Custom[customKey]
			if !ok || rawVal == nil {
				continue
			}
			strVal := fmt.Sprint(rawVal)
			if binding.Unit != "" {
				switch rawVal.(type) {
				case int, int64, float64:
					strVal += binding.Unit
				}
			}
			safeVal, valid := sanitizeTokenValue(strVal)
			if !valid {
				continue
			}
			if binding.CSSVar != "" && tokenNamePattern.MatchString(binding.CSSVar) {
				merged.Light[binding.CSSVar] = safeVal
				merged.Dark[binding.CSSVar] = safeVal
			}
			if binding.Light != "" && tokenNamePattern.MatchString(binding.Light) {
				merged.Light[binding.Light] = safeVal
			}
			if binding.Dark != "" && tokenNamePattern.MatchString(binding.Dark) {
				merged.Dark[binding.Dark] = safeVal
			}
		}
	}

	if identity.PrimaryColorLight != "" {
		if safe, ok := sanitizeTokenValue(identity.PrimaryColorLight); ok {
			merged.Light["--brand-primary"] = safe
		}
	}
	if identity.PrimaryColorDark != "" {
		if safe, ok := sanitizeTokenValue(identity.PrimaryColorDark); ok {
			merged.Dark["--brand-primary"] = safe
		}
	}

	out, mErr := merged.MarshalNormalized()
	if mErr != nil {
		return NormalizeThemeTokensJSON(nil), activeVariation
	}
	return out, activeVariation
}
