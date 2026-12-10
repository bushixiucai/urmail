package theme

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Appearance validation sentinel errors.
var (
	ErrInvalidAppearance  = errors.New("theme: invalid appearance payload")
	ErrRevisionConflict   = errors.New("theme: appearance revision conflict")
	ErrAssetTooLarge      = errors.New("theme: asset exceeds 2MB limit")
	ErrUnsupportedAsset   = errors.New("theme: unsupported or forbidden asset media type (SVG forbidden)")
	ErrAssetRecordMissing = errors.New("theme: appearance asset not found")
)

// MaxAppearanceAssetBytes is the 2 MiB size cap for uploaded logos/favicons/backgrounds.
const MaxAppearanceAssetBytes = 2 << 20

var (
	hexColorPattern       = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	sha256HexRe           = regexp.MustCompile(`^[0-9a-f]{64}$`)
	styleVariationPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,48}$`)
)

// SiteIdentity holds cross-theme brand identity fields (site name, logo, favicon, primary colors).
type SiteIdentity struct {
	SiteName          string `json:"site_name,omitempty"`
	LogoAssetSHA256   string `json:"logo_asset_sha256,omitempty"`
	LogoURL           string `json:"logo_url,omitempty"`
	FaviconAssetSHA   string `json:"favicon_asset_sha256,omitempty"`
	FaviconURL        string `json:"favicon_url,omitempty"`
	PrimaryColorLight string `json:"primary_color_light,omitempty"`
	PrimaryColorDark  string `json:"primary_color_dark,omitempty"`
}

// ThemeLayoutOptions holds the 5-axis Webmail layout presets.
type ThemeLayoutOptions struct { //nolint:revive // public API type name specified by theme contract
	Sidebar     string `json:"sidebar,omitempty"`      // full | rail | floating
	ListRow     string `json:"list_row,omitempty"`     // compact | two_line | card
	ReadingPane string `json:"reading_pane,omitempty"` // flat | card
	Compose     string `json:"compose,omitempty"`      // dock | modal | fullscreen
	Topbar      string `json:"topbar,omitempty"`       // standalone | merged
}

// LoginBackground describes the public /webmail/login background configuration.
type LoginBackground struct {
	Type        string `json:"type,omitempty"` // solid | gradient | image
	Value       string `json:"value,omitempty"`
	AssetSHA256 string `json:"asset_sha256,omitempty"`
}

// LoginTagline holds localized taglines for /webmail/login.
type LoginTagline struct {
	ZhCN string `json:"zh-CN,omitempty"`
	En   string `json:"en,omitempty"`
}

// ThemeOptionsPayload holds standard and theme-specific custom options for a (scope, domain, theme).
type ThemeOptionsPayload struct { //nolint:revive // public API type name specified by theme contract
	Radius           string             `json:"radius,omitempty"`             // sharp | standard | rounded
	FontStack        string             `json:"font_stack,omitempty"`         // system | sans | serif | cjk
	ColorModeDefault string             `json:"color_mode_default,omitempty"` // light | dark | system
	ColorModeLocked  *bool              `json:"color_mode_locked,omitempty"`
	DensityDefault   string             `json:"density_default,omitempty"` // compact | comfortable | list_only
	StyleVariation   string             `json:"style_variation,omitempty"`
	LoginBackground  *LoginBackground   `json:"login_background,omitempty"`
	LoginTagline     *LoginTagline      `json:"login_tagline,omitempty"`
	Layout           ThemeLayoutOptions `json:"layout,omitempty"`
	Custom           map[string]any     `json:"custom,omitempty"`
}

// AppearanceSettingsRecord mirrors integration.appearance_settings.
type AppearanceSettingsRecord struct {
	ID                 int64         `json:"id"`
	Scope              string        `json:"scope"`
	DomainID           *int64        `json:"domain_id,omitempty"`
	ThemeID            string        `json:"theme_id"`
	DraftThemeID       *string       `json:"draft_theme_id,omitempty"`
	Identity           SiteIdentity  `json:"identity"`
	IdentityDraft      *SiteIdentity `json:"identity_draft,omitempty"`
	UserChoiceEnabled  bool          `json:"user_choice_enabled"`
	UserChoiceThemeIDs []string      `json:"user_choice_theme_ids"`
	Revision           int64         `json:"revision"`
	PublishedAt        *time.Time    `json:"published_at,omitempty"`
	PublishedBy        *int64        `json:"published_by,omitempty"`
	UpdatedAt          time.Time     `json:"updated_at"`
}

// ThemeOptionsRecord mirrors integration.theme_options.
type ThemeOptionsRecord struct { //nolint:revive // public API type name specified by theme contract
	ID           int64                `json:"id"`
	Scope        string               `json:"scope"`
	DomainID     *int64               `json:"domain_id,omitempty"`
	ThemeID      string               `json:"theme_id"`
	Options      ThemeOptionsPayload  `json:"options"`
	OptionsDraft *ThemeOptionsPayload `json:"options_draft,omitempty"`
	Revision     int64                `json:"revision"`
	UpdatedAt    time.Time            `json:"updated_at"`
}

// AppearanceAssetRecord mirrors integration.appearance_assets.
type AppearanceAssetRecord struct {
	SHA256    string    `json:"sha256"`
	MIME      string    `json:"mime"`
	SizeBytes int       `json:"size_bytes"`
	Bytes     []byte    `json:"-"`
	CreatedBy *int64    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AppearanceMigrationReport mirrors integration.appearance_migration_reports.
type AppearanceMigrationReport struct {
	ID        int64           `json:"id"`
	BrandID   *int64          `json:"brand_id,omitempty"`
	BrandSlug string          `json:"brand_slug"`
	BrandName string          `json:"brand_name"`
	Reason    string          `json:"reason"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// UserAppearancePrefs represents the non-structural appearance preferences stored per mailbox.
