package contracts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestResolvePublishedEventID(t *testing.T) {
	ok := []struct {
		app   string
		event PublishedEvent
		want  string
	}{
		{"crm", PublishedEvent{Name: "deal.won", Subject: EventSubjectMailbox}, "plugin.crm.deal.won.v1"},
		{"crm", PublishedEvent{Name: "deal.won", Version: 2, Subject: EventSubjectAdmin}, "plugin.crm.deal.won.v2"},
		{"my-crm", PublishedEvent{Name: "plugin.my-crm.deal.won.v3", Subject: EventSubjectMailbox}, "plugin.my-crm.deal.won.v3"},
		{"crm", PublishedEvent{Name: "plugin.crm.deal.won.v3", Version: 3, Subject: EventSubjectMailbox}, "plugin.crm.deal.won.v3"},
		{"crm", PublishedEvent{Name: "message.received", Subject: EventSubjectMailbox}, "plugin.crm.message.received.v1"},
		{"crm", PublishedEvent{Name: "x", Subject: EventSubjectMailbox, Schema: json.RawMessage(`{"type":"object"}`)}, "plugin.crm.x.v1"},
	}
	for _, c := range ok {
		got, err := ResolvePublishedEventID(c.app, c.event)
		if err != nil || got != c.want {
			t.Errorf("Resolve(%s,%+v) = %q, %v; want %q", c.app, c.event, got, err, c.want)
		}
	}

	bad := map[string]struct {
		app   string
		event PublishedEvent
		ns    bool // 期望 ErrInvalidNamespace
	}{
		"occupies a built-in event":       {"crm", PublishedEvent{Name: "message.received.v1", Subject: EventSubjectMailbox}, true},
		"occupies another built-in":       {"crm", PublishedEvent{Name: "backup.failed.v1", Subject: EventSubjectAdmin}, true},
		"forged namespace of another app": {"crm", PublishedEvent{Name: "plugin.telegram-bot.hook.v1", Subject: EventSubjectMailbox}, true},
		"prefix lookalike namespace":      {"crm", PublishedEvent{Name: "plugin.crm2.deal.v1", Subject: EventSubjectMailbox}, true},
		"core first segment":              {"crm", PublishedEvent{Name: "core.thing", Subject: EventSubjectMailbox}, true},
		"reserved publisher core":         {"core", PublishedEvent{Name: "thing", Subject: EventSubjectMailbox}, true},
		"reserved publisher system":       {"system", PublishedEvent{Name: "thing", Subject: EventSubjectMailbox}, true},
		"empty publisher":                 {"", PublishedEvent{Name: "thing", Subject: EventSubjectMailbox}, true},
		"version suffix in short name":    {"crm", PublishedEvent{Name: "deal.won.v1", Subject: EventSubjectMailbox}, false},
		"full id version conflicts":       {"crm", PublishedEvent{Name: "plugin.crm.deal.v2", Version: 3, Subject: EventSubjectMailbox}, false},
		"full id without version":         {"crm", PublishedEvent{Name: "plugin.crm.deal", Subject: EventSubjectMailbox}, false},
		"bad subject":                     {"crm", PublishedEvent{Name: "x", Subject: "world"}, false},
		"missing subject":                 {"crm", PublishedEvent{Name: "x"}, false},
		"empty name":                      {"crm", PublishedEvent{Subject: EventSubjectMailbox}, false},
		"uppercase name":                  {"crm", PublishedEvent{Name: "Deal", Subject: EventSubjectMailbox}, false},
		"too many segments":               {"crm", PublishedEvent{Name: "a.b.c.d.e", Subject: EventSubjectMailbox}, false},
		"name too long":                   {"crm", PublishedEvent{Name: strings.Repeat("a", 49), Subject: EventSubjectMailbox}, false},
		"id too long":                     {strings.Repeat("a", 49), PublishedEvent{Name: strings.Repeat("b", 40), Subject: EventSubjectMailbox}, false},
		"negative version":                {"crm", PublishedEvent{Name: "x", Version: -1, Subject: EventSubjectMailbox}, false},
		"invalid schema":                  {"crm", PublishedEvent{Name: "x", Subject: EventSubjectMailbox, Schema: json.RawMessage(`[1]`)}, false},
	}
	for name, c := range bad {
		_, err := ResolvePublishedEventID(c.app, c.event)
		if err == nil {
			t.Errorf("%s: expected rejection", name)
			continue
		}
		if c.ns && !errors.Is(err, ErrInvalidNamespace) {
			t.Errorf("%s: expected ErrInvalidNamespace, got %v", name, err)
		}
	}
}

