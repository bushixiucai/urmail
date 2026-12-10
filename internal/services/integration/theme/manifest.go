// Package theme implements the urMail Webmail theme manifest parser,
// .urtheme package verification, compatibility evaluation, and theme lifecycle service.
package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// Built-in theme ID, theme types, assignment scopes, and runtime status constants.
const (
	BuiltinDefaultID = "builtin-default"
	// BuiltinVellumID is kept as an alias for BuiltinDefaultID for callers/tests.
	BuiltinVellumID = BuiltinDefaultID

	ThemeTypeTheme = "theme"
	ThemeTypeSkin  = "skin"
	ThemeTypeApp   = "app"

	ScopePlatform = "platform"
	ScopeDomain   = "domain"

	StatusStopped              = "stopped"
	StatusRunning              = "running"
	StatusDisabledIncompatible = "disabled_incompatible"
)

// Theme manifest validation sentinel errors and patterns.
var (
	ErrInvalidManifest = errors.New("theme: invalid manifest")

	themeIDPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
	publisherPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	versionPattern       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	contractTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]+$`)
)

// ThemeCompatibilityManifest declares the core platform version ranges required by a theme.
type ThemeCompatibilityManifest struct { //nolint:revive // public API type name specified by theme contract
	WebmailAPI    string `json:"webmail_api,omitempty"`
	ThemeSDK      string `json:"theme_sdk,omitempty"`
	CoreSDK       string `json:"core_sdk,omitempty"`
	UrmailVersion string `json:"urmail_version,omitempty"`
	TestedUpTo    string `json:"tested_up_to,omitempty"`
}

// ThemeFrontendManifest declares the frontend entry module for a v2 theme.
type ThemeFrontendManifest struct { //nolint:revive // public API type name specified by theme contract
	Entry string `json:"entry,omitempty"`
}

// ThemeRegionManifest declares a named layout region exposed by a v2 theme.
type ThemeRegionManifest struct { //nolint:revive // public API type name specified by theme contract
	ID          string `json:"id"`
	Description string `json:"description,omitempty"`
}

// ThemeI18nManifest declares textdomain and locales directory for a v2 theme.
type ThemeI18nManifest struct { //nolint:revive // public API type name specified by theme contract
	Textdomain string `json:"textdomain"`
	LocalesDir string `json:"locales_dir,omitempty"`
}

// ThemeStyleVariation declares a named style preset (palette/tokens/defaults) within a theme.
type ThemeStyleVariation struct { //nolint:revive // public API type name specified by theme contract
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	NameI18n       map[string]string `json:"name_i18n,omitempty"`
	Description    string            `json:"description,omitempty"`
	Tokens         ThemeTokens       `json:"tokens"`
	DefaultOptions map[string]any    `json:"default_options,omitempty"`
	Swatches       []string          `json:"swatches,omitempty"`
}

// ThemeTokenBinding maps a custom option key (options.custom.<key>) to a whitelisted CSS custom property.
type ThemeTokenBinding struct { //nolint:revive // public API type name specified by theme contract
	CSSVar string `json:"css_var,omitempty"`
	Light  string `json:"light,omitempty"`
	Dark   string `json:"dark,omitempty"`
	Unit   string `json:"unit,omitempty"`
}

// LocalizedMeta declares locale-specific metadata overrides for a theme manifest.
type LocalizedMeta struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Readme      string `json:"readme,omitempty"`
}

// ThemeManifest describes a urMail Theme Manifest v1 or v2 payload.
type ThemeManifest struct { //nolint:revive // public API type name specified by theme contract
	SchemaVersion         int                          `json:"schema_version"`
	Kind                  string                       `json:"kind"`
	ThemeType             string                       `json:"theme_type"`
	ID                    string                       `json:"id"`
	Name                  string                       `json:"name,omitempty"`
	Version               string                       `json:"version"`
	Publisher             string                       `json:"publisher,omitempty"`
	Description           string                       `json:"description,omitempty"`
	I18n                  map[string]LocalizedMeta     `json:"i18n,omitempty"`
	I18nConfig            *ThemeI18nManifest           `json:"-"`
	License               string                       `json:"license,omitempty"`
	Compatibility         *ThemeCompatibilityManifest  `json:"compatibility,omitempty"`
	Entry                 string                       `json:"entry,omitempty"`
	Frontend              *ThemeFrontendManifest       `json:"frontend,omitempty"`
	Regions               []ThemeRegionManifest        `json:"regions,omitempty"`
	Stylesheets           []string                     `json:"stylesheets,omitempty"`
	SupportedUISlots      []string                     `json:"supported_ui_slots,omitempty"`
	SupportedCapabilities []string                     `json:"supported_capabilities,omitempty"`
	CSPConnectSrc         []string                     `json:"csp_connect_src,omitempty"`
	ConfigSchema          json.RawMessage              `json:"config_schema,omitempty"`
	DefaultOptions        map[string]any               `json:"default_options,omitempty"`
	StyleVariations       []ThemeStyleVariation        `json:"style_variations,omitempty"`
	TokenBindings         map[string]ThemeTokenBinding `json:"token_bindings,omitempty"`
}

type themeManifestFields ThemeManifest

// UnmarshalJSON decodes ThemeManifest while supporting both legacy localized-meta maps
// and v2 ThemeI18nManifest objects under the "i18n" key.
func (m *ThemeManifest) UnmarshalJSON(data []byte) error {
	var rawDec struct {
		themeManifestFields
		RawI18n json.RawMessage `json:"i18n,omitempty"`
	}
	if err := json.Unmarshal(data, &rawDec); err != nil {
		return err
	}
	*m = ThemeManifest(rawDec.themeManifestFields)
	return decodeThemeI18n(m, rawDec.RawI18n)
}

// MarshalJSON encodes ThemeManifest while preserving v2 I18nConfig under the "i18n" key.
func (m ThemeManifest) MarshalJSON() ([]byte, error) {
	if m.I18nConfig != nil {
		return json.Marshal(struct {
			themeManifestFields
			I18n *ThemeI18nManifest `json:"i18n,omitempty"`
		}{
			themeManifestFields: themeManifestFields(m),
			I18n:                m.I18nConfig,
		})
	}
	return json.Marshal(themeManifestFields(m))
}

// ParseThemeManifest decodes and strictly validates a Theme Manifest v1 manifest.json payload.
func ParseThemeManifest(raw []byte) (ThemeManifest, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ThemeManifest{}, fmt.Errorf("%w: empty manifest", ErrInvalidManifest)
	}

	type themeManifestDecode struct {
		themeManifestFields
		RawI18n json.RawMessage `json:"i18n,omitempty"`
	}

	var rawDec themeManifestDecode
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rawDec); err != nil {
		return ThemeManifest{}, fmt.Errorf("%w: decode: %w", ErrInvalidManifest, err)
	}
	if dec.More() {
		return ThemeManifest{}, fmt.Errorf("%w: trailing JSON data", ErrInvalidManifest)
	}
	m := ThemeManifest(rawDec.themeManifestFields)

	if m.SchemaVersion != 1 && m.SchemaVersion != 2 {
		return ThemeManifest{}, fmt.Errorf("%w: schema_version must be 1 or 2, got %d", ErrInvalidManifest, m.SchemaVersion)
	}
	if err := decodeThemeI18n(&m, rawDec.RawI18n); err != nil {
		return ThemeManifest{}, err
	}
	if m.Kind != "theme" {
		return ThemeManifest{}, fmt.Errorf("%w: kind must be \"theme\", got %q", ErrInvalidManifest, m.Kind)
	}
	if m.ThemeType == "" || m.ThemeType == ThemeTypeSkin {
		m.ThemeType = ThemeTypeTheme
	} else if m.ThemeType != ThemeTypeTheme {
		return ThemeManifest{}, fmt.Errorf("%w: theme_type must be %q, got %q", ErrInvalidManifest, ThemeTypeTheme, m.ThemeType)
	}
	if !themeIDPattern.MatchString(m.ID) {
		return ThemeManifest{}, fmt.Errorf("%w: id %q must be a lowercase slug (2-49 chars, [a-z0-9-])", ErrInvalidManifest, m.ID)
	}
	if !versionPattern.MatchString(m.Version) {
		return ThemeManifest{}, fmt.Errorf("%w: invalid version %q", ErrInvalidManifest, m.Version)
	}
	if _, err := contracts.ParseSemVer(m.Version); err != nil {
		return ThemeManifest{}, fmt.Errorf("%w: invalid semver version %q: %w", ErrInvalidManifest, m.Version, err)
	}
	if m.Publisher != "" && !publisherPattern.MatchString(m.Publisher) {
		return ThemeManifest{}, fmt.Errorf("%w: invalid publisher %q", ErrInvalidManifest, m.Publisher)
	}

	if err := validateThemeCompatibility(&m); err != nil {
		return ThemeManifest{}, err
	}
	if err := validateThemeEntry(&m); err != nil {
		return ThemeManifest{}, err
	}
	if err := validateThemeV2Fields(&m); err != nil {
		return ThemeManifest{}, err
	}
	if err := validateThemeStylesheets(&m); err != nil {
		return ThemeManifest{}, err
	}

	for i, src := range m.CSPConnectSrc {
		normalized, err := normalizeCSPConnectOrigin(src)
		if err != nil {
			return ThemeManifest{}, fmt.Errorf("%w: csp_connect_src[%d] %w", ErrInvalidManifest, i, err)
		}
		m.CSPConnectSrc[i] = normalized
	}

	if len(bytes.TrimSpace(m.ConfigSchema)) > 0 {
		trimmed := bytes.TrimSpace(m.ConfigSchema)
		var obj map[string]any
		if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
			return ThemeManifest{}, fmt.Errorf("%w: config_schema must be a valid JSON object", ErrInvalidManifest)
		}
		m.ConfigSchema = trimmed
	}

	if err := validateThemeDefaultOptions(m.DefaultOptions); err != nil {
		return ThemeManifest{}, err
	}
	if err := validateAndSanitizeStyleVariations(&m); err != nil {
		return ThemeManifest{}, err
	}
	if err := validateTokenBindings(m.TokenBindings); err != nil {
		return ThemeManifest{}, err
	}

	return m, nil
}

func validateThemeCompatibility(m *ThemeManifest) error {
	if m.Compatibility == nil {
		return fmt.Errorf("%w: compatibility block is required", ErrInvalidManifest)
	}
	hasWebmailAPI := strings.TrimSpace(m.Compatibility.WebmailAPI) != ""
	hasCoreSDK := strings.TrimSpace(m.Compatibility.CoreSDK) != ""
	if m.SchemaVersion == 1 || hasWebmailAPI || !hasCoreSDK {
		if err := contracts.ValidateRange(m.Compatibility.WebmailAPI); err != nil {
			return fmt.Errorf("%w: compatibility.webmail_api %q: %w", ErrInvalidManifest, m.Compatibility.WebmailAPI, err)
		}
	}
	if hasCoreSDK {
		if err := contracts.ValidateRange(m.Compatibility.CoreSDK); err != nil {
			return fmt.Errorf("%w: compatibility.core_sdk %q: %w", ErrInvalidManifest, m.Compatibility.CoreSDK, err)
		}
	}
	if strings.TrimSpace(m.Compatibility.ThemeSDK) != "" {
		if err := contracts.ValidateRange(m.Compatibility.ThemeSDK); err != nil {
			return fmt.Errorf("%w: compatibility.theme_sdk %q: %w", ErrInvalidManifest, m.Compatibility.ThemeSDK, err)
		}
	}
	if strings.TrimSpace(m.Compatibility.UrmailVersion) != "" {
		if err := contracts.ValidateRange(m.Compatibility.UrmailVersion); err != nil {
			return fmt.Errorf("%w: compatibility.urmail_version %q: %w", ErrInvalidManifest, m.Compatibility.UrmailVersion, err)
		}
	}
	if strings.TrimSpace(m.Compatibility.TestedUpTo) != "" {
		if _, err := contracts.ParseSemVer(m.Compatibility.TestedUpTo); err != nil {
			return fmt.Errorf("%w: compatibility.tested_up_to %q: %w", ErrInvalidManifest, m.Compatibility.TestedUpTo, err)
		}
	}
	return nil
}

func decodeThemeI18n(m *ThemeManifest, raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if m.SchemaVersion >= 2 {
		var cfg ThemeI18nManifest
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err == nil && (cfg.Textdomain != "" || cfg.LocalesDir != "") {
			m.I18nConfig = &cfg
			return nil
		}
	}
	var localized map[string]LocalizedMeta
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&localized); err != nil {
		return fmt.Errorf("%w: i18n: %w", ErrInvalidManifest, err)
	}
	m.I18n = localized
	return nil
}

func validateThemeV2Fields(m *ThemeManifest) error {
	if m.SchemaVersion < 2 {
		if m.Frontend != nil {
			return fmt.Errorf("%w: frontend is only supported in schema_version 2", ErrInvalidManifest)
		}
		if len(m.Regions) > 0 {
			return fmt.Errorf("%w: regions is only supported in schema_version 2", ErrInvalidManifest)
		}
		return nil
	}

	if m.Frontend != nil && strings.TrimSpace(m.Frontend.Entry) != "" {
		cleaned, err := sanitizeArchiveRelPath(strings.TrimSpace(m.Frontend.Entry))
		if err != nil {
			return fmt.Errorf("%w: frontend.entry %q: %w", ErrInvalidManifest, m.Frontend.Entry, err)
		}
		m.Frontend.Entry = cleaned
	}

	seenRegions := make(map[string]struct{}, len(m.Regions))
	for i, r := range m.Regions {
		id := strings.TrimSpace(r.ID)
		if id == "" || !contractTokenPattern.MatchString(id) {
			return fmt.Errorf("%w: regions[%d].id %q is invalid", ErrInvalidManifest, i, r.ID)
		}
		if _, dup := seenRegions[id]; dup {
			return fmt.Errorf("%w: duplicate region id %q", ErrInvalidManifest, id)
		}
		seenRegions[id] = struct{}{}
		m.Regions[i].ID = id
	}

	if m.I18nConfig != nil {
		if strings.TrimSpace(m.I18nConfig.Textdomain) == "" || !contractTokenPattern.MatchString(m.I18nConfig.Textdomain) {
			return fmt.Errorf("%w: i18n.textdomain %q is invalid", ErrInvalidManifest, m.I18nConfig.Textdomain)
		}
		if strings.TrimSpace(m.I18nConfig.LocalesDir) != "" {
			cleaned, err := sanitizeArchiveRelPath(strings.TrimSpace(m.I18nConfig.LocalesDir))
			if err != nil {
				return fmt.Errorf("%w: i18n.locales_dir %q: %w", ErrInvalidManifest, m.I18nConfig.LocalesDir, err)
			}
			if cleaned != "i18n" {
				return fmt.Errorf("%w: i18n.locales_dir must be \"i18n\", got %q", ErrInvalidManifest, cleaned)
			}
			m.I18nConfig.LocalesDir = cleaned
		}
	}
	return nil
}

func validateThemeEntry(m *ThemeManifest) error {
	entry := strings.TrimSpace(m.Entry)
	if entry == "" {
		return nil
	}
	cleaned, err := sanitizeArchiveRelPath(entry)
	if err != nil {
		return fmt.Errorf("%w: invalid entry %q: %w", ErrInvalidManifest, m.Entry, err)
	}
	m.Entry = cleaned
	return nil
}

func validateThemeStylesheets(m *ThemeManifest) error {
	for i, raw := range m.Stylesheets {
		trimmed := strings.TrimSpace(raw)
		cleaned, err := sanitizeArchiveRelPath(trimmed)
		if err != nil {
			return fmt.Errorf("%w: stylesheets[%d] invalid %q: %w", ErrInvalidManifest, i, raw, err)
		}
		if strings.ToLower(path.Ext(cleaned)) != ".css" {
			return fmt.Errorf("%w: stylesheets[%d] %q must be a .css file", ErrInvalidManifest, i, raw)
		}
		m.Stylesheets[i] = cleaned
	}
	return nil
}

func normalizeCSPConnectOrigin(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("cannot be empty")
	}
	if s == "'self'" {
		return s, nil
	}
	if strings.ContainsAny(s, ";, \t\r\n") {
		return "", fmt.Errorf("invalid origin %q", raw)
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid origin %q: %w", raw, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("origin %q must use http or https scheme", raw)
	}
	if u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("origin %q must be a bare scheme://host[:port] origin", raw)
	}
	if strings.Contains(u.Host, "*") {
		return "", fmt.Errorf("wildcard host not allowed in csp_connect_src %q", raw)
	}
	return scheme + "://" + strings.ToLower(u.Host), nil
}

// EffectiveCompatibility converts a ThemeManifest into contracts.ThemeCompatInput.
func (m ThemeManifest) EffectiveCompatibility() contracts.ThemeCompatInput {
	var webmailAPI, themeSDK, coreSDK, urmailVer, testedUpTo string
	if m.Compatibility != nil {
		webmailAPI = m.Compatibility.WebmailAPI
		themeSDK = m.Compatibility.ThemeSDK
		coreSDK = m.Compatibility.CoreSDK
		urmailVer = m.Compatibility.UrmailVersion
		testedUpTo = m.Compatibility.TestedUpTo
	}
	if strings.TrimSpace(urmailVer) == "" {
		urmailVer = "*"
	}
	return contracts.ThemeCompatInput{
		ThemeType:     m.ThemeType,
		WebmailAPI:    webmailAPI,
		ThemeSDK:      themeSDK,
		CoreSDK:       coreSDK,
		UrmailVersion: urmailVer,
		TestedUpTo:    testedUpTo,
	}
}

var allowedManifestDefaultOptionKeys = map[string]bool{
	"color_mode_default": true,
	"density_default":    true,
	"radius":             true,
	"font_stack":         true,
	"layout":             true,
	"style_variation":    true,
}

func validateAndSanitizeStyleVariations(m *ThemeManifest) error {
	if len(m.StyleVariations) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(m.StyleVariations))
	for i := range m.StyleVariations {
		v := &m.StyleVariations[i]
		v.ID = strings.TrimSpace(v.ID)
		v.Name = strings.TrimSpace(v.Name)
		if !styleVariationPattern.MatchString(v.ID) {
			return fmt.Errorf("%w: style_variations[%d].id %q is invalid", ErrInvalidManifest, i, v.ID)
		}
		if seen[v.ID] {
			return fmt.Errorf("%w: duplicate style_variations id %q", ErrInvalidManifest, v.ID)
		}
		seen[v.ID] = true
		if v.Name == "" {
			return fmt.Errorf("%w: style_variations[%d].name is required", ErrInvalidManifest, i)
		}
		rawTokens, err := json.Marshal(v.Tokens)
		if err != nil {
			return fmt.Errorf("%w: style_variations[%d].tokens: %w", ErrInvalidManifest, i, err)
		}
		parsedTokens, err := ParseThemeTokens(rawTokens)
		if err != nil {
			return fmt.Errorf("%w: style_variations[%d].tokens: %w", ErrInvalidManifest, i, err)
		}
		v.Tokens = parsedTokens

		if err := validateThemeDefaultOptions(v.DefaultOptions); err != nil {
			return fmt.Errorf("%w: style_variations[%d]: %w", ErrInvalidManifest, i, err)
		}

		if len(v.Swatches) > 0 {
			cleanSwatches := make([]string, 0, len(v.Swatches))
			for _, sw := range v.Swatches {
				if safe, ok := sanitizeTokenValue(sw); ok {
					cleanSwatches = append(cleanSwatches, safe)
				}
			}
			v.Swatches = cleanSwatches
		}
	}
	return nil
}

func validateTokenBindings(bindings map[string]ThemeTokenBinding) error {
	for k, b := range bindings {
		if strings.TrimSpace(k) == "" || len(k) > 64 {
			return fmt.Errorf("%w: invalid token_bindings key %q", ErrInvalidManifest, k)
		}
		if b.CSSVar == "" && b.Light == "" && b.Dark == "" {
			return fmt.Errorf("%w: token_bindings[%q] must specify css_var, light, or dark", ErrInvalidManifest, k)
		}
		for _, cssVar := range []string{b.CSSVar, b.Light, b.Dark} {
			if cssVar != "" && !tokenNamePattern.MatchString(cssVar) {
				return fmt.Errorf("%w: token_bindings[%q] invalid CSS var %q", ErrInvalidManifest, k, cssVar)
			}
		}
		if b.Unit != "" && (len(b.Unit) > 8 || strings.ContainsAny(b.Unit, ";{}<> \t\r\n")) {
			return fmt.Errorf("%w: token_bindings[%q] invalid unit %q", ErrInvalidManifest, k, b.Unit)
		}
	}
	return nil
}

func validateThemeDefaultOptions(opts map[string]any) error {
	if len(opts) == 0 {
		return nil
	}
	for k := range opts {
		if !allowedManifestDefaultOptionKeys[k] {
			return fmt.Errorf("%w: default_options key %q is not allowed", ErrInvalidManifest, k)
		}
	}
	raw, err := json.Marshal(opts)
	if err != nil {
		return fmt.Errorf("%w: default_options: %w", ErrInvalidManifest, err)
	}
	var payload ThemeOptionsPayload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return fmt.Errorf("%w: default_options: %w", ErrInvalidManifest, err)
	}
	if _, err := ValidateThemeOptions(payload); err != nil {
		return fmt.Errorf("%w: default_options: %w", ErrInvalidManifest, err)
	}
	return nil
}

// DefaultOptionsPayload converts DefaultOptions from the manifest into a ThemeOptionsPayload.
func (m ThemeManifest) DefaultOptionsPayload() ThemeOptionsPayload {
	if len(m.DefaultOptions) == 0 {
		return ThemeOptionsPayload{}
	}
	raw, err := json.Marshal(m.DefaultOptions)
	if err != nil {
		return ThemeOptionsPayload{}
	}
	var payload ThemeOptionsPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ThemeOptionsPayload{}
	}
	return payload
}

// BuildThemeCSP constructs a strict Content-Security-Policy header for a theme,
// forbidding unsafe-eval and restricting connect-src to 'self' plus declared origins.
func BuildThemeCSP(m ThemeManifest) string {
	connectSrc := []string{"'self'"}
	seen := map[string]struct{}{"'self'": {}}
	for _, raw := range m.CSPConnectSrc {
		norm, err := normalizeCSPConnectOrigin(raw)
		if err != nil {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		connectSrc = append(connectSrc, norm)
	}
	return fmt.Sprintf(
		"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; connect-src %s; frame-ancestors 'self'; object-src 'none'; base-uri 'self'",
		strings.Join(connectSrc, " "),
	)
}

func sanitizeArchiveRelPath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, "/") {
		return "", errors.New("path must be relative")
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("invalid path segment")
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("path escapes root")
	}
	return cleaned, nil
}