type UserAppearancePrefs struct {
	ThemeID        string `json:"theme_id,omitempty"`
	ThemeMode      string `json:"theme_mode,omitempty"`
	Density        string `json:"density,omitempty"`
	SplitMode      string `json:"split_mode,omitempty"`
	MailPaperLight *bool  `json:"mail_paper_light,omitempty"`
}

// ResolvedAppearance is the effective merged appearance configuration for a domain (and optional user).
type ResolvedAppearance struct {
	Theme              ResolvedTheme       `json:"theme"`
	Identity           SiteIdentity        `json:"identity"`
	Options            ThemeOptionsPayload `json:"options"`
	UserChoiceEnabled  bool                `json:"user_choice_enabled"`
	UserChoiceThemeIDs []string            `json:"user_choice_theme_ids"`
	SelectedThemeID    string              `json:"selected_theme_id,omitempty"`
}

// ValidateSiteIdentity validates and normalizes a SiteIdentity payload.
func ValidateSiteIdentity(id SiteIdentity) (SiteIdentity, error) {
	id.SiteName = strings.TrimSpace(id.SiteName)
	if len([]rune(id.SiteName)) > 120 {
		return SiteIdentity{}, fmt.Errorf("%w: site_name exceeds 120 chars", ErrInvalidAppearance)
	}
	id.LogoAssetSHA256 = strings.TrimSpace(id.LogoAssetSHA256)
	if id.LogoAssetSHA256 != "" && !sha256HexRe.MatchString(id.LogoAssetSHA256) {
		return SiteIdentity{}, fmt.Errorf("%w: invalid logo_asset_sha256", ErrInvalidAppearance)
	}
	id.FaviconAssetSHA = strings.TrimSpace(id.FaviconAssetSHA)
	if id.FaviconAssetSHA != "" && !sha256HexRe.MatchString(id.FaviconAssetSHA) {
		return SiteIdentity{}, fmt.Errorf("%w: invalid favicon_asset_sha256", ErrInvalidAppearance)
	}
	id.LogoURL = sanitizeSafeVisualURL(id.LogoURL)
	if id.LogoAssetSHA256 != "" {
		id.LogoURL = "/api/v1/appearance/assets/" + id.LogoAssetSHA256
	}
	id.FaviconURL = sanitizeSafeVisualURL(id.FaviconURL)
	if id.FaviconAssetSHA != "" {
		id.FaviconURL = "/api/v1/appearance/assets/" + id.FaviconAssetSHA
	}
	id.PrimaryColorLight = strings.TrimSpace(id.PrimaryColorLight)
	if id.PrimaryColorLight != "" && !hexColorPattern.MatchString(id.PrimaryColorLight) {
		return SiteIdentity{}, fmt.Errorf("%w: invalid primary_color_light", ErrInvalidAppearance)
	}
	id.PrimaryColorDark = strings.TrimSpace(id.PrimaryColorDark)
	if id.PrimaryColorDark != "" && !hexColorPattern.MatchString(id.PrimaryColorDark) {
		return SiteIdentity{}, fmt.Errorf("%w: invalid primary_color_dark", ErrInvalidAppearance)
	}
	return id, nil
}