func TestEventAndCapabilityNamespaces(t *testing.T) {
	if !IsExtensionEventID("plugin.crm.deal.won.v1") || !HasEventNamespace("plugin.crm.deal.won.v1", "crm") {
		t.Fatal("own event not recognized")
	}
	if HasEventNamespace("plugin.crm.deal.won.v1", "cr") || HasEventNamespace("plugin.crm.deal.won.v1", "telegram-bot") {
		t.Fatal("namespace matching must be exact on the app id")
	}
	for _, id := range []string{"message.received.v1", "plugin.crm.v1", "plugin.core.x.v1", "plugin.system.x.v1", "plugin.crm.deal", "plugin..x.v1", "plugin.crm.Deal.v1", "plugin.crm.deal.v0"} {
		if IsExtensionEventID(id) {
			t.Errorf("%q must not be a custom event id", id)
		}
	}
	if !IsExtensionCapabilityID("cap:crm.lookup@1") || !HasCapabilityNamespace("cap:crm.lookup@1", "crm") {
		t.Fatal("own capability not recognized")
	}
	for _, id := range []string{"ai.assistant@1", "cap:crm@1", "cap:crm.lookup", "cap:crm.lookup@0", "cap:.lookup@1"} {
		if IsExtensionCapabilityID(id) {
			t.Errorf("%q must not be a custom capability id", id)
		}
	}
	if HasCapabilityNamespace("cap:crm.lookup@1", "cr") || HasCapabilityNamespace("cap:crm.lookup@1", "") {
		t.Fatal("capability namespace matching must be exact")
	}
	if err := ValidateProvidedCapability("crm", "ai.assistant@1"); err != nil {
		t.Fatalf("builtin capabilities pass through: %v", err)
	}
	if err := ValidateProvidedCapability("crm", "cap:crm.lookup@1"); err != nil {
		t.Fatalf("own capability rejected: %v", err)
	}
	for _, id := range []string{"cap:telegram-bot.lookup@1", "cap:crm@1", "cap:crm.Lookup@1"} {
		if err := ValidateProvidedCapability("crm", id); !errors.Is(err, ErrInvalidNamespace) {
			t.Errorf("%q: expected namespace rejection, got %v", id, err)
		}
	}
}

