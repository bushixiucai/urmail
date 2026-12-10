package theme

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestParseThemeManifestValidSkinAndApp(t *testing.T) {
	t.Run("minimal theme manifest without theme_sdk or entry", func(t *testing.T) {
		raw := []byte(`{
			"schema_version": 1,
			"kind": "theme",
			"id": "warm-paper",
			"name": "Warm Paper",
			"version": "1.0.0",
			"publisher": "urmail-official",
			"license": "AGPL-3.0",
			"compatibility": {
				"webmail_api": "^1.0.0"
			},
			"csp_connect_src": ["'self'", "https://CDN.Example.COM:8443"],
			"config_schema": { "type": "object", "properties": { "accent": { "type": "string" } } }
		}`)

		m, err := ParseThemeManifest(raw)
		if err != nil {
			t.Fatalf("ParseThemeManifest unexpected error: %v", err)
		}
		if m.ID != "warm-paper" || m.ThemeType != ThemeTypeTheme {
			t.Fatalf("unexpected manifest identity: %+v", m)
		}
		if len(m.CSPConnectSrc) != 2 || m.CSPConnectSrc[1] != "https://cdn.example.com:8443" {
			t.Fatalf("unexpected normalized csp_connect_src: %v", m.CSPConnectSrc)
		}
		compat := m.EffectiveCompatibility()
		if compat.ThemeType != ThemeTypeTheme || compat.WebmailAPI != "^1.0.0" || compat.UrmailVersion != "*" {
			t.Fatalf("unexpected EffectiveCompatibility: %+v", compat)
		}
		rep := contracts.EvaluateTheme(contracts.CurrentCoreContracts("1.0.0"), compat)
		if !rep.Compatible {
			t.Fatalf("expected normalized theme compatible, failed: %+v", rep.FailedContracts)
		}
	})

	t.Run("complete theme manifest with stylesheets and optional theme_sdk", func(t *testing.T) {
		raw := []byte(`{
			"schema_version": 1,
			"kind": "theme",
			"theme_type": "theme",
			"id": "nordic-clean",
			"name": "Nordic Clean",
			"version": "1.2.0",
			"publisher": "urmail-official",
			"compatibility": {
				"webmail_api": "^1.0.0",
				"theme_sdk": "^1.0.0",
				"urmail_version": ">=1.0.0 <2.0.0",
				"tested_up_to": "1.1.0"
			},
			"stylesheets": ["assets/theme.css", "assets/extra.css"],
			"supported_ui_slots": ["webmail.sidebar.nav@1", "webmail.message.toolbar@1"],
			"supported_capabilities": ["ai.assistant@1", "mail.source@1"],
			"csp_connect_src": ["http://localhost:8080", "https://api.example.com"]
		}`)

		m, err := ParseThemeManifest(raw)
		if err != nil {
			t.Fatalf("ParseThemeManifest unexpected error: %v", err)
		}
		if len(m.Stylesheets) != 2 || m.Stylesheets[0] != "assets/theme.css" {
			t.Fatalf("unexpected stylesheets: %v", m.Stylesheets)
		}
		compat := m.EffectiveCompatibility()
		want := contracts.ThemeCompatInput{
			ThemeType:     "theme",
			WebmailAPI:    "^1.0.0",
			ThemeSDK:      "^1.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
			TestedUpTo:    "1.1.0",
		}
		if !reflect.DeepEqual(compat, want) {
			t.Fatalf("EffectiveCompatibility = %+v, want %+v", compat, want)
		}
		rep := contracts.EvaluateTheme(contracts.CurrentCoreContracts("1.2.0"), compat)
		if !rep.Compatible || !rep.WarningUntested {
			t.Fatalf("expected compatible + warning_untested, got %+v", rep)
		}
		csp := BuildThemeCSP(m)
		if strings.Contains(csp, "unsafe-eval") {
			t.Fatalf("CSP must never contain unsafe-eval: %s", csp)
		}
		if !strings.Contains(csp, "connect-src 'self' http://localhost:8080 https://api.example.com;") {
			t.Fatalf("unexpected connect-src in CSP: %s", csp)
		}
	})
}

