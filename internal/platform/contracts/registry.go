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
	CurrentCoreSDK       = "2.0.0"
)

// Hook modes describe how a registered hook is dispatched.
const (
	// HookModeStage hooks run through the synchronous stage pipeline (hooks[].stage).
	HookModeStage = "stage"
	// HookModeFilter hooks are WordPress-style filters that plugins may bind to
	// through backend_hooks[] with type "filter".
	HookModeFilter = "filter"
	// HookModeAction hooks are fire-and-forget actions bound through
	// backend_hooks[] with type "action".
	HookModeAction = "action"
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
	// Mode is the dispatch mode of a hook contract (HookModeStage, HookModeFilter
	// or HookModeAction). Empty for non-hook contracts.
	Mode string `json:"mode,omitempty"`
}

// CoreContracts holds the complete contract registry exposed by a specific urMail core version.
type CoreContracts struct {
	UrmailVersion    string                   `json:"urmail_version"`
	PluginHostABI    string                   `json:"plugin_host_abi"`
	PluginHostAPI    string                   `json:"plugin_host_api"`
	WebmailAPI       string                   `json:"webmail_api"`
	ThemeSDK         string                   `json:"theme_sdk"`
	CoreSDK          string                   `json:"core_sdk"`
	Hooks            map[string]ContractEntry `json:"hooks"`
	Capabilities     map[string]ContractEntry `json:"capabilities"`
	Events           map[string]ContractEntry `json:"events"`
	HostCapabilities map[string]ContractEntry `json:"host_capabilities"`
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
		CoreSDK:       CurrentCoreSDK,
		Hooks: map[string]ContractEntry{
			"smtp.inbound@1":    hookEntry("smtp.inbound@1", HookModeStage, ""),
			"smtp.submission@1": hookEntry("smtp.submission@1", HookModeStage, ""),
			// message.before_store@1 is evaluated by the same milter pass as smtp.inbound@1.
			"message.before_store@1":     hookEntry("message.before_store@1", HookModeStage, "smtp.inbound@1"),
			"auth.before_login@1":        hookEntry("auth.before_login@1", HookModeStage, ""),
			"mail.compose.before_send@1": hookEntry("mail.compose.before_send@1", HookModeStage, ""),
			// mail.message.render_meta is the only core filter hook plugins can bind
			// through backend_hooks[] (the stage form is dispatched by the same name).
			"mail.message.render_meta@1": hookEntry("mail.message.render_meta@1", HookModeFilter, ""),
		},
		Capabilities: map[string]ContractEntry{
			"ai.assistant@1":     capabilityEntry("ai.assistant@1", CardinalityMulti),
			"mail.source@1":      capabilityEntry("mail.source@1", CardinalityMulti),
			"approval.channel@1": capabilityEntry("approval.channel@1", CardinalityMulti),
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
		WebmailFeatures: contractMap("webmail_feature", "1",
			"webmail.layout@1",
		),
	}
}

func hookEntry(id, mode, hostedBy string) ContractEntry {
	return ContractEntry{ID: id, Kind: "hook", Version: "1", State: StateActive, Mode: mode, HostedBy: hostedBy}
}

func capabilityEntry(id, cardinality string) ContractEntry {
	return ContractEntry{ID: id, Kind: "capability", Version: "1", State: StateActive, Cardinality: cardinality}
}

// BackendHookContractID maps a backend_hooks[].hook name to its registry id: a
// bare name resolves to the "@1" contract, an explicit "name@N" is used as is.
func BackendHookContractID(hook string) string {
	h := strings.TrimSpace(hook)
	if h == "" || strings.Contains(h, "@") {
		return h
	}
	return h + "@1"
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