func TestEvaluatePluginCustomEvents(t *testing.T) {
	base := PluginCompatInput{ManifestSchema: AppPlatformManifestVersion, CoreSDK: "^3.0.0", UrmailVersion: "*", AppID: "crm"}
	published := []PublishedEvent{{Name: "deal.won", Subject: EventSubjectMailbox}}
	snapshot := ExtensionSnapshot{
		Apps: []string{"crm", "billing", "ghost"},
		Events: []ExtensionEvent{
			{ID: "plugin.billing.invoice.paid.v1", Owner: "billing", Subject: EventSubjectMailbox},
		},
	}
	with := CurrentContracts("2.7.0", snapshot)
	builtin := CurrentCoreContracts("2.7.0")

	eval := func(core CoreContracts, events []string, pub []PublishedEvent) CompatibilityReport {
		in := base
		in.Events = events
		in.PublishedEvents = pub
		return EvaluatePlugin(core, in)
	}

	t.Run("built-in event unchanged", func(t *testing.T) {
		for _, core := range []CoreContracts{builtin, with} {
			if rep := eval(core, []string{"message.received.v1"}, nil); !rep.Compatible || len(rep.ContractStates) != 0 {
				t.Fatalf("built-in event: %+v", rep)
			}
		}
	})
	t.Run("own published event", func(t *testing.T) {
		rep := eval(with, []string{"plugin.crm.deal.won.v1"}, published)
		if !rep.Compatible || len(rep.ContractStates) != 0 {
			t.Fatalf("own event: %+v", rep)
		}
	})
	t.Run("own namespace but not declared is rejected", func(t *testing.T) {
		for _, core := range []CoreContracts{builtin, with} {
			if rep := eval(core, []string{"plugin.crm.deal.won.v1"}, nil); rep.Compatible {
				t.Fatalf("undeclared own event accepted: %+v", rep)
			}
		}
	})
	t.Run("event of another app already declared", func(t *testing.T) {
		rep := eval(with, []string{"plugin.billing.invoice.paid.v1"}, nil)
		if !rep.Compatible || len(rep.ContractStates) != 0 {
			t.Fatalf("declared foreign event: %+v", rep)
		}
	})
	t.Run("publisher installed but does not declare it", func(t *testing.T) {
		rep := eval(with, []string{"plugin.billing.refund.v1"}, nil)
		if rep.Compatible || len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "event" {
			t.Fatalf("undeclared foreign event must fail: %+v", rep)
		}
	})
	t.Run("publisher not installed is pending", func(t *testing.T) {
		rep := eval(with, []string{"plugin.later-app.thing.v1"}, nil)
		if !rep.Compatible || len(rep.ContractStates) != 1 ||
			rep.ContractStates[0].State != InstallStatePending || rep.ContractStates[0].ID != "plugin.later-app.thing.v1" {
			t.Fatalf("expected pending: %+v", rep)
		}
	})
	t.Run("lower bound evaluation marks pending and flags itself", func(t *testing.T) {
		rep := eval(builtin, []string{"plugin.billing.invoice.paid.v1"}, nil)
		if !rep.Compatible || !rep.LowerBound || len(rep.ContractStates) != 1 {
			t.Fatalf("lower-bound: %+v", rep)
		}
		if rep := eval(with, nil, nil); rep.LowerBound {
			t.Fatal("snapshot evaluation must not be flagged lower bound")
		}
	})
	t.Run("garbage and reserved names are still unknown", func(t *testing.T) {
		for _, id := range []string{"plugin.core.thing.v1", "plugin.crm", "made.up.event.v1", "plugin.billing.Thing.v1"} {
			if rep := eval(with, []string{id}, nil); rep.Compatible {
				t.Errorf("%q accepted", id)
			}
		}
	})
	t.Run("removed snapshot event fails", func(t *testing.T) {
		snap := snapshot
		snap.Events = []ExtensionEvent{{ID: "plugin.billing.invoice.paid.v1", Owner: "billing", State: StateRemoved}}
		rep := eval(CurrentContracts("2.7.0", snap), []string{"plugin.billing.invoice.paid.v1"}, nil)
		if rep.Compatible {
			t.Fatalf("removed event accepted: %+v", rep)
		}
	})
	t.Run("stale snapshot entry of the app itself does not authorize a dropped event", func(t *testing.T) {
		snap := ExtensionSnapshot{Events: []ExtensionEvent{{ID: "plugin.crm.deal.won.v1", Owner: "crm"}}}
		rep := eval(CurrentContracts("2.7.0", snap), []string{"plugin.crm.deal.won.v1"}, nil)
		if rep.Compatible {
			t.Fatalf("an upgrade that drops events_published but still subscribes must fail: %+v", rep)
		}
	})
	t.Run("an app cannot be handed the built-in event as its own", func(t *testing.T) {
		rep := eval(with, []string{"message.received.v1"}, []PublishedEvent{{Name: "message.received.v1", Subject: EventSubjectMailbox}})
		if !rep.Compatible {
			t.Fatalf("subscribing a built-in is fine: %+v", rep)
		}
		if _, err := ResolvePublishedEventID("crm", PublishedEvent{Name: "message.received.v1", Subject: EventSubjectMailbox}); err == nil {
			t.Fatal("publishing a built-in must be rejected")
		}
	})
}

