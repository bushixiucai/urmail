package contracts

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func m3Ext(t *testing.T, contract string, decls ...string) map[string][]json.RawMessage {
	t.Helper()
	raws := make([]json.RawMessage, len(decls))
	for i, d := range decls {
		raws[i] = json.RawMessage(d)
	}
	return map[string][]json.RawMessage{contract: raws}
}

func TestM3DescriptorsAreValid(t *testing.T) {
	for _, d := range m3Descriptors() {
		if err := d.Validate(); err != nil {
			t.Fatalf("%s: %v", d.ID, err)
		}
		got, ok := BuiltinDescriptors().Lookup(d.ID)
		if !ok || got.Builtin {
			t.Fatalf("%s must be registered as a non-builtin overlay descriptor", d.ID)
		}
	}
	rs, _ := BuiltinDescriptors().Lookup(plugingo.ProviderRemoteService)
	if rs.Mode != ContractModeDeclarative {
		t.Fatal("remote.service@1 must be declarative")
	}
	tool, _ := BuiltinDescriptors().Lookup(plugingo.ProviderMCPTool)
	if tool.Mode != ContractModeCallable || tool.Export != "on_mcp_tool" {
		t.Fatalf("mcp.tool@1 descriptor: %+v", tool)
	}
}

func TestRemoteServiceDeclSchema(t *testing.T) {
	d, _ := BuiltinDescriptors().Lookup(plugingo.ProviderRemoteService)
	good := []string{
		`{"id":"crm","contracts":["search.provider@1"]}`,
		`{"id":"crm","endpoint":"https://crm.example.com/urmail","protocol":"urmail-remote-v1","contracts":["search.provider@1","mcp.tool@1"],"timeout_ms":3000,"max_concurrency":8}`,
	}
	bad := []string{
		`{"id":"crm"}`,                                   // 缺 contracts
		`{"id":"crm","contracts":[]}`,                    // 空
		`{"id":"CRM","contracts":["search.provider@1"]}`, // id 格式
		`{"id":"crm","contracts":["search.provider"]}`,   // 契约 ID 缺版本
		`{"id":"crm","contracts":["search.provider@1"],"endpoint":"http://crm.example.com"}`,  // 非 https
		`{"id":"crm","contracts":["search.provider@1"],"endpoint":"ftp://crm.example.com/x"}`, //
		`{"id":"crm","contracts":["search.provider@1"],"timeout_ms":10}`,
		`{"id":"crm","contracts":["search.provider@1"],"timeout_ms":999999}`,
		`{"id":"crm","contracts":["search.provider@1"],"max_concurrency":0}`,
		`{"id":"crm","contracts":["search.provider@1"],"protocol":"v1"}`,
		`{"id":"crm","contracts":["search.provider@1"],"private_key":"x"}`, // additionalProperties
	}
	for _, g := range good {
		if err := ValidateAgainstSchema(d.DeclarationSchema, json.RawMessage(g)); err != nil {
			t.Errorf("good %s: %v", g, err)
		}
	}
	for _, b := range bad {
		if err := ValidateAgainstSchema(d.DeclarationSchema, json.RawMessage(b)); err == nil {
			t.Errorf("bad %s accepted", b)
		}
	}
}

