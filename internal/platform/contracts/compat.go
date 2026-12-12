package contracts

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// RequiresAppPlatform reports whether an explicitly versioned core requires
// v5 application packages.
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

// CompatibilityReport summarizes the result of evaluating a plugin
// against a CoreContracts snapshot.
type CompatibilityReport struct {
	Compatible      bool             `json:"compatible"`
	WarningUntested bool             `json:"warning_untested"`
	FailedContracts []FailedContract `json:"failed_contracts,omitempty"`
	// ContractStates 列出非 resolved 的契约引用状态（pending / unsupported）。
	// 这些引用不使评估不兼容：它们休眠或被停用，与契约生命周期正交（见 InstallState）。
	ContractStates []ContractInstallStatus `json:"contract_states,omitempty"`
	// LowerBound 为 true 表示本次评估只用了内建契约、没有叠加已安装应用声明的快照（EX-29）：
	// 离线 CLI 的结果只是「下限评估」，含快照的服务端评估可能更严格（发布方已装但未声明）。
	LowerBound     bool      `json:"lower_bound,omitempty"`
	CheckedCoreVer string    `json:"checked_core_ver"`
	CheckedAt      time.Time `json:"checked_at"`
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
	UIContract int `json:"ui_contract,omitempty"`
	// DSL 是应用所需的核心声明式视图 DSL 版本范围（compatibility.dsl，可选）。
	// 含该字段的清单须同时声明 urmail_version 下限（NewFieldsMinCoreVersion）。
	DSL string `json:"dsl,omitempty"`
	// AppID 是被评估应用自身的 ID，用于判定自定义事件 / 能力的命名空间归属；
	// 为空时无法确认归属（自定义能力一律不兼容，自定义事件订阅记为 pending）。
	AppID string `json:"-"`
	// PublishedEvents 是应用自己声明的 events_published，订阅自己发布的事件时据此放行。
	PublishedEvents  []PublishedEvent  `json:"-"`
	Hooks            []HookCompatSpec  `json:"hooks,omitempty"`
	BackendHooks     []BackendHookSpec `json:"backend_hooks,omitempty"`
	Provides         []string          `json:"provides,omitempty"`
	Events           []string          `json:"events,omitempty"`
	HostCapabilities []string          `json:"host_capabilities,omitempty"`
	// RemoteServices 是应用声明的远程服务（M3）；协议版本不被本核心支持时记为 unsupported。
	RemoteServices []RemoteServiceCompat `json:"-"`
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
	checkCapabilityRefs(&failed, core, in)
	states := checkEventRefs(&failed, core, in)
	checkContractRefs(&failed, "host_capability", core.HostCapabilities, in.HostCapabilities)
	checkDSL(&failed, core, in.DSL)
	states = append(states, checkRemoteServices(in.RemoteServices)...)

	return CompatibilityReport{
		Compatible:      len(failed) == 0,
		WarningUntested: isUntested(core.UrmailVersion, in.TestedUpTo),
		FailedContracts: failed,
		ContractStates:  states,
		LowerBound:      core.Extension == nil,
		CheckedCoreVer:  core.UrmailVersion,
		CheckedAt:       time.Now().UTC(),
	}
}

// checkDSL 评估 compatibility.dsl：核心没有 DSL 渲染器（CurrentDSL 为空）时声明了 dsl 的应用不兼容。
func checkDSL(failed *[]FailedContract, core CoreContracts, required string) {
	required = strings.TrimSpace(required)
	if required == "" {
		return
	}
	if strings.TrimSpace(core.DSL) == "" {
		*failed = append(*failed, FailedContract{Kind: "dsl", ID: "dsl", Required: required, Actual: "unsupported"})
		return
	}
	checkVersionConstraint(failed, "dsl", "dsl", required, core.DSL)
}

// checkCapabilityRefs 校验 provides[]：内建能力须存在且未移除；以 cap: 开头的自定义能力
// 只能由命名空间所属应用声明（EX-28）。
func checkCapabilityRefs(failed *[]FailedContract, core CoreContracts, in PluginCompatInput) {
	for _, id := range in.Provides {
		entry, exists := core.Capabilities[id]
		switch {
		case exists && entry.Owner != "" && entry.Owner != in.AppID:
			*failed = append(*failed, FailedContract{
				Kind: "capability", ID: id, Required: "namespace owned by " + in.AppID, Actual: "owned by " + entry.Owner,
			})
		case exists && entry.State == StateRemoved:
			*failed = append(*failed, FailedContract{Kind: "capability", ID: id, Required: id, Actual: StateRemoved})
		case exists:
			// 内建能力，或属于自己的快照条目。
		case IsExtensionCapabilityID(id):
			if !HasCapabilityNamespace(id, in.AppID) {
				actual := "foreign namespace"
				if in.AppID == "" {
					actual = "owner application unknown"
				}
				*failed = append(*failed, FailedContract{
					Kind: "capability", ID: id, Required: "cap:" + in.AppID + ".<name>@N", Actual: actual,
				})
			}
		default:
			*failed = append(*failed, FailedContract{Kind: "capability", ID: id, Required: id, Actual: "missing"})
		}
	}
}