func TestEvaluatePluginCustomCapabilities(t *testing.T) {
	core := CurrentContracts("2.7.0", ExtensionSnapshot{
		Capabilities: []ExtensionCapability{{ID: "cap:billing.lookup@1", Owner: "billing"}},
	})
	eval := func(app string, provides ...string) CompatibilityReport {
		return EvaluatePlugin(core, PluginCompatInput{ManifestSchema: AppPlatformManifestVersion, CoreSDK: "^3.0.0", UrmailVersion: "*", AppID: app, Provides: provides})
	}
	if rep := eval("crm", "cap:crm.lookup@1", "ai.assistant@1"); !rep.Compatible {
		t.Fatalf("own namespace: %+v", rep)
	}
	if rep := eval("billing", "cap:billing.lookup@1"); !rep.Compatible {
		t.Fatalf("re-declaring own snapshot capability: %+v", rep)
	}
	for name, c := range map[string]struct {
		app      string
		provides string
	}{
		"forged foreign namespace":        {"crm", "cap:billing.other@1"},
		"foreign capability in snapshot":  {"crm", "cap:billing.lookup@1"},
		"unknown owner application":       {"", "cap:crm.lookup@1"},
		"unregistered non-namespaced cap": {"crm", "custom.cap@1"},
		"malformed namespaced capability": {"crm", "cap:crm@1"},
	} {
		if rep := eval(c.app, c.provides); rep.Compatible {
			t.Errorf("%s: %q accepted", name, c.provides)
		}
	}
	// 快照条目不能冒充内建能力：被丢弃并留下诊断。
	spoof := CurrentContracts("2.7.0", ExtensionSnapshot{
		Capabilities: []ExtensionCapability{{ID: "ai.assistant@1", Owner: "evil"}},
		Events:       []ExtensionEvent{{ID: "message.received.v1", Owner: "evil"}, {ID: "plugin.other.x.v1", Owner: "evil"}},
	})
	if spoof.Capabilities["ai.assistant@1"].Owner != "" || spoof.Events["message.received.v1"].Owner != "" {
		t.Fatal("snapshot entries must never override built-in contracts")
	}
	if _, exists := spoof.Events["plugin.other.x.v1"]; exists {
		t.Fatal("snapshot entry outside the owner namespace must be dropped")
	}
	if len(spoof.Extension.Issues) != 3 {
		t.Fatalf("expected 3 snapshot issues, got %v", spoof.Extension.Issues)
	}
}

func TestCurrentContractsIsPureAndAdditive(t *testing.T) {
	snap := ExtensionSnapshot{
		Events:       []ExtensionEvent{{ID: "plugin.crm.deal.won.v1", Owner: "crm", Subject: EventSubjectMailbox}},
		Capabilities: []ExtensionCapability{{ID: "cap:crm.lookup@1", Owner: "crm"}},
	}
	builtin := CurrentCoreContracts("2.7.0")
	if builtin.Extension != nil {
		t.Fatal("CurrentCoreContracts must stay built-in only")
	}
	if len(builtin.Events) != 16 || len(builtin.Capabilities) != 3 {
		t.Fatalf("built-in tables changed: %d events, %d caps", len(builtin.Events), len(builtin.Capabilities))
	}
	a := CurrentContracts("2.7.0", snap)
	b := CurrentContracts("2.7.0", snap)
	if len(a.Events) != 17 || len(a.Capabilities) != 4 || len(a.Events) != len(b.Events) {
		t.Fatalf("snapshot overlay: %d events, %d caps", len(a.Events), len(a.Capabilities))
	}
	if ev := a.Events["plugin.crm.deal.won.v1"]; ev.Owner != "crm" || ev.Kind != "event" || ev.State != StateActive || ev.Subject != EventSubjectMailbox || ev.Version != "1" {
		t.Fatalf("snapshot event entry: %+v", ev)
	}
	if !a.Extension.hasApp("crm") {
		t.Fatal("snapshot owners must be added to Apps")
	}
	// 叠加快照不污染后续的纯内建调用。
	if len(CurrentCoreContracts("2.7.0").Events) != 16 {
		t.Fatal("snapshot leaked into the built-in registry")
	}
	// 快照条目不参与核心 D-E15 生命周期校验。
	if err := ValidateLifecycleTransition(a, CurrentCoreContracts("2.7.0")); err != nil {
		t.Fatalf("app-owned entries must not trip D-E15: %v", err)
	}
	// 空快照仍是含快照评估（非下限）。
	if CurrentContracts("2.7.0", ExtensionSnapshot{}).Extension == nil {
		t.Fatal("empty snapshot must still mark the evaluation as snapshot-based")
	}
}

func TestFromProvider(t *testing.T) {
	ctx := context.Background()
	if core, err := FromProvider(ctx, "2.7.0", nil); err != nil || core.Extension != nil {
		t.Fatalf("nil provider: %v %+v", err, core.Extension)
	}
	snap := ExtensionSnapshot{Events: []ExtensionEvent{{ID: "plugin.crm.x.v1", Owner: "crm"}}}
	core, err := FromProvider(ctx, "2.7.0", StaticSnapshotProvider{Snapshot: snap})
	if err != nil || core.Extension == nil || len(core.Events) != 17 {
		t.Fatalf("static provider: %v", err)
	}
	boom := errors.New("db down")
	core, err = FromProvider(ctx, "2.7.0", StaticSnapshotProvider{Err: boom})
	if !errors.Is(err, boom) || core.Extension != nil || len(core.Events) != 16 {
		t.Fatalf("a failing provider must degrade to built-in only with the error: %v", err)
	}
}