// sanitizeSafeVisualURL accepts only same-origin absolute paths and http(s)
// URLs. Protocol-relative ("//host") and backslash-confusable ("/\\host")
// forms are refused because browsers resolve them to foreign origins.
func sanitizeSafeVisualURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7F {
			return ""
		}
	}
	if strings.ContainsAny(s, "<>\"'` \t\r\n\\") {
		return ""
	}
	if strings.HasPrefix(s, "/api/v1/appearance/assets/") {
		return s
	}
	if strings.HasPrefix(s, "//") {
		return ""
	}
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "/") {
		return s
	}
	return ""
}

// MaxThemeOptionsBytes caps the JSON size of a saved ThemeOptionsPayload.
const MaxThemeOptionsBytes = 64 << 10

// maxCustomOptionKeys caps the number of theme-specific custom options.
const maxCustomOptionKeys = 64

// ValidateThemeOptions validates and normalizes ThemeOptionsPayload.
func ValidateThemeOptions(opts ThemeOptionsPayload) (ThemeOptionsPayload, error) {
	if len(opts.Custom) > maxCustomOptionKeys {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: more than %d custom options", ErrInvalidAppearance, maxCustomOptionKeys)
	}
	if opts.Radius != "" && !slices.Contains([]string{"sharp", "standard", "rounded"}, opts.Radius) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid radius %q", ErrInvalidAppearance, opts.Radius)
	}
	if opts.FontStack != "" && !slices.Contains([]string{"system", "sans", "serif", "cjk"}, opts.FontStack) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid font_stack %q", ErrInvalidAppearance, opts.FontStack)
	}
	if opts.ColorModeDefault != "" && !slices.Contains([]string{"light", "dark", "system"}, opts.ColorModeDefault) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid color_mode_default %q", ErrInvalidAppearance, opts.ColorModeDefault)
	}
	if opts.DensityDefault != "" && !slices.Contains([]string{"compact", "comfortable", "list_only"}, opts.DensityDefault) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid density_default %q", ErrInvalidAppearance, opts.DensityDefault)
	}
	opts.StyleVariation = strings.TrimSpace(opts.StyleVariation)
	if opts.StyleVariation != "" && !styleVariationPattern.MatchString(opts.StyleVariation) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid style_variation %q", ErrInvalidAppearance, opts.StyleVariation)
	}

	if opts.Layout.Sidebar != "" && !slices.Contains([]string{"full", "rail", "floating"}, opts.Layout.Sidebar) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid layout.sidebar %q", ErrInvalidAppearance, opts.Layout.Sidebar)
	}
	if opts.Layout.ListRow != "" && !slices.Contains([]string{"compact", "two_line", "card"}, opts.Layout.ListRow) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid layout.list_row %q", ErrInvalidAppearance, opts.Layout.ListRow)
	}
	if opts.Layout.ReadingPane != "" && !slices.Contains([]string{"flat", "card"}, opts.Layout.ReadingPane) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid layout.reading_pane %q", ErrInvalidAppearance, opts.Layout.ReadingPane)
	}
	if opts.Layout.Compose != "" && !slices.Contains([]string{"dock", "modal", "fullscreen"}, opts.Layout.Compose) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid layout.compose %q", ErrInvalidAppearance, opts.Layout.Compose)
	}
	if opts.Layout.Topbar != "" && !slices.Contains([]string{"standalone", "merged"}, opts.Layout.Topbar) {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid layout.topbar %q", ErrInvalidAppearance, opts.Layout.Topbar)
	}

	if opts.LoginBackground != nil {
		bg := *opts.LoginBackground
		bg.Type = strings.TrimSpace(bg.Type)
		bg.Value = strings.TrimSpace(bg.Value)
		bg.AssetSHA256 = strings.TrimSpace(bg.AssetSHA256)
		if bg.Type != "" && !slices.Contains([]string{"solid", "gradient", "image"}, bg.Type) {
			return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid login_background.type %q", ErrInvalidAppearance, bg.Type)
		}
		if bg.Value != "" {
			if _, ok := sanitizeTokenValue(bg.Value); !ok {
				return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid login_background.value", ErrInvalidAppearance)
			}
		}
		if bg.AssetSHA256 != "" && !sha256HexRe.MatchString(bg.AssetSHA256) {
			return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid login_background.asset_sha256", ErrInvalidAppearance)
		}
		opts.LoginBackground = &bg
	}

	if opts.LoginTagline != nil {
		tl := LoginTagline{
			ZhCN: strings.TrimSpace(opts.LoginTagline.ZhCN),
			En:   strings.TrimSpace(opts.LoginTagline.En),
		}
		if len([]rune(tl.ZhCN)) > 200 || len([]rune(tl.En)) > 200 {
			return ThemeOptionsPayload{}, fmt.Errorf("%w: login_tagline exceeds 200 chars", ErrInvalidAppearance)
		}
		opts.LoginTagline = &tl
	}

	if len(opts.Custom) > 0 {
		cleanCustom := make(map[string]any, len(opts.Custom))
		for k, v := range opts.Custom {
			if strings.TrimSpace(k) == "" || len(k) > 64 {
				return ThemeOptionsPayload{}, fmt.Errorf("%w: invalid custom option key %q", ErrInvalidAppearance, k)
			}
			switch tv := v.(type) {
			case bool, float64, int, int64:
				cleanCustom[k] = tv
			case string:
				if len(tv) > 256 || strings.ContainsAny(tv, "<>") {
					return ThemeOptionsPayload{}, fmt.Errorf("%w: custom option %q string value invalid", ErrInvalidAppearance, k)
				}
				cleanCustom[k] = tv
			default:
				return ThemeOptionsPayload{}, fmt.Errorf("%w: custom option %q must be scalar (bool/number/string)", ErrInvalidAppearance, k)
			}
		}
		opts.Custom = cleanCustom
	}

	if raw, err := json.Marshal(opts); err != nil || len(raw) > MaxThemeOptionsBytes {
		return ThemeOptionsPayload{}, fmt.Errorf("%w: options exceed %d bytes", ErrInvalidAppearance, MaxThemeOptionsBytes)
	}
	return opts, nil
}

