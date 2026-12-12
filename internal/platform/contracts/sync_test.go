package contracts

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func TestSyncFrozenValues(t *testing.T) {
	if SyncMinCoreVersion != "2.7.0" {
		t.Fatalf("SyncMinCoreVersion = %q, frozen at 2.7.0", SyncMinCoreVersion)
	}
	if !slices.Equal(SyncContractIDs(), []string{"source.calendar.sync@1", "source.contacts.sync@1"}) {
		t.Fatalf("SyncContractIDs = %v", SyncContractIDs())
	}
	if SyncExport != "on_source_sync" {
		t.Fatalf("export = %q", SyncExport)
	}
}

func TestSyncDescriptorsAreValid(t *testing.T) {
	want := map[string]struct{ kind, scope string }{
		plugingo.ProviderCalendarSync: {"calendar", "source.calendar:write"},
		plugingo.ProviderContactsSync: {"contacts", "source.contacts:write"},
	}
	for _, d := range syncDescriptors() {
		if err := d.Validate(); err != nil {
			t.Fatalf("%s: %v", d.ID, err)
		}
		got, ok := BuiltinDescriptors().Lookup(d.ID)
		if !ok || got.Builtin {
			t.Fatalf("%s must be registered as a non-builtin overlay descriptor", d.ID)
		}
		w := want[d.ID]
		if got.Mode != ContractModeCallable || got.Export != "on_source_sync" || got.TimeoutMS != 20000 ||
			got.Status != StateActive || !slices.Equal(got.Scopes, []string{w.scope}) {
			t.Fatalf("%s descriptor: %+v", d.ID, got)
		}
		if BuiltinDescriptors().Timeout(d.ID) != 20*time.Second || BuiltinDescriptors().Export(d.ID) != "on_source_sync" {
			t.Fatalf("%s export / timeout not honored by the set", d.ID)
		}
		if kind, ok := SyncContractKind(d.ID); !ok || kind != w.kind {
			t.Fatalf("SyncContractKind(%s) = %q, %v", d.ID, kind, ok)
		}
		if byKind, ok := SyncDescriptor(w.kind); !ok || byKind.ID != d.ID {
			t.Fatalf("SyncDescriptor(%s) = %+v, %v", w.kind, byKind, ok)
		}
	}
	if _, ok := SyncContractKind(plugingo.ProviderCalendarSource); ok {
		t.Fatal("read-only source contracts are not sync contracts")
	}
	if _, ok := SyncDescriptor("mail"); ok {
		t.Fatal("mail has no writable source contract")
	}
}

// 描述符的 scope 是 write scope（天然「声明即申请」）：缺它的声明被通用校验拒绝。
func TestSyncDeclSchema(t *testing.T) {
	for _, id := range SyncContractIDs() {
		d, _ := BuiltinDescriptors().Lookup(id)
		good := []string{
			`{"id":"agenda_sync","source_id":"agenda"}`,
			`{"id":"a","source_id":"my.source-1","features":["changes","etag","delete","multiget"],"max_batch":50,"max_ops_per_minute":120,"item_max_bytes":262144}`,
			`{"id":"a","source_id":"x","features":[]}`,
		}
		bad := map[string]string{
			"no id":                   `{"source_id":"agenda"}`,
			"no source_id":            `{"id":"agenda_sync"}`,
			"bad id":                  `{"id":"Agenda","source_id":"agenda"}`,
			"empty source_id":         `{"id":"a","source_id":""}`,
			"source_id bad chars":     `{"id":"a","source_id":"a b"}`,
			"source_id too long":      `{"id":"a","source_id":"` + strings.Repeat("x", 97) + `"}`,
			"unknown feature":         `{"id":"a","source_id":"x","features":["push"]}`,
			"too many features":       `{"id":"a","source_id":"x","features":["changes","etag","delete","multiget","changes"]}`,
			"max_batch 0":             `{"id":"a","source_id":"x","max_batch":0}`,
			"max_batch 51":            `{"id":"a","source_id":"x","max_batch":51}`,
			"max_ops 0":               `{"id":"a","source_id":"x","max_ops_per_minute":0}`,
			"max_ops 601":             `{"id":"a","source_id":"x","max_ops_per_minute":601}`,
			"item_max_bytes 262145":   `{"id":"a","source_id":"x","item_max_bytes":262145}`,
			"item_max_bytes 0":        `{"id":"a","source_id":"x","item_max_bytes":0}`,
			"unknown field":           `{"id":"a","source_id":"x","writable":true}`,
			"endpoint is not allowed": `{"id":"a","source_id":"x","endpoint":"https://x.example"}`,
		}
		for _, g := range good {
			if err := ValidateAgainstSchema(d.DeclarationSchema, json.RawMessage(g)); err != nil {
				t.Errorf("%s good %s: %v", id, g, err)
			}
		}
		for name, b := range bad {
			if err := ValidateAgainstSchema(d.DeclarationSchema, json.RawMessage(b)); err == nil {
				t.Errorf("%s bad (%s) accepted: %s", id, name, b)
			}
		}
	}
	if SyncMaxBatch != 50 || SyncMaxItemBytes != 262144 || SyncMaxOpsPerMinute != 600 {
		t.Fatal("schema limits drifted from the constants")
	}
}

