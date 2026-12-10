package plugin

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestParseManifestV2ValidAndDefaults(t *testing.T) {
	raw := []byte(`{
		"id": "telegram-bot",
		"name": "Telegram Bot",
		"version": "2.1.0",
		"publisher": "urmail-official",
		"license": "AGPL-3.0",
		"min_host_version": "1.0.0",
		"wasm": {},
		"scopes": ["ops:read", "alerts:read"],
		"delegated_scopes": ["mail:read", "mail:send", "ai:summarize", "auth:challenge:respond"],
		"events": ["message.received.v1", "auth.login_challenge.v1"],
		"routes": [
			{ "path_prefix": "/hooks/telegram/webhook", "kind": "http", "auth": "public" },
			{ "path_prefix": "/tg", "kind": "static", "auth": "" },
			{ "path_prefix": "/tg/api", "kind": "http", "auth": "plugin_session" }
		],
		"allowed_hosts": ["API.Telegram.Org"],
		"ticks": [{ "name": "poll_updates", "interval": "1s" }],
		"actions": [{ "id": "test", "label_key": "plugin.telegram.action.test", "kind": "primary" }],
		"hooks": [],
		"ui_slots": [],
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
	if m.Routes[1].Auth != RouteAuthPublic {
		t.Fatalf("expected empty route auth to default to public, got %q", m.Routes[1].Auth)
	}
	if m.AllowedHosts[0] != "api.telegram.org" {
		t.Fatalf("expected lowercase host, got %q", m.AllowedHosts[0])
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

func TestParseManifestRejectsReservedNonEmpty(t *testing.T) {
	cases := map[string]string{
		"non-empty hooks":    `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"hooks":[{"stage":"smtp.inbound","endpoint":"grpc://p:9000"}],"config_schema":{}}`,
		"non-empty ui_slots": `{"id":"valid-id","version":"1.0.0","scopes":[],"events":[],"ui_slots":[{"slot":"nav_menu","label_key":"k","iframe_url":"/x"}],"config_schema":{}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(raw))
			if !errors.Is(err, ErrReservedFieldNonEmpty) {
				t.Fatalf("%s: expected ErrReservedFieldNonEmpty, got %v", name, err)
			}
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest wrapper, got %v", name, err)
			}
		})
	}
}

