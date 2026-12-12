package plugin

import (
	"fmt"
	"slices"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// M5 可写来源契约（source.calendar.sync@1 / source.contacts.sync@1）对清单的静态约束（设计文档 §11.2）。
// 通用部分（契约已注册、write scope 已声明、声明符合 declaration_schema）由 validateProviderExt 完成；
// 这里补充描述符 schema 表达不了的跨字段规则：urmail_version 下限、source_id 交叉引用、read + write 双 scope。

func init() {
	// 可写来源 scope 是高风险：升级时新增它们会出现在权限差异里并要求重新批准（与 workspace_scopes.go 同做法，
	// 并入清单校验使用的 highRiskScopeSet，使 Manifest.HighRiskScopes 与审批界面一致）。
	highRiskScopeSet[contracts.ScopeSourceCalendarWrite] = struct{}{}
	highRiskScopeSet[contracts.ScopeSourceContactsWrite] = struct{}{}
}

// validateSyncDecls 校验 providers.ext[contract] 的可写来源声明；contract 必须是 contracts.SyncContractIDs 之一。
func validateSyncDecls(m *Manifest, contract string) error {
	kind, ok := contracts.SyncContractKind(contract)
	if !ok {
		return nil
	}
	urmailRange := ""
	if m.Compatibility != nil {
		urmailRange = m.Compatibility.UrmailVersion
	}
	if err := contracts.ValidateSyncFloor(urmailRange, []string{"providers.ext " + contract}); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	// 声明可写来源必须同时在 scopes[]（管理员批准）与 delegated_scopes[]（成员同意）里声明 read 与 write：
	// 只读镜像（read）是写回的前提，write 是高风险 scope。
	for _, scope := range []string{"source." + kind + ":read", "source." + kind + ":write"} {
		if !slices.Contains(m.Scopes, scope) || !slices.Contains(m.DelegatedScopes, scope) {
			return fmt.Errorf("%w: providers.ext[%q] requires %q in both scopes (admin approval) and delegated_scopes (member consent)",
				ErrInvalidManifest, contract, scope)
		}
	}
	var sources map[string]string // source id → kind
	if m.Providers != nil {
		sources = make(map[string]string, len(m.Providers.Sources))
		for _, s := range m.Providers.Sources {
			sources[s.ID] = s.Kind
		}
	}
	bound := make(map[string]string)
	for i, d := range m.Providers.SyncDecls(contract) {
		prefix := fmt.Sprintf("providers.ext[%q][%d] (%s)", contract, i, d.ID)
		srcKind, found := sources[d.SourceID]
		switch {
		case !found:
			return fmt.Errorf("%w: %s: source_id %q does not reference a providers.sources entry of this manifest", ErrInvalidManifest, prefix, d.SourceID)
		case srcKind != kind:
			return fmt.Errorf("%w: %s: source_id %q is a %q source but the contract %s is for %q sources",
				ErrInvalidManifest, prefix, d.SourceID, srcKind, contract, kind)
		}
		// 一个来源只能绑定一个可写声明：引擎按（应用, 来源）打开适配器，重复绑定会产生歧义。
		if other, dup := bound[d.SourceID]; dup {
			return fmt.Errorf("%w: %s: source_id %q is already bound by %q", ErrInvalidManifest, prefix, d.SourceID, other)
		}
		bound[d.SourceID] = d.ID
		seen := make(map[string]struct{}, len(d.Features))
		for _, f := range d.Features {
			if _, dup := seen[f]; dup {
				return fmt.Errorf("%w: %s: duplicate feature %q", ErrInvalidManifest, prefix, f)
			}
			seen[f] = struct{}{}
		}
	}
	return nil
}

// SyncDecls 返回清单对某个可写来源契约（contracts.SyncContractIDs 之一）的声明，供安装、启用与同步引擎读取。
func (m Manifest) SyncDecls(contract string) []plugingo.SourceSyncDecl {
	if m.Providers == nil {
		return nil
	}
	return m.Providers.SyncDecls(contract)
}
