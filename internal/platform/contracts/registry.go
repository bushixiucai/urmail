package contracts

import (
	"fmt"
	"slices"
	"strings"

	urmail "github.com/bushixiucai/urmail"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// Current core platform contract versions.
const (
	// CurrentPluginHostABI 为 3.1.0：在 3.0.0 之上新增通用宿主入口 host_call(capability@N, op, payload)
	// （EX-20，minor 扩展）；既有宿主函数不变，应用用 compatibility.host_abi 下限表达依赖，
	// 不再单设 host_call 版本字段。
	CurrentPluginHostABI = "3.1.0"
	CurrentPluginHostAPI = "1.0.0"
	CurrentWebmailAPI    = "1.2.0"
	// CurrentCoreSDK 为 3.1.0（minor 递增，纯增量）：M0 起支持 providers.ext、events_published、
	// compatibility.dsl 与 cap:<app_id>.* 能力命名空间。
	CurrentCoreSDK = "3.1.0"
	// CurrentDSL 是核心内置声明式视图 DSL 渲染器的版本（SemVer，用于 compatibility.dsl 范围协商）。
	// M2 起为 "1.0.0"：主版本 1 对应文档字段 `dsl: 1`（见 internal/domain/dsl.CurrentDSL）。
	// 清单声明了 compatibility.dsl 而核心渲染器版本为空时评估为不兼容（kind=dsl）；
	// 版本号只增不减，minor 表示新增可选原语 / 属性，major 变化意味着不兼容的文档格式。
	CurrentDSL = "1.0.0"
	// NewFieldsMinCoreVersion 是首个理解 M0 新增清单字段（providers.ext、events_published、
	// compatibility.dsl、cap: 能力、core:workspace/collections/jobs/broker 宿主能力、订阅自定义事件）
	// 的核心版本。Manifest v5 不升版本，Manifest 严格解析会让旧核心拒绝这些字段，
	// 因此使用这些字段的清单必须声明 compatibility.urmail_version 下限不低于该版本，
	// 以便 Catalog 对旧核心过滤（EX-04、§5.14）。
	NewFieldsMinCoreVersion = "2.7.0"
	// DeclarativeMinCoreVersion 是首个能运行纯声明式应用（runtime:"declarative"，EX-08 / EX-30）的核心版本。
	// 声明式应用不含任何可执行内容，完全由核心渲染与执行，因此旧核心的严格解析与运行时都无法处理它；
	// 清单必须声明不低于该版本的 compatibility.urmail_version 下限（独立于 NewFieldsMinCoreVersion，
	// 后者只覆盖 M0 的新增字段）。
	DeclarativeMinCoreVersion = "2.7.0"
)

// 宿主能力 ID（host_capabilities[] 与 host_call 的 capability 参数）。
const (
	HostCapabilityAPI      = "core:api@1"
	HostCapabilityKV       = "core:kv@1"
	HostCapabilityHTTP     = "net:http@1"
	HostCapabilityIMAPSMTP = "net:imap_smtp@1"
	// 以下四项在 M0 仅注册占位：清单可声明并经管理员批准，但 host_call 在 M1 之前
	// 对其返回 CAPABILITY_UNAVAILABLE（处理器随 M1 实现，EX-21）。
	HostCapabilityWorkspace   = "core:workspace@1"
	HostCapabilityCollections = "core:collections@1"
	HostCapabilityJobs        = "core:jobs@1"
	HostCapabilityBroker      = "core:broker@1"
)

// PlaceholderHostCapabilities 返回 M0 仅占位（处理器尚未实现）的宿主能力。
func PlaceholderHostCapabilities() []string {
	return []string{HostCapabilityWorkspace, HostCapabilityCollections, HostCapabilityJobs, HostCapabilityBroker}
}

// IsPlaceholderHostCapability 判断宿主能力是否为 M0 占位（已注册但处理器未实现）。
func IsPlaceholderHostCapability(id string) bool {
	return slices.Contains(PlaceholderHostCapabilities(), id)
}

// coreVersion is embedded at compile time from the repository root VERSION file.
// It is validated during init so a broken build can never silently fall back to "1.0.0".
var coreVersion = urmail.CoreVersion()

func init() {
	parsed, err := ParseSemVer(coreVersion)
	if err != nil {
		panic(fmt.Sprintf("contracts: invalid embedded VERSION %q: %v", coreVersion, err))
	}
	floor, err := ParseSemVer(NewFieldsMinCoreVersion)
	if err != nil {
		panic(fmt.Sprintf("contracts: invalid NewFieldsMinCoreVersion %q: %v", NewFieldsMinCoreVersion, err))
	}
	if CompareSemVer(parsed, floor) < 0 {
		panic(fmt.Sprintf("contracts: embedded VERSION %q is below NewFieldsMinCoreVersion %q", coreVersion, NewFieldsMinCoreVersion))
	}
}

// CoreVersion returns the compile-time embedded urMail semantic version (from VERSION).
// It never depends on environment variables, ldflags, or git commit SHAs.
func CoreVersion() string {
	return coreVersion
}

// Hook modes describe how a registered hook is dispatched.
const (
	// HookModeStage hooks run through the synchronous stage pipeline (hooks[].stage).
	HookModeStage = "stage"
	// HookModeFilter hooks are legacy filter hooks that v4 plugins bound to
	// through backend_hooks[] with type "filter".
	// 已退役，保留解析（仅用于历史包识别与回滚评估，v5 不再接受新注册）。
	HookModeFilter = "filter"
	// HookModeAction hooks are fire-and-forget actions bound through
	// backend_hooks[] with type "action".
	// 已退役，保留解析（仅用于历史包识别与回滚评估，v5 不再接受新注册）。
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
	// Owner 是声明该事件 / 能力的应用 ID；内建（核心）契约为空。仅来自注册表快照的条目有值，
	// 此类条目的生命周期由所属应用管理，不受核心 D-E15 窗口约束。
	Owner string `json:"owner,omitempty"`
	// Subject 是自定义事件的主体（EventSubjectMailbox / EventSubjectAdmin）。
	Subject string `json:"subject,omitempty"`
	// Placeholder 标记已注册但处理器尚未实现的占位契约（M0 的四项 core:* 宿主能力）。
	Placeholder bool `json:"placeholder,omitempty"`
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
	CoreSDK          string                   `json:"core_sdk"`
	Hooks            map[string]ContractEntry `json:"hooks"`
	Capabilities     map[string]ContractEntry `json:"capabilities"`
	Events           map[string]ContractEntry `json:"events"`
	HostCapabilities map[string]ContractEntry `json:"host_capabilities"`
	WebmailFeatures  map[string]ContractEntry `json:"webmail_features,omitempty"`
	Providers        map[string]ContractEntry `json:"providers"`
	UIActions        map[string]ContractEntry `json:"ui_actions"`
	AITasks          map[string]ContractEntry `json:"ai_tasks"`
	// DSL 是核心 DSL 渲染器版本（空串 = 尚无渲染器）。
	DSL string `json:"dsl,omitempty"`
	// Extension 非 nil 表示这是含注册表快照的评估（CurrentContracts）；nil 表示仅内建契约，
	// 评估结果只是「下限」（CompatibilityReport.LowerBound）。
	Extension *ExtensionSnapshot `json:"extension,omitempty"`

	// descriptors 是叠加后的契约描述符集合；零值表示仅内建。
	descriptors DescriptorSet
}

// Descriptors 返回该注册表可见的契约描述符集合（内建 + 快照叠加）。
func (c CoreContracts) Descriptors() DescriptorSet {
	if c.descriptors.Len() > 0 {
		return c.descriptors
	}
	return BuiltinDescriptors()
}

// NormalizeCoreVersion normalizes a core version string into a valid SemVer string.
// Empty and non-SemVer build identifiers (such as git SHAs, "dev", or "snapshot")
// fall back to the compile-time embedded CoreVersion() from VERSION — never "1.0.0".
func NormalizeCoreVersion(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || strings.EqualFold(trimmed, "dev") || strings.EqualFold(trimmed, "snapshot") {
		return CoreVersion()
	}
	if !strings.Contains(trimmed, ".") {
		return CoreVersion()
	}
	if _, err := ParseSemVer(trimmed); err != nil {
		return CoreVersion()
	}
	return strings.TrimPrefix(trimmed, "v")
}

// RunningCoreContracts returns the built-in contract registry for the currently
// running binary, always anchored to the compile-time embedded CoreVersion().
// Runtime compatibility checks MUST use this (or overlay a snapshot on top of it)
// rather than passing external version strings or build SHAs.
func RunningCoreContracts() CoreContracts {
	return CurrentCoreContracts(CoreVersion())
}

// ContractsForVersion returns the built-in contract registry for an explicit target
// or historical SemVer string (for upgrade preflight, rollback evaluation, and tests).
// Unlike NormalizeCoreVersion, invalid or non-SemVer inputs return an error instead
// of silently falling back.
func ContractsForVersion(urmailVersion string) (CoreContracts, error) {
	trimmed := strings.TrimSpace(urmailVersion)
	if trimmed == "" || !strings.Contains(trimmed, ".") {
		return CoreContracts{}, fmt.Errorf("contracts: invalid core version %q: must be SemVer", urmailVersion)
	}
	if _, err := ParseSemVer(trimmed); err != nil {
		return CoreContracts{}, fmt.Errorf("contracts: invalid core version %q: %w", urmailVersion, err)
	}
	return CurrentCoreContracts(strings.TrimPrefix(trimmed, "v")), nil
}

// ValidateRunningContracts verifies that a CoreContracts value used for live boot
// reconciliation is self-consistent with this compiled binary's embedded version
// and contract baseline. Any mismatch indicates a broken version wiring and must
// abort boot reconciliation rather than disabling installed plugins.
func ValidateRunningContracts(core CoreContracts) error {
	parsed, err := ParseSemVer(core.UrmailVersion)
	if err != nil {
		return fmt.Errorf("contracts: invalid running core version %q: %w", core.UrmailVersion, err)
	}
	floor, err := ParseSemVer(NewFieldsMinCoreVersion)
	if err != nil {
		return fmt.Errorf("contracts: invalid floor %q: %w", NewFieldsMinCoreVersion, err)
	}
	if CompareSemVer(parsed, floor) < 0 {
		return fmt.Errorf("contracts: running core version %q is below compiled baseline %q", core.UrmailVersion, NewFieldsMinCoreVersion)
	}
	if core.PluginHostABI != CurrentPluginHostABI || core.CoreSDK != CurrentCoreSDK {
		return fmt.Errorf("contracts: running contracts (host_abi=%q, core_sdk=%q) do not match compiled binary (host_abi=%q, core_sdk=%q)",
			core.PluginHostABI, core.CoreSDK, CurrentPluginHostABI, CurrentCoreSDK)
	}
	return nil
}

// CurrentCoreContracts returns the built-in contract registry for the given urmailVersion.
// 它是纯函数，只返回内建契约，不依赖任何运行时状态（EX-29）；需要叠加已安装应用声明的
// 自定义事件 / 能力时使用 CurrentContracts。仅用它做评估的结果是「下限评估」。
func CurrentCoreContracts(urmailVersion string) CoreContracts {
	hostABI, coreSDK, dslVer := CurrentPluginHostABI, CurrentCoreSDK, CurrentDSL
	if parsed, err := ParseSemVer(urmailVersion); err == nil {
		switch {
		case parsed.Major < 2:
			// Upgrade preflight and package recovery can explicitly evaluate an
			// installed release from the previous core generation.
			hostABI, coreSDK, dslVer = "2.0.0", "2.0.0", ""
		case parsed.Major == 2 && parsed.Minor < 7:
			// 2.0.0 .. 2.6.x shipped with Host ABI 3.0.0 / Core SDK 3.0.0
			// (before 2.7.0 introduced host_call in 3.1.0 and declarative DSL).
			hostABI, coreSDK, dslVer = "3.0.0", "3.0.0", ""
		}
	}
	core := CoreContracts{
		UrmailVersion: urmailVersion,
		PluginHostABI: hostABI,
		PluginHostAPI: CurrentPluginHostAPI,
		WebmailAPI:    CurrentWebmailAPI,
		CoreSDK:       coreSDK,
		DSL:           dslVer,
		Hooks: map[string]ContractEntry{
			"smtp.inbound@1":    hookEntry("smtp.inbound@1", HookModeStage, ""),
			"smtp.submission@1": hookEntry("smtp.submission@1", HookModeStage, ""),
			// message.before_store@1 is evaluated by the same milter pass as smtp.inbound@1.
			"message.before_store@1":     hookEntry("message.before_store@1", HookModeStage, "smtp.inbound@1"),
			"auth.before_login@1":        hookEntry("auth.before_login@1", HookModeStage, ""),
			"mail.compose.before_send@1": hookEntry("mail.compose.before_send@1", HookModeStage, ""),
		},
		Capabilities: map[string]ContractEntry{
			"ai.assistant@1":     capabilityEntry("ai.assistant@1", CardinalityMulti),
			"mail.source@1":      capabilityEntry("mail.source@1", CardinalityMulti),
			"approval.channel@1": capabilityEntry("approval.channel@1", CardinalityMulti),
		},
		Events: contractMap("event", "1", builtinEventIDs...),
		HostCapabilities: contractMap("host_capability", "1",
			HostCapabilityAPI,
			HostCapabilityKV,
			HostCapabilityHTTP,
			HostCapabilityIMAPSMTP,
		),
		WebmailFeatures: contractMap("webmail_feature", "1",
			"webmail.layout@1",
		),
		Providers: contractMap("provider", "1",
			plugingo.ProviderNavigation, plugingo.ProviderWidget, plugingo.ProviderSettings,
			plugingo.ProviderSearch, plugingo.ProviderNotificationSource, plugingo.ProviderNotificationChannel,
			plugingo.ProviderEvent, plugingo.ProviderMailSource, plugingo.ProviderCalendarSource,
			plugingo.ProviderContactsSource, plugingo.ProviderUIAction, plugingo.ProviderCapability, plugingo.ProviderAITask,
		),
		UIActions: contractMap("ui_action", "1",
			"command.actions", "mail.message.toolbar", "mail.compose.toolbar", "mail.reading.sidebar",
			"notes.editor.toolbar", "tasks.item.actions", "settings.tabs",
			// M2-C 插槽预埋（UI 契约 2 内新增，since 记录于 sdk/ui-contract.json）。
			"mail.message.row.badge", "mail.message.banner", "mail.folder.actions",
			"contacts.card", "contacts.actions",
			"calendar.event.detail", "calendar.event.actions",
			"tasks.item.detail", "notes.note.sidebar",
			"directory.person.card", "search.result.actions", "home.widgets",
		),
		AITasks: contractMap("ai_task", "1",
			"summary@1", "translate@1", "improve@1", "draft@1", "classify@1", "risk@1",
		),
	}
	if hostABI != "2.0.0" {
		// M4：附件扫描的 inline 阶段（HookStageAttachmentScan），floor 见 PipelineMinCoreVersion。
		core.Hooks[HookStageAttachmentScan] = hookEntry(HookStageAttachmentScan, HookModeStage, "")
		// M0 占位宿主能力（EX-21）：已注册、可声明与批准；处理器 M1 才实现。
		for _, id := range PlaceholderHostCapabilities() {
			core.HostCapabilities[id] = ContractEntry{ID: id, Kind: "host_capability", Version: "1", State: StateActive, Placeholder: true}
		}
	}
	if hostABI == "2.0.0" {
		// The previous contract is needed to evaluate historical packages during rollback.
		legacy := hookEntry("mail.message.render_meta@1", HookModeFilter, "")
		legacy.State, legacy.ReplacedBy = StateDeprecated, plugingo.ProviderUIAction
		core.Hooks[legacy.ID] = legacy
	}
	return core
}

// builtinEventIDs 是核心内建的 16 个事件（EX-28：应用不能发布这些名字）。
var builtinEventIDs = []string{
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
}

// builtinCapabilityIDs 是核心内建的 3 个能力。
var builtinCapabilityIDs = []string{"ai.assistant@1", "mail.source@1", "approval.channel@1"}

var (
	builtinEventIDSet      = toSet(builtinEventIDs)
	builtinCapabilityIDSet = toSet(builtinCapabilityIDs)
)

func toSet(ids []string) map[string]struct{} {
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func isBuiltinCapabilityID(id string) bool {
	_, ok := builtinCapabilityIDSet[id]
	return ok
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
		{"provider", prev.Providers, next.Providers},
		{"ui_action", prev.UIActions, next.UIActions},
		{"ai_task", prev.AITasks, next.AITasks},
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
		if prevEntry.Owner != "" {
			// 应用自行声明的事件 / 能力（注册表快照条目）由所属应用管理生命周期，
			// 不受核心契约 D-E15 窗口约束。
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