func TestMCPToolDeclSchema(t *testing.T) {
	d, _ := BuiltinDescriptors().Lookup(plugingo.ProviderMCPTool)
	ok := `{"id":"find_contact","description":"Find a contact","input_schema":{"type":"object"},"risk":"read"}`
	if err := ValidateAgainstSchema(d.DeclarationSchema, json.RawMessage(ok)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"missing risk":   `{"id":"a","description":"d","input_schema":{"type":"object"}}`,
		"bad risk":       `{"id":"a","description":"d","input_schema":{"type":"object"},"risk":"admin"}`,
		"dotted id":      `{"id":"a.b","description":"d","input_schema":{"type":"object"},"risk":"read"}`,
		"uppercase id":   `{"id":"A","description":"d","input_schema":{"type":"object"},"risk":"read"}`,
		"empty desc":     `{"id":"a","description":"","input_schema":{"type":"object"},"risk":"read"}`,
		"long desc":      `{"id":"a","description":"` + strings.Repeat("x", 1025) + `","input_schema":{"type":"object"},"risk":"read"}`,
		"schema not obj": `{"id":"a","description":"d","input_schema":[],"risk":"read"}`,
		"extra field":    `{"id":"a","description":"d","input_schema":{"type":"object"},"risk":"read","admin":true}`,
		"rate 0":         `{"id":"a","description":"d","input_schema":{"type":"object"},"risk":"read","rate_limit_per_minute":0}`,
	} {
		if err := ValidateAgainstSchema(d.DeclarationSchema, json.RawMessage(bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidateRemoteFloor(t *testing.T) {
	for _, tc := range []struct {
		rng  string
		used []string
		ok   bool
	}{
		{"", nil, true},
		{"", []string{"x"}, false},
		{">=2.6.0", []string{"x"}, false},
		{">=2.7.0", []string{"x"}, true},
		{"^2.7.0", []string{"x"}, true},
		{">=2.8.0", []string{"x"}, true},
		{"*", []string{"x"}, false},
	} {
		err := ValidateRemoteFloor(tc.rng, tc.used)
		if tc.ok != (err == nil) {
			t.Errorf("%q: err=%v", tc.rng, err)
		}
		if err != nil && !errors.Is(err, ErrRemoteFloor) && !strings.Contains(err.Error(), "compatibility") {
			t.Errorf("%q: unexpected error type %v", tc.rng, err)
		}
	}
}

func TestRemoteBindingAndCallableContracts(t *testing.T) {
	p := Providers{
		Search:  []SearchProvider{{ID: "s", LabelKey: "k", Types: []string{"x"}}},
		Widgets: []WidgetProvider{{ID: "w", Size: "1x1"}},
		Ext: map[string][]json.RawMessage{
			plugingo.ProviderRemoteService: {json.RawMessage(`{"id":"crm","contracts":["search.provider@1"]}`)},
			plugingo.ProviderMCPTool: {
				json.RawMessage(`{"id":"a","description":"d","input_schema":{"type":"object"},"risk":"read","service":"crm"}`),
			},
		},
	}
	got := p.CallableContracts()
	if slices.Contains(got, plugingo.ProviderSearch) {
		t.Errorf("remote-bound contract still requires a WASM export: %v", got)
	}
	if !slices.Contains(got, plugingo.ProviderWidget) {
		t.Errorf("WASM contract dropped: %v", got)
	}
	if slices.Contains(got, plugingo.ProviderMCPTool) {
		t.Errorf("all-remote mcp.tool@1 must not require on_mcp_tool: %v", got)
	}
	if s, ok := p.RemoteServiceFor(plugingo.ProviderSearch); !ok || s.ID != "crm" {
		t.Errorf("RemoteServiceFor = %+v %v", s, ok)
	}
	if _, ok := p.RemoteServiceFor(plugingo.ProviderWidget); ok {
		t.Error("widget must not be remote")
	}
	if _, ok := p.RemoteServiceFor(plugingo.ProviderMCPTool); ok {
		t.Error("mcp.tool@1 is bound per tool, not per contract")
	}
	if s, ok := p.MCPToolService("a"); !ok || s.ID != "crm" {
		t.Errorf("MCPToolService = %+v %v", s, ok)
	}
	// 加一个 WASM 工具后需要 on_mcp_tool。
	p.Ext[plugingo.ProviderMCPTool] = append(p.Ext[plugingo.ProviderMCPTool],
		json.RawMessage(`{"id":"b","description":"d","input_schema":{"type":"object"},"risk":"write"}`))
	if !slices.Contains(p.CallableContracts(), plugingo.ProviderMCPTool) {
		t.Error("a WASM-implemented tool requires on_mcp_tool")
	}
	if _, ok := p.MCPToolService("b"); ok {
		t.Error("WASM tool must not resolve to a remote service")
	}
	// 没有远程服务的应用与 M3 之前行为一致。
	plain := Providers{Search: p.Search}
	if !slices.Contains(plain.CallableContracts(), plugingo.ProviderSearch) {
		t.Error("plain app lost its search contract")
	}
}

func TestM3AccessEntriesAreContentSensitive(t *testing.T) {
	mk := func(decl string) []string {
		return (&Providers{Ext: m3Ext(t, plugingo.ProviderMCPTool, decl)}).AccessEntries(nil)
	}
	read := mk(`{"id":"a","description":"d","input_schema":{"type":"object"},"risk":"read"}`)
	destructive := mk(`{"id":"a","description":"d","input_schema":{"type":"object"},"risk":"destructive"}`)
	other := mk(`{"id":"a","description":"changed text","input_schema":{"type":"object"},"risk":"read"}`)
	if slices.Equal(read, destructive) {
		t.Error("risk escalation must change the access entries")
	}
	if !slices.Equal(read, other) {
		t.Error("description edits must not force re-approval")
	}
	svc := func(endpoint string) []string {
		return (&Providers{Ext: m3Ext(t, plugingo.ProviderRemoteService,
			`{"id":"crm","endpoint":"`+endpoint+`","contracts":["search.provider@1"]}`)}).AccessEntries(nil)
	}
	if slices.Equal(svc("https://a.example.com"), svc("https://b.example.com")) {
		t.Error("endpoint change must change the access entries")
	}
}

func TestRemoteServiceCompatUnsupported(t *testing.T) {
	core := CurrentCoreContracts("2.7.0")
	rep := EvaluatePlugin(core, PluginCompatInput{
		ManifestSchema: AppPlatformManifestVersion, CoreSDK: core.CoreSDK, UrmailVersion: ">=2.7.0",
		RemoteServices: []RemoteServiceCompat{{ID: "ok", Protocol: ""}, {ID: "v1", Protocol: RemoteProtocolV1}, {ID: "future", Protocol: "urmail-remote-v9"}},
	})
	if !rep.Compatible {
		t.Fatalf("an unsupported remote protocol must not make the whole app incompatible: %+v", rep.FailedContracts)
	}
	var got []ContractInstallStatus
	for _, s := range rep.ContractStates {
		if s.Kind == "remote_service" {
			got = append(got, s)
		}
	}
	if len(got) != 1 || got[0].ID != "future" || got[0].State != InstallStateUnsupported {
		t.Fatalf("states = %+v", rep.ContractStates)
	}
}
