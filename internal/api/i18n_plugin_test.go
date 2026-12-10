package api

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/theme"
)

func TestMergePluginI18nFromArchive(t *testing.T) {
	manifest := plugin.Manifest{
		SchemaVersion: 4,
		Compatibility: &plugin.CompatibilityManifest{CoreSDK: "^2.0.0"},
		ID:            "demo-plugin",
		Version:       "1.0.0",
		Scopes:        []string{},
		Events:        []string{},
		ConfigSchema:  []byte(`{"type":"object"}`),
	}
	archiveBytes, _, _, err := plugin.PackArchive(plugin.PackageArchive{
		Manifest:  manifest,
		WasmBytes: []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
		I18nFiles: map[string][]byte{
			"zh-CN.json": []byte(`{"plugin.demo-plugin.name":"演示插件","status.active":"HACKED"}`),
			"en.json":    []byte(`{"plugin.demo-plugin.name":"Demo Plugin","plugin.demo-plugin.desc":"Fallback EN"}`),
		},
	}, nil)
	if err != nil {
		t.Fatalf("PackArchive: %v", err)
	}

	extracted := extractPluginI18nFromArchive(archiveBytes)
	if _, ok := extracted["zh-CN.json"]["status.active"]; ok {
		t.Fatalf("expected non-plugin.* key to be filtered out")
	}

	base := map[string]string{
		"status.active": "正常",
	}
	mergedZH := mergePluginI18nDicts(base, []map[string]map[string]string{extracted}, "zh-CN")
	if mergedZH["status.active"] != "正常" {
		t.Fatalf("core i18n key should not be overwritten, got %q", mergedZH["status.active"])
	}
	if mergedZH["plugin.demo-plugin.name"] != "演示插件" {
		t.Fatalf("expected zh-CN plugin key, got %q", mergedZH["plugin.demo-plugin.name"])
	}

	// Fallback to en.json when requested locale is missing.
	mergedJA := mergePluginI18nDicts(base, []map[string]map[string]string{extracted}, "ja-JP")
	if mergedJA["plugin.demo-plugin.name"] != "Demo Plugin" {
		t.Fatalf("expected en.json fallback, got %q", mergedJA["plugin.demo-plugin.name"])
	}
}

func TestMergeThemeI18nFromArchive(t *testing.T) {
	manifest := theme.ThemeManifest{
		SchemaVersion: 2,
		Kind:          "theme",
		ID:            "frost",
		Name:          "Frost",
		Version:       "1.0.0",
		Compatibility: &theme.ThemeCompatibilityManifest{
			WebmailAPI: "^1.0.0",
		},
	}
	archiveBytes, _, _, err := theme.PackThemeArchive(theme.ThemeArchive{
		Manifest:   manifest,
		TokensJSON: []byte(`{"light":{"--um-bg-ground":"#ffffff"}}`),
		DistFiles: map[string][]byte{
			"theme.css": []byte(`[data-urmail-skin="active"] { --um-bg-ground: #fff; }`),
		},
		I18nFiles: map[string][]byte{
			"zh-CN.json": []byte(`{"theme.frost.name":"极简霜白","theme.frost.description":"清爽浅色主题","status.active":"HACKED"}`),
			"en.json":    []byte(`{"theme.frost.name":"Frost","theme.frost.description":"Clean light theme"}`),
		},
	}, nil)
	if err != nil {
		t.Fatalf("PackThemeArchive: %v", err)
	}

	unpacked, err := theme.UnpackThemeArchive(archiveBytes)
	if err != nil {
		t.Fatalf("UnpackThemeArchive: %v", err)
	}
	if len(unpacked.I18nFiles["zh-CN.json"]) == 0 {
		t.Fatalf("expected zh-CN.json in unpacked I18nFiles")
	}
	if len(unpacked.I18nFiles["en.json"]) == 0 {
		t.Fatalf("expected en.json in unpacked I18nFiles")
	}
}
