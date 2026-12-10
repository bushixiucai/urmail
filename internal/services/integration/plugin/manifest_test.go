package plugin

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// v4Manifest builds a minimal valid Plugin Manifest v4 document. extra is spliced
// in as additional top-level members (it must start with a comma when non-empty).
func v4Manifest(id, extra string) []byte {
	return []byte(`{"schema_version":4,"kind":"plugin","id":"` + id + `","version":"1.0.0",` +
		`"compatibility":{"core_sdk":"^2.0.0"},"scopes":[],"events":[],"config_schema":{}` + extra + `}`)
}

func TestParseManifestValidAndDefaults(t *testing.T) {
	raw := []byte(`{
		"schema_version": 4,
		"kind": "plugin",
		"id": "telegram-bot",
		"name": "Telegram Bot",
		"version": "3.1.0",
		"publisher": "urmail-official",
		"license": "AGPL-3.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0", "core_sdk": "^2.0.0", "urmail_version": ">=1.0.0 <2.0.0", "tested_up_to": "1.2.0", "ui_contract": 1},
		"wasm": {},
		"scopes": ["ops:read"],
		"delegated_scopes": ["mail:read", "mail:send", "auth:challenge:respond"],
		"events": ["message.received.v1", "auth.login_challenge.v1"],
		"routes": [
			{ "path": "/webhook", "kind": "http", "auth": "public" },
			{ "path": "/app", "kind": "static", "auth": "" },
			{ "path": "/app/api", "kind": "http" }
		],
		"allowed_hosts": ["API.Telegram.Org"],
		"ticks": [{ "name": "poll_updates", "interval": "1s" }],
		"actions": [{ "id": "test", "label_key": "plugin.telegram.action.test", "kind": "primary" }],
		"config_schema": {
			"type": "object",
			"properties": {
				"bot_token": { "type": "string", "format": "password" },
				"nested": {
					"type": "object",
					"properties": {
						"api_secret": { "type": "string", "format": "password" }
					}
				}
			}
		}
	}`)

	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest unexpected error: %v", err)
	}
	if m.Wasm == nil {
		t.Fatal("expected wasm block")
	}
	if m.Wasm.MemoryMaxMB != DefaultWasmMemoryMaxMB ||
		m.Wasm.CallTimeoutMS != DefaultWasmCallTimeoutMS ||
		m.Wasm.TickTimeoutMS != DefaultWasmTickTimeoutMS ||
		m.Wasm.MaxInstances != DefaultWasmMaxInstances {
		t.Fatalf("unexpected wasm defaults: %+v", m.Wasm)
	}
	for i, r := range m.Routes {
		if r.Auth != RouteAuthPublic {
			t.Fatalf("routes[%d]: expected auth to default to public, got %q", i, r.Auth)
		}
	}
	if m.Routes[1].Path != "/app" {
		t.Fatalf("unexpected route path %q", m.Routes[1].Path)
	}
	if m.AllowedHosts[0] != "api.telegram.org" {
		t.Fatalf("expected lowercase host, got %q", m.AllowedHosts[0])
	}
	if m.Compatibility.UIContract != 1 {
		t.Fatalf("ui_contract must be parsed, got %+v", m.Compatibility)
	}

	gotHigh := m.HighRiskScopes()
	wantHigh := []string{"auth:challenge:respond", "mail:send"}
	if !reflect.DeepEqual(gotHigh, wantHigh) {
		t.Fatalf("HighRiskScopes = %v, want %v", gotHigh, wantHigh)
	}

	gotPwd := ExtractPasswordFields(m.ConfigSchema)
	wantPwd := []string{"bot_token", "nested.api_secret"}
	if !reflect.DeepEqual(gotPwd, wantPwd) {
		t.Fatalf("ExtractPasswordFields = %v, want %v", gotPwd, wantPwd)
	}
}