func TestParseManifestRejectsInvalidV2Fields(t *testing.T) {
	cases := map[string]string{
		"wasm memory > 256":   `{"id":"valid-id","version":"1.0.0","wasm":{"memory_max_mb":512},"scopes":[],"events":[],"config_schema":{}}`,
		"wasm tick > 60s":     `{"id":"valid-id","version":"1.0.0","wasm":{"tick_timeout_ms":60001},"scopes":[],"events":[],"config_schema":{}}`,
		"bad route kind":      `{"id":"valid-id","version":"1.0.0","routes":[{"path_prefix":"/a","kind":"ws","auth":"public"}],"scopes":[],"events":[],"config_schema":{}}`,
		"bad route auth":      `{"id":"valid-id","version":"1.0.0","routes":[{"path_prefix":"/a","kind":"http","auth":"admin"}],"scopes":[],"events":[],"config_schema":{}}`,
		"route traversal":     `{"id":"valid-id","version":"1.0.0","routes":[{"path_prefix":"/a/../b","kind":"http","auth":"public"}],"scopes":[],"events":[],"config_schema":{}}`,
		"bad allowed_host":    `{"id":"valid-id","version":"1.0.0","allowed_hosts":["https://api.telegram.org"],"scopes":[],"events":[],"config_schema":{}}`,
		"bad tick interval":   `{"id":"valid-id","version":"1.0.0","ticks":[{"name":"t","interval":"0s"}],"scopes":[],"events":[],"config_schema":{}}`,
		"missing action key":  `{"id":"valid-id","version":"1.0.0","actions":[{"id":"test","label_key":""}],"scopes":[],"events":[],"config_schema":{}}`,
		"bad delegated scope": `{"id":"valid-id","version":"1.0.0","scopes":[],"delegated_scopes":["bad scope"],"events":[],"config_schema":{}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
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
	raw := []byte(`{"id":"urmail-ai","version":"1.0.0","scopes":[],"events":[],"allowed_hosts":["*","*.OpenAI.com"],"config_schema":{}}`)
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest wildcard hosts: %v", err)
	}
	want := []string{"*", "*.openai.com"}
	if !reflect.DeepEqual(m.AllowedHosts, want) {
		t.Fatalf("AllowedHosts = %v, want %v", m.AllowedHosts, want)
	}
}

func TestParseManifestV3Valid(t *testing.T) {
	raw := []byte(`{
		"schema_version": 3,
		"kind": "plugin",
		"id": "ai-assistant",
		"name": "AI Assistant",
		"version": "1.2.0",
		"publisher": "urmail-official",
		"compatibility": {
			"host_abi": "^2.0.0",
			"host_api": "^1.0.0",
			"urmail_version": ">=1.0.0",
			"tested_up_to": "1.2.0"
		},
		"wasm": {
			"hook_timeout_ms": 800
		},
		"host_capabilities": ["core:api@1", "net:http@1"],
		"provides": ["ai.assistant@1"],
		"scopes": ["mail:read"],
		"events": ["message.received.v1"],
		"hooks": [
			{
				"stage": "smtp.inbound@1",
				"priority": 10,
				"timeout_ms": 500,
				"fail_policy": "fail-closed",
				"security_critical": true
			}
		],
		"ui_slots": [
			{
				"id": "ai-nav",
				"slot": "webmail.sidebar.nav@1",
				"kind": "nav_item",
				"label_key": "plugin.ai.nav",
				"icon": "sparkles",
				"action": {"type": "open_panel"},
				"visible_when": {"has_capability": "ai.assistant@1"}
			}
		],
		"config_schema": {"type": "object"}
	}`)

	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest v3 unexpected error: %v", err)
	}
	if m.SchemaVersion != 3 || m.Kind != "plugin" {
		t.Fatalf("unexpected v3 header: schema=%d kind=%q", m.SchemaVersion, m.Kind)
	}
	compat := m.EffectiveCompatibility()
	if compat.HostABI != "^2.0.0" || compat.TestedUpTo != "1.2.0" || len(compat.Hooks) != 1 || len(compat.UISlots) != 1 {
		t.Fatalf("unexpected EffectiveCompatibility: %+v", compat)
	}
	snap := m.PermissionSnapshot()
	if len(snap.HostCapabilities) != 2 || len(snap.Hooks) != 1 || snap.Hooks[0].FailPolicy != "fail_closed" {
		t.Fatalf("unexpected PermissionSnapshot: %+v", snap)
	}
}

func TestParseManifestV3ValidationErrors(t *testing.T) {
	cases := map[string]string{
		"fail-closed without security_critical": `{
			"schema_version": 3,
			"id": "sec-plugin",
			"version": "1.0.0",
			"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
			"scopes": [],
			"events": [],
			"hooks": [{"stage": "smtp.inbound@1", "timeout_ms": 500, "fail_policy": "fail-closed"}],
			"config_schema": {}
		}`,
		"hook timeout_ms > 1500": `{
			"schema_version": 3,
			"id": "slow-hook",
			"version": "1.0.0",
			"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
			"scopes": [],
			"events": [],
			"hooks": [{"stage": "smtp.inbound@1", "timeout_ms": 1501}],
			"config_schema": {}
		}`,
		"wasm hook_timeout_ms > 1500": `{
			"schema_version": 3,
			"id": "slow-wasm-hook",
			"version": "1.0.0",
			"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
			"wasm": {"hook_timeout_ms": 1501},
			"scopes": [],
			"events": [],
			"config_schema": {}
		}`,
		"invalid kind": `{
			"schema_version": 3,
			"kind": "theme",
			"id": "bad-kind",
			"version": "1.0.0",
			"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
			"scopes": [],
			"events": [],
			"config_schema": {}
		}`,
		"empty ui_slot slot": `{
			"schema_version": 3,
			"id": "bad-slot",
			"version": "1.0.0",
			"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
			"scopes": [],
			"events": [],
			"ui_slots": [{"slot": ""}],
			"config_schema": {}
		}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("%s: expected ErrInvalidManifest, got %v", name, err)
			}
		})
	}
}

func TestV2EffectiveHostCapabilitiesAndCompatibility(t *testing.T) {
	raw := []byte(`{
		"id": "legacy-v2",
		"version": "1.0.0",
		"min_host_version": "1.1.0",
		"scopes": ["ops:read"],
		"events": ["message.received.v1"],
		"config_schema": {}
	}`)
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest v2: %v", err)
	}
	caps := m.EffectiveHostCapabilities()
	wantCaps := []string{"core:api@1", "core:kv@1", "net:http@1"}
	if !reflect.DeepEqual(caps, wantCaps) {
		t.Fatalf("EffectiveHostCapabilities = %v, want %v", caps, wantCaps)
	}
	compat := m.EffectiveCompatibility()
	if compat.HostABI != ">=1.0.0" || compat.HostAPI != ">=1.0.0" || compat.UrmailVersion != ">=1.1.0" {
		t.Fatalf("unexpected v2 EffectiveCompatibility: %+v", compat)
	}
}

