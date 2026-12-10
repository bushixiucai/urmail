package theme

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestParseThemeManifestValid(t *testing.T) {
	t.Run("minimal CSS-only theme", func(t *testing.T) {
		raw := []byte(`{
			"schema_version": 2,
			"kind": "theme",
			"id": "warm-paper",
			"name": "Warm Paper",
			"version": "1.0.0",
			"publisher": "urmail-official",
			"license": "AGPL-3.0",
			"compatibility": {
				"core_sdk": "^2.0.0"
			},
			"csp_connect_src": ["'self'", "https://CDN.Example.COM:8443"],
			"config_schema": { "type": "object", "properties": { "accent": { "type": "string" } } }
		}`)

		m, err := ParseThemeManifest(raw)
		if err != nil {
			t.Fatalf("ParseThemeManifest unexpected error: %v", err)
		}
		if m.ID != "warm-paper" || m.SchemaVersion != 2 {
			t.Fatalf("unexpected manifest identity: %+v", m)
		}
		if len(m.CSPConnectSrc) != 2 || m.CSPConnectSrc[1] != "https://cdn.example.com:8443" {
			t.Fatalf("unexpected normalized csp_connect_src: %v", m.CSPConnectSrc)
		}
		compat := m.EffectiveCompatibility()
		if compat.CoreSDK != "^2.0.0" || compat.UrmailVersion != "*" {
			t.Fatalf("unexpected EffectiveCompatibility: %+v", compat)
		}
		rep := contracts.EvaluateTheme(contracts.CurrentCoreContracts("1.0.0"), compat)
		if !rep.Compatible {
			t.Fatalf("expected normalized theme compatible, failed: %+v", rep.FailedContracts)
		}
	})

	t.Run("theme with stylesheets, ui_contract and tested_up_to", func(t *testing.T) {
		raw := []byte(`{
			"schema_version": 2,
			"kind": "theme",
			"id": "nordic-clean",
			"name": "Nordic Clean",
			"version": "1.2.0",
			"publisher": "urmail-official",
			"compatibility": {
				"core_sdk": "^2.0.0",
				"urmail_version": ">=1.0.0 <2.0.0",
				"tested_up_to": "1.1.0",
				"ui_contract": 1
			},
			"stylesheets": ["assets/theme.css", "assets/extra.css"],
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
			CoreSDK:       "^2.0.0",
			UrmailVersion: ">=1.0.0 <2.0.0",
			TestedUpTo:    "1.1.0",
			UIContract:    1,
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

// TestParseThemeManifestRejectsOldSchemas pins D-10: Theme Manifest v1 (and any
// value other than 2) is rejected with an upgrade message.
func TestParseThemeManifestRejectsOldSchemas(t *testing.T) {
	cases := map[string]string{
		"missing schema_version": `{"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"}}`,
		"v1":                     `{"schema_version":1,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"webmail_api":"^1.0.0"}}`,
		"v0":                     `{"schema_version":0,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"}}`,
		"v3":                     `{"schema_version":3,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseThemeManifest([]byte(raw))
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
			if !strings.Contains(err.Error(), "schema_version") || !strings.Contains(err.Error(), "Theme Manifest v2") {
				t.Fatalf("expected an upgrade-guidance error, got %v", err)
			}
		})
	}
}

// TestParseThemeManifestRejectsRemovedFields pins the removal of the theme type,
// app entry, slot/capability declarations and the legacy i18n locale map.
func TestParseThemeManifestRejectsRemovedFields(t *testing.T) {
	const head = `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"}`
	cases := map[string]string{
		"theme_type skin":        `,"theme_type":"skin"}`,
		"theme_type theme":       `,"theme_type":"theme"}`,
		"theme_type app":         `,"theme_type":"app","entry":"dist/index.html"}`,
		"entry":                  `,"entry":"dist/index.html"}`,
		"supported_ui_slots":     `,"supported_ui_slots":["webmail.sidebar.nav@1"]}`,
		"supported_capabilities": `,"supported_capabilities":["ai.assistant@1"]}`,
		"legacy i18n map":        `,"i18n":{"zh-CN":{"name":"暖纸"}}}`,
		"unknown field":          `,"extra":1}`,
	}
	for name, tail := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseThemeManifest([]byte(head + tail)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}

	_, err := ParseThemeManifest([]byte(head + `,"theme_type":"skin"}`))
	if err == nil || !strings.Contains(err.Error(), `"theme_type" was removed`) {
		t.Fatalf("expected an explicit removal message, got %v", err)
	}
}

func TestParseThemeManifestValidationErrors(t *testing.T) {
	const c = `"compatibility":{"core_sdk":"^2.0.0"}`
	cases := map[string]string{
		"empty":                  ``,
		"wrong kind":             `{"schema_version":2,"kind":"plugin","id":"a-theme","version":"1.0.0",` + c + `}`,
		"invalid id uppercase":   `{"schema_version":2,"kind":"theme","id":"BadTheme","version":"1.0.0",` + c + `}`,
		"invalid version":        `{"schema_version":2,"kind":"theme","id":"a-theme","version":"not-semver",` + c + `}`,
		"missing compatibility":  `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0"}`,
		"invalid core_sdk":       `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"invalid"}}`,
		"missing core_sdk":       `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"urmail_version":"*"}}`,
		"stylesheet non-css":     `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","stylesheets":["assets/main.js"],` + c + `}`,
		"stylesheet traversal":   `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","stylesheets":["../evil.css"],` + c + `}`,
		"csp wildcard":           `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"csp_connect_src":["*"]}`,
		"csp javascript":         `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"csp_connect_src":["javascript:alert(1)"]}`,
		"csp path":               `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"csp_connect_src":["https://example.com/api"]}`,
		"csp semicolon inject":   `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"csp_connect_src":["https://example.com;script-src"]}`,
		"config_schema non-obj":  `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"config_schema":[]}`,
		"invalid tested_up_to":   `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0","tested_up_to":"abc"}}`,
		"invalid urmail_version": `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0","urmail_version":"bad"}}`,
		"negative ui_contract":   `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0","ui_contract":-1}}`,
		"duplicate region id":    `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"regions":[{"id":"r1"},{"id":"r1"}]}`,
		"frontend traversal":     `{"schema_version":2,"kind":"theme","id":"a-theme","version":"1.0.0",` + c + `,"frontend":{"entry":"../evil.mjs"}}`,
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseThemeManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
	}
}

func TestParseThemeManifestFrontendRegionsAndI18n(t *testing.T) {
	raw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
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
			"locales_dir": "i18n"
		}
	}`)

	m, err := ParseThemeManifest(raw)
	if err != nil {
		t.Fatalf("ParseThemeManifest unexpected error: %v", err)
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
	if m.I18nConfig == nil || m.I18nConfig.Textdomain != "v2-aurora" || m.I18nConfig.LocalesDir != "i18n" {
		t.Fatalf("I18nConfig = %+v", m.I18nConfig)
	}
}

func TestThemeManifestJSONRoundTripAndLenientStoredRows(t *testing.T) {
	v2Raw := []byte(`{
		"schema_version": 2,
		"kind": "theme",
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

	// A row stored before schema 1 was removed still decodes leniently (so it can
	// be listed and reported incompatible); removed keys are dropped on re-encode.
	legacyRaw := []byte(`{
		"schema_version": 1,
		"kind": "theme",
		"theme_type": "skin",
		"id": "warm-paper",
		"version": "1.0.0",
		"supported_ui_slots": ["webmail.sidebar.nav@1"],
		"i18n": {"zh-CN": {"name": "暖纸"}},
		"compatibility": {"webmail_api": "^1.0.0"}
	}`)
	var legacy ThemeManifest
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatalf("lenient decode of a legacy stored row failed: %v", err)
	}
	if legacy.SchemaVersion != 1 || legacy.I18nConfig != nil {
		t.Fatalf("unexpected legacy decode: %+v", legacy)
	}
	reencoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"theme_type", "supported_ui_slots"} {
		if strings.Contains(string(reencoded), removed) {
			t.Fatalf("removed key %q must not be re-emitted: %s", removed, reencoded)
		}
	}
}

