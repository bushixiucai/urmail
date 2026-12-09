package contracts

import (
	"fmt"
	"strings"
)

// Current core platform contract versions.
const (
	CurrentPluginHostABI = "2.0.0"
	CurrentPluginHostAPI = "1.0.0"
	CurrentWebmailAPI    = "1.2.0"
	CurrentThemeSDK      = "1.0.0"
)

// Contract lifecycle states.
const (
	StateActive     = "active"
	StateDeprecated = "deprecated"
	StateRemoved    = "removed"
)

// Capability cardinality modes.
const (
	CardinalitySingle = "single"
	CardinalityMulti  = "multi"
)

// ContractEntry describes a single versioned contract registered by the core platform.
type ContractEntry struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Version     string `json:"version"`
	State       string `json:"state"`
	HostedBy    string `json:"hosted_by,omitempty"`
	Cardinality string `json:"cardinality,omitempty"`
	ScopedTo    string `json:"scoped_to,omitempty"`
	ReplacedBy  string `json:"replaced_by,omitempty"`
}

// CoreContracts holds the complete contract registry exposed by a specific urMail core version.
type CoreContracts struct {
	UrmailVersion    string                   `json:"urmail_version"`
	PluginHostABI    string                   `json:"plugin_host_abi"`
	PluginHostAPI    string                   `json:"plugin_host_api"`
	WebmailAPI       string                   `json:"webmail_api"`
	ThemeSDK         string                   `json:"theme_sdk"`
	Hooks            map[string]ContractEntry `json:"hooks"`
	Capabilities     map[string]ContractEntry `json:"capabilities"`
	Events           map[string]ContractEntry `json:"events"`
	HostCapabilities map[string]ContractEntry `json:"host_capabilities"`
	UISlots          map[string]ContractEntry `json:"ui_slots"`
	WebmailFeatures  map[string]ContractEntry `json:"webmail_features,omitempty"`
}

// NormalizeCoreVersion normalizes a core build version string into a valid SemVer string.
// Empty, "dev", "snapshot", or non-SemVer build tags (such as git SHAs) fall back to "1.0.0".
func NormalizeCoreVersion(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || strings.EqualFold(trimmed, "dev") || strings.EqualFold(trimmed, "snapshot") {
		return "1.0.0"
	}
	if !strings.Contains(trimmed, ".") {
		return "1.0.0"
	}
	if _, err := ParseSemVer(trimmed); err != nil {
		return "1.0.0"
	}
	return strings.TrimPrefix(trimmed, "v")
}

