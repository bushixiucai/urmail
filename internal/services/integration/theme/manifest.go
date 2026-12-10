// Package theme implements urMail theme parsing, package verification,
// compatibility evaluation, and lifecycle management.
package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// SupportedSchemaVersion is the legacy schema read for upgrade and rollback.
const SupportedSchemaVersion = 2

// App platform theme schema and package classes.
const (
	AppPlatformSchemaVersion = contracts.AppPlatformThemeManifestVersion
	ThemeClassBase           = "base"
	ThemeClassSupplement     = "supplement"
)

func supportsThemeSchema(version int) bool {
	return version == SupportedSchemaVersion || version == AppPlatformSchemaVersion
}

// Built-in theme ID, assignment scopes, and runtime status constants.
const (
	BuiltinDefaultID = "builtin-default"

	ScopePlatform = "platform"
	ScopeDomain   = "domain"

	StatusStopped              = "stopped"
	StatusRunning              = "running"
	StatusDisabledIncompatible = "disabled_incompatible"
	// StatusDisabledCorrupt marks a stored theme row whose manifest or
	// compatibility JSON can no longer be decoded. Such rows are never delivered.
	StatusDisabledCorrupt = "disabled_corrupt"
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
	// UIContract is the minimum core UI contract version (data-um-* / --um-*
	// surface) the theme was built against. Zero means undeclared (== 1).
	UIContract int `json:"ui_contract,omitempty"`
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

// ThemeManifest describes a signed urMail theme.
type ThemeManifest struct { //nolint:revive // public API type name specified by theme contract
	SchemaVersion   int                          `json:"schema_version"`
	Class           string                       `json:"class,omitempty"`
	Kind            string                       `json:"kind"`
	ID              string                       `json:"id"`
	Name            string                       `json:"name,omitempty"`
	Version         string                       `json:"version"`
	Publisher       string                       `json:"publisher,omitempty"`
	Description     string                       `json:"description,omitempty"`
	I18nConfig      *ThemeI18nManifest           `json:"-"`
	License         string                       `json:"license,omitempty"`
	Compatibility   *ThemeCompatibilityManifest  `json:"compatibility,omitempty"`
	Frontend        *ThemeFrontendManifest       `json:"frontend,omitempty"`
	Regions         []ThemeRegionManifest        `json:"regions,omitempty"`
	Stylesheets     []string                     `json:"stylesheets,omitempty"`
	CSPConnectSrc   []string                     `json:"csp_connect_src,omitempty"`
	ConfigSchema    json.RawMessage              `json:"config_schema,omitempty"`
	DefaultOptions  map[string]any               `json:"default_options,omitempty"`
	StyleVariations []ThemeStyleVariation        `json:"style_variations,omitempty"`
	TokenBindings   map[string]ThemeTokenBinding `json:"token_bindings,omitempty"`
}

type themeManifestFields ThemeManifest

// UnmarshalJSON decodes a stored ThemeManifest (for example a row of integration.themes).
// It is deliberately lenient: keys left over from removed contracts are ignored and
// an unrecognized "i18n" shape is dropped, so a stored legacy row can still be loaded
// and reported incompatible. Input from outside the core must go through
// ParseThemeManifest.
func (m *ThemeManifest) UnmarshalJSON(data []byte) error {
	var rawDec struct {
		themeManifestFields
		RawI18n json.RawMessage `json:"i18n,omitempty"`
	}
	if err := json.Unmarshal(data, &rawDec); err != nil {
		return err
	}
	*m = ThemeManifest(rawDec.themeManifestFields)
	if cfg, err := decodeThemeI18n(rawDec.RawI18n); err == nil {
		m.I18nConfig = cfg
	}
	return nil
}

// MarshalJSON encodes ThemeManifest while preserving I18nConfig under the "i18n" key.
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

// removedThemeManifestKeys lists top-level manifest keys of removed contracts and
// the hint reported when a manifest still declares one.
var removedThemeManifestKeys = map[string]string{
	"theme_type":             "theme types (skin/app) were removed; every theme is a complete theme, omit frontend.entry for a CSS-only theme",
	"entry":                  "the top-level app entry was removed; use frontend.entry",
	"supported_ui_slots":     "UI slots were removed; declare regions[] and register region items from frontend.entry",
	"supported_capabilities": "capabilities declarations were removed from themes",
}

// checkRemovedKeys rejects removed top-level keys with an actionable message.
func checkRemovedKeys(raw []byte, removed map[string]string, what string) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil // reported by the strict decoder
	}
	keys := make([]string, 0, len(removed))
	for k := range removed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := top[k]; ok {
			return fmt.Errorf("%w: %s field %q was removed: %s", ErrInvalidManifest, what, k, removed[k])
		}
	}
	return nil
}

