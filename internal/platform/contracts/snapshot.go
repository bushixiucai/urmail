package contracts

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// 注册表快照（EX-29，M0）。
//
// 契约注册表保持纯函数：CurrentCoreContracts(version) 只返回内建契约，
// 不依赖任何运行时状态；CurrentContracts(version, snapshot) 把「已激活的扩展声明」
// 作为显式参数叠加在内建契约之上。评估结果因此只取决于入参，升级预检与回滚可复现。
//
// 调用点分类：
//   - 离线 CLI（urmailctl plugin / upgrade-check）：仅内建 → CompatibilityReport.LowerBound=true
//     （「下限评估」：未包含已安装应用声明的自定义事件 / 能力，结果只是下限）；
//   - 服务端安装 / 启用 / 回滚 / 恢复 / 启动对账 / Catalog 调度 / 控制台升级预检：含快照；
//   - 插件宿主进程加载闸门（pluginhost）：仅内建（宿主没有数据库），自定义命名空间
//     的订阅记为 pending，安装期已由服务端含快照校验。

// ExtensionSnapshot 是已激活扩展声明的快照（M0 仅含应用声明的自定义事件 / 能力命名空间项）。
// 零值是合法的「空快照」，与「没有快照」（CurrentCoreContracts，LowerBound）不同。
type ExtensionSnapshot struct {
	// Apps 是快照所覆盖的已安装应用 ID：这些应用的清单是其命名空间的权威声明方。
	// 事件 / 能力的 Owner 会被自动并入。
	Apps []string `json:"apps,omitempty"`
	// Events 是应用通过 events_published 声明的自定义事件。
	Events []ExtensionEvent `json:"events,omitempty"`
	// Capabilities 是应用通过 provides 声明的自定义能力（cap:<app_id>.<name>@N）。
	Capabilities []ExtensionCapability `json:"capabilities,omitempty"`
	// Descriptors 是叠加的契约描述符。M0 不会产生任何叠加项，仅为后置的契约包运行时
	// （EX-26）预留叠加点；非法或与内建冲突的描述符会被丢弃并记入 Issues。
	Descriptors []ContractDescriptor `json:"descriptors,omitempty"`
	// Issues 记录规范化时被丢弃的非法条目（仅诊断用，由 CurrentContracts 填充）。
	Issues []string `json:"issues,omitempty"`
}

// ExtensionEvent 是快照中的一个自定义事件。
type ExtensionEvent struct {
	ID      string          `json:"id"`
	Owner   string          `json:"owner"`
	Subject string          `json:"subject,omitempty"`
	Schema  json.RawMessage `json:"schema,omitempty"`
	State   string          `json:"state,omitempty"`
}

// ExtensionCapability 是快照中的一个自定义能力。
type ExtensionCapability struct {
	ID    string `json:"id"`
	Owner string `json:"owner"`
	State string `json:"state,omitempty"`
}

// SnapshotProvider 提供当前已激活的扩展声明快照。
// 服务端实现基于已安装应用的清单（见 plugin.Service.ExtensionSnapshot）；
// 测试可用 StaticSnapshotProvider。
type SnapshotProvider interface {
	ExtensionSnapshot(ctx context.Context) (ExtensionSnapshot, error)
}

// StaticSnapshotProvider 返回固定快照（或固定错误），用作空实现与测试替身。
type StaticSnapshotProvider struct {
	Snapshot ExtensionSnapshot
	Err      error
}

// ExtensionSnapshot 实现 SnapshotProvider。
func (p StaticSnapshotProvider) ExtensionSnapshot(context.Context) (ExtensionSnapshot, error) {
	return p.Snapshot, p.Err
}

// FromProvider 取得快照并返回含快照的契约。
// provider 为 nil 时返回仅内建契约（下限评估）；取快照失败时同样返回仅内建契约和该错误，
// 调用方应记录日志并继续（仅内建评估不会比含快照评估更严格，不会误伤应用）。
func FromProvider(ctx context.Context, urmailVersion string, provider SnapshotProvider) (CoreContracts, error) {
	if provider == nil {
		return CurrentCoreContracts(urmailVersion), nil
	}
	snap, err := provider.ExtensionSnapshot(ctx)
	if err != nil {
		return CurrentCoreContracts(urmailVersion), fmt.Errorf("contracts: extension snapshot unavailable: %w", err)
	}
	return CurrentContracts(urmailVersion, snap), nil
}

