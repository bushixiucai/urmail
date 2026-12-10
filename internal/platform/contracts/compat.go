package contracts

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// RequiresAppPlatform reports whether an explicitly versioned core requires
// v5 application packages and v3 themes.
func RequiresAppPlatform(coreVersion string) bool {
	current, err := ParseSemVer(coreVersion)
	return err == nil && current.Major >= 2
}

func checkAppPlatformSchema(failed *[]FailedContract, core string, actual, required int) {
	if RequiresAppPlatform(core) && actual != required {
		*failed = append(*failed, FailedContract{
			Kind: "manifest_schema", ID: "schema_version",
			Required: fmt.Sprint(required), Actual: fmt.Sprint(actual),
		})
	}
}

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

// BackendHookSpec describes a plugin backend_hooks[] registration (a filter or
// action bound to a named core hook) for compatibility and permission-diff
// evaluation. Identity is (Type, Hook, Priority): moving a hook earlier in the
// chain is a new registration.
type BackendHookSpec struct {
	Hook             string `json:"hook"`
	Type             string `json:"type"` // "filter" | "action"
	Priority         int    `json:"priority,omitempty"`
	TimeoutMS        int    `json:"timeout_ms,omitempty"`
	FailPolicy       string `json:"fail_policy,omitempty"`
	SecurityCritical bool   `json:"security_critical,omitempty"`
}

// Key returns the stable identity string used when reporting a backend hook in
// PermissionDiff.ElevatedHooks.
func (b BackendHookSpec) Key() string {
	return fmt.Sprintf("backend:%s:%s#p%d", b.Type, b.Hook, b.Priority)
}

// PluginCompatInput holds the contract requirements declared by a plugin manifest.
// A v4 plugin must declare CoreSDK; HostABI and HostAPI are checked when declared.
type PluginCompatInput struct {
	ManifestSchema int    `json:"-"`
	HostABI        string `json:"host_abi,omitempty"`
	HostAPI        string `json:"host_api,omitempty"`
	CoreSDK        string `json:"core_sdk,omitempty"`
	UrmailVersion  string `json:"urmail_version"`
	TestedUpTo     string `json:"tested_up_to,omitempty"`
	// UIContract is the minimum core UI contract version the plugin frontend
	// requires (compatibility.ui_contract). Zero means undeclared (== 1).
	UIContract       int               `json:"ui_contract,omitempty"`
	Hooks            []HookCompatSpec  `json:"hooks,omitempty"`
	BackendHooks     []BackendHookSpec `json:"backend_hooks,omitempty"`
	Provides         []string          `json:"provides,omitempty"`
	Events           []string          `json:"events,omitempty"`
	HostCapabilities []string          `json:"host_capabilities,omitempty"`
}

// ThemeCompatInput holds the contract requirements declared by a theme manifest.
type ThemeCompatInput struct {
	ManifestSchema int      `json:"-"`
	WebmailAPI     string   `json:"webmail_api,omitempty"`
	ThemeSDK       string   `json:"theme_sdk,omitempty"`
	CoreSDK        string   `json:"core_sdk,omitempty"`
	UrmailVersion  string   `json:"urmail_version"`
	TestedUpTo     string   `json:"tested_up_to,omitempty"`
	Regions        []string `json:"regions,omitempty"`
	// UIContract is the minimum UI contract version the theme requires
	// (compatibility.ui_contract). Zero means undeclared and is treated as 1.
	UIContract int `json:"ui_contract,omitempty"`
}