// checkSchemaVersion rejects every manifest whose schema_version is not 2 before
// the strict decode so an old theme gets one actionable upgrade message.
func checkSchemaVersion(raw []byte) error {
	var probe struct {
		SchemaVersion *int `json:"schema_version"`
	}
	_ = json.Unmarshal(raw, &probe) // a decode error is reported by the strict decoder
	switch {
	case probe.SchemaVersion == nil:
		return fmt.Errorf("%w: schema_version is required and must be %d (Theme Manifest v1 is no longer supported); upgrade the theme to Theme Manifest v2 (compatibility.core_sdk, regions, frontend.entry; see sdk/DEVELOPER_GUIDE.md)",
			ErrInvalidManifest, SupportedSchemaVersion)
	case !supportsThemeSchema(*probe.SchemaVersion):
		return fmt.Errorf("%w: schema_version %d is unsupported; upgrade the theme to schema_version %d or %d",
			ErrInvalidManifest, *probe.SchemaVersion, SupportedSchemaVersion, AppPlatformSchemaVersion)
	}
	return nil
}

// ParseThemeManifest decodes and strictly validates a theme manifest.json payload.
func ParseThemeManifest(raw []byte) (ThemeManifest, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ThemeManifest{}, fmt.Errorf("%w: empty manifest", ErrInvalidManifest)
	}
	if err := checkSchemaVersion(raw); err != nil {
		return ThemeManifest{}, err
	}
	if err := checkRemovedKeys(raw, removedThemeManifestKeys, "theme manifest"); err != nil {
		return ThemeManifest{}, err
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
	if m.SchemaVersion == AppPlatformSchemaVersion {
		if err := checkRemovedKeys(raw, map[string]string{
			"frontend":        "v3 themes use tokens and scoped CSS",
			"regions":         "workspace layout is rendered by the core",
			"csp_connect_src": "v3 themes use package assets",
		}, "theme manifest v3"); err != nil {
			return ThemeManifest{}, err
		}
		if m.Class != ThemeClassBase && m.Class != ThemeClassSupplement {
			return ThemeManifest{}, fmt.Errorf("%w: v3 class must be base or supplement", ErrInvalidManifest)
		}
	} else if m.Class != "" {
		return ThemeManifest{}, fmt.Errorf("%w: class requires schema_version 3", ErrInvalidManifest)
	}

	cfg, err := decodeThemeI18n(rawDec.RawI18n)
	if err != nil {
		return ThemeManifest{}, err
	}
	m.I18nConfig = cfg
	if m.Kind != "theme" {
		return ThemeManifest{}, fmt.Errorf("%w: kind must be \"theme\", got %q", ErrInvalidManifest, m.Kind)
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
	if err := validateThemeFields(&m); err != nil {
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
	if hasWebmailAPI || !hasCoreSDK {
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
	if err := contracts.ValidateUIContract(m.Compatibility.UIContract); err != nil {
		return fmt.Errorf("%w: compatibility.ui_contract: %w", ErrInvalidManifest, err)
	}
	return nil
}

// decodeThemeI18n decodes the manifest "i18n" key, which must be an object
// {"textdomain": "...", "locales_dir": "..."}. Absent or null yields (nil, nil).
func decodeThemeI18n(raw json.RawMessage) (*ThemeI18nManifest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil //nolint:nilnil // The optional manifest section is absent.
	}
	var cfg ThemeI18nManifest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%w: i18n must be an object {textdomain, locales_dir}: %w", ErrInvalidManifest, err)
	}
	if strings.TrimSpace(cfg.Textdomain) == "" {
		return nil, fmt.Errorf("%w: i18n.textdomain is required", ErrInvalidManifest)
	}
	return &cfg, nil
}

func validateThemeFields(m *ThemeManifest) error {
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
	var uiContract int
	if m.Compatibility != nil {
		uiContract = m.Compatibility.UIContract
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
		ManifestSchema: m.SchemaVersion,
		WebmailAPI:     webmailAPI,
		ThemeSDK:       themeSDK,
		CoreSDK:        coreSDK,
		UrmailVersion:  urmailVer,
		TestedUpTo:     testedUpTo,
		UIContract:     uiContract,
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
