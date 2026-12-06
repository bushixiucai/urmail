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