func TestValidateSyncFloor(t *testing.T) {
	used := []string{"providers.ext source.calendar.sync@1"}
	for _, tc := range []struct {
		rng  string
		used []string
		ok   bool
	}{
		{"", nil, true},
		{">=2.0.0", nil, true},
		{"", used, false},
		{"   ", used, false},
		{">=2.6.0", used, false},
		{">=2.6.0 <3.0.0", used, false},
		{"^2.6.0", used, false},
		{"*", used, false},
		{">=2.7.0", used, true},
		{">=2.7.0 <3.0.0", used, true},
		{"^2.7.0", used, true},
		{"~2.7.0", used, true},
		{">=2.13.0", used, true},
		{">=3.0.0", used, true},
		{"not a range", used, false},
	} {
		err := ValidateSyncFloor(tc.rng, tc.used)
		if tc.ok != (err == nil) {
			t.Errorf("%q used=%v: err=%v", tc.rng, tc.used, err)
		}
		if err != nil && !errors.Is(err, ErrSyncFloor) && !strings.Contains(err.Error(), "compatibility") {
			t.Errorf("%q: unexpected error type %v", tc.rng, err)
		}
		if err != nil && errors.Is(err, ErrSyncFloor) && !strings.Contains(err.Error(), SyncMinCoreVersion) {
			t.Errorf("%q: floor error should name %s: %v", tc.rng, SyncMinCoreVersion, err)
		}
	}
	// 发版统一后 Sync/Pipeline/Remote 下限同为 2.7.0；低于 2.7.0 的范围仍被拒。
	if err := ValidatePipelineFloor(">=2.7.0", used); err != nil {
		t.Fatalf("pipeline floor sanity: %v", err)
	}
	if err := ValidateSyncFloor(">=2.6.0", used); !errors.Is(err, ErrSyncFloor) {
		t.Fatalf("2.6.0 floor must not satisfy the sync floor: %v", err)
	}
}

func TestProvidersSyncDecls(t *testing.T) {
	p := Providers{Ext: map[string][]json.RawMessage{
		plugingo.ProviderCalendarSync: {
			json.RawMessage(`{"id":"a","source_id":"agenda","features":["changes","etag"],"max_batch":20}`),
			json.RawMessage(`{"nope":true}`), // 无 id：被跳过
		},
	}}
	decls := p.SyncDecls(plugingo.ProviderCalendarSync)
	if len(decls) != 1 || decls[0].SourceID != "agenda" || decls[0].MaxBatch != 20 || !slices.Equal(decls[0].Features, []string{"changes", "etag"}) {
		t.Fatalf("SyncDecls = %+v", decls)
	}
	if got := p.SyncDecls(plugingo.ProviderContactsSync); len(got) != 0 {
		t.Fatalf("contacts decls = %+v", got)
	}
	if got := p.SyncDecls(plugingo.ProviderCalendarSource); got != nil {
		t.Fatalf("non-sync contract must yield nil, got %+v", got)
	}
	if !p.UsesSync() || (Providers{}).UsesSync() {
		t.Fatal("UsesSync")
	}
	if !slices.Equal(BuiltinDescriptors().CallableContracts(p), []string{plugingo.ProviderCalendarSync}) {
		t.Fatalf("CallableContracts = %v", BuiltinDescriptors().CallableContracts(p))
	}
	if !BuiltinDescriptors().Declares(p, plugingo.ProviderCalendarSync, "a") {
		t.Fatal("Declares must match the sync declaration id")
	}
}