// checkEventRefs 校验订阅的事件，口径 =「内建 ∪ 命名空间规则」（EX-28）。
//
// 保守策略（订阅他人自定义事件）：安装期不能要求发布方已安装，否则出现安装顺序依赖。因此
//   - 事件在内建表 / 快照中已登记 → 通过（removed 则失败）；
//   - 属于应用自己的命名空间 → 必须在自己的 events_published 中声明，否则失败（防笔误与伪造）；
//   - 他人命名空间且发布方已在快照 Apps 中却未声明该事件 → 失败（权威清单没有它，订阅必然落空）；
//   - 他人命名空间且发布方不在快照中（或没有快照，离线下限评估）→ 允许声明，记为 pending：
//     休眠、不投递，待发布方安装并声明后才解析为 resolved；运行期投递仍按已安装应用解析。
func checkEventRefs(failed *[]FailedContract, core CoreContracts, in PluginCompatInput) []ContractInstallStatus {
	own := make(map[string]struct{}, len(in.PublishedEvents))
	if in.AppID != "" {
		for _, ev := range in.PublishedEvents {
			if id, err := ResolvePublishedEventID(in.AppID, ev); err == nil {
				own[id] = struct{}{}
			}
		}
	}
	var states []ContractInstallStatus
	for _, id := range in.Events {
		if _, ok := own[id]; ok {
			continue
		}
		entry, exists := core.Events[id]
		switch {
		case exists && entry.Owner != "" && entry.Owner == in.AppID:
			// 快照中记录的是旧版本的自己：以本次清单声明为准，未再声明即视为已撤销。
			*failed = append(*failed, FailedContract{Kind: "event", ID: id, Required: id, Actual: "not declared in events_published"})
		case exists && entry.State == StateRemoved:
			*failed = append(*failed, FailedContract{Kind: "event", ID: id, Required: id, Actual: StateRemoved})
		case exists:
			// 内建事件，或他人已声明的自定义事件。
		case !IsExtensionEventID(id):
			*failed = append(*failed, FailedContract{Kind: "event", ID: id, Required: id, Actual: "missing"})
		case in.AppID != "" && HasEventNamespace(id, in.AppID):
			*failed = append(*failed, FailedContract{Kind: "event", ID: id, Required: id, Actual: "not declared in events_published"})
		default:
			publisher, known := core.Extension.publisherOfEvent(id, in.AppID)
			if known {
				*failed = append(*failed, FailedContract{
					Kind: "event", ID: id, Required: id, Actual: "publisher " + publisher + " does not declare it",
				})
				continue
			}
			reason := "publisher not installed"
			if core.Extension == nil {
				reason = "publisher unresolved (built-in contracts only)"
			}
			states = append(states, ContractInstallStatus{Kind: "event", ID: id, State: InstallStatePending, Reason: reason})
		}
	}
	return states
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
	// PublishedEvents 是 events_published[] 解析出的 "<完整事件 ID>:<subject>" 条目（M1，EX-14）。
	PublishedEvents []string `json:"published_events,omitempty"`
	// Provides 只含自定义能力 cap:<app_id>.<name>@N（内建能力沿用既有批准流程，不进差异）。
	Provides []string `json:"provides,omitempty"`
	// Requires 是 requires[] 声明的能力依赖（M1，EX-14）。
	Requires []string `json:"requires,omitempty"`
	// Collections 是声明式应用的集合清单（M2，EX-08，条目为集合名）。仅纯声明式应用填充：
	// 它没有可审查的代码，批准内容就是「它会创建哪些集合、能做哪些白名单操作」。
	Collections []string `json:"collections,omitempty"`
	// DeclarativeOps 是声明式应用的白名单操作与提醒，条目形如 "op:<id>:<kind>[:<collection>]" 与 "reminder:<id>"。
	DeclarativeOps []string `json:"declarative_ops,omitempty"`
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
	// 以下三项随 M1 新增：发布新的自定义事件、对外提供新的自定义能力、新增能力依赖都需要重新批准。
	AddedPublishedEvents []string `json:"added_published_events,omitempty"`
	AddedProvides        []string `json:"added_provides,omitempty"`
	AddedRequires        []string `json:"added_requires,omitempty"`
	// 以下两项随 M2 新增（纯声明式应用）：新增集合、新增白名单操作 / 提醒都需要重新批准。
	AddedCollections    []string `json:"added_collections,omitempty"`
	AddedDeclarativeOps []string `json:"added_declarative_ops,omitempty"`
}

// HasExpansion reports whether any permission was added or any hook was elevated.
func (d PermissionDiff) HasExpansion() bool {
	return len(d.AddedScopes) > 0 ||
		len(d.AddedDelegatedScopes) > 0 ||
		len(d.AddedHostCapabilities) > 0 ||
		len(d.AddedAllowedHosts) > 0 ||
		len(d.AddedRoutes) > 0 ||
		len(d.AddedProviderAccess) > 0 ||
		len(d.ElevatedHooks) > 0 ||
		len(d.AddedPublishedEvents) > 0 ||
		len(d.AddedProvides) > 0 ||
		len(d.AddedRequires) > 0 ||
		len(d.AddedCollections) > 0 ||
		len(d.AddedDeclarativeOps) > 0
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
		AddedPublishedEvents:  diffStrings(oldIn.PublishedEvents, newIn.PublishedEvents),
		AddedProvides:         diffStrings(oldIn.Provides, newIn.Provides),
		AddedRequires:         diffStrings(oldIn.Requires, newIn.Requires),
		AddedCollections:      diffStrings(oldIn.Collections, newIn.Collections),
		AddedDeclarativeOps:   diffStrings(oldIn.DeclarativeOps, newIn.DeclarativeOps),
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