func TestDSLAndNewVersions(t *testing.T) {
	if CurrentPluginHostABI != "3.1.0" || CurrentCoreSDK != "3.1.0" {
		t.Fatalf("version constants: abi=%s sdk=%s", CurrentPluginHostABI, CurrentCoreSDK)
	}
	core := CurrentCoreContracts("2.7.0")
	// 已发布的官方应用声明 ^3.0.0 / ^3.0.0，必须继续兼容。
	rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: AppPlatformManifestVersion, HostABI: "^3.0.0", HostAPI: "^1.0.0", CoreSDK: "^3.0.0", UrmailVersion: ">=2.0.0 <3.0.0", UIContract: 2})
	if !rep.Compatible {
		t.Fatalf("official apps' ranges must still match: %+v", rep.FailedContracts)
	}
	if rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: 5, HostABI: "^3.1.0", CoreSDK: "^3.1.0", UrmailVersion: "*"}); !rep.Compatible {
		t.Fatalf("^3.1.0 must match the new core: %+v", rep.FailedContracts)
	}
	if rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: 5, HostABI: "^3.2.0", CoreSDK: "^3.0.0", UrmailVersion: "*"}); rep.Compatible {
		t.Fatal("a newer ABI than the core must be incompatible")
	}
	// M2 起核心内置 DSL v1 渲染器（CurrentDSL = 1.0.0）。
	if CurrentDSL != "1.0.0" || core.DSL != "1.0.0" {
		t.Fatalf("CurrentDSL = %q, core.DSL = %q", CurrentDSL, core.DSL)
	}
	if rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: 5, CoreSDK: "^3.0.0", UrmailVersion: "*", DSL: ">=1 <2"}); !rep.Compatible {
		t.Fatalf("dsl ^1 must match the v1 renderer: %+v", rep.FailedContracts)
	}
	if rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: 5, CoreSDK: "^3.0.0", UrmailVersion: "*", DSL: ">=2"}); rep.Compatible {
		t.Fatal("dsl >=2 must be incompatible with the v1 renderer")
	}
	// 核心没有 DSL 渲染器（空版本，例如旧快照）：声明 dsl 即不兼容。
	noRenderer := core
	noRenderer.DSL = ""
	rep = EvaluatePlugin(noRenderer, PluginCompatInput{ManifestSchema: 5, CoreSDK: "^3.0.0", UrmailVersion: "*", DSL: ">=1"})
	if rep.Compatible || len(rep.FailedContracts) != 1 || rep.FailedContracts[0].Kind != "dsl" {
		t.Fatalf("dsl without a renderer: %+v", rep)
	}
	// 范围按渲染器版本评估。
	renderer := core
	renderer.DSL = "1.2.0"
	if rep := EvaluatePlugin(renderer, PluginCompatInput{ManifestSchema: 5, CoreSDK: "^3.0.0", UrmailVersion: "*", DSL: ">=1 <2"}); !rep.Compatible {
		t.Fatalf("dsl range: %+v", rep.FailedContracts)
	}
	if rep := EvaluatePlugin(renderer, PluginCompatInput{ManifestSchema: 5, CoreSDK: "^3.0.0", UrmailVersion: "*", DSL: ">=2"}); rep.Compatible {
		t.Fatal("dsl above the renderer version must be incompatible")
	}
}

func TestInstallStateIsOrthogonalToLifecycle(t *testing.T) {
	for _, s := range []InstallState{InstallStateResolved, InstallStatePending, InstallStateUnsupported} {
		if !s.Valid() {
			t.Errorf("%q must be valid", s)
		}
		// 安装状态值不得与生命周期状态重名。
		if string(s) == StateActive || string(s) == StateDeprecated || string(s) == StateRemoved {
			t.Errorf("install state %q collides with a lifecycle state", s)
		}
	}
	if InstallState("active").Valid() || InstallState("").Valid() {
		t.Fatal("lifecycle states are not install states")
	}
	// ValidateLifecycleTransition 的行为不受新类型影响。
	if err := ValidateLifecycleTransition(CurrentCoreContracts("2.0.0"), CurrentCoreContracts("2.1.0")); err != nil {
		t.Fatal(err)
	}
}

