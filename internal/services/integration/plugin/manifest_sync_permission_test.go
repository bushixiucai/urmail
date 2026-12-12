package plugin

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// 可写来源声明的权限快照 / 差异（SY-04 安全绑定）：同一 id 的声明改指 source_id、增 features、
// 提升额度、新增声明都必须算作权限扩大；纯收窄 / 无变化不要求重新批准。

func syncTestManifest(t *testing.T, sourcesJSON, declsJSON string) Manifest {
	t.Helper()
	raw := pipeManifest(syncFloorRange, calScopes, calScopes,
		fmt.Sprintf(`"sources": [%s], "ext": {"source.calendar.sync@1": [%s]}`, sourcesJSON, declsJSON), "")
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	return m
}

const twoCalSources = `{"id":"work","kind":"calendar"},{"id":"personal","kind":"calendar"}`

func TestManifestSyncPermissionDiff(t *testing.T) {
	prev := syncTestManifest(t, twoCalSources, `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":60}`)
	cases := []struct {
		name      string
		decl      string
		expansion bool
		added     string
	}{
		{"unchanged", `{"id":"cal","source_id":"work","features":["etag","changes"],"max_ops_per_minute":60}`, false, ""},
		{"source_id repointed", `{"id":"cal","source_id":"personal","features":["changes","etag"],"max_ops_per_minute":60}`, true,
			"sync:source.calendar.sync@1:personal"},
		{"feature added", `{"id":"cal","source_id":"work","features":["changes","etag","delete"],"max_ops_per_minute":60}`, true,
			"sync:source.calendar.sync@1:work:feature:delete"},
		{"max_ops raised", `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":120}`, true,
			"sync:source.calendar.sync@1:work:ops>=120"},
		{"features narrowed", `{"id":"cal","source_id":"work","features":["changes"],"max_ops_per_minute":60}`, false, ""},
		{"max_ops lowered", `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":10}`, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := syncTestManifest(t, twoCalSources, tc.decl)
			diff := contracts.ComputePermissionDiff(prev.PermissionSnapshot(), next.PermissionSnapshot())
			if diff.HasExpansion() != tc.expansion {
				t.Fatalf("HasExpansion = %v, want %v: %+v", diff.HasExpansion(), tc.expansion, diff)
			}
			if tc.added != "" && !slices.Contains(diff.AddedProviderAccess, tc.added) {
				t.Fatalf("AddedProviderAccess %v must contain %q", diff.AddedProviderAccess, tc.added)
			}
		})
	}

	// 新增第二条声明（绑定另一个来源）。
	both := syncTestManifest(t, twoCalSources,
		`{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":60},{"id":"cal2","source_id":"personal"}`)
	diff := contracts.ComputePermissionDiff(prev.PermissionSnapshot(), both.PermissionSnapshot())
	if !diff.HasExpansion() || !slices.Contains(diff.AddedProviderAccess, "sync:source.calendar.sync@1:personal") {
		t.Fatalf("a new sync declaration must be an expansion: %+v", diff)
	}
	// 反向：删掉第二条声明是收窄。
	if d := contracts.ComputePermissionDiff(both.PermissionSnapshot(), prev.PermissionSnapshot()); d.HasExpansion() {
		t.Fatalf("removing a declaration must not require re-approval: %+v", d)
	}
}

// 没有可写来源声明的清单，快照里不出现任何 sync: 条目（官方应用快照 / golden 不变）。
func TestManifestWithoutSyncHasNoSyncSnapshotEntries(t *testing.T) {
	raw := pipeManifest(">=2.7.0 <3.0.0", `"source.calendar:read"`, `"source.calendar:read"`,
		`"sources": [{"id":"agenda","kind":"calendar"}]`, "")
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range m.PermissionSnapshot().ProviderAccess {
		if len(e) >= 5 && e[:5] == "sync:" {
			t.Fatalf("unexpected sync entry %q", e)
		}
	}
}

// 走 Service 的升级：已启用且已批准的应用，把 source_id 改指到另一个来源或增加 features / 提升额度，
// 新版本只会暂存（pending_reapproval），运行版本不变；纯收窄的升级则在已批准范围内直接生效。
func TestSyncUpgradeRequiresReapprovalViaService(t *testing.T) {
	ctx := context.Background()
	pack := func(version, decl string) []byte {
		return packV3TestArchive(t, fmt.Sprintf(`{"schema_version": 5,
			"id": "cal-sync", "version": %q,
			"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "host_api": "^1.0.0", "urmail_version": %q},
			"scopes": [%s], "delegated_scopes": [%s],
			"providers": {"sources": [%s], "ext": {"source.calendar.sync@1": [%s]}},
			"config_schema": {"type": "object"}
		}`, version, syncFloorRange, calScopes, calScopes, twoCalSources, decl))
	}
	// 每个子用例从同一个「已安装、已启用、已批准」的 v1 起步。
	setup := func(t *testing.T) *Service {
		t.Helper()
		svc, err := NewService(newMemoryStore(), &fakeBinder{})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		svc.SetCoreVersion("2.7.0")
		v1 := pack("1.0.0", `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":60}`)
		if _, err := svc.InstallPackage(ctx, v1, true); err != nil {
			t.Fatalf("InstallPackage v1: %v", err)
		}
		if _, err := svc.EnablePlugin(ctx, "cal-sync", []string{"source.calendar:read", "source.calendar:write"}, nil); err != nil {
			t.Fatalf("EnablePlugin: %v", err)
		}
		return svc
	}

	expand := map[string]string{
		"repointed source_id": `{"id":"cal","source_id":"personal","features":["changes","etag"],"max_ops_per_minute":60}`,
		"feature added":       `{"id":"cal","source_id":"work","features":["changes","etag","delete"],"max_ops_per_minute":60}`,
		"max_ops raised":      `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":120}`,
	}
	for name, decl := range expand {
		t.Run(name, func(t *testing.T) {
			svc := setup(t)
			if _, err := svc.InstallPackage(ctx, pack("2.0.0", decl), true); err != nil {
				t.Fatalf("InstallPackage: %v", err)
			}
			p, _ := svc.GetPlugin(ctx, "cal-sync")
			if p.Status != StatusPendingReapproval {
				t.Fatalf("status = %s, want pending_reapproval", p.Status)
			}
			if p.ActiveVersion != "1.0.0" || p.Version != "2.0.0" || !p.Enabled {
				t.Fatalf("expanded package must stay staged: active=%s available=%s enabled=%v", p.ActiveVersion, p.Version, p.Enabled)
			}
			if p.PendingPermissionDiff == nil || len(p.PendingPermissionDiff.AddedProviderAccess) == 0 {
				t.Fatalf("pending diff must list the added provider access: %+v", p.PendingPermissionDiff)
			}
		})
	}

	narrow := map[string]string{
		"features narrowed": `{"id":"cal","source_id":"work","features":["changes"],"max_ops_per_minute":60}`,
		"max_ops lowered":   `{"id":"cal","source_id":"work","features":["changes","etag"],"max_ops_per_minute":10}`,
	}
	for name, decl := range narrow {
		t.Run(name, func(t *testing.T) {
			svc := setup(t)
			if _, err := svc.InstallPackage(ctx, pack("1.1.0", decl), true); err != nil {
				t.Fatalf("InstallPackage: %v", err)
			}
			p, _ := svc.GetPlugin(ctx, "cal-sync")
			if p.Status == StatusPendingReapproval || p.ActiveVersion != "1.1.0" {
				t.Fatalf("narrowing must not require re-approval: status=%s active=%s", p.Status, p.ActiveVersion)
			}
		})
	}
}
