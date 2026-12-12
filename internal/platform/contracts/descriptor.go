package contracts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// 契约描述符（EX-03、EX-28、§5.1.1 注册表改造，M0）。
//
// 描述符把「一个 Provider 契约长什么样」从 Go 代码里的固定 switch 变成数据：
// ID、种类、调用模式、导出函数、超时、scope、声明 / 请求 / 响应的 JSON Schema。
// M0 内建的 13 个 Provider 契约自动生成**等价**描述符，行为与旧路径逐契约一致；
// 描述符集合是「内建 + 可选叠加」，叠加点留给后置的契约包运行时（EX-26），
// M0 不实现任何包加载。新增契约（`mcp.tool@1` 等）在对应里程碑以内建描述符登记。

// 契约描述符的取值常量。
const (
	// ContractKindProvider 是 Provider 类契约（当前唯一支持的描述符种类）。
	ContractKindProvider = "provider"

	// ContractModeCallable 的契约由核心经 Provider RPC 调用应用导出函数。
	ContractModeCallable = "callable"
	// ContractModeDeclarative 的契约只有声明，由核心直接渲染或登记，不调用应用。
	ContractModeDeclarative = "declarative"

	// DefaultProviderExport 是通用可调用导出名的约定值，由 req.contract 区分契约。
	DefaultProviderExport = "on_provider"

	maxDescriptorTimeoutMS = 60_000
)