// 可写来源契约不得改变既有来源契约与内建描述符（SY-04：@1 只读契约冻结）。
func TestSyncDoesNotTouchReadOnlySourceContracts(t *testing.T) {
	for _, id := range []string{plugingo.ProviderCalendarSource, plugingo.ProviderContactsSource} {
		d, ok := BuiltinDescriptors().Lookup(id)
		if !ok || !d.Builtin || d.Export != "on_source" || len(d.Scopes) != 1 || !strings.HasSuffix(d.Scopes[0], ":read") {
			t.Fatalf("%s changed: %+v", id, d)
		}
	}
}

// syncAccess 把一组可写来源声明渲染成 AccessEntries，供权限差异测试使用。
func syncAccess(t *testing.T, contract string, decls ...string) []string {
	t.Helper()
	raws := make([]json.RawMessage, 0, len(decls))
	for _, d := range decls {
		raws = append(raws, json.RawMessage(d))
	}
	return (&Providers{Ext: map[string][]json.RawMessage{contract: raws}}).AccessEntries(nil)
}

func syncDiff(oldEntries, newEntries []string) PermissionDiff {
	return ComputePermissionDiff(
		PermissionSnapshot{ProviderAccess: oldEntries},
		PermissionSnapshot{ProviderAccess: newEntries},
	)
}

func TestSyncAccessEntriesShape(t *testing.T) {
	got := syncAccess(t, plugingo.ProviderCalendarSync,
		`{"id":"cal","source_id":"team:main/2","features":["etag","delete","etag"],"max_ops_per_minute":30}`)
	for _, want := range []string{
		"ext:source.calendar.sync@1:cal",
		"sync:source.calendar.sync@1:team%3Amain%2F2",
		"sync:source.calendar.sync@1:team%3Amain%2F2:feature:delete",
		"sync:source.calendar.sync@1:team%3Amain%2F2:feature:etag",
		"sync:source.calendar.sync@1:team%3Amain%2F2:ops>=10",
		"sync:source.calendar.sync@1:team%3Amain%2F2:ops>=30",
		"sync:source.calendar.sync@1:team%3Amain%2F2:batch>=50",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("missing entry %q in %v", want, got)
		}
	}
	if slices.Contains(got, "sync:source.calendar.sync@1:team%3Amain%2F2:ops>=60") {
		t.Errorf("ops ladder must stop at the declared band: %v", got)
	}
	// 省略额度与显式写宿主默认值等价（不应产生差异）。
	implicit := syncAccess(t, plugingo.ProviderContactsSync, `{"id":"b","source_id":"book"}`)
	explicit := syncAccess(t, plugingo.ProviderContactsSync,
		`{"id":"b","source_id":"book","max_batch":50,"max_ops_per_minute":120,"item_max_bytes":262144}`)
	if !slices.Equal(implicit, explicit) {
		t.Errorf("defaults must equal explicit defaults:\n%v\n%v", implicit, explicit)
	}
	// 无法解析（缺 source_id）的声明回落到通用 ext 条目，不会被静默忽略。
	bad := syncAccess(t, plugingo.ProviderCalendarSync, `{"id":"cal"}`)
	if len(bad) != 1 || bad[0] != "ext:source.calendar.sync@1:cal" {
		t.Errorf("fallback entries = %v", bad)
	}
}

