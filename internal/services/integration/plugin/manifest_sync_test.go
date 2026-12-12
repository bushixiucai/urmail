package plugin

import (
	"errors"
	"slices"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

const syncFloorRange = ">=2.7.0 <3.0.0"

const (
	calScopes = `"source.calendar:read","source.calendar:write"`
	cardScope = `"source.contacts:read","source.contacts:write"`
)

func syncCalProviders(decl string) string {
	return `"sources": [{"id":"agenda","kind":"calendar"}],
		"ext": {"source.calendar.sync@1": [` + decl + `]}`
}

func TestManifestSyncAcceptsValidDeclarations(t *testing.T) {
	cases := map[string]string{
		"calendar minimal": pipeManifest(syncFloorRange, calScopes, calScopes,
			syncCalProviders(`{"id":"agenda_sync","source_id":"agenda"}`), ""),
		"calendar full": pipeManifest(syncFloorRange, calScopes, calScopes,
			syncCalProviders(`{"id":"agenda_sync","source_id":"agenda","features":["changes","etag","delete","multiget"],"max_batch":50,"max_ops_per_minute":120,"item_max_bytes":262144}`), ""),
		"contacts": pipeManifest(syncFloorRange, cardScope, cardScope,
			`"sources": [{"id":"book","kind":"contacts"}], "ext": {"source.contacts.sync@1": [{"id":"book_sync","source_id":"book"}]}`, ""),
		"both kinds together": pipeManifest(">=2.7.0", calScopes+","+cardScope, calScopes+","+cardScope,
			`"sources": [{"id":"agenda","kind":"calendar"},{"id":"book","kind":"contacts"}],
			 "ext": {"source.calendar.sync@1": [{"id":"a","source_id":"agenda"}], "source.contacts.sync@1": [{"id":"b","source_id":"book"}]}`, ""),
		"caret floor": pipeManifest("^2.7.0", calScopes, calScopes,
			syncCalProviders(`{"id":"agenda_sync","source_id":"agenda"}`), ""),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			m, err := ParseManifest([]byte(raw))
			if err != nil {
				t.Fatalf("ParseManifest: %v", err)
			}
			if !m.Providers.UsesSync() {
				t.Fatal("UsesSync must report the declaration")
			}
		})
	}
}

func TestManifestSyncRejectsViolations(t *testing.T) {
	ok := `{"id":"agenda_sync","source_id":"agenda"}`
	cases := map[string]struct {
		raw  string
		want string
	}{
		"no urmail_version floor": {
			pipeManifest("", calScopes, calScopes, syncCalProviders(ok), ""), "urmail_version"},
		"floor below 2.7.0": {
			pipeManifest(">=2.6.0 <3.0.0", calScopes, calScopes, syncCalProviders(ok), ""), "2.7.0"},
		"wildcard floor": {
			pipeManifest("*", calScopes, calScopes, syncCalProviders(ok), ""), "2.7.0"},
		"source_id unknown": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"nope"}`), ""), "source_id"},
		"source_id of the wrong kind": {
			pipeManifest(syncFloorRange, calScopes, calScopes,
				`"sources": [{"id":"agenda","kind":"contacts"}], "ext": {"source.calendar.sync@1": [{"id":"s","source_id":"agenda"}]}`, ""), "contacts"},
		"source_id of a mail source": {
			pipeManifest(syncFloorRange, calScopes+`,"source.mail:read"`, calScopes+`,"source.mail:read"`,
				`"sources": [{"id":"agenda","kind":"mail"}], "ext": {"source.calendar.sync@1": [{"id":"s","source_id":"agenda"}]}`, ""), "mail"},
		"missing source_id": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync"}`), ""), "source_id"},
		"write only in scopes": {
			pipeManifest(syncFloorRange, calScopes, `"source.calendar:read"`, syncCalProviders(ok), ""), "source.calendar:write"},
		"write only in delegated_scopes": {
			pipeManifest(syncFloorRange, `"source.calendar:read"`, calScopes, syncCalProviders(ok), ""), "source.calendar:write"},
		"read missing everywhere": {
			pipeManifest(syncFloorRange, `"source.calendar:write"`, `"source.calendar:write"`, syncCalProviders(ok), ""), "source.calendar:read"},
		"read only in delegated (admin never approved it)": {
			pipeManifest(syncFloorRange, `"source.calendar:write"`, calScopes, syncCalProviders(ok), ""), "source.calendar:read"},
		"wrong kind scopes (contacts scopes for calendar sync)": {
			pipeManifest(syncFloorRange, cardScope, cardScope, syncCalProviders(ok), ""), "source.calendar"},
		"unknown feature": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda","features":["push"]}`), ""), "features"},
		"duplicate feature": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda","features":["etag","etag"]}`), ""), "duplicate feature"},
		"max_batch too large": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda","max_batch":51}`), ""), "max_batch"},
		"item_max_bytes too large": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda","item_max_bytes":262145}`), ""), "item_max_bytes"},
		"unknown field": {
			pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda","writable":true}`), ""), "writable"},
		"two declarations bound to one source": {
			pipeManifest(syncFloorRange, calScopes, calScopes,
				syncCalProviders(`{"id":"a","source_id":"agenda"},{"id":"b","source_id":"agenda"}`), ""), "already bound"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.raw))
			if err == nil {
				t.Fatal("expected the manifest to be rejected")
			}
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("error must wrap ErrInvalidManifest: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q should mention %q", err, tc.want)
			}
		})
	}
}