var (
	descriptorIDPattern     = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*@[1-9][0-9]{0,5}$`)
	descriptorExportPattern = regexp.MustCompile(`^on_[a-z][a-z0-9_]{0,47}$`)
)

// ContractDescriptor 描述一个版本化契约（name@N）。
type ContractDescriptor struct {
	// ID 形如 name@N。
	ID string `json:"id"`
	// Kind 目前仅 ContractKindProvider。
	Kind string `json:"kind"`
	// Mode 为 ContractModeCallable 或 ContractModeDeclarative。
	Mode string `json:"mode"`
	// Export 是 callable 契约的 WASM 导出函数名；declarative 契约为空。
	Export string `json:"export,omitempty"`
	// TimeoutMS 是单次调用的上限；0 表示使用默认 5 秒。
	TimeoutMS int `json:"timeout_ms,omitempty"`
	// Scopes 是声明该契约的应用必须已在 scopes / delegated_scopes 中申请的 scope。
	Scopes []string `json:"scopes,omitempty"`
	// DeclarationSchema 约束 providers.ext[ID] 数组中每个声明对象（M0 子集见 schema.go）。
	DeclarationSchema json.RawMessage `json:"declaration_schema,omitempty"`
	// PayloadSchema 约束调用请求 payload；ResultSchema 约束响应 data。
	PayloadSchema json.RawMessage `json:"payload_schema,omitempty"`
	ResultSchema  json.RawMessage `json:"result_schema,omitempty"`
	// Status 是契约生命周期（StateActive / StateDeprecated / StateRemoved），
	// 与「安装状态」（InstallState）正交。
	Status     string `json:"status"`
	ReplacedBy string `json:"replaced_by,omitempty"`
	// Builtin 标记随核心发布的内建描述符；其声明保存在 Providers 的专用字段中，
	// 不能通过 providers.ext 重复声明。
	Builtin bool `json:"builtin,omitempty"`
	// Field 是内建契约对应的 Providers JSON 字段名（如 "nav"），仅供文档与诊断。
	Field string `json:"field,omitempty"`
}

// Timeout 返回调用超时，未声明时为默认 5 秒。
func (d ContractDescriptor) Timeout() time.Duration {
	if d.TimeoutMS > 0 {
		return time.Duration(d.TimeoutMS) * time.Millisecond
	}
	return defaultProviderTimeout
}

// Validate 检查描述符自身是否合法。
func (d ContractDescriptor) Validate() error {
	if !descriptorIDPattern.MatchString(d.ID) {
		return fmt.Errorf("contract descriptor id %q must look like name@N", d.ID)
	}
	if d.Kind != ContractKindProvider {
		return fmt.Errorf("contract descriptor %q has unsupported kind %q", d.ID, d.Kind)
	}
	switch d.Mode {
	case ContractModeCallable:
		if !descriptorExportPattern.MatchString(d.Export) {
			return fmt.Errorf("contract descriptor %q: callable contracts require an on_* export", d.ID)
		}
	case ContractModeDeclarative:
		if d.Export != "" {
			return fmt.Errorf("contract descriptor %q: declarative contracts must not declare an export", d.ID)
		}
	default:
		return fmt.Errorf("contract descriptor %q has invalid mode %q", d.ID, d.Mode)
	}
	if d.TimeoutMS < 0 || d.TimeoutMS > maxDescriptorTimeoutMS {
		return fmt.Errorf("contract descriptor %q: timeout_ms must be in [0, %d]", d.ID, maxDescriptorTimeoutMS)
	}
	switch d.Status {
	case StateActive, StateDeprecated, StateRemoved:
	default:
		return fmt.Errorf("contract descriptor %q has invalid status %q", d.ID, d.Status)
	}
	if d.Status == StateDeprecated && strings.TrimSpace(d.ReplacedBy) == "" {
		return fmt.Errorf("contract descriptor %q: a deprecated contract requires replaced_by", d.ID)
	}
	for name, schema := range map[string]json.RawMessage{
		"declaration_schema": d.DeclarationSchema,
		"payload_schema":     d.PayloadSchema,
		"result_schema":      d.ResultSchema,
	} {
		if len(bytes.TrimSpace(schema)) == 0 {
			continue
		}
		if err := ValidateSchemaDocument(schema); err != nil {
			return fmt.Errorf("contract descriptor %q %s: %w", d.ID, name, err)
		}
	}
	for _, scope := range d.Scopes {
		if strings.TrimSpace(scope) == "" || strings.ContainsAny(scope, " \t\r\n") {
			return fmt.Errorf("contract descriptor %q has invalid scope %q", d.ID, scope)
		}
	}
	return nil
}

const defaultProviderTimeout = 5 * time.Second

// DescriptorSet 是不可变的描述符集合（内建 + 叠加）。零值为空集合。
type DescriptorSet struct {
	byID map[string]ContractDescriptor
}

// Lookup 按契约 ID 查找描述符。返回值不得被调用方修改其切片 / RawMessage 内容。
func (s DescriptorSet) Lookup(id string) (ContractDescriptor, bool) {
	d, ok := s.byID[id]
	return d, ok
}

// IDs 返回已排序的契约 ID 列表。
func (s DescriptorSet) IDs() []string {
	ids := make([]string, 0, len(s.byID))
	for id := range s.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Len 返回描述符数量。
func (s DescriptorSet) Len() int { return len(s.byID) }

// With 返回叠加 extra 后的新集合；任何非法描述符或与现有 ID 冲突（包括内建 ID）
// 都会使整个叠加失败，不会部分生效。叠加的描述符一律不是内建（Builtin=false）。
func (s DescriptorSet) With(extra ...ContractDescriptor) (DescriptorSet, error) {
	out := make(map[string]ContractDescriptor, len(s.byID)+len(extra))
	for id, d := range s.byID {
		out[id] = d
	}
	for _, d := range extra {
		d.Builtin = false
		d.Field = ""
		if d.Status == "" {
			d.Status = StateActive
		}
		if err := d.Validate(); err != nil {
			return DescriptorSet{}, err
		}
		if _, exists := out[d.ID]; exists {
			return DescriptorSet{}, fmt.Errorf("contract descriptor %q conflicts with an existing contract", d.ID)
		}
		out[d.ID] = d
	}
	return DescriptorSet{byID: out}, nil
}

// Export 返回 callable 契约的导出函数名：先查描述符，未登记时回退到内建表。
// declarative 契约与未知契约返回空串。
func (s DescriptorSet) Export(contract string) string {
	if d, ok := s.byID[contract]; ok {
		if d.Mode != ContractModeCallable {
			return ""
		}
		return d.Export
	}
	return legacyProviderExport(contract)
}

// Timeout 返回契约的调用超时：先查描述符，未登记时回退到内建表。
func (s DescriptorSet) Timeout(contract string) time.Duration {
	if d, ok := s.byID[contract]; ok {
		return d.Timeout()
	}
	return legacyProviderTimeout(contract)
}

// Declares 判断 p 是否声明了 callable 契约 contract 下 id 为 id 的 Provider。
// 内建契约沿用类型化字段的匹配规则；ext 契约要求描述符为 callable 且 ext 声明含该 id。
func (s DescriptorSet) Declares(p Providers, contract, id string) bool {
	d, ok := s.byID[contract]
	if !ok {
		return p.declaresBuiltin(contract, id)
	}
	if d.Builtin {
		return p.declaresBuiltin(contract, id)
	}
	if d.Mode != ContractModeCallable || d.Status == StateRemoved {
		return false
	}
	return slices.ContainsFunc(p.Ext[contract], func(raw json.RawMessage) bool {
		got, _ := ExtDeclarationID(raw)
		return got == id
	})
}

// CallableContracts 返回需要宿主导出函数的契约：内建契约顺序与旧路径一致，
// 之后按 ID 排序追加声明了 ext 且描述符为 callable 的契约。
func (s DescriptorSet) CallableContracts(p Providers) []string {
	ids := p.callableBuiltin()
	extIDs := make([]string, 0, len(p.Ext))
	for id, decls := range p.Ext {
		d, ok := s.byID[id]
		if !ok || d.Builtin || d.Mode != ContractModeCallable || d.Status == StateRemoved || len(decls) == 0 {
			continue
		}
		extIDs = append(extIDs, id)
	}
	sort.Strings(extIDs)
	return append(ids, extIDs...)
}

// ExtDeclarationID 读取 ext 声明对象的 "id" 字段。
func ExtDeclarationID(raw json.RawMessage) (string, bool) {
	var probe struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.ID == "" {
		return "", false
	}
	return probe.ID, true
}

// builtinProviderSpec 是内建 Provider 契约的静态事实，用于生成等价描述符。
type builtinProviderSpec struct {
	id     string
	field  string
	mode   string
	scopes []string
}

// builtinProviderSpecs 与 CurrentCoreContracts 的 Providers 表一一对应（13 个）。
// 导出函数与超时仍由 legacyProviderExport / legacyProviderTimeout 提供，
// 描述符由它们生成，保证等价。
var builtinProviderSpecs = []builtinProviderSpec{
	{plugingo.ProviderNavigation, "nav", ContractModeDeclarative, nil},
	{plugingo.ProviderWidget, "dashboard_widgets", ContractModeCallable, nil},
	{plugingo.ProviderSettings, "settings_sections", ContractModeDeclarative, nil},
	{plugingo.ProviderSearch, "search", ContractModeCallable, []string{"search:query"}},
	{plugingo.ProviderNotificationSource, "notification_sources", ContractModeDeclarative, nil},
	{plugingo.ProviderNotificationChannel, "notification_channels", ContractModeCallable, nil},
	{plugingo.ProviderEvent, "event_subscriptions", ContractModeDeclarative, nil},
	{plugingo.ProviderMailSource, "sources", ContractModeCallable, []string{"source.mail:read"}},
	{plugingo.ProviderCalendarSource, "sources", ContractModeCallable, []string{"source.calendar:read"}},
	{plugingo.ProviderContactsSource, "sources", ContractModeCallable, []string{"source.contacts:read"}},
	{plugingo.ProviderUIAction, "ui_actions", ContractModeCallable, nil},
	{plugingo.ProviderCapability, "capabilities", ContractModeDeclarative, nil},
	{plugingo.ProviderAITask, "ai_tasks", ContractModeCallable, nil},
}

var builtinDescriptors = buildBuiltinDescriptors()

func buildBuiltinDescriptors() DescriptorSet {
	byID := make(map[string]ContractDescriptor, len(builtinProviderSpecs))
	for _, spec := range builtinProviderSpecs {
		d := ContractDescriptor{
			ID:      spec.id,
			Kind:    ContractKindProvider,
			Mode:    spec.mode,
			Status:  StateActive,
			Scopes:  slices.Clone(spec.scopes),
			Builtin: true,
			Field:   spec.field,
		}
		if spec.mode == ContractModeCallable {
			d.Export = legacyProviderExport(spec.id)
			if timeout := legacyProviderTimeout(spec.id); timeout != defaultProviderTimeout {
				d.TimeoutMS = int(timeout / time.Millisecond)
			}
		}
		byID[spec.id] = d
	}
	overlay := append(pipelineDescriptors(), m3Descriptors()...)
	overlay = append(overlay, syncDescriptors()...) // M5：可写来源契约（sync.go）
	set, err := DescriptorSet{byID: byID}.With(overlay...)
	if err != nil {
		panic("contracts: invalid builtin overlay descriptors: " + err.Error())
	}
	return set
}

// BuiltinDescriptors 返回随核心发布的内建描述符集合（13 个 Provider 契约）。
func BuiltinDescriptors() DescriptorSet { return builtinDescriptors }

// 兼容性说明：以下两个函数保持原有导出签名；它们先查内建描述符再回退旧表。

// ProviderExport returns the WASM entry point for a callable contract.
// Declarative contracts and event delivery do not use the Provider RPC.
func ProviderExport(contract string) string {
	return builtinDescriptors.Export(contract)
}

// ProviderTimeout is the maximum time allotted to a provider invocation.
func ProviderTimeout(contract string) time.Duration {
	return builtinDescriptors.Timeout(contract)
}

// legacyProviderExport 是 M0 之前的内建导出表，作为描述符缺失时的回退与等价基线。
func legacyProviderExport(contract string) string {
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

// legacyProviderTimeout 是 M0 之前的内建超时表。
func legacyProviderTimeout(contract string) time.Duration {
	switch contract {
	case plugingo.ProviderSearch:
		return 800 * time.Millisecond
	case plugingo.ProviderAITask:
		return 60 * time.Second
	default:
		return defaultProviderTimeout
	}
}