// EvaluatePlugin checks whether a plugin's declared requirements are satisfied by core.
//
// core_sdk is mandatory: a plugin that does not declare it is incompatible (there
// is no legacy fallback to host_abi/host_api only). host_abi and host_api are
// checked whenever they are declared.
func EvaluatePlugin(core CoreContracts, in PluginCompatInput) CompatibilityReport {
	var failed []FailedContract
	checkAppPlatformSchema(&failed, core.UrmailVersion, in.ManifestSchema, AppPlatformManifestVersion)

	if strings.TrimSpace(in.CoreSDK) == "" {
		failed = append(failed, FailedContract{
			Kind:     "core_sdk",
			ID:       "core_sdk",
			Required: "compatibility.core_sdk must be declared",
			Actual:   core.CoreSDK,
		})
	} else {
		checkVersionConstraint(&failed, "core_sdk", "core_sdk", in.CoreSDK, core.CoreSDK)
	}
	if strings.TrimSpace(in.HostABI) != "" {
		checkVersionConstraint(&failed, "host_abi", "plugin_host_abi", in.HostABI, core.PluginHostABI)
	}
	if strings.TrimSpace(in.HostAPI) != "" {
		checkVersionConstraint(&failed, "host_api", "plugin_host_api", in.HostAPI, core.PluginHostAPI)
	}
	checkVersionConstraint(&failed, "urmail_version", "urmail_version", in.UrmailVersion, core.UrmailVersion)
	checkUIContract(&failed, in.UIContract)

	hookIDs := make([]string, 0, len(in.Hooks))
	for _, h := range in.Hooks {
		hookIDs = append(hookIDs, h.Stage)
	}
	checkContractRefs(&failed, "hook", core.Hooks, hookIDs)
	checkBackendHookRefs(&failed, core.Hooks, in.BackendHooks)
	checkContractRefs(&failed, "capability", core.Capabilities, in.Provides)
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

func checkUIContract(failed *[]FailedContract, declared int) {
	if err := EvaluateUIContract(declared); err != nil {
		*failed = append(*failed, FailedContract{
			Kind:     "ui_contract",
			ID:       "ui_contract",
			Required: fmt.Sprintf(">=%d", NormalizeUIContract(declared)),
			Actual:   fmt.Sprintf("%d", CurrentUIContract),
		})
	}
}

// checkBackendHookRefs verifies that every backend_hooks[] entry binds to a
// registered, non-removed hook whose dispatch mode matches the declared type.
// Stage-mode hooks must be declared through hooks[].stage instead.
func checkBackendHookRefs(failed *[]FailedContract, registry map[string]ContractEntry, hooks []BackendHookSpec) {
	for _, bh := range hooks {
		id := BackendHookContractID(bh.Hook)
		entry, exists := registry[id]
		switch {
		case !exists:
			*failed = append(*failed, FailedContract{Kind: "hook", ID: id, Required: id, Actual: "missing"})
		case entry.State == StateRemoved:
			*failed = append(*failed, FailedContract{Kind: "hook", ID: id, Required: id, Actual: StateRemoved})
		case entry.Mode != bh.Type:
			*failed = append(*failed, FailedContract{
				Kind:     "hook",
				ID:       id,
				Required: "backend_hooks type " + bh.Type,
				Actual:   "mode " + entry.Mode,
			})
		}
	}
}

// EvaluateTheme checks whether a theme's declared requirements are satisfied by core.
// theme_sdk and core_sdk are optional and checked when declared.
func EvaluateTheme(core CoreContracts, in ThemeCompatInput) CompatibilityReport {
	var failed []FailedContract
	checkAppPlatformSchema(&failed, core.UrmailVersion, in.ManifestSchema, AppPlatformThemeManifestVersion)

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
	checkUIContract(&failed, in.UIContract)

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
	Scopes           []string `json:"scopes,omitempty"`
	DelegatedScopes  []string `json:"delegated_scopes,omitempty"`
	HostCapabilities []string `json:"host_capabilities,omitempty"`
	AllowedHosts     []string `json:"allowed_hosts,omitempty"`
	Routes           []string `json:"routes,omitempty"`
	ProviderAccess   []string `json:"provider_access,omitempty"`
	// Hooks are the SMTP/auth/message stage hooks (manifest hooks[]).
	Hooks []HookCompatSpec `json:"hooks,omitempty"`
	// BackendHooks are the v4 backend_hooks[] registrations.
	BackendHooks []BackendHookSpec `json:"backend_hooks,omitempty"`
}

// PermissionDiff lists any newly added or elevated permissions between two
// plugin versions.
type PermissionDiff struct {
	AddedScopes           []string `json:"added_scopes,omitempty"`
	AddedDelegatedScopes  []string `json:"added_delegated_scopes,omitempty"`
	AddedHostCapabilities []string `json:"added_host_capabilities,omitempty"`
	AddedAllowedHosts     []string `json:"added_allowed_hosts,omitempty"`
	AddedRoutes           []string `json:"added_routes,omitempty"`
	AddedProviderAccess   []string `json:"added_provider_access,omitempty"`
	ElevatedHooks         []string `json:"elevated_hooks,omitempty"`
}

// HasExpansion reports whether any permission was added or any hook was elevated.
func (d PermissionDiff) HasExpansion() bool {
	return len(d.AddedScopes) > 0 ||
		len(d.AddedDelegatedScopes) > 0 ||
		len(d.AddedHostCapabilities) > 0 ||
		len(d.AddedAllowedHosts) > 0 ||
		len(d.AddedRoutes) > 0 ||
		len(d.AddedProviderAccess) > 0 ||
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
		AddedProviderAccess:   diffStrings(oldIn.ProviderAccess, newIn.ProviderAccess),
		ElevatedHooks:         diffElevatedHooks(oldIn.Hooks, oldIn.BackendHooks, newIn.Hooks, newIn.BackendHooks),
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

func diffElevatedHooks(oldHooks []HookCompatSpec, oldBackend []BackendHookSpec, newHooks []HookCompatSpec, newBackend []BackendHookSpec) []string {
	if len(newHooks) == 0 && len(newBackend) == 0 {
		return nil
	}
	oldByKey := make(map[string]hookPolicy, len(oldHooks)+len(oldBackend))
	for _, h := range oldHooks {
		oldByKey[h.Stage] = hookPolicy{NormalizeStageHookTimeoutMS(h.TimeoutMS), h.FailPolicy, h.SecurityCritical}
	}
	for _, h := range oldBackend {
		oldByKey[h.Key()] = hookPolicy{NormalizeBackendHookTimeoutMS(h.TimeoutMS), h.FailPolicy, h.SecurityCritical}
	}
	seen := make(map[string]struct{})
	var elevated []string
	consider := func(key string, nh hookPolicy) {
		if _, done := seen[key]; done {
			return
		}
		oh, exists := oldByKey[key]
		if !exists || isHookElevated(oh, nh) {
			seen[key] = struct{}{}
			elevated = append(elevated, key)
		}
	}
	for _, nh := range newHooks {
		consider(nh.Stage, hookPolicy{NormalizeStageHookTimeoutMS(nh.TimeoutMS), nh.FailPolicy, nh.SecurityCritical})
	}
	for _, nh := range newBackend {
		consider(nh.Key(), hookPolicy{NormalizeBackendHookTimeoutMS(nh.TimeoutMS), nh.FailPolicy, nh.SecurityCritical})
	}
	slices.Sort(elevated)
	return elevated
}

// Effective hook timeouts applied when a manifest omits timeout_ms. They mirror the
// defaults of the plugin host (backend hooks) and of the persisted plugin_hooks rows
// (stage hooks), so an omitted timeout compares equal to an explicit one.
const (
	DefaultStageHookTimeoutMS   = 1000
	DefaultBackendHookTimeoutMS = 500
)

// NormalizeStageHookTimeoutMS returns the effective timeout of a stage hook.
func NormalizeStageHookTimeoutMS(ms int) int {
	if ms <= 0 {
		return DefaultStageHookTimeoutMS
	}
	return ms
}

// NormalizeBackendHookTimeoutMS returns the effective timeout of a backend hook.
func NormalizeBackendHookTimeoutMS(ms int) int {
	if ms <= 0 {
		return DefaultBackendHookTimeoutMS
	}
	return ms
}

// hookPolicy is the security-relevant subset shared by stage and backend hooks.
// timeoutMS is always the normalized (effective) timeout.
type hookPolicy struct {
	timeoutMS        int
	failPolicy       string
	securityCritical bool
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

func isHookElevated(oldHook, newHook hookPolicy) bool {
	if !oldHook.securityCritical && newHook.securityCritical {
		return true
	}
	if normalizeFailPolicy(oldHook.failPolicy) != "fail_closed" && normalizeFailPolicy(newHook.failPolicy) == "fail_closed" {
		return true
	}
	return newHook.timeoutMS > oldHook.timeoutMS
}
