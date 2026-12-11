package plugin

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// DeclaredEvents is the subscription list registered when the package becomes active.
func (m Manifest) DeclaredEvents() []string {
	if m.SchemaVersion != contracts.AppPlatformManifestVersion || m.Providers == nil {
		return slices.Clone(m.Events)
	}
	events := make([]string, 0, len(m.Providers.EventSubscriptions))
	for _, item := range m.Providers.EventSubscriptions {
		events = append(events, item.Event)
	}
	return events
}

func validateProviderManifest(m *Manifest) error {
	if m.Providers == nil {
		return nil
	}
	p := m.Providers
	registry := contracts.CurrentCoreContracts("")
	seen := make(map[string]struct{})
	register := func(kind, id, label string) error {
		key := kind + ":" + id
		if len(id) > 96 || !contractTokenPattern.MatchString(id) {
			return fmt.Errorf("%w: %s has invalid id %q", ErrInvalidManifest, kind, id)
		}
		if label != "" && (len(label) > 128 || !tokenPattern.MatchString(label)) {
			return fmt.Errorf("%w: %s %q has invalid label_key", ErrInvalidManifest, kind, id)
		}
		if _, exists := seen[key]; exists {
			return fmt.Errorf("%w: duplicate %s provider %q", ErrInvalidManifest, kind, id)
		}
		if len(seen) >= 128 {
			return fmt.Errorf("%w: too many Provider declarations", ErrInvalidManifest)
		}
		seen[key] = struct{}{}
		return nil
	}
	pagePath := func(page string) (string, error) {
		clean, err := sanitizePluginRelPath(page)
		if err != nil || !strings.EqualFold(".html", path.Ext(clean)) {
			return "", fmt.Errorf("%w: Provider page %q must be a relative HTML path", ErrInvalidManifest, page)
		}
		return clean, nil
	}
	for i, item := range p.Navigation {
		if err := register(plugingo.ProviderNavigation, item.ID, item.LabelKey); err != nil {
			return err
		}
		page, err := pagePath(item.Page)
		if err != nil {
			return err
		}
		p.Navigation[i].Page = page
		if strings.TrimSpace(item.Icon) != "" {
			icon, err := validatePluginIcon(item.Icon)
			if err != nil {
				return fmt.Errorf("%w: nav %q icon %q: %w", ErrInvalidManifest, item.ID, item.Icon, err)
			}
			p.Navigation[i].Icon = icon
		}
	}
	for _, item := range p.Widgets {
		if err := register(plugingo.ProviderWidget, item.ID, ""); err != nil {
			return err
		}
		if (item.Size != "1x1" && item.Size != "2x1") || item.RefreshSeconds < 0 {
			return fmt.Errorf("%w: invalid widget size or refresh interval for %q", ErrInvalidManifest, item.ID)
		}
	}
	for i, item := range p.SettingsSections {
		if strings.TrimSpace(item.LabelKey) == "" {
			return fmt.Errorf("%w: settings section %q requires label_key", ErrInvalidManifest, item.ID)
		}
		if err := register(plugingo.ProviderSettings, item.ID, item.LabelKey); err != nil {
			return err
		}
		if item.Scope != "" && item.Scope != "user" && item.Scope != "platform" {
			return fmt.Errorf("%w: settings section %q has invalid scope %q", ErrInvalidManifest, item.ID, item.Scope)
		}
		if item.Page != "" {
			page, err := pagePath(item.Page)
			if err != nil {
				return err
			}
			p.SettingsSections[i].Page = page
		}
	}
	for _, item := range p.Search {
		if err := register(plugingo.ProviderSearch, item.ID, item.LabelKey); err != nil {
			return err
		}
		if !slices.Contains(m.DelegatedScopes, "search:query") || len(item.Types) == 0 {
			return fmt.Errorf("%w: search %q requires result types and delegated search:query", ErrInvalidManifest, item.ID)
		}
	}
	for _, item := range p.NotificationSources {
		if strings.TrimSpace(item.LabelKey) == "" {
			return fmt.Errorf("%w: notification source %q requires label_key", ErrInvalidManifest, item.Type)
		}
		if err := register(plugingo.ProviderNotificationSource, item.Type, item.LabelKey); err != nil {
			return err
		}
		seenChannels := make(map[string]struct{}, len(item.DefaultChannels))
		for _, ch := range item.DefaultChannels {
			switch ch {
			case "inapp", "email", "external":
			default:
				return fmt.Errorf("%w: notification source %q has invalid default channel %q", ErrInvalidManifest, item.Type, ch)
			}
			if _, dup := seenChannels[ch]; dup {
				return fmt.Errorf("%w: notification source %q has duplicate default channel %q", ErrInvalidManifest, item.Type, ch)
			}
			seenChannels[ch] = struct{}{}
		}
	}
	for _, item := range p.NotificationChannels {
		if err := register(plugingo.ProviderNotificationChannel, item.ID, item.LabelKey); err != nil {
			return err
		}
		var schema map[string]json.RawMessage
		if err := json.Unmarshal(item.BindingSchema, &schema); err != nil || schema == nil {
			return fmt.Errorf("%w: channel %q binding_schema must be an object", ErrInvalidManifest, item.ID)
		}
	}
	for _, item := range p.EventSubscriptions {
		if _, exists := registry.Events[item.Event]; !exists {
			return fmt.Errorf("%w: unknown event %q", ErrInvalidManifest, item.Event)
		}
		if err := register(plugingo.ProviderEvent, item.Event, ""); err != nil {
			return err
		}
	}
	for _, item := range p.Sources {
		contract := item.Contract()
		if contract == "" {
			return fmt.Errorf("%w: unknown source kind %q", ErrInvalidManifest, item.Kind)
		}
		if err := register(contract, item.ID, ""); err != nil {
			return err
		}
		requiredScope := "source." + item.Kind + ":read"
		if !slices.Contains(m.DelegatedScopes, requiredScope) {
			return fmt.Errorf("%w: source %q (%s) requires delegated scope %q", ErrInvalidManifest, item.ID, item.Kind, requiredScope)
		}
	}
	for i, item := range p.UIActions {
		if _, exists := registry.UIActions[item.Point]; !exists {
			return fmt.Errorf("%w: unknown UI action point %q", ErrInvalidManifest, item.Point)
		}
		if err := register(plugingo.ProviderUIAction, item.ID, item.LabelKey); err != nil {
			return err
		}
		if item.Page != "" {
			page, err := pagePath(item.Page)
			if err != nil {
				return err
			}
			p.UIActions[i].Page = page
		}
	}
	for _, item := range p.Capabilities {
		if err := register(plugingo.ProviderCapability, item.Key, ""); err != nil {
			return err
		}
		if len(item.Value) == 0 {
			return fmt.Errorf("%w: capability %q requires a value", ErrInvalidManifest, item.Key)
		}
	}
	for _, item := range p.AITasks {
		if _, exists := registry.AITasks[item.TaskType]; !exists {
			return fmt.Errorf("%w: unknown AI task %q", ErrInvalidManifest, item.TaskType)
		}
		if err := register(plugingo.ProviderAITask, item.TaskType, ""); err != nil {
			return err
		}
		if len(item.SupportedLocalities) == 0 || len(item.SupportedLocalities) > 2 || item.CostUnit == "" {
			return fmt.Errorf("%w: AI task %q requires supported localities and a cost unit", ErrInvalidManifest, item.TaskType)
		}
		localities := make(map[string]bool, len(item.SupportedLocalities))
		for _, locality := range item.SupportedLocalities {
			if (locality != "local" && locality != "cloud") || localities[locality] {
				return fmt.Errorf("%w: invalid AI locality %q", ErrInvalidManifest, locality)
			}
			localities[locality] = true
		}
	}
	return nil
}
