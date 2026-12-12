package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// v5ExtManifest 渲染一份最小 v5 清单。extra 追加在 providers 之前的顶层字段（须以逗号结尾），
// providers 为 providers 对象内容（可为空），compat 为 compatibility 的额外键（须以逗号开头）。
func v5ExtManifest(id, floor, compat, extra, providers string) string {
	if floor != "" {
		floor = fmt.Sprintf(`,"urmail_version":%q`, floor)
	}
	prov := ""
	if providers != "" {
		prov = fmt.Sprintf(`"providers": {%s},`, providers)
	}
	return fmt.Sprintf(`{
		"schema_version": 5,
		"id": %q,
		"version": "1.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0"%s%s},
		"config_schema": {},
		"scopes": [],
		"delegated_scopes": ["search:query"],
		%s
		%s
		"host_capabilities": []
	}`, id, floor, compat, extra, prov)
}

const floor27 = ">=2.7.0 <3.0.0"

func TestManifestOpenRegistryAcceptsDeclarations(t *testing.T) {
	cases := map[string]string{
		"publisher with events and capability": v5ExtManifest("crm", floor27, "", `
			"events_published": [
				{"name":"deal.won","subject":"mailbox"},
				{"name":"deal.lost","version":2,"subject":"admin","schema":{"type":"object","required":["deal_id"]}}
			],
			"provides": ["cap:crm.lookup@1","ai.assistant@1"],`, ""),
		"fully qualified own event name": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"plugin.crm.deal.won.v1","subject":"mailbox"}],`, ""),
		"subscribe own published event": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"deal.won","subject":"mailbox"}],`,
			`"event_subscriptions":[{"event":"plugin.crm.deal.won.v1"},{"event":"message.received.v1"}]`),
		"subscribe another app's event (publisher resolved later)": v5ExtManifest("reporting", floor27, "", "",
			`"event_subscriptions":[{"event":"plugin.crm.deal.won.v1"}]`),
		"placeholder host capabilities": strings.Replace(v5ExtManifest("crm", floor27, "", "", ""),
			`"host_capabilities": []`, `"host_capabilities": ["core:workspace@1","core:collections@1","core:jobs@1","core:broker@1"]`, 1),
		"dsl range with a floor": v5ExtManifest("crm", floor27, `,"dsl":">=1 <2"`, "", ""),
		"legacy manifest without new fields and without a floor": v5ExtManifest("legacy", "", "", "",
			`"event_subscriptions":[{"event":"message.received.v1"}]`),
		"legacy manifest with the old range": v5ExtManifest("legacy", ">=2.0.0 <3.0.0", "", "", ""),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); err != nil {
				t.Fatalf("ParseManifest: %v", err)
			}
		})
	}
}

