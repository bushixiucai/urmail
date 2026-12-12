package contracts

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// builtinProviderContractIDs 是 13 个内建 Provider 契约，测试里手写一份，
// 不从被测表生成，避免「用自己验证自己」。
var builtinProviderContractIDs = []string{
	"app.nav@1", "dashboard.widget@1", "settings.section@1", "search.provider@1",
	"notification.source@1", "notification.channel@1", "event.subscribe@1",
	"source.mail@1", "source.calendar@1", "source.contacts@1",
	"ui.action@1", "capability@1", "ai.task@1",
}

func TestBuiltinDescriptorsCoverAllProviderContracts(t *testing.T) {
	set := BuiltinDescriptors()
	// 13 个内建 Provider 契约 + M4 的 6 个邮件管线契约 + M3 的 2 个契约 + M5 的 2 个可写来源契约（后三者 Builtin=false，经 With 叠加）。
	if set.Len() != 13+len(PipelineContractIDs())+len(M3ContractIDs())+len(SyncContractIDs()) {
		t.Fatalf("core descriptors = %d, want %d", set.Len(), 13+len(PipelineContractIDs())+len(M3ContractIDs())+len(SyncContractIDs()))
	}
	registry := CurrentCoreContracts("2.0.0").Providers
	if len(registry) != 13 {
		t.Fatalf("registry providers = %d, want 13", len(registry))
	}
	for _, id := range builtinProviderContractIDs {
		if _, ok := registry[id]; !ok {
			t.Fatalf("registry lacks %s", id)
		}
		d, ok := set.Lookup(id)
		if !ok {
			t.Fatalf("no descriptor for %s", id)
		}
		if !d.Builtin || d.Kind != ContractKindProvider || d.Status != StateActive || d.Field == "" {
			t.Fatalf("%s: unexpected descriptor %+v", id, d)
		}
		if err := d.Validate(); err != nil {
			t.Fatalf("%s: builtin descriptor invalid: %v", id, err)
		}
	}
	for _, id := range set.IDs() {
		if !slices.Contains(builtinProviderContractIDs, id) && !IsPipelineContract(id) && !IsM3Contract(id) && !IsSyncContract(id) {
			t.Fatalf("unexpected builtin descriptor %s", id)
		}
	}
}

// 逐契约对照：手写的期望表 + 旧路径函数，二者都必须与描述符路径一致。
func TestBuiltinDescriptorEquivalenceWithLegacyTables(t *testing.T) {
	type want struct {
		mode    string
		export  string
		timeout time.Duration
	}
	expected := map[string]want{
		plugingo.ProviderNavigation:          {ContractModeDeclarative, "", 5 * time.Second},
		plugingo.ProviderWidget:              {ContractModeCallable, "on_widget", 5 * time.Second},
		plugingo.ProviderSettings:            {ContractModeDeclarative, "", 5 * time.Second},
		plugingo.ProviderSearch:              {ContractModeCallable, "on_search", 800 * time.Millisecond},
		plugingo.ProviderNotificationSource:  {ContractModeDeclarative, "", 5 * time.Second},
		plugingo.ProviderNotificationChannel: {ContractModeCallable, "on_notify", 5 * time.Second},
		plugingo.ProviderEvent:               {ContractModeDeclarative, "", 5 * time.Second},
		plugingo.ProviderMailSource:          {ContractModeCallable, "on_source", 5 * time.Second},
		plugingo.ProviderCalendarSource:      {ContractModeCallable, "on_source", 5 * time.Second},
		plugingo.ProviderContactsSource:      {ContractModeCallable, "on_source", 5 * time.Second},
		plugingo.ProviderUIAction:            {ContractModeCallable, "on_ui_action", 5 * time.Second},
		plugingo.ProviderCapability:          {ContractModeDeclarative, "", 5 * time.Second},
		plugingo.ProviderAITask:              {ContractModeCallable, "on_ai_task", 60 * time.Second},
	}
	if len(expected) != 13 {
		t.Fatalf("expectation table has %d rows", len(expected))
	}
	set := BuiltinDescriptors()
	for _, id := range builtinProviderContractIDs {
		w, ok := expected[id]
		if !ok {
			t.Fatalf("no expectation for %s", id)
		}
		d, _ := set.Lookup(id)
		if d.Mode != w.mode || d.Export != w.export {
			t.Fatalf("%s descriptor mode/export = %s/%q, want %s/%q", id, d.Mode, d.Export, w.mode, w.export)
		}
		if got := ProviderExport(id); got != w.export || got != legacyProviderExport(id) {
			t.Fatalf("%s ProviderExport = %q, want %q (legacy %q)", id, got, w.export, legacyProviderExport(id))
		}
		if got := ProviderTimeout(id); got != w.timeout || got != legacyProviderTimeout(id) {
			t.Fatalf("%s ProviderTimeout = %v, want %v (legacy %v)", id, got, w.timeout, legacyProviderTimeout(id))
		}
	}
	for _, unknown := range []string{"", "unknown@1", "ui.action@2", "mcp.tool@2"} {
		if ProviderExport(unknown) != "" || ProviderTimeout(unknown) != 5*time.Second {
			t.Fatalf("unknown contract %q must fall back to the legacy defaults", unknown)
		}
	}
}

