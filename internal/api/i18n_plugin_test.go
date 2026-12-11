package api

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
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
