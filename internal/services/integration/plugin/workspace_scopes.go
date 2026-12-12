package plugin

import (
	"fmt"
	"sort"
	"strings"
)

// 工作台数据 API（core:workspace@1，EX-10 / EX-11 / EX-31）的 scope 目录。
//
// 本文件只**扩展 scope 目录**，不引入第二套授权体系：
//   - 成员委托使用 delegated_scopes[]（成员 Consent 授予），形如 `workspace.tasks:read`；
//   - 应用服务主体使用 scopes[]（管理员批准）里的「组织级 scope」，形如
//     `app:workspace.tasks.read`；`app:` 前缀只是目录分组，授权仍走 scopes[]。
//
// 批量与删除类 scope 登记为 high_risk（需管理员批准）；组织级 scope 能跨邮箱读写，
// 除组织目录读之外全部视为 high_risk。

// WorkspaceResource 是工作台数据 API 开放的资源。
type WorkspaceResource string

// 开放的工作台资源。
const (
	WorkspaceResourceTasks     WorkspaceResource = "tasks"
	WorkspaceResourceNotes     WorkspaceResource = "notes"
	WorkspaceResourceCalendar  WorkspaceResource = "calendar"
	WorkspaceResourceContacts  WorkspaceResource = "contacts"
	WorkspaceResourceDirectory WorkspaceResource = "directory"
)

const orgScopePrefix = "app:workspace."

// WorkspaceScopeSpec 描述目录中的一个 scope。
type WorkspaceScopeSpec struct {
	Scope    string            `json:"scope"`
	Resource WorkspaceResource `json:"resource"`
	// Action 为 read / write / delete / bulk_write。
	Action string `json:"action"`
	// Org 为 true 表示组织级 scope（仅应用服务主体，只能出现在 scopes[]）。
	Org      bool `json:"org"`
	HighRisk bool `json:"high_risk"`
}

var workspaceScopeCatalog = buildWorkspaceScopeCatalog()

func buildWorkspaceScopeCatalog() map[string]WorkspaceScopeSpec {
	out := make(map[string]WorkspaceScopeSpec)
	add := func(resource WorkspaceResource, action string, memberHigh, orgHigh bool) {
		member := fmt.Sprintf("workspace.%s:%s", resource, action)
		out[member] = WorkspaceScopeSpec{Scope: member, Resource: resource, Action: action, HighRisk: memberHigh}
		org := fmt.Sprintf("%s%s.%s", orgScopePrefix, resource, action)
		out[org] = WorkspaceScopeSpec{Scope: org, Resource: resource, Action: action, Org: true, HighRisk: orgHigh}
	}
	for _, r := range []WorkspaceResource{WorkspaceResourceTasks, WorkspaceResourceNotes, WorkspaceResourceCalendar, WorkspaceResourceContacts} {
		add(r, "read", false, true)
		add(r, "write", false, true)
		add(r, "delete", true, true)
	}
	// 批量写入只对任务与联系人开放（同步 / 导入场景）。
	add(WorkspaceResourceTasks, "bulk_write", true, true)
	add(WorkspaceResourceContacts, "bulk_write", true, true)
	// 组织目录只读，不开放写；组织级读也不属于高风险。
	add(WorkspaceResourceDirectory, "read", false, false)
	return out
}

func init() {
	// 把工作台 scope 的高风险标记并入清单校验使用的 highRiskScopeSet，
	// 使 Manifest.HighRiskScopes 与审批界面对它们的处理和既有高风险 scope 一致。
	for scope, spec := range workspaceScopeCatalog {
		if spec.HighRisk {
			highRiskScopeSet[scope] = struct{}{}
		}
	}
}

// WorkspaceScopeCatalog 返回按 scope 排序的目录副本（供控制台与文档生成使用）。
func WorkspaceScopeCatalog() []WorkspaceScopeSpec {
	out := make([]WorkspaceScopeSpec, 0, len(workspaceScopeCatalog))
	for _, spec := range workspaceScopeCatalog {
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scope < out[j].Scope })
	return out
}

// LookupWorkspaceScope 返回目录中的 scope；未登记时 ok 为 false。
func LookupWorkspaceScope(scope string) (WorkspaceScopeSpec, bool) {
	spec, ok := workspaceScopeCatalog[scope]
	return spec, ok
}

// IsOrgScope 报告 scope 是否为已登记的组织级 scope（应用服务主体使用）。
// 未登记的 `app:workspace.*` 一律返回 false，防止凭空拼出越权 scope。
func IsOrgScope(scope string) bool {
	spec, ok := workspaceScopeCatalog[scope]
	return ok && spec.Org
}

// OrgScopeFor 把成员 scope（如 workspace.tasks:read）映射为对应的组织级 scope。
func OrgScopeFor(memberScope string) (string, bool) {
	spec, ok := workspaceScopeCatalog[memberScope]
	if !ok || spec.Org {
		return "", false
	}
	return fmt.Sprintf("%s%s.%s", orgScopePrefix, spec.Resource, spec.Action), true
}

// isWorkspaceScopeNamespace 报告 scope 是否落在工作台数据 API 的命名空间内。
func isWorkspaceScopeNamespace(scope string) bool {
	return strings.HasPrefix(scope, "workspace.") || strings.HasPrefix(scope, orgScopePrefix)
}

// validateWorkspaceScopes 校验清单中的工作台 scope：
//   - 命名空间内的 scope 必须在目录登记，拒绝拼写错误或凭空构造的 scope；
//   - 组织级 scope 只能出现在 scopes[]，不得作为成员可授予的 delegated_scopes[]；
//   - 成员 scope 是否同时出现在 scopes[] 不在此处强制：Provider 契约等既有用法允许只声明
//     delegated_scopes[]；数据 API 在运行时要求「管理员批准（scopes[]）∩ 成员授予」，缺一不可。
func validateWorkspaceScopes(scopes, delegated []string) error {
	for _, s := range scopes {
		if isWorkspaceScopeNamespace(s) {
			if _, ok := workspaceScopeCatalog[s]; !ok {
				return fmt.Errorf("%w: unknown workspace scope %q", ErrInvalidManifest, s)
			}
		}
	}
	for _, s := range delegated {
		if !isWorkspaceScopeNamespace(s) {
			continue
		}
		spec, ok := workspaceScopeCatalog[s]
		if !ok {
			return fmt.Errorf("%w: unknown workspace delegated_scope %q", ErrInvalidManifest, s)
		}
		if spec.Org {
			return fmt.Errorf("%w: organization scope %q cannot be a delegated_scope", ErrInvalidManifest, s)
		}
	}
	return nil
}