func fullProviders() Providers {
	return Providers{
		Navigation:           []NavigationProvider{{ID: "n", LabelKey: "k", Page: "p.html"}},
		Widgets:              []WidgetProvider{{ID: "w", Size: "1x1"}},
		SettingsSections:     []SettingsSectionProvider{{ID: "s", LabelKey: "k"}},
		Search:               []SearchProvider{{ID: "q", LabelKey: "k", Types: []string{"x"}}},
		NotificationSources:  []NotificationSourceProvider{{Type: "ns", LabelKey: "k"}},
		NotificationChannels: []NotificationChannelProvider{{ID: "nc", LabelKey: "k"}},
		EventSubscriptions:   []EventSubscription{{Event: "message.received.v1"}},
		Sources: []SourceProvider{
			{ID: "m", Kind: "mail"}, {ID: "c", Kind: "calendar"}, {ID: "p", Kind: "contacts"}, {ID: "m2", Kind: "mail"},
		},
		UIActions: []UIActionProvider{
			{ID: "a", Point: "command.actions", LabelKey: "k"},
			{ID: "pg", Point: "command.actions", LabelKey: "k", Page: "p.html"},
		},
		Capabilities: []CapabilityProvider{{Key: "cap", Value: json.RawMessage(`1`)}},
		AITasks:      []AITaskProvider{{TaskType: "summary@1", SupportedLocalities: []string{"local"}, CostUnit: "t"}},
	}
}

func TestDeclaresAndCallableContractsMatchLegacyPath(t *testing.T) {
	cases := map[string]Providers{
		"empty": {},
		"full":  fullProviders(),
		"ui action with page only": {
			UIActions: []UIActionProvider{{ID: "pg", Point: "command.actions", LabelKey: "k", Page: "p.html"}},
		},
		"sources of one kind": {Sources: []SourceProvider{{ID: "m", Kind: "mail"}, {ID: "m2", Kind: "mail"}}},
		"declarative only":    {Navigation: []NavigationProvider{{ID: "n"}}, EventSubscriptions: []EventSubscription{{Event: "e"}}},
	}
	ids := []string{"n", "w", "s", "q", "ns", "nc", "m", "c", "p", "m2", "a", "pg", "cap", "summary@1", "missing", ""}
	for name, p := range cases {
		if got, want := p.CallableContracts(), p.callableBuiltin(); !slices.Equal(got, want) {
			t.Fatalf("%s: CallableContracts = %v, legacy %v", name, got, want)
		}
		for _, contract := range append(slices.Clone(builtinProviderContractIDs), "unknown@1", "") {
			for _, id := range ids {
				if got, want := p.Declares(contract, id), p.declaresBuiltin(contract, id); got != want {
					t.Fatalf("%s: Declares(%q,%q) = %v, legacy %v", name, contract, id, got, want)
				}
			}
		}
	}
	// 手写期望：full 夹具的可调用契约及其顺序与 M0 之前一致。
	wantFull := []string{
		plugingo.ProviderWidget, plugingo.ProviderSearch, plugingo.ProviderNotificationChannel,
		plugingo.ProviderMailSource, plugingo.ProviderCalendarSource, plugingo.ProviderContactsSource,
		plugingo.ProviderUIAction, plugingo.ProviderAITask,
	}
	if got := fullProviders().CallableContracts(); !slices.Equal(got, wantFull) {
		t.Fatalf("full CallableContracts = %v, want %v", got, wantFull)
	}
	p := fullProviders()
	if !p.Declares(plugingo.ProviderUIAction, "a") || p.Declares(plugingo.ProviderUIAction, "pg") {
		t.Fatal("ui.action with a page is a panel, not a callable action")
	}
	if p.Declares(plugingo.ProviderMailSource, "c") || !p.Declares(plugingo.ProviderCalendarSource, "c") {
		t.Fatal("source declarations must be matched by their kind")
	}
	if p.Declares(plugingo.ProviderNavigation, "n") {
		t.Fatal("declarative contracts are never callable")
	}
}

const contactCardSchema = `{
  "type": "object",
  "required": ["id", "label_key"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "^[a-z][a-z0-9_]*$"},
    "label_key": {"type": "string", "minLength": 1},
    "max_items": {"type": "integer", "minimum": 1, "maximum": 50}
  }
}`

func testExtDescriptor() ContractDescriptor {
	return ContractDescriptor{
		ID: "contact.card@1", Kind: ContractKindProvider, Mode: ContractModeCallable,
		Export: DefaultProviderExport, TimeoutMS: 1500, Scopes: []string{"workspace.contacts:read"},
		DeclarationSchema: json.RawMessage(contactCardSchema), Status: StateActive,
	}
}

