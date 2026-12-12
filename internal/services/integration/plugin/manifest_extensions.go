package plugin

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// M0 开放契约注册表对清单的静态约束（EX-28、§5.14）。
//
// 这里的校验与上下文无关（不读取数据库、不依赖已安装应用），因此任何离线工具都可以复用：
//   - provides 中的 cap:<app_id>.<name>@N 只能属于自己的命名空间；
//   - events_published 的命名空间 / 内建名由 contracts.ResolvePublishedEventID 把关；
//   - compatibility.dsl 必须是合法版本范围；
//   - 使用任何 M0 新增字段的清单必须声明 compatibility.urmail_version 下限
//     （不低于 contracts.NewFieldsMinCoreVersion），因为 Manifest v5 不升版本，
//     旧核心的严格解析会拒绝新字段，下限让 Catalog 对旧核心过滤。
// 依赖安装现场的判定（订阅他人事件的发布方是否已安装 / 已声明）留给含快照的
// contracts.EvaluatePlugin。

// newFieldsUsed 返回清单使用了的 M0 新增字段名（用于下限校验与报错）。
func newFieldsUsed(m *Manifest) []string {
	var used []string
	if m.Compatibility != nil && strings.TrimSpace(m.Compatibility.DSL) != "" {
		used = append(used, "compatibility.dsl")
	}
	if m.Providers != nil && len(m.Providers.Ext) > 0 {
		used = append(used, "providers.ext")
	}
	if len(m.EventsPublished) > 0 {
		used = append(used, "events_published")
	}
	for _, prov := range m.Provides {
		if strings.HasPrefix(prov, "cap:") {
			used = append(used, "provides "+prov)
			break
		}
	}
	if len(m.Requires) > 0 {
		used = append(used, "requires")
	}
	if len(m.Collections) > 0 {
		used = append(used, "collections")
	}
	for _, capID := range m.HostCapabilities {
		if contracts.IsPlaceholderHostCapability(capID) {
			used = append(used, "host_capabilities "+capID)
			break
		}
	}
	if m.Providers != nil {
		for _, sub := range m.Providers.EventSubscriptions {
			if contracts.IsExtensionEventID(sub.Event) {
				used = append(used, "event_subscriptions "+sub.Event)
				break
			}
		}
	}
	return used
}

// validateExtensionDeclarations 校验 v5 清单的开放注册字段与兼容字段。
func validateExtensionDeclarations(m *Manifest) error {
	if _, err := publishedEventIDs(m); err != nil {
		return err
	}
	seenCaps := make(map[string]struct{})
	for i, prov := range m.Provides {
		if err := contracts.ValidateProvidedCapability(m.ID, prov); err != nil {
			return fmt.Errorf("%w: provides[%d]: %w", ErrInvalidManifest, i, err)
		}
		if strings.HasPrefix(prov, "cap:") {
			if _, dup := seenCaps[prov]; dup {
				return fmt.Errorf("%w: provides[%d]: duplicate capability %q", ErrInvalidManifest, i, prov)
			}
			seenCaps[prov] = struct{}{}
		}
	}
	if err := validateRequires(m); err != nil {
		return err
	}
	if err := validateCollections(m); err != nil {
		return err
	}
	if dsl := strings.TrimSpace(m.Compatibility.DSL); dsl != "" {
		if err := contracts.ValidateRange(dsl); err != nil {
			return fmt.Errorf("%w: compatibility.dsl %q: %w", ErrInvalidManifest, dsl, err)
		}
	}
	used := newFieldsUsed(m)
	if err := contracts.ValidateNewFieldsFloor(m.Compatibility.UrmailVersion, used); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if err := validatePipelineManifest(m); err != nil {
		return err
	}
	return validateRemoteManifest(m)
}

// rejectV5OnlyExtensions 拒绝在遗留 v4 清单里使用 M0 新字段：它们只属于 Manifest v5。
func rejectV5OnlyExtensions(m *Manifest) error {
	switch {
	case len(m.EventsPublished) > 0:
		return fmt.Errorf("%w: events_published requires manifest v5", ErrInvalidManifest)
	case m.Compatibility != nil && strings.TrimSpace(m.Compatibility.DSL) != "":
		return fmt.Errorf("%w: compatibility.dsl requires manifest v5", ErrInvalidManifest)
	case len(m.Requires) > 0:
		return fmt.Errorf("%w: requires requires manifest v5", ErrInvalidManifest)
	case len(m.Collections) > 0:
		return fmt.Errorf("%w: collections requires manifest v5", ErrInvalidManifest)
	case slices.ContainsFunc(m.Provides, func(p string) bool { return strings.HasPrefix(p, "cap:") }):
		return fmt.Errorf("%w: cap:<app_id>.<name>@N capabilities require manifest v5", ErrInvalidManifest)
	}
	return nil
}