func TestManifestOpenRegistryRejectsViolations(t *testing.T) {
	old := ">=2.0.0 <3.0.0"
	cases := map[string]string{
		// 命名空间：伪造他人 / 占用内建名。
		"forged namespace in events_published": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"plugin.telegram-bot.hook.v1","subject":"mailbox"}],`, ""),
		"occupying a built-in event name": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"message.received.v1","subject":"mailbox"}],`, ""),
		"occupying another built-in event": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"backup.failed.v1","subject":"admin"}],`, ""),
		"core event namespace": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"core.thing","subject":"mailbox"}],`, ""),
		"reserved publisher id": v5ExtManifest("core", floor27, "", `
			"events_published": [{"name":"thing","subject":"mailbox"}],`, ""),
		"duplicate published event": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"deal.won","subject":"mailbox"},{"name":"plugin.crm.deal.won.v1","subject":"admin"}],`, ""),
		"invalid subject": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"deal.won","subject":"everyone"}],`, ""),
		"unknown field in events_published": v5ExtManifest("crm", floor27, "", `
			"events_published": [{"name":"deal.won","subject":"mailbox","bogus":true}],`, ""),
		"forged capability namespace": v5ExtManifest("crm", floor27, "", `
			"provides": ["cap:telegram-bot.lookup@1"],`, ""),
		"malformed capability": v5ExtManifest("crm", floor27, "", `
			"provides": ["cap:crm@1"],`, ""),
		"duplicate capability": v5ExtManifest("crm", floor27, "", `
			"provides": ["cap:crm.lookup@1","cap:crm.lookup@1"],`, ""),
		"subscribe own namespace without declaring": v5ExtManifest("crm", floor27, "", "",
			`"event_subscriptions":[{"event":"plugin.crm.ghost.v1"}]`),
		"subscribe garbage": v5ExtManifest("crm", floor27, "", "",
			`"event_subscriptions":[{"event":"plugin.core.thing.v1"}]`),
		"subscribe unknown core style event": v5ExtManifest("crm", floor27, "", "",
			`"event_subscriptions":[{"event":"deal.won.v1"}]`),

		// 新字段必须声明 urmail_version 下限。
		"events_published without a floor": v5ExtManifest("crm", "", "", `
			"events_published": [{"name":"deal.won","subject":"mailbox"}],`, ""),
		"events_published with the old floor": v5ExtManifest("crm", old, "", `
			"events_published": [{"name":"deal.won","subject":"mailbox"}],`, ""),
		"cap provides with the old floor": v5ExtManifest("crm", old, "", `
			"provides": ["cap:crm.lookup@1"],`, ""),
		"dsl without a floor":      v5ExtManifest("crm", "", `,"dsl":">=1"`, "", ""),
		"dsl with the old floor":   v5ExtManifest("crm", old, `,"dsl":">=1"`, "", ""),
		"dsl is not a valid range": v5ExtManifest("crm", floor27, `,"dsl":"lots"`, "", ""),
		"custom event subscription with the old floor": v5ExtManifest("reporting", old, "", "",
			`"event_subscriptions":[{"event":"plugin.crm.deal.won.v1"}]`),
		"placeholder host capability with the old floor": strings.Replace(v5ExtManifest("crm", old, "", "", ""),
			`"host_capabilities": []`, `"host_capabilities": ["core:jobs@1"]`, 1),
		"placeholder host capability without a floor": strings.Replace(v5ExtManifest("crm", "", "", "", ""),
			`"host_capabilities": []`, `"host_capabilities": ["core:broker@1"]`, 1),
		"ext declared with the old floor": v5ExtManifest("crm", old, "", "",
			`"ext":{"contact.card@1":[{"id":"card"}]}`),

		// 内建契约集合里没有任何 ext 契约：清晰报错。
		"ext contract without a descriptor": v5ExtManifest("crm", floor27, "", "",
			`"ext":{"contact.card@1":[{"id":"card"}]}`),
		"ext key for a built-in contract": v5ExtManifest("crm", floor27, "", "",
			`"ext":{"search.provider@1":[{"id":"x"}]}`),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}

	// 清晰的错误信息。
	_, err := ParseManifest([]byte(v5ExtManifest("crm", floor27, "", "", `"ext":{"contact.card@1":[{"id":"card"}]}`)))
	if err == nil || !strings.Contains(err.Error(), "no contract descriptor") || !strings.Contains(err.Error(), "contact.card@1") {
		t.Fatalf("ext error must name the contract and the missing descriptor: %v", err)
	}
	_, err = ParseManifest([]byte(v5ExtManifest("crm", floor27, "", `
		"events_published": [{"name":"message.received.v1","subject":"mailbox"}],`, "")))
	if err == nil || !strings.Contains(err.Error(), "built-in") {
		t.Fatalf("occupying a built-in name must say so: %v", err)
	}
	_, err = ParseManifest([]byte(v5ExtManifest("crm", "", "", `"provides":["cap:crm.x@1"],`, "")))
	if err == nil || !strings.Contains(err.Error(), "urmail_version") {
		t.Fatalf("missing floor must mention urmail_version: %v", err)
	}
}

func TestManifestV4RejectsV5OnlyExtensions(t *testing.T) {
	v4 := func(extra, compat string) string {
		return fmt.Sprintf(`{
			"schema_version": 4, "id": "legacy4", "version": "1.0.0",
			"compatibility": {"core_sdk": "^2.0.0"%s},
			"config_schema": {}, "scopes": [] %s
		}`, compat, extra)
	}
	for name, raw := range map[string]string{
		"events_published": v4(`,"events_published":[{"name":"x","subject":"mailbox"}]`, ""),
		"dsl":              v4("", `,"dsl":">=1"`),
		"cap provides":     v4(`,"provides":["cap:legacy4.x@1"]`, ""),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}
	if _, err := ParseManifest([]byte(v4("", ""))); err != nil {
		t.Fatalf("a plain v4 manifest must still parse: %v", err)
	}
}

