package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func TestExtractLocalizedMeta(t *testing.T) {
	i18nFiles := map[string][]byte{
		"zh-CN.json": []byte(`{
			"plugin.demo.name": "演示插件",
			"plugin.demo.description": "来自字典的描述",
			"plugin.other.name": "其他插件"
		}`),
		"i18n/en.json": []byte(`{
			"plugin.demo.name": "Demo Plugin",
			"plugin.demo.description": "Demo description",
			"plugin.demo.readme": "Demo readme"
		}`),
		"invalid.json": []byte(`not-json`),
		"empty.json":   []byte(`{"unrelated.key": "value"}`),
	}

	got := ExtractLocalizedMeta(KindPlugin, "demo", i18nFiles)
	want := map[string]LocalizedMeta{
		"zh-CN": {
			Name:        "演示插件",
			Description: "来自字典的描述",
		},
		"en": {
			Name:        "Demo Plugin",
			Description: "Demo description",
			Readme:      "Demo readme",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractLocalizedMeta(plugin) = %+v, want %+v", got, want)
	}

	themeI18n := ExtractLocalizedMeta(KindTheme, "vellum", map[string][]byte{
		"zh-CN.json": []byte(`{"theme.vellum.name": "素笺", "theme.vellum.description": "纸墨风格"}`),
	})
	wantTheme := map[string]LocalizedMeta{
		"zh-CN": {Name: "素笺", Description: "纸墨风格"},
	}
	if !reflect.DeepEqual(themeI18n, wantTheme) {
		t.Fatalf("ExtractLocalizedMeta(theme) = %+v, want %+v", themeI18n, wantTheme)
	}

	if empty := ExtractLocalizedMeta(KindPlugin, "demo", nil); empty != nil {
		t.Fatalf("expected nil for empty inputs, got %+v", empty)
	}
}

func TestScanLocalBundledDirLocalizedMeta(t *testing.T) {
	dir := t.TempDir()
	_, priv, err := plugin.GeneratePublisherKeypair()
	if err != nil {
		t.Fatalf("GeneratePublisherKeypair: %v", err)
	}

	plugManifest := plugin.Manifest{
		SchemaVersion: plugin.SupportedSchemaVersion,
		Kind:          "plugin",
		ID:            "urmail-ai",
		Name:          "urMail AI",
		Version:       "1.2.0",
		Publisher:     plugin.OfficialPublisher,
		Description:   "AI Assistant",
		Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0",
			HostABI: "^2.0.0",
			HostAPI: "^1.0.0",
		},
		Scopes:       []string{"mail:read"},
		Events:       []string{},
		ConfigSchema: json.RawMessage(`{"type":"object"}`),
	}
	plugBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest:  plugManifest,
		WasmBytes: []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
		I18nFiles: map[string][]byte{
			"zh-CN.json": []byte(`{"plugin.urmail-ai.name": "urMail AI 助手", "plugin.urmail-ai.description": "智能邮件助手", "plugin.urmail-ai.readme": "AI 助手说明"}`),
			"en.json":    []byte(`{"plugin.urmail-ai.name": "urMail AI", "plugin.urmail-ai.description": "Smart mail assistant"}`),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "urmail-ai-1.2.0.urplug"), plugBytes, 0o644); err != nil {
		t.Fatalf("WriteFile .urplug: %v", err)
	}

	themeManifest := theme.ThemeManifest{
		SchemaVersion: theme.SupportedSchemaVersion,
		Kind:          "theme",
		ID:            "warm-paper",
		Name:          "Warm Paper",
		Version:       "1.0.0",
		Publisher:     plugin.OfficialPublisher,
		Description:   "Warm paper theme",
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI: "^1.0.0",
		},
		Stylesheets: []string{"assets/theme.css"},
	}
	themeBytes, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest: themeManifest,
		AssetFiles: map[string][]byte{
			"theme.css": []byte(`:root[data-urmail-skin="active"]{}`),
		},
		I18nFiles: map[string][]byte{
			"zh-CN.json": []byte(`{"theme.warm-paper.name": "暖纸墨韵", "theme.warm-paper.description": "温润纸张风格"}`),
		},
	}, priv)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "warm-paper-1.0.0.urtheme"), themeBytes, 0o644); err != nil {
		t.Fatalf("WriteFile .urtheme: %v", err)
	}

	idx, err := ScanLocalBundledDir(dir)
	if err != nil {
		t.Fatalf("ScanLocalBundledDir: %v", err)
	}
	if len(idx.Plugins) != 1 {
		t.Fatalf("expected 1 plugin, got %d", len(idx.Plugins))
	}
	wantPlugI18n := map[string]LocalizedMeta{
		"zh-CN": {Name: "urMail AI 助手", Description: "智能邮件助手", Readme: "AI 助手说明"},
		"en":    {Name: "urMail AI", Description: "Smart mail assistant"},
	}
	if !reflect.DeepEqual(idx.Plugins[0].I18n, wantPlugI18n) {
		t.Fatalf("plugin I18n = %+v, want %+v", idx.Plugins[0].I18n, wantPlugI18n)
	}

	if len(idx.Themes) != 1 {
		t.Fatalf("expected 1 theme, got %d", len(idx.Themes))
	}
	wantThemeI18n := map[string]LocalizedMeta{
		"zh-CN": {Name: "暖纸墨韵", Description: "温润纸张风格"},
	}
	if !reflect.DeepEqual(idx.Themes[0].I18n, wantThemeI18n) {
		t.Fatalf("theme I18n = %+v, want %+v", idx.Themes[0].I18n, wantThemeI18n)
	}
}