func TestParseManifestWorkspaceExtensions(t *testing.T) {
	raw := []byte(`{
		"schema_version": 3,
		"id": "workspace-ext",
		"version": "1.0.0",
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
		"scopes": ["ops:read"],
		"events": [],
		"nav_placement": "rail",
		"user_settings_schema": {"type": "object", "properties": {"digest": {"type": "boolean"}}},
		"console_menus": [
			{"id": "ext-menu", "label_key": "plugin.ext.menu", "icon": "plug", "path": "/console/ext", "permission": "plugins:read", "order": 10}
		],
		"command_actions": [
			{"id": "ext-cmd", "label_key": "plugin.ext.cmd", "keywords": ["ext", "run"], "shortcut": "mod+k", "action": "navigate", "route": "/workspace/ext"}
		],
		"home_widgets": [
			{"id": "ext-widget", "title_key": "plugin.ext.widget", "size": "2x1", "kind": "declarative", "rpc_path": "/summary", "default_enabled": true, "config_schema": {"type": "object"}}
		],
		"config_schema": {}
	}`)
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest workspace extensions: %v", err)
	}
	if m.NavPlacement != "rail" {
		t.Fatalf("NavPlacement = %q, want rail", m.NavPlacement)
	}
	if len(m.ConsoleMenus) != 1 || m.ConsoleMenus[0].ID != "ext-menu" || m.ConsoleMenus[0].Order != 10 {
		t.Fatalf("unexpected ConsoleMenus: %+v", m.ConsoleMenus)
	}
	if len(m.CommandActions) != 1 || m.CommandActions[0].ID != "ext-cmd" || len(m.CommandActions[0].Keywords) != 2 {
		t.Fatalf("unexpected CommandActions: %+v", m.CommandActions)
	}
	if len(m.HomeWidgets) != 1 || m.HomeWidgets[0].ID != "ext-widget" || m.HomeWidgets[0].RPCPath != "/summary" {
		t.Fatalf("unexpected HomeWidgets: %+v", m.HomeWidgets)
	}
	if len(m.UserSettingsSchema) == 0 {
		t.Fatal("expected UserSettingsSchema to be populated")
	}

	badNav := `{"id":"bad-nav","version":"1.0.0","scopes":[],"events":[],"nav_placement":"footer","config_schema":{}}`
	if _, err := ParseManifest([]byte(badNav)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for invalid nav_placement, got %v", err)
	}
	badSchema := `{"id":"bad-schema","version":"1.0.0","scopes":[],"events":[],"user_settings_schema":"not-an-object","config_schema":{}}`
	if _, err := ParseManifest([]byte(badSchema)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for invalid user_settings_schema, got %v", err)
	}
}

func TestParseManifestHomeWidgetValidation(t *testing.T) {
	validCases := []string{
		`{"id":"hw-ok1","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w1","title_key":"t1","kind":"declarative","size":"1x1","default_enabled":false,"config_schema":{"type":"object"}}],"config_schema":{}}`,
		`{"id":"hw-ok2","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w2","title_key":"t2","kind":"iframe","size":"2x1","iframe_url":"/_plugin-ui/hw-ok2/widget.html"}],"config_schema":{}}`,
		`{"id":"hw-ok3","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w3","title_key":"t3"}],"config_schema":{}}`,
	}
	for _, raw := range validCases {
		m, err := ParseManifest([]byte(raw))
		if err != nil {
			t.Fatalf("expected valid manifest, got error %v for %s", err, raw)
		}
		if len(m.HomeWidgets) != 1 {
			t.Fatalf("expected 1 home widget, got %d", len(m.HomeWidgets))
		}
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"invalid kind", `{"id":"hw-bad1","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w1","title_key":"t1","kind":"rpc"}],"config_schema":{}}`},
		{"invalid size", `{"id":"hw-bad2","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w1","title_key":"t1","size":"3x3"}],"config_schema":{}}`},
		{"array config_schema", `{"id":"hw-bad3","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w1","title_key":"t1","config_schema":[]}],"config_schema":{}}`},
		{"null config_schema", `{"id":"hw-bad4","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w1","title_key":"t1","config_schema":null}],"config_schema":{}}`},
		{"string config_schema", `{"id":"hw-bad5","version":"1.0.0","scopes":[],"events":[],"home_widgets":[{"id":"w1","title_key":"t1","config_schema":"bad"}],"config_schema":{}}`},
	}
	for _, tc := range invalidCases {
		if _, err := ParseManifest([]byte(tc.raw)); !errors.Is(err, ErrInvalidManifest) {
			t.Fatalf("%s: expected ErrInvalidManifest, got %v", tc.name, err)
		}
	}
}