// normalizeSnapshot 复制并规范化快照：丢弃非法 / 越界 / 与内建冲突的条目，排序去重。
func normalizeSnapshot(in ExtensionSnapshot) ExtensionSnapshot {
	out := ExtensionSnapshot{}
	apps := make(map[string]struct{}, len(in.Apps))
	addApp := func(id string) {
		if strings.TrimSpace(id) != "" {
			apps[id] = struct{}{}
		}
	}
	for _, app := range in.Apps {
		addApp(app)
	}
	issue := func(format string, args ...any) {
		out.Issues = append(out.Issues, fmt.Sprintf(format, args...))
	}

	seenEvents := make(map[string]struct{}, len(in.Events))
	for _, ev := range in.Events {
		switch {
		case !HasEventNamespace(ev.ID, ev.Owner):
			issue("event %q is outside the namespace of %q", ev.ID, ev.Owner)
			continue
		case isBuiltinEventID(ev.ID):
			issue("event %q collides with a built-in event", ev.ID)
			continue
		}
		if _, dup := seenEvents[ev.ID]; dup {
			continue
		}
		seenEvents[ev.ID] = struct{}{}
		if ev.State == "" {
			ev.State = StateActive
		}
		ev.Schema = slices.Clone(ev.Schema)
		addApp(ev.Owner)
		out.Events = append(out.Events, ev)
	}
	seenCaps := make(map[string]struct{}, len(in.Capabilities))
	for _, c := range in.Capabilities {
		switch {
		case !HasCapabilityNamespace(c.ID, c.Owner):
			issue("capability %q is outside the namespace of %q", c.ID, c.Owner)
			continue
		case isBuiltinCapabilityID(c.ID):
			issue("capability %q collides with a built-in capability", c.ID)
			continue
		}
		if _, dup := seenCaps[c.ID]; dup {
			continue
		}
		seenCaps[c.ID] = struct{}{}
		if c.State == "" {
			c.State = StateActive
		}
		addApp(c.Owner)
		out.Capabilities = append(out.Capabilities, c)
	}
	for _, d := range in.Descriptors {
		// 仅做合法性与冲突检查；真正叠加发生在 CurrentContracts。
		if _, err := BuiltinDescriptors().With(d); err != nil {
			issue("descriptor %q rejected: %v", d.ID, err)
			continue
		}
		out.Descriptors = append(out.Descriptors, d)
	}

	for app := range apps {
		out.Apps = append(out.Apps, app)
	}
	sort.Strings(out.Apps)
	sort.Slice(out.Events, func(i, j int) bool { return out.Events[i].ID < out.Events[j].ID })
	sort.Slice(out.Capabilities, func(i, j int) bool { return out.Capabilities[i].ID < out.Capabilities[j].ID })
	sort.Slice(out.Descriptors, func(i, j int) bool { return out.Descriptors[i].ID < out.Descriptors[j].ID })
	return out
}

func (s *ExtensionSnapshot) hasApp(id string) bool {
	if s == nil {
		return false
	}
	_, found := slices.BinarySearch(s.Apps, id)
	return found
}

// publisherOfEvent 在已知应用中找出自定义事件 id 的命名空间归属（最长匹配），skip 为被评估应用自身。
func (s *ExtensionSnapshot) publisherOfEvent(id, skip string) (string, bool) {
	if s == nil {
		return "", false
	}
	best := ""
	for _, app := range s.Apps {
		if app == skip {
			continue
		}
		if HasEventNamespace(id, app) && len(app) > len(best) {
			best = app
		}
	}
	return best, best != ""
}

// CurrentContracts 返回内建契约叠加扩展快照后的注册表。
//
// 与 CurrentCoreContracts 一样是纯函数：相同入参得到相同结果。快照条目会被规范化，
// 越界（不在 Owner 命名空间内）或与内建契约冲突的条目被丢弃并记入 Extension.Issues，
// 因此快照无法覆盖或伪造内建契约。返回值的 Extension 非 nil，表示这是含快照的评估。
func CurrentContracts(urmailVersion string, snapshot ExtensionSnapshot) CoreContracts {
	core := CurrentCoreContracts(urmailVersion)
	snap := normalizeSnapshot(snapshot)
	for _, ev := range snap.Events {
		entry := ContractEntry{
			ID: ev.ID, Kind: "event", Version: eventVersionOf(ev.ID), State: ev.State,
			Owner: ev.Owner, Subject: ev.Subject,
		}
		core.Events[ev.ID] = entry
	}
	for _, c := range snap.Capabilities {
		core.Capabilities[c.ID] = ContractEntry{
			ID: c.ID, Kind: "capability", Version: capabilityVersionOf(c.ID), State: c.State,
			Cardinality: CardinalitySingle, Owner: c.Owner,
		}
	}
	if len(snap.Descriptors) > 0 {
		if set, err := BuiltinDescriptors().With(snap.Descriptors...); err == nil {
			core.descriptors = set
		}
	}
	core.Extension = &snap
	return core
}

func eventVersionOf(id string) string {
	if m := eventVersionSuffix.FindStringSubmatch(id); m != nil {
		return m[1]
	}
	return "1"
}

func capabilityVersionOf(id string) string {
	if m := capVersionSuffix.FindStringSubmatch(id); m != nil {
		return m[1]
	}
	return "1"
}

// Install states 与契约生命周期（active / deprecated / removed）正交（§5.1.0、EX-26）：
// 生命周期描述契约本身，安装状态描述「某个包对某个契约的引用在本实例上能否落地」。

// InstallState 是包 / 契约引用的安装状态。
type InstallState string

// 安装状态取值。
const (
	// InstallStateResolved 表示引用已解析，可正常工作。
	InstallStateResolved InstallState = "resolved"
	// InstallStatePending 表示引用暂未解析（例如订阅的自定义事件的发布方尚未安装，
	// 或契约的 scope 尚未批准）：不阻止安装，休眠直至条件满足。
	InstallStatePending InstallState = "pending"
	// InstallStateUnsupported 表示本核心版本不支持该契约所需的原语：
	// 该引用被停用并回退为「当前版本不支持」，其余契约照常生效。
	InstallStateUnsupported InstallState = "unsupported"
)

// Valid 判断是否为已知安装状态。
func (s InstallState) Valid() bool {
	switch s {
	case InstallStateResolved, InstallStatePending, InstallStateUnsupported:
		return true
	default:
		return false
	}
}

// ContractInstallStatus 记录一个契约引用的非 resolved 安装状态。
type ContractInstallStatus struct {
	Kind   string       `json:"kind"`
	ID     string       `json:"id"`
	State  InstallState `json:"state"`
	Reason string       `json:"reason,omitempty"`
}
