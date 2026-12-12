package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

const (
	maxPublishedEvents = 32
	maxExtContracts    = 16
	maxExtDeclarations = 64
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

func validateProviderManifest(m *Manifest, descriptors contracts.DescriptorSet) error {
	if m.Providers == nil {
		return nil
	}
	p := m.Providers
	registry := contracts.CurrentCoreContracts("")
	publishedIDs, err := publishedEventIDs(m)
	if err != nil {
		return err
	}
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
		if err := checkEventSubscription(m.ID, item.Event, registry.Events, publishedIDs); err != nil {
			return err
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
	return validateProviderExt(m, descriptors, register)
}

// publishedEventIDs resolves events_published into full event IDs, rejecting forged
// namespaces, built-in names and duplicates (EX-28).
func publishedEventIDs(m *Manifest) (map[string]struct{}, error) {
	if len(m.EventsPublished) > maxPublishedEvents {
		return nil, fmt.Errorf("%w: events_published declares %d events, max %d", ErrInvalidManifest, len(m.EventsPublished), maxPublishedEvents)
	}
	ids := make(map[string]struct{}, len(m.EventsPublished))
	for _, ev := range m.EventsPublished {
		id, err := contracts.ResolvePublishedEventID(m.ID, ev)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
		}
		if _, dup := ids[id]; dup {
			return nil, fmt.Errorf("%w: duplicate published event %q", ErrInvalidManifest, id)
		}
		ids[id] = struct{}{}
	}
	return ids, nil
}

// checkEventSubscription validates a providers.event_subscriptions entry against
// "built-in ∪ namespace rules" (EX-28):
//   - built-in core events are always subscribable;
//   - the application's own plugin.<id>.* namespace must be declared in events_published;
//   - another application's plugin.<other>.* event is syntactically accepted: the
//     publisher may not be installed yet, so the manifest parse stays context-free and
//     the install-time evaluation (contracts.EvaluatePlugin) resolves it against the
//     registry snapshot as resolved / pending / rejected;
//   - anything else is an unknown event.
func checkEventSubscription(appID, event string, builtin map[string]contracts.ContractEntry, published map[string]struct{}) error {
	if _, ok := builtin[event]; ok {
		return nil
	}
	if _, ok := published[event]; ok {
		return nil
	}
	if !contracts.IsExtensionEventID(event) {
		return fmt.Errorf("%w: unknown event %q", ErrInvalidManifest, event)
	}
	if contracts.HasEventNamespace(event, appID) {
		return fmt.Errorf("%w: event %q is in this application's namespace but is not declared in events_published", ErrInvalidManifest, event)
	}
	return nil
}

// validateProviderExt validates providers.ext against the contract descriptors:
// every key must have a registered, non-builtin descriptor and every declaration must
// be an object with a unique id satisfying the descriptor's declaration_schema.
func validateProviderExt(m *Manifest, descriptors contracts.DescriptorSet, register func(kind, id, label string) error) error {
	p := m.Providers
	if len(p.Ext) == 0 {
		return nil
	}
	if len(p.Ext) > maxExtContracts {
		return fmt.Errorf("%w: providers.ext declares %d contracts, max %d", ErrInvalidManifest, len(p.Ext), maxExtContracts)
	}
	keys := make([]string, 0, len(p.Ext))
	for key := range p.Ext {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		d, ok := descriptors.Lookup(key)
		switch {
		case !ok:
			return fmt.Errorf("%w: providers.ext[%q]: no contract descriptor is registered for this contract (unknown contract id or not supported by this core version)", ErrInvalidManifest, key)
		case d.Builtin:
			return fmt.Errorf("%w: providers.ext[%q]: built-in contract %q is declared through its dedicated providers field %q", ErrInvalidManifest, key, key, d.Field)
		case d.Status == contracts.StateRemoved:
			return fmt.Errorf("%w: providers.ext[%q]: contract is removed", ErrInvalidManifest, key)
		}
		decls := p.Ext[key]
		if len(decls) == 0 || len(decls) > maxExtDeclarations {
			return fmt.Errorf("%w: providers.ext[%q] must declare between 1 and %d entries", ErrInvalidManifest, key, maxExtDeclarations)
		}
		for _, scope := range d.Scopes {
			if !slices.Contains(m.Scopes, scope) && !slices.Contains(m.DelegatedScopes, scope) {
				return fmt.Errorf("%w: providers.ext[%q] requires scope %q to be declared in scopes or delegated_scopes", ErrInvalidManifest, key, scope)
			}
		}
		for i, raw := range decls {
			id, ok := contracts.ExtDeclarationID(raw)
			if !ok {
				return fmt.Errorf("%w: providers.ext[%q][%d] must be an object with a string id", ErrInvalidManifest, key, i)
			}
			if err := register(key, id, ""); err != nil {
				return err
			}
			if len(bytes.TrimSpace(d.DeclarationSchema)) > 0 {
				if err := contracts.ValidateAgainstSchema(d.DeclarationSchema, raw); err != nil {
					return fmt.Errorf("%w: providers.ext[%q][%d] (%s): %w", ErrInvalidManifest, key, i, id, err)
				}
			}
		}
		// M5：可写来源契约的下限、source_id 交叉引用与 read + write 双 scope（manifest_sync.go）。
		if err := validateSyncDecls(m, key); err != nil {
			return err
		}
	}
	return nil
}