func TestParseManifestLocalizedMeta(t *testing.T) {
	raw := []byte(`{
		"id": "i18n-plug",
		"name": "I18n Plugin",
		"version": "1.0.0",
		"description": "English description",
		"i18n": {
			"zh-CN": {
				"name": "国际化插件",
				"description": "中文描述",
				"readme": "说明文档"
			},
			"en": {
				"name": "I18n Plugin",
				"description": "English description"
			}
		},
		"scopes": [],
		"events": [],
		"config_schema": {}
	}`)

	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest unexpected error: %v", err)
	}
	want := map[string]LocalizedMeta{
		"zh-CN": {Name: "国际化插件", Description: "中文描述", Readme: "说明文档"},
		"en":    {Name: "I18n Plugin", Description: "English description"},
	}
	if !reflect.DeepEqual(m.I18n, want) {
		t.Fatalf("m.I18n = %+v, want %+v", m.I18n, want)
	}
}

func TestParseManifestV4(t *testing.T) {
	raw := []byte(`{
		"schema_version": 4,
		"kind": "plugin",
		"id": "v4-sample",
		"name": "V4 Sample",
		"version": "2.0.0",
		"compatibility": {
			"core_sdk": "^2.0.0",
			"urmail_version": ">=2.0.0"
		},
		"backend_hooks": [
			{
				"hook": "mail.compose.subject",
				"type": "filter",
				"priority": 10,
				"timeout_ms": 400,
				"fail_policy": "fail-open"
			},
			{
				"hook": "auth.login.audit",
				"type": "action",
				"priority": 5,
				"timeout_ms": 1000,
				"fail_policy": "fail-closed",
				"security_critical": true
			}
		],
		"frontend": {
			"entry": "dist/index.mjs",
			"stylesheets": ["dist/style.css"],
			"render_mode": "esm"
		},
		"i18n": {
			"textdomain": "v4-sample",
			"locales_dir": "locales"
		},
		"scopes": [],
		"events": [],
		"config_schema": {}
	}`)

	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest v4 unexpected error: %v", err)
	}
	if m.SchemaVersion != 4 {
		t.Fatalf("SchemaVersion = %d, want 4", m.SchemaVersion)
	}
	if m.Compatibility == nil || m.Compatibility.CoreSDK != "^2.0.0" {
		t.Fatalf("Compatibility = %+v", m.Compatibility)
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

func TestParseManifestV4RejectsInvalidFields(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "invalid backend hook type",
			raw: `{
				"schema_version": 4,
				"id": "bad-hook",
				"version": "1.0.0",
				"compatibility": {"core_sdk": "^2.0.0"},
				"backend_hooks": [{"hook": "x.y", "type": "unknown"}],
				"scopes": [], "events": [], "config_schema": {}
			}`,
		},
		{
			name: "fail-closed without security_critical",
			raw: `{
				"schema_version": 4,
				"id": "bad-fail-policy",
				"version": "1.0.0",
				"compatibility": {"core_sdk": "^2.0.0"},
				"backend_hooks": [{"hook": "x.y", "type": "filter", "fail_policy": "fail-closed"}],
				"scopes": [], "events": [], "config_schema": {}
			}`,
		},
		{
			name: "invalid frontend render_mode",
			raw: `{
				"schema_version": 4,
				"id": "bad-render-mode",
				"version": "1.0.0",
				"compatibility": {"core_sdk": "^2.0.0"},
				"frontend": {"render_mode": "raw_dom"},
				"scopes": [], "events": [], "config_schema": {}
			}`,
		},
		{
			name: "frontend entry path traversal",
			raw: `{
				"schema_version": 4,
				"id": "bad-entry",
				"version": "1.0.0",
				"compatibility": {"core_sdk": "^2.0.0"},
				"frontend": {"entry": "../escape.js", "render_mode": "esm"},
				"scopes": [], "events": [], "config_schema": {}
			}`,
		},
		{
			name: "v3 rejects backend_hooks",
			raw: `{
				"schema_version": 3,
				"id": "v3-reserved",
				"version": "1.0.0",
				"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
				"backend_hooks": [{"hook": "x.y", "type": "filter"}],
				"scopes": [], "events": [], "config_schema": {}
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestManifestJSONRoundTripV4AndLegacyI18n(t *testing.T) {
	v4Raw := []byte(`{
		"schema_version": 4,
		"kind": "plugin",
		"id": "external-mail",
		"name": "External Mail",
		"version": "3.0.1",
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

	legacyRaw := []byte(`{
		"schema_version": 3,
		"id": "legacy-plugin",
		"version": "1.0.0",
		"i18n": {"zh-CN": {"name": "旧插件", "description": "描述"}},
		"compatibility": {"host_abi": "^2.0.0", "host_api": "^1.0.0"},
		"scopes": [],
		"events": [],
		"config_schema": {}
	}`)
	var legacy Manifest
	if err := json.Unmarshal(legacyRaw, &legacy); err != nil {
		t.Fatalf("json.Unmarshal legacy failed: %v", err)
	}
	if legacy.I18n["zh-CN"].Name != "旧插件" {
		t.Fatalf("unexpected legacy I18n: %+v", legacy.I18n)
	}
}