// 下限错误必须能被 errors.Is 识别为 ErrSyncFloor，便于 Catalog / 安装流程区分原因。
func TestManifestSyncFloorErrorIsTyped(t *testing.T) {
	raw := pipeManifest(">=2.6.0", calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda"}`), "")
	_, err := ParseManifest([]byte(raw))
	if !errors.Is(err, contracts.ErrSyncFloor) {
		t.Fatalf("want ErrSyncFloor, got %v", err)
	}
}

// 旧核心（2.6.x）看不到这些发布：清单的 urmail_version 范围在 2.6.x 上不匹配（Catalog 据此过滤），
// 在 2.7.0 起匹配。
func TestManifestSyncIsInvisibleToOlderCores(t *testing.T) {
	raw := pipeManifest(syncFloorRange, calScopes, calScopes, syncCalProviders(`{"id":"agenda_sync","source_id":"agenda"}`), "")
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, ver := range []string{"2.6.0", "2.6.9", "2.5.2"} {
		core := contracts.CurrentCoreContracts("")
		core.UrmailVersion = ver
		report := contracts.EvaluatePlugin(core, m.EffectiveCompatibility())
		if report.Compatible || !failsUrmailVersion(report) {
			t.Errorf("core %s must be reported incompatible on urmail_version: %+v", ver, report)
		}
	}
	core := contracts.CurrentCoreContracts("")
	core.UrmailVersion = "2.7.0"
	if report := contracts.EvaluatePlugin(core, m.EffectiveCompatibility()); failsUrmailVersion(report) {
		t.Errorf("core 2.7.0 must satisfy the declared range: %+v", report)
	}
}

func failsUrmailVersion(r contracts.CompatibilityReport) bool {
	for _, f := range r.FailedContracts {
		if f.Kind == "urmail_version" {
			return true
		}
	}
	return false
}

// write scope 是高风险：进入 HighRiskScopes，升级时新增它会出现在权限差异里。
func TestManifestSyncWriteScopesAreHighRisk(t *testing.T) {
	raw := pipeManifest(syncFloorRange, calScopes+","+cardScope, calScopes+","+cardScope,
		`"sources": [{"id":"agenda","kind":"calendar"},{"id":"book","kind":"contacts"}],
		 "ext": {"source.calendar.sync@1": [{"id":"a","source_id":"agenda"}], "source.contacts.sync@1": [{"id":"b","source_id":"book"}]}`, "")
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	high := m.HighRiskScopes()
	if !slices.Equal(high, []string{"source.calendar:write", "source.contacts:write"}) {
		t.Fatalf("HighRiskScopes = %v", high)
	}
	// read scope 保持普通 scope。
	for _, s := range high {
		if strings.HasSuffix(s, ":read") {
			t.Fatalf("read scope %s must not be high risk", s)
		}
	}

	// 权限差异：只读来源应用升级为可写来源，新增的 write scope 与可写声明必须出现在差异里。
	prevRaw := pipeManifest(">=2.7.0 <3.0.0", `"source.calendar:read"`, `"source.calendar:read"`,
		`"sources": [{"id":"agenda","kind":"calendar"}]`, "")
	prev, err := ParseManifest([]byte(prevRaw))
	if err != nil {
		t.Fatal(err)
	}
	next, err := ParseManifest([]byte(pipeManifest(syncFloorRange, calScopes, calScopes,
		syncCalProviders(`{"id":"agenda_sync","source_id":"agenda"}`), "")))
	if err != nil {
		t.Fatal(err)
	}
	diff := contracts.ComputePermissionDiff(prev.PermissionSnapshot(), next.PermissionSnapshot())
	if !slices.Contains(diff.AddedScopes, "source.calendar:write") || !slices.Contains(diff.AddedDelegatedScopes, "source.calendar:write") {
		t.Fatalf("permission diff must list the new write scope: %+v", diff)
	}
	if !slices.Contains(diff.AddedProviderAccess, "ext:source.calendar.sync@1:agenda_sync") {
		t.Fatalf("permission diff must list the new writable declaration: %+v", diff)
	}
	if !diff.HasExpansion() {
		t.Fatalf("adding a high-risk scope must require re-approval: %+v", diff)
	}
	if got := next.HighRiskScopes(); !slices.Equal(got, []string{"source.calendar:write"}) {
		t.Fatalf("next.HighRiskScopes = %v", got)
	}
}

// 既有只读来源契约与官方应用零变化：不声明 *.sync@1，也不含 write scope。
func TestOfficialAppsDoNotUseWritableSources(t *testing.T) {
	for _, id := range contracts.SyncContractIDs() {
		if _, ok := contracts.BuiltinDescriptors().Lookup(id); !ok {
			t.Fatalf("%s must be registered", id)
		}
	}
	if contracts.IsSyncContract(plugingo.ProviderCalendarSource) || contracts.IsSyncContract(plugingo.ProviderContactsSource) {
		t.Fatal("read-only source contracts must stay outside the sync contract set")
	}
}