// TestParseManifestRejectsOldSchemaVersions pins D-10: only schema_version 4 is
// accepted, and every other value gets an actionable upgrade message.
func TestParseManifestRejectsOldSchemaVersions(t *testing.T) {
	cases := map[string]string{
		"missing (v1/v2)": `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"zero":            `{"schema_version":0,"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"v2":              `{"schema_version":2,"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"v3": `{"schema_version":3,"id":"valid-id","version":"1.0.0","compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0"},
			"scopes":[],"events":[],"config_schema":{}}`,
		"v5": `{"schema_version":5,"id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"},"scopes":[],"events":[],"config_schema":{}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(raw))
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
			if !strings.Contains(err.Error(), "schema_version") || !strings.Contains(err.Error(), "upgrade") {
				t.Fatalf("expected an upgrade-guidance error mentioning schema_version, got %v", err)
			}
		})
	}
}

// TestParseManifestRejectsRemovedFields pins the removal of every v2/v3 field and
// the encoded forms that used to be accepted next to the v4 ones.
func TestParseManifestRejectsRemovedFields(t *testing.T) {
	cases := map[string]string{
		"ui_slots":            `,"ui_slots":[]`,
		"ui_slots entry":      `,"ui_slots":[{"slot":"nav_menu","label_key":"k","iframe_url":"/x"}]`,
		"nav_placement":       `,"nav_placement":"rail"`,
		"command_actions":     `,"command_actions":[{"id":"a","label_key":"k"}]`,
		"home_widgets":        `,"home_widgets":[{"id":"w","title_key":"t"}]`,
		"runtime":             `,"runtime":{"image":"x"}`,
		"min_host_version":    `,"min_host_version":"1.0.0"`,
		"plugin_session":      `,"routes":[{"path":"/a","kind":"http","auth":"plugin_session"}]`,
		"path_prefix":         `,"routes":[{"path_prefix":"/a","kind":"http"}]`,
		"legacy i18n map":     `,"i18n":{"zh-CN":{"name":"x"}}`,
		"unknown permissions": `,"permissions":["x"]`,
		"unknown field":       `,"extra":1`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest(v4Manifest("valid-id", extra)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}

	// A removed top-level key is reported by name, not as a generic decode error.
	_, err := ParseManifest(v4Manifest("valid-id", `,"nav_placement":"rail"`))
	if err == nil || !strings.Contains(err.Error(), `"nav_placement" was removed`) {
		t.Fatalf("expected an explicit removal message, got %v", err)
	}
}

func TestParseManifestRejectsInvalidFields(t *testing.T) {
	cases := map[string]string{
		"wasm memory > 256":     `,"wasm":{"memory_max_mb":512}`,
		"wasm tick > 60s":       `,"wasm":{"tick_timeout_ms":60001}`,
		"wasm hook > 1500":      `,"wasm":{"hook_timeout_ms":1501}`,
		"bad route kind":        `,"routes":[{"path":"/a","kind":"ws","auth":"public"}]`,
		"bad route auth":        `,"routes":[{"path":"/a","kind":"http","auth":"admin"}]`,
		"route traversal":       `,"routes":[{"path":"/a/../b","kind":"http","auth":"public"}]`,
		"bad allowed_host":      `,"allowed_hosts":["https://api.telegram.org"]`,
		"bad tick interval":     `,"ticks":[{"name":"t","interval":"0s"}]`,
		"missing action key":    `,"actions":[{"id":"test","label_key":""}]`,
		"bad delegated scope":   `,"delegated_scopes":["bad scope"]`,
		"stage hook timeout":    `,"hooks":[{"stage":"smtp.inbound@1","timeout_ms":1501}]`,
		"stage hook fail-close": `,"hooks":[{"stage":"smtp.inbound@1","timeout_ms":500,"fail_policy":"fail-closed"}]`,
		"bad user_settings":     `,"user_settings_schema":"not-an-object"`,
		"bad console menu":      `,"console_menus":[{"id":"m","label_key":"k","path":"console/x"}]`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			raw := `{"schema_version":4,"id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"},` +
				`"scopes":[],"events":[],"config_schema":{}` + extra + `}`
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
	}

	wrongKind := `{"schema_version":4,"kind":"theme","id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0"},"scopes":[],"events":[],"config_schema":{}}`
	if _, err := ParseManifest([]byte(wrongKind)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("kind theme: expected ErrInvalidManifest, got %v", err)
	}
}

func TestParseManifestCompatibilityBlock(t *testing.T) {
	cases := map[string]string{
		"missing block": `{"schema_version":4,"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"config_schema":{}}`,
		"missing core_sdk": `{"schema_version":4,"id":"valid-id","version":"1.0.0","compatibility":{"host_abi":"^2.0.0"},
			"scopes":[],"events":[],"config_schema":{}}`,
		"bad core_sdk range":   `{"schema_version":4,"id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"nope"},"scopes":[],"events":[],"config_schema":{}}`,
		"negative ui_contract": `{"schema_version":4,"id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0","ui_contract":-1},"scopes":[],"events":[],"config_schema":{}}`,
		"bad tested_up_to":     `{"schema_version":4,"id":"valid-id","version":"1.0.0","compatibility":{"core_sdk":"^2.0.0","tested_up_to":"abc"},"scopes":[],"events":[],"config_schema":{}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}
}

func TestEffectiveCompatibilityCarriesUIContractAndBackendHooks(t *testing.T) {
	m, err := ParseManifest([]byte(`{
		"schema_version": 4, "id": "ai-assistant", "version": "1.2.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0", "core_sdk": "^2.0.0", "urmail_version": ">=1.0.0", "tested_up_to": "1.2.0", "ui_contract": 1},
		"host_capabilities": ["core:api@1", "net:http@1"],
		"provides": ["ai.assistant@1"],
		"hooks": [{"stage": "smtp.inbound@1", "priority": 10, "timeout_ms": 500, "fail_policy": "fail-closed", "security_critical": true}],
		"backend_hooks": [{"hook": "mail.message.render_meta", "type": "filter", "priority": 20}],
		"scopes": ["mail:read"], "events": ["message.received.v1"], "config_schema": {"type": "object"}
	}`))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	compat := m.EffectiveCompatibility()
	if compat.CoreSDK != "^2.0.0" || compat.UIContract != 1 || compat.HostABI != "^2.0.0" ||
		len(compat.Hooks) != 1 || len(compat.BackendHooks) != 1 {
		t.Fatalf("unexpected EffectiveCompatibility: %+v", compat)
	}
	if rep := contracts.EvaluatePlugin(contracts.CurrentCoreContracts("1.2.0"), compat); !rep.Compatible {
		t.Fatalf("expected the manifest to be compatible, got %+v", rep.FailedContracts)
	}

	snap := m.PermissionSnapshot()
	if len(snap.HostCapabilities) != 2 || len(snap.Hooks) != 1 || snap.Hooks[0].FailPolicy != "fail_closed" {
		t.Fatalf("unexpected PermissionSnapshot: %+v", snap)
	}
	if len(snap.BackendHooks) != 1 || snap.BackendHooks[0].Hook != "mail.message.render_meta" {
		t.Fatalf("backend hooks must be an explicit snapshot field: %+v", snap.BackendHooks)
	}

	// A manifest without a compatibility block yields no core_sdk, which core
	// reports as incompatible instead of falling back to host_abi/host_api.
	var stored Manifest
	if err := json.Unmarshal([]byte(`{"schema_version":4,"id":"no-compat","version":"1.0.0"}`), &stored); err != nil {
		t.Fatal(err)
	}
	if rep := evaluateManifestCompat(contracts.CurrentCoreContracts("1.2.0"), stored); rep.Compatible {
		t.Fatal("a manifest without compatibility.core_sdk must be incompatible")
	}
}

func TestEvaluateManifestCompatFlagsLegacySchemaRows(t *testing.T) {
	core := contracts.CurrentCoreContracts("1.2.0")
	for _, raw := range []string{
		`{"schema_version":3,"id":"old-plug","version":"1.0.0","compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0"},"ui_slots":[{"slot":"x"}]}`,
		`{"id":"older-plug","version":"1.0.0","min_host_version":"1.0.0"}`,
	} {
		var stored Manifest
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			t.Fatalf("a stored legacy row must still decode leniently: %v", err)
		}
		rep := evaluateManifestCompat(core, stored)
		if rep.Compatible {
			t.Fatalf("legacy schema row must be incompatible: %s", raw)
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
}

func TestExtractPasswordFieldsEdgeCases(t *testing.T) {
	if got := ExtractPasswordFields(nil); len(got) != 0 {
		t.Fatalf("expected empty for nil, got %v", got)
	}
	if got := ExtractPasswordFields(json.RawMessage(`not json`)); len(got) != 0 {
		t.Fatalf("expected empty for invalid json, got %v", got)
	}
}

func TestParseManifestAllowsWildcardHosts(t *testing.T) {
	m, err := ParseManifest(v4Manifest("urmail-ai", `,"allowed_hosts":["*","*.OpenAI.com"]`))
	if err != nil {
		t.Fatalf("ParseManifest wildcard hosts: %v", err)
	}
	want := []string{"*", "*.openai.com"}
	if !reflect.DeepEqual(m.AllowedHosts, want) {
		t.Fatalf("AllowedHosts = %v, want %v", m.AllowedHosts, want)
	}
}

func TestParseManifestConsoleMenusAndUserSettings(t *testing.T) {
	m, err := ParseManifest(v4Manifest("workspace-ext",
		`,"user_settings_schema":{"type":"object","properties":{"digest":{"type":"boolean"}}},`+
			`"console_menus":[{"id":"ext-menu","label_key":"plugin.ext.menu","icon":"plug","path":"/console/ext","permission":"plugins:read","order":10}]`))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if len(m.ConsoleMenus) != 1 || m.ConsoleMenus[0].ID != "ext-menu" || m.ConsoleMenus[0].Order != 10 {
		t.Fatalf("unexpected ConsoleMenus: %+v", m.ConsoleMenus)
	}
	if len(m.UserSettingsSchema) == 0 {
		t.Fatal("expected UserSettingsSchema to be populated")
	}
}

func TestParseManifestBackendHooksAndFrontend(t *testing.T) {
	raw := []byte(`{
		"schema_version": 4,
		"kind": "plugin",
		"id": "v4-sample",
		"name": "V4 Sample",
		"version": "2.0.0",
		"compatibility": {"core_sdk": "^2.0.0", "urmail_version": ">=2.0.0"},
		"backend_hooks": [
			{"hook": "mail.message.render_meta", "type": "filter", "priority": 10, "timeout_ms": 400, "fail_policy": "fail-open"},
			{"hook": "mail.compose.before_send", "type": "action", "priority": 5, "timeout_ms": 1000, "fail_policy": "fail-closed", "security_critical": true}
		],
		"frontend": {"entry": "dist/index.mjs", "stylesheets": ["dist/style.css"], "render_mode": "esm"},
		"i18n": {"textdomain": "v4-sample", "locales_dir": "locales"},
		"scopes": [], "events": [], "config_schema": {}
	}`)
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest unexpected error: %v", err)
	}
	if m.SchemaVersion != 4 {
		t.Fatalf("SchemaVersion = %d, want 4", m.SchemaVersion)
	}
	if len(m.BackendHooks) != 2 || m.BackendHooks[0].Type != "filter" || m.BackendHooks[1].Type != "action" {
		t.Fatalf("BackendHooks = %+v", m.BackendHooks)
	}
	if m.Frontend == nil || m.Frontend.RenderMode != "esm" || m.Frontend.Entry != "dist/index.mjs" {
		t.Fatalf("Frontend = %+v", m.Frontend)
	}
	if m.I18nConfig == nil || m.I18nConfig.Textdomain != "v4-sample" || m.I18nConfig.LocalesDir != "locales" {
		t.Fatalf("I18nConfig = %+v", m.I18nConfig)
	}
}

func TestParseManifestRejectsInvalidV4Fields(t *testing.T) {
	cases := map[string]string{
		"invalid backend hook type":             `,"backend_hooks":[{"hook":"x.y","type":"unknown"}]`,
		"fail-closed without security_critical": `,"backend_hooks":[{"hook":"x.y","type":"filter","fail_policy":"fail-closed"}]`,
		"backend hook timeout":                  `,"backend_hooks":[{"hook":"x.y","type":"filter","timeout_ms":1501}]`,
		"invalid frontend render_mode":          `,"frontend":{"render_mode":"raw_dom"}`,
		"frontend entry path traversal":         `,"frontend":{"entry":"../escape.js","render_mode":"esm"}`,
		"frontend stylesheet not css":           `,"frontend":{"stylesheets":["dist/a.js"]}`,
		"i18n without textdomain":               `,"i18n":{"locales_dir":"locales"}`,
		"i18n textdomain invalid":               `,"i18n":{"textdomain":"bad domain"}`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest(v4Manifest("bad-plugin", extra)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}
}

func TestManifestJSONRoundTripV4AndLenientStoredRows(t *testing.T) {
	v4Raw := []byte(`{
		"schema_version": 4,
		"kind": "plugin",
		"id": "external-mail",
		"name": "External Mail",
		"version": "3.1.0",
		"i18n": {"textdomain": "external-mail", "locales_dir": "i18n"},
		"compatibility": {"core_sdk": "^2.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {}
	}`)
	var v4 Manifest
	if err := json.Unmarshal(v4Raw, &v4); err != nil {
		t.Fatalf("json.Unmarshal v4 failed: %v", err)
	}
	if v4.I18nConfig == nil || v4.I18nConfig.Textdomain != "external-mail" || v4.I18nConfig.LocalesDir != "i18n" {
		t.Fatalf("unexpected v4 I18nConfig: %+v", v4.I18nConfig)
	}
	encoded, err := json.Marshal(v4)
	if err != nil {
		t.Fatalf("json.Marshal v4 failed: %v", err)
	}
	var roundTripped Manifest
	if err := json.Unmarshal(encoded, &roundTripped); err != nil {
		t.Fatalf("json.Unmarshal round-trip v4 failed: %v", err)
	}
	if roundTripped.I18nConfig == nil || roundTripped.I18nConfig.Textdomain != "external-mail" {
		t.Fatalf("round-trip lost I18nConfig: %+v", roundTripped.I18nConfig)
	}

	// A row stored before the old contracts were removed still decodes (so it can
	// be listed and reported incompatible), but the removed keys are dropped.
	legacyRaw := []byte(`{
		"schema_version": 3,
		"id": "legacy-plugin",
		"version": "1.0.0",
		"i18n": {"zh-CN": {"name": "旧插件", "description": "描述"}},
		"ui_slots": [{"slot": "x"}],
		"routes": [{"path_prefix": "/hooks/x", "kind": "http", "auth": "plugin_session"}],
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {}
	}`)
	var legacy Manifest
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatalf("lenient decode of a legacy stored row failed: %v", err)
	}
	if legacy.I18nConfig != nil {
		t.Fatalf("a legacy i18n locale map must be dropped, got %+v", legacy.I18nConfig)
	}
	if legacy.SchemaVersion != 3 || legacy.ID != "legacy-plugin" {
		t.Fatalf("unexpected legacy decode: %+v", legacy)
	}
	reencoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(reencoded), "ui_slots") || strings.Contains(string(reencoded), "path_prefix") {
		t.Fatalf("removed keys must not be re-emitted: %s", reencoded)
	}
}

// officialManifestUpgradeCases mirrors the permission-relevant fields of the
// installed 3.0.x official manifests (the shape stored in integration.plugins
// before this release) and of their 3.1.0 replacements.
var officialManifestUpgradeCases = []struct {
	name          string
	stored        string // already-installed manifest, may contain removed keys
	next          string // new Manifest v4 release
	wantExpansion bool
}{
	{
		name: "urmail-ai 3.0.3 to 3.1.0",
		stored: `{"schema_version":4,"kind":"plugin","id":"urmail-ai","version":"3.0.3",
			"compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0 <2.0.0","tested_up_to":"1.2.0"},
			"host_capabilities":["core:api@1","core:kv@1","net:http@1"],"provides":["ai.assistant@1"],
			"scopes":[],"delegated_scopes":["mail:read"],"events":[],"allowed_hosts":["*"],"hooks":[],
			"backend_hooks":[{"hook":"mail.message.render_meta","type":"filter","priority":20}],"routes":[],
			"ui_slots":[],"config_schema":{}}`,
		next: `{"schema_version":4,"kind":"plugin","id":"urmail-ai","version":"3.1.0",
			"compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0 <2.0.0","tested_up_to":"1.2.0","ui_contract":1},
			"host_capabilities":["core:api@1","core:kv@1","net:http@1"],
			"scopes":[],"delegated_scopes":["mail:read"],"events":[],"allowed_hosts":["*"],
			"backend_hooks":[{"hook":"mail.message.render_meta","type":"filter","priority":20,"timeout_ms":500,"fail_policy":"fail-open"}],
			"config_schema":{}}`,
	},
	{
		name: "external-mail 3.0.7 to 3.1.0",
		stored: `{"schema_version":4,"kind":"plugin","id":"external-mail","version":"3.0.7",
			"compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0 <2.0.0","tested_up_to":"1.2.0"},
			"host_capabilities":["core:api@1","core:kv@1","net:http@1","net:imap_smtp@1"],
			"scopes":[],"delegated_scopes":[],"events":[],"allowed_hosts":["*"],"hooks":[],"routes":[],"config_schema":{}}`,
		next: `{"schema_version":4,"kind":"plugin","id":"external-mail","version":"3.1.0",
			"compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0 <2.0.0","tested_up_to":"1.2.0","ui_contract":1},
			"host_capabilities":["core:api@1","core:kv@1","net:http@1","net:imap_smtp@1"],
			"scopes":[],"delegated_scopes":[],"events":[],"allowed_hosts":["*"],"config_schema":{}}`,
	},
	{
		// 3.1.0 renames the routes and adds a script origin, so it legitimately
		// needs a fresh operator approval.
		name: "telegram-bot 3.0.2 to 3.1.0",
		stored: `{"schema_version":4,"kind":"plugin","id":"telegram-bot","version":"3.0.2",
			"compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0 <2.0.0","tested_up_to":"1.2.0"},
			"host_capabilities":["core:api@1","core:kv@1","net:http@1"],"provides":["approval.channel@1"],
			"scopes":["ops:read","alerts:read"],"delegated_scopes":["mail:read","mail:send","ai:summarize","auth:challenge:respond"],
			"events":["message.received.v1"],"allowed_hosts":["api.telegram.org"],"hooks":[],
			"routes":[{"path_prefix":"/hooks/telegram/webhook","kind":"http","auth":"public"},{"path_prefix":"/tg-app","kind":"static","auth":"public"},{"path_prefix":"/tg-app/api","kind":"http","auth":"plugin_session"}],
			"config_schema":{}}`,
		next: `{"schema_version":4,"kind":"plugin","id":"telegram-bot","version":"3.1.0",
			"compatibility":{"host_abi":"^2.0.0","host_api":"^1.0.0","core_sdk":"^2.0.0","urmail_version":">=1.0.0 <2.0.0","tested_up_to":"1.2.0","ui_contract":1},
			"host_capabilities":["core:api@1","core:kv@1","net:http@1"],
			"scopes":["ops:read"],"delegated_scopes":["mail:read","mail:send","auth:challenge:respond"],
			"events":["message.received.v1"],"allowed_hosts":["api.telegram.org"],
			"routes":[{"path":"/webhook","kind":"http","auth":"public"},{"path":"/app","kind":"static","auth":"public","allowed_script_origins":["https://telegram.org"]},{"path":"/app/api","kind":"http","auth":"public"}],
			"config_schema":{}}`,
		wantExpansion: true,
	},
}

// TestOfficialPluginUpgradeDoesNotMisjudgePermissionExpansion guards the online
// upgrade path: a stored (already enabled) manifest read leniently and the new
// release parsed strictly must produce a diff only when permissions really grew.
func TestOfficialPluginUpgradeDoesNotMisjudgePermissionExpansion(t *testing.T) {
	core := contracts.CurrentCoreContracts("1.2.0")
	for _, tc := range officialManifestUpgradeCases {
		t.Run(tc.name, func(t *testing.T) {
			var stored Manifest
			if err := json.Unmarshal([]byte(tc.stored), &stored); err != nil {
				t.Fatalf("decode stored manifest: %v", err)
			}
			next, err := ParseManifest([]byte(tc.next))
			if err != nil {
				t.Fatalf("ParseManifest next: %v", err)
			}

			if rep := evaluateManifestCompat(core, stored); !rep.Compatible {
				t.Fatalf("the already-installed manifest must stay compatible, got %+v", rep.FailedContracts)
			}
			if rep := evaluateManifestCompat(core, next); !rep.Compatible {
				t.Fatalf("the new release must be compatible, got %+v", rep.FailedContracts)
			}

			diff := contracts.ComputePermissionDiff(stored.PermissionSnapshot(), next.PermissionSnapshot())
			if diff.HasExpansion() != tc.wantExpansion {
				t.Fatalf("HasExpansion = %v, want %v (diff %+v)", diff.HasExpansion(), tc.wantExpansion, diff)
			}
		})
	}
}