// ValidateThemeOptionsForManifest runs ValidateThemeOptions and additionally
// type-checks opts.Custom against the theme's config_schema (JSON-Schema style
// "properties"). Without a schema only keys bound through token_bindings are
// accepted, so a theme that declares nothing cannot store arbitrary data.
func ValidateThemeOptionsForManifest(opts ThemeOptionsPayload, manifest ThemeManifest) (ThemeOptionsPayload, error) {
	clean, err := ValidateThemeOptions(opts)
	if err != nil {
		return ThemeOptionsPayload{}, err
	}
	if len(clean.Custom) == 0 {
		return clean, nil
	}
	props := map[string]map[string]any{}
	if trimmed := bytes.TrimSpace(manifest.ConfigSchema); len(trimmed) > 0 {
		var schema struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(trimmed, &schema); err == nil {
			for k, v := range schema.Properties {
				props[k] = v
			}
		}
	}
	for k := range manifest.TokenBindings {
		if _, ok := props[k]; !ok {
			props[k] = nil // bound key without a declared schema: any scalar
		}
	}
	for k, v := range clean.Custom {
		def, ok := props[k]
		if !ok {
			return ThemeOptionsPayload{}, fmt.Errorf("%w: custom option %q is not declared by the theme", ErrInvalidAppearance, k)
		}
		if err := checkCustomOptionValue(k, v, def); err != nil {
			return ThemeOptionsPayload{}, err
		}
	}
	return clean, nil
}