func TestDescriptorSetWithOverlay(t *testing.T) {
	set, err := BuiltinDescriptors().With(testExtDescriptor())
	if err != nil {
		t.Fatal(err)
	}
	base := 13 + len(PipelineContractIDs()) + len(M3ContractIDs()) + len(SyncContractIDs())
	if set.Len() != base+1 || BuiltinDescriptors().Len() != base {
		t.Fatalf("overlay must not mutate the builtin set: %d / %d", set.Len(), BuiltinDescriptors().Len())
	}
	if set.Export("contact.card@1") != DefaultProviderExport || set.Timeout("contact.card@1") != 1500*time.Millisecond {
		t.Fatal("overlay descriptor export / timeout not honored")
	}
	if got := set.Export(plugingo.ProviderSearch); got != "on_search" {
		t.Fatalf("builtin export changed by overlay: %q", got)
	}

	p := Providers{Ext: map[string][]json.RawMessage{
		"contact.card@1": {json.RawMessage(`{"id":"card","label_key":"k"}`)},
	}}
	if !set.Declares(p, "contact.card@1", "card") || set.Declares(p, "contact.card@1", "other") {
		t.Fatal("ext Declares must match the declaration id")
	}
	if got := set.CallableContracts(p); !slices.Equal(got, []string{"contact.card@1"}) {
		t.Fatalf("CallableContracts = %v", got)
	}
	// 内建集合没有该描述符：ext 契约既不可调用也不被声明。
	if p.Declares("contact.card@1", "card") || len(p.CallableContracts()) != 0 {
		t.Fatal("an ext contract without a descriptor must not be callable")
	}
}

func TestDescriptorOverlayRejections(t *testing.T) {
	base := testExtDescriptor()
	cases := map[string]func(*ContractDescriptor){
		"collides with a builtin id": func(d *ContractDescriptor) { d.ID = plugingo.ProviderSearch },
		"bad id":                     func(d *ContractDescriptor) { d.ID = "Contact.Card" },
		"missing version":            func(d *ContractDescriptor) { d.ID = "contact.card" },
		"unsupported kind":           func(d *ContractDescriptor) { d.Kind = "ui_point" },
		"invalid mode":               func(d *ContractDescriptor) { d.Mode = "magic" },
		"callable without export":    func(d *ContractDescriptor) { d.Export = "" },
		"export not on_*":            func(d *ContractDescriptor) { d.Export = "run" },
		"declarative with export": func(d *ContractDescriptor) {
			d.Mode = ContractModeDeclarative
		},
		"timeout too large":           func(d *ContractDescriptor) { d.TimeoutMS = 600_000 },
		"negative timeout":            func(d *ContractDescriptor) { d.TimeoutMS = -1 },
		"invalid status":              func(d *ContractDescriptor) { d.Status = "pending" },
		"deprecated without replaced": func(d *ContractDescriptor) { d.Status = StateDeprecated },
		"schema is not an object":     func(d *ContractDescriptor) { d.DeclarationSchema = json.RawMessage(`[1]`) },
		"schema pattern invalid":      func(d *ContractDescriptor) { d.PayloadSchema = json.RawMessage(`{"pattern":"("}`) },
		"scope with space":            func(d *ContractDescriptor) { d.Scopes = []string{"a b"} },
	}
	for name, mutate := range cases {
		d := base
		mutate(&d)
		if _, err := BuiltinDescriptors().With(d); err == nil {
			t.Errorf("%s: expected overlay to be rejected", name)
		}
	}
	if _, err := BuiltinDescriptors().With(base, base); err == nil {
		t.Error("duplicate overlay ids must be rejected")
	}
	// 失败不会部分生效。
	set, err := BuiltinDescriptors().With(base, ContractDescriptor{ID: "bad"})
	if err == nil || set.Len() != 0 {
		t.Errorf("a failed overlay must return an empty set, got %d (%v)", set.Len(), err)
	}
}

func TestExtAccessEntriesParticipateInPermissionDiff(t *testing.T) {
	old := Providers{}
	next := Providers{Ext: map[string][]json.RawMessage{
		"contact.card@1": {json.RawMessage(`{"id":"card"}`), json.RawMessage(`{"nope":true}`)},
	}}
	entries := next.AccessEntries(nil)
	if len(entries) != 2 || entries[0] != "ext:contact.card@1:card" || !strings.HasPrefix(entries[1], "ext:contact.card@1:#") {
		t.Fatalf("ext access entries = %v", entries)
	}
	diff := ComputePermissionDiff(
		PermissionSnapshot{ProviderAccess: old.AccessEntries(nil)},
		PermissionSnapshot{ProviderAccess: entries},
	)
	if !diff.HasExpansion() || len(diff.AddedProviderAccess) != 2 {
		t.Fatalf("new ext declarations must require re-approval: %+v", diff)
	}
}

func TestProvidersExtJSONRoundTrip(t *testing.T) {
	var p Providers
	raw := `{"ext":{"contact.card@1":[{"id":"card","label_key":"k"}]},"nav":[{"id":"n","label_key":"k","page":"p.html"}]}`
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Ext["contact.card@1"]) != 1 || len(p.Navigation) != 1 {
		t.Fatalf("decoded providers: %+v", p)
	}
	out, err := json.Marshal(Providers{})
	if err != nil || string(out) != `{}` {
		t.Fatalf("legacy providers must not emit ext: %s %v", out, err)
	}
}
