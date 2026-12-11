package contracts

import (
	"encoding/json"
	"slices"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

const (
	// AppPlatformManifestVersion identifies packages using Provider contracts.
	AppPlatformManifestVersion = 5
	// AppPlatformThemeManifestVersion identifies declarative base and supplementary themes.
	AppPlatformThemeManifestVersion = 3
)

// ProviderExport returns the WASM entry point for a callable contract.
// Declarative contracts and event delivery do not use the Provider RPC.
func ProviderExport(contract string) string {
	switch contract {
	case plugingo.ProviderWidget:
		return "on_widget"
	case plugingo.ProviderSearch:
		return "on_search"
	case plugingo.ProviderNotificationChannel:
		return "on_notify"
	case plugingo.ProviderMailSource, plugingo.ProviderCalendarSource, plugingo.ProviderContactsSource:
		return "on_source"
	case plugingo.ProviderUIAction:
		return "on_ui_action"
	case plugingo.ProviderAITask:
		return "on_ai_task"
	default:
		return ""
	}
}

// ProviderTimeout is the maximum time allotted to a provider invocation.
func ProviderTimeout(contract string) time.Duration {
	switch contract {
	case plugingo.ProviderSearch:
		return 800 * time.Millisecond
	case plugingo.ProviderAITask:
		return 60 * time.Second
	default:
		return 5 * time.Second
	}
}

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
}

// Declares reports whether the package registers the requested callable provider.
func (p Providers) Declares(contract, id string) bool {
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
func (p Providers) CallableContracts() []string {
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
