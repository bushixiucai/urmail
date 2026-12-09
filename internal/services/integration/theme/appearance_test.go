package theme

import (
	"errors"
	"testing"
)

func TestValidateAppearanceAssetRejectsSVGAndOversize(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, _, err := ValidateAppearanceAsset(svg); !errors.Is(err, ErrUnsupportedAsset) {
		t.Fatalf("expected ErrUnsupportedAsset for SVG, got %v", err)
	}

	xmlSvg := []byte(`<?xml version="1.0"?><svg></svg>`)
	if _, _, err := ValidateAppearanceAsset(xmlSvg); !errors.Is(err, ErrUnsupportedAsset) {
		t.Fatalf("expected ErrUnsupportedAsset for XML SVG, got %v", err)
	}

	oversize := make([]byte, MaxAppearanceAssetBytes+1)
	copy(oversize, []byte("\x89PNG\r\n\x1a\n"))
	if _, _, err := ValidateAppearanceAsset(oversize); !errors.Is(err, ErrAssetTooLarge) {
		t.Fatalf("expected ErrAssetTooLarge, got %v", err)
	}

	// Minimal 1x1 PNG header + bytes
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}
	sha, mime, err := ValidateAppearanceAsset(png)
	if err != nil {
		t.Fatalf("expected valid PNG, got %v", err)
	}
	if mime != "image/png" || len(sha) != 64 {
		t.Fatalf("unexpected result: mime=%s sha=%s", mime, sha)
	}
}

func TestMergeIdentityAndOptions(t *testing.T) {
	plat := SiteIdentity{SiteName: "Platform", PrimaryColorLight: "#2563eb", PrimaryColorDark: "#60a5fa"}
	dom := SiteIdentity{PrimaryColorLight: "#0284c7"}
	merged := MergeSiteIdentity(plat, dom)
	if merged.SiteName != "Platform" || merged.PrimaryColorLight != "#0284c7" || merged.PrimaryColorDark != "#60a5fa" {
		t.Fatalf("unexpected merged identity: %+v", merged)
	}

	locked := true
	themeDef := ThemeOptionsPayload{Radius: "sharp", FontStack: "sans", Layout: ThemeLayoutOptions{Sidebar: "floating"}}
	platOpts := ThemeOptionsPayload{ColorModeLocked: &locked, ColorModeDefault: "dark"}
	domOpts := ThemeOptionsPayload{Layout: ThemeLayoutOptions{ReadingPane: "card"}}
	out := MergeThemeOptions(themeDef, platOpts, domOpts)
	if out.Radius != "sharp" || out.Layout.Sidebar != "floating" || out.Layout.ReadingPane != "card" {
		t.Fatalf("unexpected merged options: %+v", out)
	}
	if out.ColorModeLocked == nil || !*out.ColorModeLocked || out.ColorModeDefault != "dark" {
		t.Fatalf("expected locked dark mode, got %+v", out)
	}
}

func TestMergeThemeConfig4Layer(t *testing.T) {
	coreDefaults := ThemeOptionsPayload{
		Radius:           "standard",
		FontStack:        "system",
		ColorModeDefault: "system",
		Custom: map[string]any{
			"core_key":    "core",
			"plugin_key":  "from_core",
			"theme_key":   "from_core",
			"user_key":    "from_core",
		},
	}
	pluginLayer := ThemeOptionsPayload{
		Radius:    "rounded",
		FontStack: "sans",
		Custom: map[string]any{
			"plugin_key": "from_plugin",
			"theme_key":  "from_plugin",
			"user_key":   "from_plugin",
		},
	}
	themeLayer := ThemeOptionsPayload{
		Radius: "sharp",
		Layout: ThemeLayoutOptions{Sidebar: "rail"},
		Custom: map[string]any{
			"theme_key": "from_theme",
			"user_key":  "from_theme",
		},
	}
	userLayer := ThemeOptionsPayload{
		ColorModeDefault: "dark",
		Custom: map[string]any{
			"user_key": "from_user",
		},
	}

	merged := MergeThemeConfig4Layer(coreDefaults, pluginLayer, themeLayer, userLayer)
	if merged.Radius != "sharp" {
		t.Fatalf("expected themeLayer to override pluginLayer radius, got %q", merged.Radius)
	}
	if merged.FontStack != "sans" {
		t.Fatalf("expected pluginLayer to override coreDefaults font_stack, got %q", merged.FontStack)
	}
	if merged.ColorModeDefault != "dark" {
		t.Fatalf("expected userLayer to override coreDefaults color_mode_default, got %q", merged.ColorModeDefault)
	}
	if merged.Layout.Sidebar != "rail" {
		t.Fatalf("expected themeLayer sidebar rail, got %q", merged.Layout.Sidebar)
	}
	if merged.Custom["core_key"] != "core" ||
		merged.Custom["plugin_key"] != "from_plugin" ||
		merged.Custom["theme_key"] != "from_theme" ||
		merged.Custom["user_key"] != "from_user" {
		t.Fatalf("unexpected merged custom keys: %+v", merged.Custom)
	}
}