func TestEvaluateThemeCompatFlagsLegacySchemaRows(t *testing.T) {
	core := contracts.CurrentCoreContracts("1.2.0")
	ok := ThemeManifest{SchemaVersion: SupportedSchemaVersion, Compatibility: &ThemeCompatibilityManifest{CoreSDK: "^2.0.0"}}
	if rep := evaluateThemeCompat(core, ok); !rep.Compatible {
		t.Fatalf("a v2 manifest must be compatible, got %+v", rep.FailedContracts)
	}
	legacy := ThemeManifest{SchemaVersion: 1, Compatibility: &ThemeCompatibilityManifest{CoreSDK: "^2.0.0"}}
	rep := evaluateThemeCompat(core, legacy)
	if rep.Compatible {
		t.Fatal("a stored schema 1 manifest must be incompatible")
	}
	found := false
	for _, f := range rep.FailedContracts {
		if f.Kind == "manifest_schema" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a manifest_schema failed contract, got %+v", rep.FailedContracts)
	}
}

func TestBuiltinDefaultManifestIsThemeManifestV2(t *testing.T) {
	m := BuiltinDefaultManifest()
	if m.SchemaVersion != SupportedSchemaVersion || m.Compatibility == nil || m.Compatibility.CoreSDK == "" {
		t.Fatalf("the built-in manifest must be a v2 manifest declaring core_sdk: %+v", m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseThemeManifest(raw); err != nil {
		t.Fatalf("the built-in manifest must pass strict v2 parsing: %v", err)
	}
	if rep := evaluateThemeCompat(contracts.CurrentCoreContracts("1.0.0"), m); !rep.Compatible {
		t.Fatalf("the built-in theme must be compatible with core, got %+v", rep.FailedContracts)
	}
}