func checkCustomOptionValue(key string, v any, def map[string]any) error {
	if def == nil {
		return nil
	}
	bad := func(msg string) error {
		return fmt.Errorf("%w: custom option %q %s", ErrInvalidAppearance, key, msg)
	}
	if t, _ := def["type"].(string); t != "" {
		switch t {
		case "string":
			if _, ok := v.(string); !ok {
				return bad("must be a string")
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return bad("must be a boolean")
			}
		case "number", "integer":
			f, ok := toFloat(v)
			if !ok {
				return bad("must be a number")
			}
			if t == "integer" && f != float64(int64(f)) {
				return bad("must be an integer")
			}
		default:
			return bad("has an unsupported schema type")
		}
	}
	if enum, ok := def["enum"].([]any); ok && len(enum) > 0 {
		found := false
		for _, e := range enum {
			if e == v {
				found = true
				break
			}
			if ef, ok1 := toFloat(e); ok1 {
				if vf, ok2 := toFloat(v); ok2 && ef == vf {
					found = true
					break
				}
			}
		}
		if !found {
			return bad("is not one of the allowed values")
		}
	}
	if sv, ok := v.(string); ok {
		if ml, ok := toFloat(def["maxLength"]); ok && float64(len([]rune(sv))) > ml {
			return bad("exceeds maxLength")
		}
	}
	if f, ok := toFloat(v); ok {
		if mn, ok := toFloat(def["minimum"]); ok && f < mn {
			return bad("is below minimum")
		}
		if mx, ok := toFloat(def["maximum"]); ok && f > mx {
			return bad("is above maximum")
		}
	}
	return nil
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// ValidateAppearanceAsset inspects magic bytes and enforces the strict image allowlist (SVG forbidden, <= 2MB).
func ValidateAppearanceAsset(raw []byte) (sha256Hex, detectedMIME string, err error) {
	if len(raw) == 0 {
		return "", "", fmt.Errorf("%w: empty asset", ErrUnsupportedAsset)
	}
	if len(raw) > MaxAppearanceAssetBytes {
		return "", "", ErrAssetTooLarge
	}

	trimmed := bytes.TrimSpace(raw)
	if bytes.HasPrefix(bytes.ToLower(trimmed), []byte("<svg")) ||
		(bytes.HasPrefix(bytes.ToLower(trimmed), []byte("<?xml")) && bytes.Contains(bytes.ToLower(trimmed), []byte("<svg"))) {
		return "", "", ErrUnsupportedAsset
	}

	mime := http.DetectContentType(raw)
	switch mime {
	case "image/png", "image/jpeg", "image/webp":
		// Allowed directly.
	case "image/x-icon", "image/vnd.microsoft.icon":
		// Allowed ICO.
	default:
		// Check ICO magic header (00 00 01 00) since DetectContentType may return application/octet-stream on some platforms.
		if len(raw) >= 4 && raw[0] == 0x00 && raw[1] == 0x00 && raw[2] == 0x01 && raw[3] == 0x00 {
			mime = "image/x-icon"
		} else {
			return "", "", fmt.Errorf("%w: %s", ErrUnsupportedAsset, mime)
		}
	}

	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), mime, nil
}

// MergeSiteIdentity merges domain overrides on top of platform defaults.
func MergeSiteIdentity(platform, domain SiteIdentity) SiteIdentity {
	out := platform
	if domain.SiteName != "" {
		out.SiteName = domain.SiteName
	}
	if domain.LogoAssetSHA256 != "" {
		out.LogoAssetSHA256 = domain.LogoAssetSHA256
		out.LogoURL = "/api/v1/appearance/assets/" + domain.LogoAssetSHA256
	} else if domain.LogoURL != "" {
		out.LogoURL = domain.LogoURL
		out.LogoAssetSHA256 = ""
	}
	if domain.FaviconAssetSHA != "" {
		out.FaviconAssetSHA = domain.FaviconAssetSHA
		out.FaviconURL = "/api/v1/appearance/assets/" + domain.FaviconAssetSHA
	} else if domain.FaviconURL != "" {
		out.FaviconURL = domain.FaviconURL
		out.FaviconAssetSHA = ""
	}
	if domain.PrimaryColorLight != "" {
		out.PrimaryColorLight = domain.PrimaryColorLight
	}
	if domain.PrimaryColorDark != "" {
		out.PrimaryColorDark = domain.PrimaryColorDark
	}
	return out
}

