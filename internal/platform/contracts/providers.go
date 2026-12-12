package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

const (
	// AppPlatformManifestVersion identifies packages using Provider contracts.
	AppPlatformManifestVersion = 5
)

// NavigationProvider declares a workspace navigation item.
type NavigationProvider struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key"`
	Icon     string `json:"icon,omitempty"`
	Page     string `json:"page"`
	Order    int    `json:"order,omitempty"`
}

// WidgetProvider declares a dashboard widget and its refresh interval.
type WidgetProvider struct {
	ID             string `json:"id"`
	Size           string `json:"size"`
	RefreshSeconds int    `json:"refresh_seconds,omitempty"`
}

// SettingsSectionProvider declares a declarative settings section (settings.section@1).
// Packages may also realize settings declaratively through top-level config_schema
// and user_settings_schema without declaring settings_sections entries.
type SettingsSectionProvider struct {
	ID       string `json:"id"`
	LabelKey string `json:"label_key"`
	Scope    string `json:"scope,omitempty"`
	Page     string `json:"page,omitempty"`
	Order    int    `json:"order,omitempty"`
}

// SearchProvider declares the result types offered to workspace search.
type SearchProvider struct {
	ID       string   `json:"id"`
	LabelKey string   `json:"label_key"`
	Types    []string `json:"types"`
}

// NotificationSourceProvider declares an application notification type.
type NotificationSourceProvider struct {
	Type            string   `json:"type"`
	LabelKey        string   `json:"label_key"`
	DefaultChannels []string `json:"default_channels,omitempty"`
}

// NotificationChannelProvider declares a delivery channel and its binding schema.
type NotificationChannelProvider struct {
	ID            string          `json:"id"`
	LabelKey      string          `json:"label_key"`
	BindingSchema json.RawMessage `json:"binding_schema"`
}

// EventSubscription declares a workspace event the application can receive.
type EventSubscription struct {
	Event string `json:"event"`
}

// SourceProvider declares an external mail, calendar, or contacts source.
type SourceProvider struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

// Contract identifies the provider contract for the declared source kind.
func (s SourceProvider) Contract() string {
	switch s.Kind {
	case "mail":
		return plugingo.ProviderMailSource
	case "calendar":
		return plugingo.ProviderCalendarSource
	case "contacts":
		return plugingo.ProviderContactsSource
	default:
		return ""
	}
}

// UIActionProvider declares an action at a supported workspace extension point.
type UIActionProvider struct {
	ID       string `json:"id"`
	Point    string `json:"point"`
	LabelKey string `json:"label_key"`
	Icon     string `json:"icon,omitempty"`
	Page     string `json:"page,omitempty"`
}

// CapabilityProvider makes typed metadata available to other workspace features.
type CapabilityProvider struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// AITaskProvider declares a task, supported processing localities, and cost unit.
type AITaskProvider struct {
	TaskType            string   `json:"task_type"`
	SupportedLocalities []string `json:"supported_localities"`
	CostUnit            string   `json:"cost_unit"`
}

// AccessEntries lists the permissions affected by a provider upgrade.
func (p *Providers) AccessEntries(events []string) []string {
	entries := make([]string, 0, len(events))
	for _, event := range events {
		entries = append(entries, plugingo.ProviderEvent+":"+event)
	}
	if p == nil {
		return entries
	}
	for _, item := range p.Search {
		entries = append(entries, plugingo.ProviderSearch+":"+item.ID)
	}
	for _, item := range p.Widgets {
		entries = append(entries, plugingo.ProviderWidget+":"+item.ID)
	}
	for _, source := range p.NotificationSources {
		entries = append(entries, plugingo.ProviderNotificationSource+":"+source.Type)
	}
	for _, item := range p.NotificationChannels {
		entries = append(entries, plugingo.ProviderNotificationChannel+":"+item.ID)
	}
	for _, source := range p.Sources {
		entries = append(entries, source.Contract()+":"+source.ID)
	}
	for _, item := range p.UIActions {
		entries = append(entries, plugingo.ProviderUIAction+":"+item.Point+":"+item.ID)
	}
	for _, task := range p.AITasks {
		for _, locality := range task.SupportedLocalities {
			entries = append(entries, plugingo.ProviderAITask+":"+task.TaskType+":"+locality)
		}
	}
	entries = append(entries, p.extAccessEntries()...)
	return entries
}