func TestParseThemeManifestValidationErrors(t *testing.T) {
	cases := map[string]string{
		"empty":                  ``,
		"wrong schema_version":   `{"schema_version":3,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"}}`,
		"wrong kind":             `{"schema_version":1,"kind":"plugin","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"}}`,
		"invalid theme_type":     `{"schema_version":1,"kind":"theme","theme_type":"widget","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"}}`,
		"invalid id uppercase":   `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"BadTheme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"}}`,
		"invalid version":        `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"not-semver","compatibility":{"webmail_api":"^1.0.0"}}`,
		"missing compatibility":  `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0"}`,
		"invalid webmail_api":    `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"invalid"}}`,
		"app theme rejected":     `{"schema_version":1,"kind":"theme","theme_type":"app","id":"a-theme","version":"1.0.0","entry":"dist/index.html","compatibility":{"webmail_api":"^1.0.0","theme_sdk":"^1.0.0"}}`,
		"stylesheet non-css":     `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","stylesheets":["assets/main.js"],"compatibility":{"webmail_api":"^1.0.0"}}`,
		"stylesheet traversal":   `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","stylesheets":["../evil.css"],"compatibility":{"webmail_api":"^1.0.0"}}`,
		"entry traversal":        `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","entry":"../index.html","compatibility":{"webmail_api":"^1.0.0"}}`,
		"csp wildcard":           `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"},"csp_connect_src":["*"]}`,
		"csp javascript":         `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"},"csp_connect_src":["javascript:alert(1)"]}`,
		"csp path":               `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"},"csp_connect_src":["https://example.com/api"]}`,
		"csp semicolon inject":   `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"},"csp_connect_src":["https://example.com;script-src"]}`,
		"unknown field":          `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"},"extra":1}`,
		"config_schema non-obj":  `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"},"config_schema":[]}`,
		"invalid tested_up_to":   `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0","tested_up_to":"abc"}}`,
		"invalid urmail_version": `{"schema_version":1,"kind":"theme","theme_type":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0","urmail_version":"bad"}}`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseThemeManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
	}
}

func TestParseThemeManifestLocalizedMeta(t *testing.T) {
	raw := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "theme",
		"id": "i18n-theme",
		"name": "I18n Theme",
		"version": "1.0.0",
		"description": "English theme",
		"i18n": {
			"zh-CN": {
				"name": "国际化主题",
				"description": "中文主题描述",
				"readme": "主题说明"
			}
		},
		"compatibility": {
			"webmail_api": "^1.0.0"
		}
	}`)

	m, err := ParseThemeManifest(raw)
	if err != nil {
		t.Fatalf("ParseThemeManifest unexpected error: %v", err)
	}
	want := map[string]LocalizedMeta{
		"zh-CN": {Name: "国际化主题", Description: "中文主题描述", Readme: "主题说明"},
	}
	if !reflect.DeepEqual(m.I18n, want) {
		t.Fatalf("m.I18n = %+v, want %+v", m.I18n, want)
	}
}

func TestParseThemeManifestV2(t *testing.T) {
	raw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"theme_type": "theme",
		"id": "v2-aurora",
		"name": "Aurora V2",
		"version": "2.0.0",
		"compatibility": {
			"core_sdk": "^2.0.0",
			"urmail_version": ">=2.0.0"
		},
		"frontend": {
			"entry": "dist/theme.mjs"
		},
		"regions": [
			{"id": "workspace.sidebar", "description": "Primary sidebar"},
			{"id": "workspace.header", "description": "Top header"}
		],
		"i18n": {
			"textdomain": "v2-aurora",
			"locales_dir": "locales"
		}
	}`)

	m, err := ParseThemeManifest(raw)
	if err != nil {
		t.Fatalf("ParseThemeManifest v2 unexpected error: %v", err)
	}
	if m.SchemaVersion != 2 {
		t.Fatalf("SchemaVersion = %d, want 2", m.SchemaVersion)
	}
	if m.Compatibility == nil || m.Compatibility.CoreSDK != "^2.0.0" {
		t.Fatalf("Compatibility = %+v", m.Compatibility)
	}
	if m.Frontend == nil || m.Frontend.Entry != "dist/theme.mjs" {
		t.Fatalf("Frontend = %+v", m.Frontend)
	}
	if len(m.Regions) != 2 || m.Regions[0].ID != "workspace.sidebar" {
		t.Fatalf("Regions = %+v", m.Regions)
	}
	if m.I18nConfig == nil || m.I18nConfig.Textdomain != "v2-aurora" || m.I18nConfig.LocalesDir != "locales" {
		t.Fatalf("I18nConfig = %+v", m.I18nConfig)
	}
}