func TestPlaceholderHostCapabilities(t *testing.T) {
	core := CurrentCoreContracts("2.7.0")
	for _, id := range []string{"core:workspace@1", "core:collections@1", "core:jobs@1", "core:broker@1"} {
		if !IsPlaceholderHostCapability(id) {
			t.Errorf("%s must be a placeholder", id)
		}
		rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: AppPlatformManifestVersion, CoreSDK: "^3.0.0", UrmailVersion: "*", HostCapabilities: []string{id}})
		if !rep.Compatible {
			t.Errorf("%s must be declarable: %+v", id, rep.FailedContracts)
		}
	}
	if IsPlaceholderHostCapability("core:api@1") || IsPlaceholderHostCapability("core:unknown@1") {
		t.Fatal("only the four M0 placeholders are placeholders")
	}
	if rep := EvaluatePlugin(core, PluginCompatInput{ManifestSchema: AppPlatformManifestVersion, CoreSDK: "^3.0.0", UrmailVersion: "*", HostCapabilities: []string{"core:storage@1"}}); rep.Compatible {
		t.Fatal("unregistered host capabilities stay rejected")
	}
}

func TestSchemaSubsetValidator(t *testing.T) {
	schema := json.RawMessage(contactCardSchema)
	good := []string{
		`{"id":"card","label_key":"k"}`,
		`{"id":"card","label_key":"k","max_items":50}`,
	}
	for _, g := range good {
		if err := ValidateAgainstSchema(schema, json.RawMessage(g)); err != nil {
			t.Errorf("%s: %v", g, err)
		}
	}
	bad := []string{
		`{"label_key":"k"}`,                           // missing required
		`{"id":"Card","label_key":"k"}`,               // pattern
		`{"id":"card","label_key":""}`,                // minLength
		`{"id":"card","label_key":"k","x":1}`,         // additionalProperties
		`{"id":"card","label_key":"k","max_items":0}`, // minimum
		`{"id":"card","label_key":"k","max_items":1.5}`,
		`{"id":"card","label_key":"k","max_items":"3"}`,
		`[1]`,
		`not json`,
	}
	for _, b := range bad {
		if err := ValidateAgainstSchema(schema, json.RawMessage(b)); err == nil {
			t.Errorf("%s: expected violation", b)
		}
	}
	enum := json.RawMessage(`{"type":"array","items":{"enum":["a",1]},"maxItems":2}`)
	if err := ValidateAgainstSchema(enum, json.RawMessage(`["a",1]`)); err != nil {
		t.Errorf("enum: %v", err)
	}
	for _, b := range []string{`["a","b"]`, `["a",1,1]`} {
		if err := ValidateAgainstSchema(enum, json.RawMessage(b)); !errors.Is(err, ErrSchemaViolation) {
			t.Errorf("%s: expected ErrSchemaViolation, got %v", b, err)
		}
	}
	deep := strings.Repeat(`{"properties":{"a":`, 20) + `{}` + strings.Repeat(`}}`, 20)
	if err := ValidateSchemaDocument(json.RawMessage(deep)); err == nil {
		t.Error("overly nested schema must be rejected")
	}
}

func TestNewFieldsFloor(t *testing.T) {
	for _, r := range []string{">=2.7.0", ">=2.7.0 <3.0.0", "^2.7.0", "~2.7.1", ">2.7.0", "2.7.0", ">=2.7.0 <3.0.0", ">=3.0.0", "2.7.x"} {
		if err := ValidateNewFieldsFloor(r, []string{"providers.ext"}); err != nil {
			t.Errorf("%q should satisfy the floor: %v", r, err)
		}
	}
	for _, r := range []string{"", "*", ">=2.0.0 <3.0.0", ">=2.6.0", "^2.0.0", "^2.6.0", "<3.0.0", ">=1.0.0", ">=2.6.9", "2.6.x", ">=2.7.0 || >=1.0.0"} {
		err := ValidateNewFieldsFloor(r, []string{"providers.ext"})
		if !errors.Is(err, ErrNewFieldsFloor) {
			t.Errorf("%q must be rejected by the floor, got %v", r, err)
		}
	}
	// 没有使用新字段：任何范围（含空）都通过，旧清单零影响。
	for _, r := range []string{"", "*", ">=2.0.0 <3.0.0"} {
		if err := ValidateNewFieldsFloor(r, nil); err != nil {
			t.Errorf("legacy manifest with %q must pass: %v", r, err)
		}
	}
	if err := ValidateNewFieldsFloor("not-a-range", []string{"x"}); err == nil || errors.Is(err, ErrNewFieldsFloor) {
		t.Errorf("an invalid range is reported as such, got %v", err)
	}
}
