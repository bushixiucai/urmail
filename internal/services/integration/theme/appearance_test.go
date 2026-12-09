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
	if out.ExtensionLayout.MailAccountsStyle != "tree" || out.ExtensionLayout.AIPanelPosition != "sidebar" || out.ExtensionLayout.BannerStyle != "inline" {
		t.Fatalf("expected default extension_layout, got %+v", out.ExtensionLayout)
	}
}

func TestValidateAndMergeExtensionLayout(t *testing.T) {
	if _, err := ValidateThemeOptions(ThemeOptionsPayload{
		ExtensionLayout: ThemeExtensionLayout{MailAccountsStyle: "invalid"},
	}); !errors.Is(err, ErrInvalidAppearance) {
		t.Fatalf("expected ErrInvalidAppearance for invalid mail_accounts_style, got %v", err)
	}
	if _, err := ValidateThemeOptions(ThemeOptionsPayload{
		ExtensionLayout: ThemeExtensionLayout{AIPanelPosition: "bottom"},
	}); !errors.Is(err, ErrInvalidAppearance) {
		t.Fatalf("expected ErrInvalidAppearance for invalid ai_panel_position, got %v", err)
	}
	if _, err := ValidateThemeOptions(ThemeOptionsPayload{
		ExtensionLayout: ThemeExtensionLayout{BannerStyle: "toast"},
	}); !errors.Is(err, ErrInvalidAppearance) {
		t.Fatalf("expected ErrInvalidAppearance for invalid banner_style, got %v", err)
	}

	valid, err := ValidateThemeOptions(ThemeOptionsPayload{
		ExtensionLayout: ThemeExtensionLayout{
			MailAccountsStyle: "switcher",
			AIPanelPosition:   "drawer",
			BannerStyle:       "card",
		},
	})
	if err != nil {
		t.Fatalf("expected valid extension_layout, got %v", err)
	}
	merged := MergeThemeOptions(
		ThemeOptionsPayload{ExtensionLayout: ThemeExtensionLayout{MailAccountsStyle: "tree", BannerStyle: "inline"}},
		valid,
	)
	if merged.ExtensionLayout.MailAccountsStyle != "switcher" ||
		merged.ExtensionLayout.AIPanelPosition != "drawer" ||
		merged.ExtensionLayout.BannerStyle != "card" {
		t.Fatalf("unexpected merged extension_layout: %+v", merged.ExtensionLayout)
	}
}