// extAccessEntries 把 ext 声明纳入权限差异：新增或变更任何 ext 声明都需要重新批准。
// 声明对象缺少 id（不应出现，清单校验会拒绝）时用内容摘要作键，保证不被静默忽略。
func (p *Providers) extAccessEntries() []string {
	if p == nil || len(p.Ext) == 0 {
		return nil
	}
	contractIDs := make([]string, 0, len(p.Ext))
	for id := range p.Ext {
		contractIDs = append(contractIDs, id)
	}
	sort.Strings(contractIDs)
	var entries []string
	for _, contract := range contractIDs {
		for _, raw := range p.Ext[contract] {
			if sync, ok := syncAccessEntries(contract, raw); ok {
				entries = append(entries, sync...)
				continue
			}
			if entry, ok := m3AccessEntry(contract, raw); ok {
				entries = append(entries, entry)
				continue
			}
			if id, ok := ExtDeclarationID(raw); ok {
				entries = append(entries, "ext:"+contract+":"+id)
				continue
			}
			sum := sha256.Sum256(raw)
			entries = append(entries, "ext:"+contract+":#"+hex.EncodeToString(sum[:6]))
		}
	}
	return entries
}

// Providers is the signed declaration shared by the package parser and host.
type Providers struct {
	Navigation           []NavigationProvider          `json:"nav,omitempty"`
	Widgets              []WidgetProvider              `json:"dashboard_widgets,omitempty"`
	SettingsSections     []SettingsSectionProvider     `json:"settings_sections,omitempty"`
	Search               []SearchProvider              `json:"search,omitempty"`
	NotificationSources  []NotificationSourceProvider  `json:"notification_sources,omitempty"`
	NotificationChannels []NotificationChannelProvider `json:"notification_channels,omitempty"`
	EventSubscriptions   []EventSubscription           `json:"event_subscriptions,omitempty"`
	Sources              []SourceProvider              `json:"sources,omitempty"`
	UIActions            []UIActionProvider            `json:"ui_actions,omitempty"`
	Capabilities         []CapabilityProvider          `json:"capabilities,omitempty"`
	AITasks              []AITaskProvider              `json:"ai_tasks,omitempty"`
	// Ext 是开放映射：契约 ID（name@N）→ 该契约的声明数组（EX-03、§5.1.1，M0 起可选）。
	// 键必须在核心的契约描述符集合中登记且不是内建契约（内建契约使用上面的专用字段），
	// 数组元素是带 "id" 字段的对象，并按描述符的 declaration_schema 校验。
	// 旧清单不含该字段，解析与行为零影响；含该字段的清单须声明 compatibility.urmail_version 下限。
	Ext map[string][]json.RawMessage `json:"ext,omitempty"`
}

// Declares reports whether the package registers the requested callable provider.
// 先查契约描述符（含 ext 契约），内建契约回退到类型化字段的匹配规则，行为与 M0 之前一致。
func (p Providers) Declares(contract, id string) bool {
	return builtinDescriptors.Declares(p, contract, id)
}

// declaresBuiltin 是 M0 之前的内建 Declares 实现。
func (p Providers) declaresBuiltin(contract, id string) bool {
	switch contract {
	case plugingo.ProviderWidget:
		return slices.ContainsFunc(p.Widgets, func(v WidgetProvider) bool { return v.ID == id })
	case plugingo.ProviderSearch:
		return slices.ContainsFunc(p.Search, func(v SearchProvider) bool { return v.ID == id })
	case plugingo.ProviderNotificationChannel:
		return slices.ContainsFunc(p.NotificationChannels, func(v NotificationChannelProvider) bool { return v.ID == id })
	case plugingo.ProviderMailSource, plugingo.ProviderCalendarSource, plugingo.ProviderContactsSource:
		return slices.ContainsFunc(p.Sources, func(v SourceProvider) bool { return v.ID == id && v.Contract() == contract })
	case plugingo.ProviderUIAction:
		return slices.ContainsFunc(p.UIActions, func(v UIActionProvider) bool { return v.ID == id && v.Page == "" })
	case plugingo.ProviderAITask:
		return slices.ContainsFunc(p.AITasks, func(v AITaskProvider) bool { return v.TaskType == id })
	default:
		return false
	}
}

// CallableContracts returns the contracts that require a host export.
// 内建契约顺序与 M0 之前一致，ext 契约（描述符为 callable）按 ID 排序追加。
func (p Providers) CallableContracts() []string {
	return p.wasmCallable(builtinDescriptors.CallableContracts(p))
}

// callableBuiltin 是 M0 之前的内建 CallableContracts 实现。
func (p Providers) callableBuiltin() []string {
	var ids []string
	if len(p.Widgets) > 0 {
		ids = append(ids, plugingo.ProviderWidget)
	}
	if len(p.Search) > 0 {
		ids = append(ids, plugingo.ProviderSearch)
	}
	if len(p.NotificationChannels) > 0 {
		ids = append(ids, plugingo.ProviderNotificationChannel)
	}
	for _, source := range p.Sources {
		if !slices.Contains(ids, source.Contract()) {
			ids = append(ids, source.Contract())
		}
	}
	if slices.ContainsFunc(p.UIActions, func(action UIActionProvider) bool { return action.Page == "" }) {
		ids = append(ids, plugingo.ProviderUIAction)
	}
	if len(p.AITasks) > 0 {
		ids = append(ids, plugingo.ProviderAITask)
	}
	return ids
}