func TestParseThemeManifestV2RejectsInvalidFields(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "v1 rejects frontend",
			raw: `{
				"schema_version": 1,
				"kind": "theme",
				"theme_type": "theme",
				"id": "v1-bad",
				"version": "1.0.0",
				"compatibility": {"webmail_api": "^1.0.0"},
				"frontend": {"entry": "dist/theme.mjs"}
			}`,
		},
		{
			name: "v2 duplicate region id",
			raw: `{
				"schema_version": 2,
				"kind": "theme",
				"theme_type": "theme",
				"id": "v2-dup",
				"version": "2.0.0",
				"compatibility": {"core_sdk": "^2.0.0"},
				"regions": [{"id": "r1"}, {"id": "r1"}]
			}`,
		},
		{
			name: "v2 frontend entry traversal",
			raw: `{
				"schema_version": 2,
				"kind": "theme",
				"theme_type": "theme",
				"id": "v2-trav",
				"version": "2.0.0",
				"compatibility": {"core_sdk": "^2.0.0"},
				"frontend": {"entry": "../evil.mjs"}
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseThemeManifest([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestThemeManifestJSONRoundTripV2AndLegacyI18n(t *testing.T) {
	v2Raw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
		"theme_type": "theme",
		"id": "frost",
		"name": "Frost",
		"version": "3.0.1",
		"i18n": {"textdomain": "frost", "locales_dir": "i18n"},
		"compatibility": {"core_sdk": "^2.0.0"},
		"frontend": {"entry": "dist/theme.mjs"}
	}`)
	var v2 ThemeManifest
	if err := json.Unmarshal(v2Raw, &v2); err != nil {
		t.Fatalf("json.Unmarshal v2 failed: %v", err)
	}
	if v2.I18nConfig == nil || v2.I18nConfig.Textdomain != "frost" || v2.I18nConfig.LocalesDir != "i18n" {
		t.Fatalf("unexpected v2 I18nConfig: %+v", v2.I18nConfig)
	}
	encoded, err := json.Marshal(v2)
	if err != nil {
		t.Fatalf("json.Marshal v2 failed: %v", err)
	}
	var roundTripped ThemeManifest
	if err := json.Unmarshal(encoded, &roundTripped); err != nil {
		t.Fatalf("json.Unmarshal round-trip v2 failed: %v", err)
	}
	if roundTripped.I18nConfig == nil || roundTripped.I18nConfig.Textdomain != "frost" {
		t.Fatalf("round-trip lost I18nConfig: %+v", roundTripped.I18nConfig)
	}

	legacyRaw := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "theme",
		"id": "warm-paper",
		"version": "1.0.0",
		"i18n": {"zh-CN": {"name": "暖纸"}},
		"compatibility": {"webmail_api": "^1.0.0"}
	}`)
	var legacy ThemeManifest
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatalf("json.Unmarshal legacy failed: %v", err)
	}
	if legacy.I18n["zh-CN"].Name != "暖纸" {
		t.Fatalf("unexpected legacy I18n: %+v", legacy.I18n)
	}
}