// maxRequires 限制 requires[] 的条目数。
const maxRequires = 32

// validateRequires 校验 requires[]（EX-14）：只能依赖他人发布的自定义能力 cap:<other>.<name>@N，
// 不能依赖自己的命名空间（自调用无意义，且会绕过绑定批准的语义），也不能重复。
// 提供方是否已安装、是否已批准绑定是运行期事实，不在清单解析时判断。
func validateRequires(m *Manifest) error {
	if len(m.Requires) > maxRequires {
		return fmt.Errorf("%w: requires declares %d capabilities, max %d", ErrInvalidManifest, len(m.Requires), maxRequires)
	}
	seen := make(map[string]struct{}, len(m.Requires))
	for i, id := range m.Requires {
		if !contracts.IsExtensionCapabilityID(id) {
			return fmt.Errorf("%w: requires[%d] %q must look like cap:<app_id>.<name>@N", ErrInvalidManifest, i, id)
		}
		if contracts.HasCapabilityNamespace(id, m.ID) {
			return fmt.Errorf("%w: requires[%d] %q is provided by this application itself", ErrInvalidManifest, i, id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%w: requires[%d]: duplicate capability %q", ErrInvalidManifest, i, id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

// publishedEventSnapshotEntries 把 events_published 渲染为权限差异条目 "<完整事件 ID>:<subject>"。
// 不合法的声明（已被 ParseManifest 拒绝；存量脏数据）被跳过。
func publishedEventSnapshotEntries(m Manifest) []string {
	if len(m.EventsPublished) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.EventsPublished))
	for _, ev := range m.EventsPublished {
		id, err := contracts.ResolvePublishedEventID(m.ID, ev)
		if err != nil {
			continue
		}
		out = append(out, id+":"+ev.Subject)
	}
	return out
}

// extensionProvides 返回 provides[] 中的自定义能力（cap: 前缀）。
func extensionProvides(m Manifest) []string {
	var out []string
	for _, prov := range m.Provides {
		if strings.HasPrefix(prov, "cap:") {
			out = append(out, prov)
		}
	}
	return out
}

// 集合 scope（core:collections@1，EX-12）：读 / 写。命名空间内的 scope 必须登记，拒绝拼写错误。
const (
	collectionsScopeRead  = "collections:read"
	collectionsScopeWrite = "collections:write"
)

// ParsedCollections 解析并校验清单的 collections[]（EX-12 / EX-13，设计 §5.4）。
// 没有声明时返回 (nil, nil)。校验与上下文无关：槽位容量、被索引字段必须已声明、数量 / 体积上限、
// schema 子集等都在 collections.ParseDeclarations 内完成，安装期与运行期口径一致。
func (m Manifest) ParsedCollections() ([]*collections.Collection, error) {
	if len(m.Collections) == 0 {
		return nil, nil
	}
	parsed, err := collections.ParseDeclarations(m.Collections)
	if err != nil {
		return nil, fmt.Errorf("%w: collections: %w", ErrInvalidManifest, err)
	}
	return parsed, nil
}

// validateCollections 校验 collections[]：声明可解析、应用已声明 core:collections@1 宿主能力
// （没有它 host_call 无法访问数据，声明没有意义），且集合 scope 命名正确。
func validateCollections(m *Manifest) error {
	for _, list := range [][]string{m.Scopes, m.DelegatedScopes} {
		for _, s := range list {
			if strings.HasPrefix(s, "collections:") && s != collectionsScopeRead && s != collectionsScopeWrite {
				return fmt.Errorf("%w: unknown collections scope %q (use %s or %s)", ErrInvalidManifest, s, collectionsScopeRead, collectionsScopeWrite)
			}
		}
	}
	if len(m.Collections) == 0 {
		return nil
	}
	if !slices.Contains(m.HostCapabilities, contracts.HostCapabilityCollections) {
		return fmt.Errorf("%w: collections requires host_capabilities to include %q", ErrInvalidManifest, contracts.HostCapabilityCollections)
	}
	if _, err := m.ParsedCollections(); err != nil {
		return err
	}
	return nil
}