func TestSyncPermissionDiff(t *testing.T) {
	const c = plugingo.ProviderCalendarSync
	base := syncAccess(t, c, `{"id":"cal","source_id":"work","features":["changes","etag"]}`)
	cases := []struct {
		name      string
		next      []string
		expansion bool
		wantAdded string // 必须出现在 AddedProviderAccess 中
	}{
		{"no change (reordered features)",
			syncAccess(t, c, `{"id":"cal","source_id":"work","features":["etag","changes"]}`), false, ""},
		{"source_id repointed to another source",
			syncAccess(t, c, `{"id":"cal","source_id":"personal","features":["changes","etag"]}`), true, "sync:" + c + ":personal"},
		{"feature added (delete = remote deletion)",
			syncAccess(t, c, `{"id":"cal","source_id":"work","features":["changes","etag","delete"]}`), true, "sync:" + c + ":work:feature:delete"},
		{"max_ops above core cap (same band as default)",
			syncAccess(t, c, `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":600}`), false, ""},
		{"new declaration for another source",
			append(slices.Clone(base), syncAccess(t, c, `{"id":"cal2","source_id":"extra"}`)...), true, "sync:" + c + ":extra"},
		{"declaration id renamed",
			syncAccess(t, c, `{"id":"cal_v2","source_id":"work","features":["changes","etag"]}`), true, "ext:" + c + ":cal_v2"},
		{"features narrowed",
			syncAccess(t, c, `{"id":"cal","source_id":"work","features":["changes"]}`), false, ""},
		{"declaration removed", nil, false, ""},
	}
	// 额度提升的各档位用例见 TestSyncPermissionDiffLimitLadders。
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diff := syncDiff(base, tc.next)
			if diff.HasExpansion() != tc.expansion {
				t.Fatalf("HasExpansion = %v, want %v: %+v", diff.HasExpansion(), tc.expansion, diff)
			}
			if tc.wantAdded != "" && !slices.Contains(diff.AddedProviderAccess, tc.wantAdded) {
				t.Fatalf("AddedProviderAccess %v must contain %q", diff.AddedProviderAccess, tc.wantAdded)
			}
		})
	}
}

func TestSyncPermissionDiffLimitLadders(t *testing.T) {
	const c = plugingo.ProviderContactsSync
	decl := func(extra string) []string {
		return syncAccess(t, c, `{"id":"b","source_id":"book"`+extra+`}`)
	}
	low := decl(`,"max_ops_per_minute":10,"max_batch":5,"item_max_bytes":4096`)
	def := decl(``)
	for name, tc := range map[string]struct {
		from, to  []string
		expansion bool
	}{
		"ops raised to default band":     {low, def, true},
		"ops lowered from default":       {def, low, false},
		"ops raised across bands":        {decl(`,"max_ops_per_minute":30`), decl(`,"max_ops_per_minute":60`), true},
		"ops tweaked inside one band":    {decl(`,"max_ops_per_minute":70`), decl(`,"max_ops_per_minute":110`), false},
		"ops above the core cap is same": {def, decl(`,"max_ops_per_minute":600`), false},
		"batch raised":                   {decl(`,"max_batch":10`), decl(`,"max_batch":11`), true},
		"batch lowered":                  {decl(`,"max_batch":11`), decl(`,"max_batch":10`), false},
		"item_max_bytes raised":          {decl(`,"item_max_bytes":65536`), decl(`,"item_max_bytes":262144`), true},
		"item_max_bytes lowered":         {decl(`,"item_max_bytes":262144`), decl(`,"item_max_bytes":65536`), false},
		"unchanged":                      {def, decl(`,"max_batch":50`), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := syncDiff(tc.from, tc.to).HasExpansion(); got != tc.expansion {
				t.Fatalf("HasExpansion = %v, want %v", got, tc.expansion)
			}
		})
	}
}

// 没有可写来源声明的应用，AccessEntries 与引入本逻辑前字节级相同（官方应用快照 / golden 不受影响）。
func TestSyncAccessEntriesDoNotTouchOtherExt(t *testing.T) {
	got := (&Providers{Ext: map[string][]json.RawMessage{
		"contact.card@1": {json.RawMessage(`{"id":"card"}`)},
	}}).AccessEntries(nil)
	if !slices.Equal(got, []string{"ext:contact.card@1:card"}) {
		t.Fatalf("entries = %v", got)
	}
}