// CurrentCoreContracts returns the built-in contract registry for the given urmailVersion.
func CurrentCoreContracts(urmailVersion string) CoreContracts {
	return CoreContracts{
		UrmailVersion: urmailVersion,
		PluginHostABI: CurrentPluginHostABI,
		PluginHostAPI: CurrentPluginHostAPI,
		WebmailAPI:    CurrentWebmailAPI,
		ThemeSDK:      CurrentThemeSDK,
		Hooks: map[string]ContractEntry{
			"smtp.inbound@1": {
				ID:      "smtp.inbound@1",
				Kind:    "hook",
				Version: "1",
				State:   StateActive,
			},
			"smtp.submission@1": {
				ID:      "smtp.submission@1",
				Kind:    "hook",
				Version: "1",
				State:   StateActive,
			},
			"message.before_store@1": {
				ID:       "message.before_store@1",
				Kind:     "hook",
				Version:  "1",
				State:    StateActive,
				HostedBy: "smtp.inbound@1",
			},
			"auth.before_login@1": {
				ID:      "auth.before_login@1",
				Kind:    "hook",
				Version: "1",
				State:   StateActive,
			},
			"mail.compose.before_send@1": {
				ID:      "mail.compose.before_send@1",
				Kind:    "hook",
				Version: "1",
				State:   StateActive,
			},
			"mail.message.render_meta@1": {
				ID:      "mail.message.render_meta@1",
				Kind:    "hook",
				Version: "1",
				State:   StateActive,
			},
		},
		Capabilities: map[string]ContractEntry{
			"ai.assistant@1": {
				ID:          "ai.assistant@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalitySingle,
			},
			"mail.source@1": {
				ID:          "mail.source@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalityMulti,
			},
			"approval.channel@1": {
				ID:          "approval.channel@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalityMulti,
			},
			"storage.archive@1": {
				ID:          "storage.archive@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalitySingle,
			},
			"calendar.source@1": {
				ID:          "calendar.source@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalityMulti,
			},
			"contacts.source@1": {
				ID:          "contacts.source@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalityMulti,
			},
			"attachment.source@1": {
				ID:          "attachment.source@1",
				Kind:        "capability",
				Version:     "1",
				State:       StateActive,
				Cardinality: CardinalityMulti,
			},
		},
		Events: contractMap("event", "1",
			"message.received.v1",
			"message.sent.v1",
			"message.bounced.v1",
			"auth.login_succeeded.v1",
			"auth.login_failed_anomaly.v1",
			"auth.login_challenge.v1",
			"domain.dns_error.v1",
			"quota.warning.v1",
			"bounce_rate.high.v1",
			"backup.failed.v1",
			"calendar.event.created.v1",
			"calendar.event.updated.v1",
			"task.created.v1",
			"task.completed.v1",
			"note.updated.v1",
			"contact.updated.v1",
		),
		HostCapabilities: contractMap("host_capability", "1",
			"core:api@1",
			"core:kv@1",
			"net:http@1",
			"net:imap_smtp@1",
		),
		UISlots: map[string]ContractEntry{
			"workspace.app@1": {
				ID:      "workspace.app@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.sidebar.nav@1": {
				ID:      "workspace.sidebar.nav@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.mail.message.toolbar@1": {
				ID:      "workspace.mail.message.toolbar@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.mail.message.banner@1": {
				ID:      "workspace.mail.message.banner@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.mail.compose.toolbar@1": {
				ID:      "workspace.mail.compose.toolbar@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.settings.nav@1": {
				ID:      "workspace.settings.nav@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"webmail.sidebar.nav@1": {
				ID:         "webmail.sidebar.nav@1",
				Kind:       "ui_slot",
				Version:    "1",
				State:      StateDeprecated,
				ReplacedBy: "workspace.sidebar.nav@1",
			},
			"webmail.message.toolbar@1": {
				ID:         "webmail.message.toolbar@1",
				Kind:       "ui_slot",
				Version:    "1",
				State:      StateDeprecated,
				ReplacedBy: "workspace.mail.message.toolbar@1",
			},
			"webmail.message.banner@1": {
				ID:         "webmail.message.banner@1",
				Kind:       "ui_slot",
				Version:    "1",
				State:      StateDeprecated,
				ReplacedBy: "workspace.mail.message.banner@1",
			},
			"webmail.compose.toolbar@1": {
				ID:         "webmail.compose.toolbar@1",
				Kind:       "ui_slot",
				Version:    "1",
				State:      StateDeprecated,
				ReplacedBy: "workspace.mail.compose.toolbar@1",
			},
			"webmail.settings.nav@1": {
				ID:         "webmail.settings.nav@1",
				Kind:       "ui_slot",
				Version:    "1",
				State:      StateDeprecated,
				ReplacedBy: "workspace.settings.nav@1",
			},
			"console.plugin.settings@1": {
				ID:       "console.plugin.settings@1",
				Kind:     "ui_slot",
				Version:  "1",
				State:    StateActive,
				ScopedTo: "console.plugin.detail",
			},
			"console.menu@1": {
				ID:      "console.menu@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.home.widget@1": {
				ID:      "workspace.home.widget@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.command.action@1": {
				ID:      "workspace.command.action@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.mail.reading.sidebar@1": {
				ID:      "workspace.mail.reading.sidebar@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.calendar.event.toolbar@1": {
				ID:      "workspace.calendar.event.toolbar@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.contacts.detail.panel@1": {
				ID:      "workspace.contacts.detail.panel@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.tasks.item.action@1": {
				ID:      "workspace.tasks.item.action@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
			"workspace.notes.editor.toolbar@1": {
				ID:      "workspace.notes.editor.toolbar@1",
				Kind:    "ui_slot",
				Version: "1",
				State:   StateActive,
			},
		},
		WebmailFeatures: contractMap("webmail_feature", "1",
			"webmail.layout@1",
		),
	}
}

func contractMap(kind, version string, ids ...string) map[string]ContractEntry {
	out := make(map[string]ContractEntry, len(ids))
	for _, id := range ids {
		out[id] = ContractEntry{
			ID:      id,
			Kind:    kind,
			Version: version,
			State:   StateActive,
		}
	}
	return out
}

// ValidateLifecycleTransition enforces D-E15 deprecation window rules when
// upgrading from prev to next CoreContracts:
//   - Within the same major version, no contract may transition to StateRemoved
//     or disappear.
//   - On a major version bump, any contract newly marked StateRemoved or removed
//     must have been StateDeprecated in prev with a non-empty ReplacedBy.
func ValidateLifecycleTransition(prev, next CoreContracts) error {
	prevVer, err := ParseSemVer(prev.UrmailVersion)
	if err != nil {
		return fmt.Errorf("invalid prev urmail_version %q: %w", prev.UrmailVersion, err)
	}
	nextVer, err := ParseSemVer(next.UrmailVersion)
	if err != nil {
		return fmt.Errorf("invalid next urmail_version %q: %w", next.UrmailVersion, err)
	}
	if nextVer.Major < prevVer.Major {
		return fmt.Errorf("major version downgrade from %s to %s is not allowed", prev.UrmailVersion, next.UrmailVersion)
	}

	majorBump := nextVer.Major > prevVer.Major
	groups := []struct {
		kind string
		prev map[string]ContractEntry
		next map[string]ContractEntry
	}{
		{"hook", prev.Hooks, next.Hooks},
		{"capability", prev.Capabilities, next.Capabilities},
		{"event", prev.Events, next.Events},
		{"host_capability", prev.HostCapabilities, next.HostCapabilities},
		{"ui_slot", prev.UISlots, next.UISlots},
		{"webmail_feature", prev.WebmailFeatures, next.WebmailFeatures},
	}

	for _, g := range groups {
		if err := validateGroupTransition(g.kind, g.prev, g.next, majorBump); err != nil {
			return err
		}
	}
	return nil
}

func validateGroupTransition(kind string, prev, next map[string]ContractEntry, majorBump bool) error {
	for id, prevEntry := range prev {
		if prevEntry.State == StateRemoved {
			continue
		}
		nextEntry, exists := next[id]
		removed := !exists || nextEntry.State == StateRemoved
		if !removed {
			continue
		}
		if !majorBump {
			return fmt.Errorf("D-E15 violation: %s contract %q cannot be removed within the same major version", kind, id)
		}
		if prevEntry.State != StateDeprecated || prevEntry.ReplacedBy == "" {
			return fmt.Errorf("D-E15 violation: %s contract %q cannot be removed on major bump without prior deprecated state and replaced_by", kind, id)
		}
	}
	return nil
}
