package contracts

import (
	"slices"
	"strings"
	"time"
)

// FailedContract records a single compatibility check failure against core contracts.
type FailedContract struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Required string `json:"required"`
	Actual   string `json:"actual"`
}

// CompatibilityReport summarizes the result of evaluating a plugin or theme
// against a CoreContracts snapshot.
type CompatibilityReport struct {
	Compatible      bool             `json:"compatible"`
	WarningUntested bool             `json:"warning_untested"`
	FailedContracts []FailedContract `json:"failed_contracts,omitempty"`
	CheckedCoreVer  string           `json:"checked_core_ver"`
	CheckedAt       time.Time        `json:"checked_at"`
}

// HookCompatSpec describes a plugin hook registration for compatibility and
// permission-diff evaluation.
type HookCompatSpec struct {
	Stage            string `json:"stage"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
	FailPolicy       string `json:"fail_policy,omitempty"`
	SecurityCritical bool   `json:"security_critical,omitempty"`
}

// PluginCompatInput holds the contract requirements declared by a plugin manifest.
type PluginCompatInput struct {
	HostABI          string           `json:"host_abi,omitempty"`
	HostAPI          string           `json:"host_api,omitempty"`
	CoreSDK          string           `json:"core_sdk,omitempty"`
	UrmailVersion    string           `json:"urmail_version"`
	TestedUpTo       string           `json:"tested_up_to,omitempty"`
	Hooks            []HookCompatSpec `json:"hooks,omitempty"`
	Provides         []string         `json:"provides,omitempty"`
	Events           []string         `json:"events,omitempty"`
	HostCapabilities []string         `json:"host_capabilities,omitempty"`
	UISlots          []string         `json:"ui_slots,omitempty"`
	Regions          []string         `json:"regions,omitempty"`
}

// ThemeCompatInput holds the contract requirements declared by a theme manifest.
type ThemeCompatInput struct {
	ThemeType     string   `json:"theme_type"`
	WebmailAPI    string   `json:"webmail_api,omitempty"`
	ThemeSDK      string   `json:"theme_sdk,omitempty"`
	CoreSDK       string   `json:"core_sdk,omitempty"`
	UrmailVersion string   `json:"urmail_version"`
	TestedUpTo    string   `json:"tested_up_to,omitempty"`
	Regions       []string `json:"regions,omitempty"`
}

// EvaluatePlugin checks whether a plugin's declared requirements are satisfied by core.
func EvaluatePlugin(core CoreContracts, in PluginCompatInput) CompatibilityReport {
	var failed []FailedContract

	hasCoreSDK := strings.TrimSpace(in.CoreSDK) != ""
	if hasCoreSDK {
		checkVersionConstraint(&failed, "core_sdk", "core_sdk", in.CoreSDK, core.CoreSDK)
	}
	if !hasCoreSDK || strings.TrimSpace(in.HostABI) != "" {
		checkVersionConstraint(&failed, "host_abi", "plugin_host_abi", in.HostABI, core.PluginHostABI)
	}
	if !hasCoreSDK || strings.TrimSpace(in.HostAPI) != "" {
		checkVersionConstraint(&failed, "host_api", "plugin_host_api", in.HostAPI, core.PluginHostAPI)
	}
	checkVersionConstraint(&failed, "urmail_version", "urmail_version", in.UrmailVersion, core.UrmailVersion)

	hookIDs := make([]string, 0, len(in.Hooks))
	for _, h := range in.Hooks {
		hookIDs = append(hookIDs, h.Stage)
	}
	checkContractRefs(&failed, "hook", core.Hooks, hookIDs)
	checkContractRefs(&failed, "event", core.Events, in.Events)
	checkContractRefs(&failed, "host_capability", core.HostCapabilities, in.HostCapabilities)

	return CompatibilityReport{
		Compatible:      len(failed) == 0,
		WarningUntested: isUntested(core.UrmailVersion, in.TestedUpTo),
		FailedContracts: failed,
		CheckedCoreVer:  core.UrmailVersion,
		CheckedAt:       time.Now().UTC(),
	}
}

// EvaluateTheme checks whether a theme's declared requirements are satisfied by core.
// theme_sdk and core_sdk are optional and checked when declared.
func EvaluateTheme(core CoreContracts, in ThemeCompatInput) CompatibilityReport {
	var failed []FailedContract

	hasCoreSDK := strings.TrimSpace(in.CoreSDK) != ""
	if hasCoreSDK {
		checkVersionConstraint(&failed, "core_sdk", "core_sdk", in.CoreSDK, core.CoreSDK)
	}
	if !hasCoreSDK || strings.TrimSpace(in.WebmailAPI) != "" {
		checkVersionConstraint(&failed, "webmail_api", "webmail_api", in.WebmailAPI, core.WebmailAPI)
	}
	if strings.TrimSpace(in.ThemeSDK) != "" {
		checkVersionConstraint(&failed, "theme_sdk", "theme_sdk", in.ThemeSDK, core.ThemeSDK)
	}
	checkVersionConstraint(&failed, "urmail_version", "urmail_version", in.UrmailVersion, core.UrmailVersion)

	return CompatibilityReport{
		Compatible:      len(failed) == 0,
		WarningUntested: isUntested(core.UrmailVersion, in.TestedUpTo),
		FailedContracts: failed,
		CheckedCoreVer:  core.UrmailVersion,
		CheckedAt:       time.Now().UTC(),
	}
}

func checkVersionConstraint(failed *[]FailedContract, kind, id, required, actual string) {
	ok, err := MatchRange(actual, required)
	if err != nil || !ok {
		*failed = append(*failed, FailedContract{
			Kind:     kind,
			ID:       id,
			Required: required,
			Actual:   actual,
		})
	}
}

func checkContractRefs(failed *[]FailedContract, kind string, registry map[string]ContractEntry, ids []string) {
	for _, id := range ids {
		entry, exists := registry[id]
		if !exists {
			*failed = append(*failed, FailedContract{
				Kind:     kind,
				ID:       id,
				Required: id,
				Actual:   "missing",
			})
			continue
		}
		if entry.State == StateRemoved {
			*failed = append(*failed, FailedContract{
				Kind:     kind,
				ID:       id,
				Required: id,
				Actual:   StateRemoved,
			})
		}
	}
}

func isUntested(coreVerStr, testedUpTo string) bool {
	if testedUpTo == "" {
		return false
	}
	coreVer, err := ParseSemVer(coreVerStr)
	if err != nil {
		return false
	}
	testedVer, err := ParseSemVer(testedUpTo)
	if err != nil {
		return false
	}
	return CompareSemVer(coreVer, testedVer) > 0
}

// PermissionSnapshot captures the security-sensitive permissions declared by a
// plugin version for upgrade diffing.
type PermissionSnapshot struct {
	Scopes           []string         `json:"scopes,omitempty"`
	DelegatedScopes  []string         `json:"delegated_scopes,omitempty"`
	HostCapabilities []string         `json:"host_capabilities,omitempty"`
	AllowedHosts     []string         `json:"allowed_hosts,omitempty"`
	Routes           []string         `json:"routes,omitempty"`
	Hooks            []HookCompatSpec `json:"hooks,omitempty"`
}

// PermissionDiff lists any newly added or elevated permissions between two
// plugin versions.
type PermissionDiff struct {
	AddedScopes           []string `json:"added_scopes,omitempty"`
	AddedDelegatedScopes  []string `json:"added_delegated_scopes,omitempty"`
	AddedHostCapabilities []string `json:"added_host_capabilities,omitempty"`
	AddedAllowedHosts     []string `json:"added_allowed_hosts,omitempty"`
	AddedRoutes           []string `json:"added_routes,omitempty"`
	ElevatedHooks         []string `json:"elevated_hooks,omitempty"`
}

// HasExpansion reports whether any permission was added or any hook was elevated.
func (d PermissionDiff) HasExpansion() bool {
	return len(d.AddedScopes) > 0 ||
		len(d.AddedDelegatedScopes) > 0 ||
		len(d.AddedHostCapabilities) > 0 ||
		len(d.AddedAllowedHosts) > 0 ||
		len(d.AddedRoutes) > 0 ||
		len(d.ElevatedHooks) > 0
}

// ComputePermissionDiff computes the newly added permissions and elevated hooks
// when transitioning from oldIn to newIn.
func ComputePermissionDiff(oldIn, newIn PermissionSnapshot) PermissionDiff {
	return PermissionDiff{
		AddedScopes:           diffStrings(oldIn.Scopes, newIn.Scopes),
		AddedDelegatedScopes:  diffStrings(oldIn.DelegatedScopes, newIn.DelegatedScopes),
		AddedHostCapabilities: diffStrings(oldIn.HostCapabilities, newIn.HostCapabilities),
		AddedAllowedHosts:     diffStrings(oldIn.AllowedHosts, newIn.AllowedHosts),
		AddedRoutes:           diffStrings(oldIn.Routes, newIn.Routes),
		ElevatedHooks:         diffElevatedHooks(oldIn.Hooks, newIn.Hooks),
	}
}

func diffStrings(oldList, newList []string) []string {
	if len(newList) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(oldList))
	for _, s := range oldList {
		seen[s] = struct{}{}
	}
	var added []string
	for _, s := range newList {
		if _, exists := seen[s]; !exists {
			seen[s] = struct{}{}
			added = append(added, s)
		}
	}
	slices.Sort(added)
	return added
}

func diffElevatedHooks(oldHooks, newHooks []HookCompatSpec) []string {
	if len(newHooks) == 0 {
		return nil
	}
	oldByStage := make(map[string]HookCompatSpec, len(oldHooks))
	for _, h := range oldHooks {
		oldByStage[h.Stage] = h
	}
	seen := make(map[string]struct{})
	var elevated []string
	for _, nh := range newHooks {
		if _, done := seen[nh.Stage]; done {
			continue
		}
		oh, exists := oldByStage[nh.Stage]
		if !exists || isHookElevated(oh, nh) {
			seen[nh.Stage] = struct{}{}
			elevated = append(elevated, nh.Stage)
		}
	}
	slices.Sort(elevated)
	return elevated
}

func normalizeFailPolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "fail-closed", "fail_closed":
		return "fail_closed"
	case "fail-open", "fail_open":
		return "fail_open"
	default:
		return strings.ToLower(strings.TrimSpace(policy))
	}
}

func isHookElevated(oldHook, newHook HookCompatSpec) bool {
	if !oldHook.SecurityCritical && newHook.SecurityCritical {
		return true
	}
	if normalizeFailPolicy(oldHook.FailPolicy) != "fail_closed" && normalizeFailPolicy(newHook.FailPolicy) == "fail_closed" {
		return true
	}
	if newHook.TimeoutMS > oldHook.TimeoutMS {
		return true
	}
	return false
}