// MergeThemeConfig4Layer performs deterministic 4-layer theme configuration merging:
// Core Default -> Plugins -> Theme -> User Custom.
func MergeThemeConfig4Layer(coreDefaults, pluginLayer, themeLayer, userLayer ThemeOptionsPayload) ThemeOptionsPayload {
	return MergeThemeOptions(coreDefaults, pluginLayer, themeLayer, userLayer)
}

// MergeThemeOptionLayers merges multiple ThemeOptionsPayload layers in order without
// filling in core fallback defaults for unset fields.
func MergeThemeOptionLayers(layers ...ThemeOptionsPayload) ThemeOptionsPayload {
	var out ThemeOptionsPayload
	for _, layer := range layers {
		if layer.Radius != "" {
			out.Radius = layer.Radius
		}
		if layer.FontStack != "" {
			out.FontStack = layer.FontStack
		}
		if layer.ColorModeDefault != "" {
			out.ColorModeDefault = layer.ColorModeDefault
		}
		if layer.ColorModeLocked != nil {
			v := *layer.ColorModeLocked
			out.ColorModeLocked = &v
		}
		if layer.DensityDefault != "" {
			out.DensityDefault = layer.DensityDefault
		}
		if layer.StyleVariation != "" {
			out.StyleVariation = layer.StyleVariation
		}
		if layer.LoginBackground != nil {
			bg := *layer.LoginBackground
			out.LoginBackground = &bg
		}
		if layer.LoginTagline != nil {
			if out.LoginTagline == nil {
				out.LoginTagline = &LoginTagline{}
			}
			if layer.LoginTagline.ZhCN != "" {
				out.LoginTagline.ZhCN = layer.LoginTagline.ZhCN
			}
			if layer.LoginTagline.En != "" {
				out.LoginTagline.En = layer.LoginTagline.En
			}
		}
		if layer.Layout.Sidebar != "" {
			out.Layout.Sidebar = layer.Layout.Sidebar
		}
		if layer.Layout.ListRow != "" {
			out.Layout.ListRow = layer.Layout.ListRow
		}
		if layer.Layout.ReadingPane != "" {
			out.Layout.ReadingPane = layer.Layout.ReadingPane
		}
		if layer.Layout.Compose != "" {
			out.Layout.Compose = layer.Layout.Compose
		}
		if layer.Layout.Topbar != "" {
			out.Layout.Topbar = layer.Layout.Topbar
		}
		if len(layer.Custom) > 0 {
			if out.Custom == nil {
				out.Custom = make(map[string]any, len(layer.Custom))
			}
			for k, v := range layer.Custom {
				out.Custom[k] = v
			}
		}
	}
	return out
}

// MergeThemeOptions merges theme defaults -> platform options -> domain overrides,
// then applies core fallback defaults for any remaining unset fields.
func MergeThemeOptions(layers ...ThemeOptionsPayload) ThemeOptionsPayload {
	out := MergeThemeOptionLayers(layers...)
	if out.Radius == "" {
		out.Radius = "standard"
	}
	if out.FontStack == "" {
		out.FontStack = "system"
	}
	if out.ColorModeDefault == "" {
		out.ColorModeDefault = "system"
	}
	if out.DensityDefault == "" {
		out.DensityDefault = "comfortable"
	}
	if out.Layout.Sidebar == "" {
		out.Layout.Sidebar = "full"
	}
	if out.Layout.ListRow == "" {
		out.Layout.ListRow = "two_line"
	}
	if out.Layout.ReadingPane == "" {
		out.Layout.ReadingPane = "flat"
	}
	if out.Layout.Compose == "" {
		out.Layout.Compose = "dock"
	}
	if out.Layout.Topbar == "" {
		out.Layout.Topbar = "standalone"
	}
	return out
}