func TestParseManifestWithExtDescriptors(t *testing.T) {
	set, err := contracts.BuiltinDescriptors().With(contracts.ContractDescriptor{
		ID: "contact.card@1", Kind: contracts.ContractKindProvider, Mode: contracts.ContractModeCallable,
		Export: contracts.DefaultProviderExport, TimeoutMS: 1500, Scopes: []string{"workspace.contacts:read"},
		DeclarationSchema: json.RawMessage(`{"type":"object","required":["id","label_key"],"additionalProperties":false,
			"properties":{"id":{"type":"string"},"label_key":{"type":"string","minLength":1},"max_items":{"type":"integer","maximum":50}}}`),
		Status: contracts.StateActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	build := func(scope, decls string) string {
		raw := v5ExtManifest("crm", floor27, "", "", `"ext":{"contact.card@1":`+decls+`}`)
		return strings.Replace(raw, `"delegated_scopes": ["search:query"]`, `"delegated_scopes": [`+scope+`]`, 1)
	}
	good := build(`"workspace.contacts:read"`, `[{"id":"card","label_key":"k","max_items":10}]`)
	m, err := ParseManifestWith([]byte(good), set)
	if err != nil {
		t.Fatalf("valid ext declaration rejected: %v", err)
	}
	if got := m.Providers.CallableContracts(); len(got) != 0 {
		t.Fatalf("built-in registry must not treat the ext contract as callable: %v", got)
	}
	if got := set.CallableContracts(*m.Providers); len(got) != 1 || got[0] != "contact.card@1" || !set.Declares(*m.Providers, "contact.card@1", "card") {
		t.Fatalf("overlay registry must see the ext contract: %v", got)
	}
	if diff := contracts.ComputePermissionDiff(contracts.PermissionSnapshot{}, m.PermissionSnapshot()); len(diff.AddedProviderAccess) != 1 {
		t.Fatalf("ext declarations must require approval: %+v", diff)
	}
	// 没有该描述符的内建解析仍然报清晰错误。
	if _, err := ParseManifest([]byte(good)); err == nil || !strings.Contains(err.Error(), "no contract descriptor") {
		t.Fatalf("builtin parse: %v", err)
	}
	for name, raw := range map[string]string{
		"schema: missing required":      build(`"workspace.contacts:read"`, `[{"id":"card"}]`),
		"schema: extra property":        build(`"workspace.contacts:read"`, `[{"id":"card","label_key":"k","zzz":1}]`),
		"schema: out of range":          build(`"workspace.contacts:read"`, `[{"id":"card","label_key":"k","max_items":99}]`),
		"descriptor scope not declared": build(`"search:query"`, `[{"id":"card","label_key":"k"}]`),
		"declaration without id":        build(`"workspace.contacts:read"`, `[{"label_key":"k"}]`),
		"duplicate declaration id":      build(`"workspace.contacts:read"`, `[{"id":"card","label_key":"k"},{"id":"card","label_key":"k"}]`),
		"empty declaration list":        build(`"workspace.contacts:read"`, `[]`),
		"declaration is not an object":  build(`"workspace.contacts:read"`, `["card"]`),
		"ext value is not an array":     build(`"workspace.contacts:read"`, `{"id":"card"}`),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManifestWith([]byte(raw), set); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}
}

// 端到端：清单 → EffectiveCompatibility → 含快照 / 仅内建评估。
func TestManifestEvaluationAgainstRegistrySnapshot(t *testing.T) {
	publisher, err := ParseManifest([]byte(v5ExtManifest("crm", floor27, "", `
		"events_published": [{"name":"deal.won","subject":"mailbox"}],
		"provides": ["cap:crm.lookup@1"],`, "")))
	if err != nil {
		t.Fatal(err)
	}
	subscriber, err := ParseManifest([]byte(v5ExtManifest("reporting", floor27, "", "",
		`"event_subscriptions":[{"event":"plugin.crm.deal.won.v1"},{"event":"plugin.ghost.thing.v1"}]`)))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := SnapshotFromRecords([]PluginRecord{{ID: "crm", Manifest: publisher}, {ID: "reporting", Manifest: subscriber}})
	if len(snapshot.Events) != 1 || snapshot.Events[0].ID != "plugin.crm.deal.won.v1" || len(snapshot.Capabilities) != 1 {
		t.Fatalf("snapshot: %+v", snapshot)
	}

	with := contracts.CurrentContracts("2.7.0", snapshot)
	if rep := evaluateManifestCompat(with, publisher); !rep.Compatible || rep.LowerBound {
		t.Fatalf("publisher with snapshot: %+v", rep)
	}
	rep := evaluateManifestCompat(with, subscriber)
	if !rep.Compatible || len(rep.ContractStates) != 1 || rep.ContractStates[0].ID != "plugin.ghost.thing.v1" {
		t.Fatalf("subscriber: ghost publisher must be pending, crm event resolved: %+v", rep)
	}

	// 离线下限评估：两个自定义订阅都 pending，并标注下限。
	lower := evaluateManifestCompat(contracts.CurrentCoreContracts("2.7.0"), subscriber)
	if !lower.Compatible || !lower.LowerBound || len(lower.ContractStates) != 2 {
		t.Fatalf("lower bound: %+v", lower)
	}

	// 发布方已装但（新版本）没有声明：订阅者对它失败。
	noEvents := SnapshotFromRecords([]PluginRecord{{ID: "crm"}})
	if rep := evaluateManifestCompat(contracts.CurrentContracts("2.7.0", noEvents), subscriber); rep.Compatible {
		t.Fatalf("installed publisher that does not declare the event must be rejected: %+v", rep)
	}

	// 低于下限的核心：升版本下限 2.7.0 而核心为 2.6.0 → 不兼容。
	if rep := evaluateManifestCompat(contracts.CurrentContracts("2.6.0", snapshot), publisher); rep.Compatible {
		t.Fatalf("a 2.7.0 floor must reject a 2.6.0 core: %+v", rep)
	}

	// 声明了 dsl 的清单：核心内置 DSL v1 渲染器（CurrentDSL = 1.0.0），按范围评估。
	dslOK, err := ParseManifest([]byte(v5ExtManifest("viewer", floor27, `,"dsl":">=1 <2"`, "", "")))
	if err != nil {
		t.Fatal(err)
	}
	if rep := evaluateManifestCompat(with, dslOK); !rep.Compatible {
		t.Fatalf("dsl ^1 app must be compatible with the v1 renderer: %+v", rep)
	}
	dslApp, err := ParseManifest([]byte(v5ExtManifest("viewer2", floor27, `,"dsl":">=2"`, "", "")))
	if err != nil {
		t.Fatal(err)
	}
	if rep := evaluateManifestCompat(with, dslApp); rep.Compatible || rep.FailedContracts[0].Kind != "dsl" {
		t.Fatalf("dsl app: %+v", rep)
	}
}

func TestServiceCoreContractsCtxOverlaysInstalledApps(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	svc, err := NewService(store, &fakeBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("2.7.0")
	crm, err := ParseManifest([]byte(v5ExtManifest("crm", floor27, "", `
		"events_published": [{"name":"deal.won","subject":"mailbox"}],`, "")))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPlugin(ctx, PluginRecord{ID: "crm", Version: "1.0.0", Manifest: crm}); err != nil {
		t.Fatal(err)
	}
	core := svc.CoreContractsCtx(ctx)
	if core.Extension == nil || core.Events["plugin.crm.deal.won.v1"].Owner != "crm" {
		t.Fatalf("snapshot not overlaid: %+v", core.Extension)
	}
	if builtin := svc.CoreContracts(); builtin.Extension != nil || len(builtin.Events) != 16 {
		t.Fatal("CoreContracts must stay built-in only")
	}
	var nilSvc *Service
	if core := nilSvc.ContractsFor(ctx, "2.7.0"); core.Extension != nil || core.UrmailVersion != "2.7.0" {
		t.Fatalf("nil service must degrade to built-in contracts: %+v", core)
	}
}

// 三个官方应用的真实清单（工作区 ../plugins/*/manifest.json）必须仍通过新校验与新评估。
func TestOfficialManifestsStillPass(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "..", "plugins")
	found := 0
	for _, name := range []string{"external-mail", "telegram-bot", "urmail-ai"} {
		raw, err := os.ReadFile(filepath.Join(root, name, "manifest.json"))
		if err != nil {
			continue
		}
		found++
		m, err := ParseManifest(raw)
		if err != nil {
			t.Fatalf("%s: ParseManifest: %v", name, err)
		}
		if len(m.EventsPublished) != 0 || (m.Providers != nil && len(m.Providers.Ext) != 0) {
			t.Fatalf("%s must not use new fields", name)
		}
		for _, core := range []contracts.CoreContracts{
			contracts.CurrentCoreContracts("2.6.0"),
			contracts.CurrentCoreContracts("2.7.0"),
			contracts.CurrentContracts("2.7.0", contracts.ExtensionSnapshot{}),
		} {
			rep := evaluateManifestCompat(core, m)
			if !rep.Compatible || len(rep.ContractStates) != 0 {
				t.Fatalf("%s on core %s: %+v", name, core.UrmailVersion, rep)
			}
		}
	}
	if found == 0 {
		t.Skip("workspace plugins directory not available")
	}
	for _, name := range []string{"external-mail", "telegram-bot", "urmail-ai"} {
		m, _ := loadOfficialNext(t, name) // testdata 中的（v4 时代）清单，在其所属核心代际上仍兼容
		if rep := evaluateManifestCompat(contracts.CurrentCoreContracts("1.3.2"), m); !rep.Compatible {
			t.Fatalf("testdata %s: %+v", name, rep)
		}
	}
}
