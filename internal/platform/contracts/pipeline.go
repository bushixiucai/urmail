package contracts

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// M4 邮件管线契约：六个新增扩展阶段全部走开放契约注册表（ContractDescriptor），
// 不改 plugingo 里的 13 个内建 Provider 契约，也不改 BuiltinDescriptors() 的计数。

// PipelineMinCoreVersion 是首个理解邮件管线契约（providers.ext 里的 message.after_store@1 等
// 与 hooks[] 的 attachment.scan@1 阶段）的核心版本。声明它们的清单必须声明
// compatibility.urmail_version 下限不低于该版本，旧核心的 Catalog 才能把它们过滤掉。
const PipelineMinCoreVersion = "2.7.0"

// HookStageAttachmentScan 是同步（inline）附件扫描的 hooks[] 阶段。
const HookStageAttachmentScan = plugingo.HookStageAttachmentScan

// 管线契约使用的 scope（均为 core:* 之外的普通 scope，由管理员批准）。
const (
	// ScopePipelineMailRead 允许应用接收 message.after_store 通知（还需成员授权 mail:read）。
	ScopePipelineMailRead = "mail:read"
	// ScopePipelineSnippet 允许 after_store 载荷带邮件摘要片段（需成员委托授权）。
	ScopePipelineSnippet = "mail.snippet:read"
	// ScopeRulesExtend 允许应用注册规则条件/动作。
	ScopeRulesExtend = "mail.rules:extend"
	// ScopeComposeTemplate 允许应用提供写信模板。
	ScopeComposeTemplate = "compose:template"
	// ScopeAttachmentScan 允许应用扫描附件（只拿元数据与 SHA256）。
	ScopeAttachmentScan = "attachment:scan"
	// ScopeAttachmentContent 允许应用读取附件内容；另需管理员为该应用显式授予内容访问（管线设置里的 content_granted）。
	ScopeAttachmentContent = "attachment:scan_content"
	// ScopeArchiveExport 允许应用声明归档导出目标；每次导出还需租户管理员显式发起并授权。
	ScopeArchiveExport = "archive:export"
)

const (
	pipelineIDPattern = `^[a-z][a-z0-9_]{0,39}$`
)

const afterStoreDeclSchema = `{
  "type": "object",
  "required": ["id"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + pipelineIDPattern + `"},
    "label_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "include_snippet": {"type": "boolean"},
    "folders": {"type": "array", "maxItems": 8, "items": {"type": "string", "minLength": 1, "maxLength": 128}},
    "max_per_minute": {"type": "integer", "minimum": 1, "maximum": 600}
  }
}`

const ruleExtDeclSchema = `{
  "type": "object",
  "required": ["id", "label_key"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + pipelineIDPattern + `"},
    "label_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "description_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "params_schema": {"type": "object"}
  }
}`

const composeTemplateDeclSchema = `{
  "type": "object",
  "required": ["id", "label_key"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + pipelineIDPattern + `"},
    "label_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "kind": {"type": "string", "enum": ["static", "dynamic"]},
    "subject": {"type": "string", "maxLength": 200},
    "body_text": {"type": "string", "maxLength": 16000},
    "action": {"type": "string", "pattern": "` + pipelineIDPattern + `"},
    "variables": {"type": "array", "maxItems": 16, "items": {"type": "string", "pattern": "` + pipelineIDPattern + `"}}
  }
}`

const attachmentScanDeclSchema = `{
  "type": "object",
  "required": ["id"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + pipelineIDPattern + `"},
    "label_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "modes": {"type": "array", "minItems": 1, "maxItems": 2, "items": {"type": "string", "enum": ["inline", "deferred"]}},
    "max_bytes": {"type": "integer", "minimum": 1, "maximum": 33554432},
    "content": {"type": "boolean"}
  }
}`

const archiveExportDeclSchema = `{
  "type": "object",
  "required": ["id", "label_key", "formats"],
  "additionalProperties": false,
  "properties": {
    "id": {"type": "string", "pattern": "` + pipelineIDPattern + `"},
    "label_key": {"type": "string", "minLength": 1, "maxLength": 128},
    "formats": {"type": "array", "minItems": 1, "maxItems": 8, "items": {"type": "string", "pattern": "` + pipelineIDPattern + `"}},
    "include_attachments": {"type": "boolean"},
    "max_bytes": {"type": "integer", "minimum": 1, "maximum": 33554432}
  }
}`

// PipelineContractIDs 是 M4 新增的六个契约 ID（声明在 providers.ext 下）。
func PipelineContractIDs() []string {
	return []string{
		plugingo.ProviderAfterStore, plugingo.ProviderRuleCondition, plugingo.ProviderRuleAction,
		plugingo.ProviderComposeTemplate, plugingo.ProviderAttachmentScan, plugingo.ProviderArchiveExport,
	}
}

// IsPipelineContract 报告 id 是否是 M4 管线契约。
func IsPipelineContract(id string) bool {
	for _, c := range PipelineContractIDs() {
		if c == id {
			return true
		}
	}
	return false
}

// pipelineDescriptors 返回 M4 管线契约描述符。回调超时遵循「同步钩子限制」：
// 规则条件是受限同步调用，超时 ≤ 800ms（失败按不匹配）；其余异步契约放宽到秒级。
func pipelineDescriptors() []ContractDescriptor {
	return []ContractDescriptor{
		{
			ID: plugingo.ProviderAfterStore, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: "on_after_store", TimeoutMS: 5000, Scopes: []string{ScopePipelineMailRead},
			DeclarationSchema: json.RawMessage(afterStoreDeclSchema), Status: StateActive,
		},
		{
			ID: plugingo.ProviderRuleCondition, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: "on_rule_condition", TimeoutMS: 800, Scopes: []string{ScopeRulesExtend},
			DeclarationSchema: json.RawMessage(ruleExtDeclSchema), Status: StateActive,
		},
		{
			ID: plugingo.ProviderRuleAction, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: "on_rule_action", TimeoutMS: 5000, Scopes: []string{ScopeRulesExtend},
			DeclarationSchema: json.RawMessage(ruleExtDeclSchema), Status: StateActive,
		},
		{
			// 声明式：静态模板由核心直接渲染；动态模板经 ui.action@1 的 on_ui_action 生成。
			ID: plugingo.ProviderComposeTemplate, Kind: ContractKindProvider, Mode: ContractModeDeclarative,
			Scopes:            []string{ScopeComposeTemplate},
			DeclarationSchema: json.RawMessage(composeTemplateDeclSchema), Status: StateActive,
		},
		{
			ID: plugingo.ProviderAttachmentScan, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: "on_attachment_scan", TimeoutMS: 10000, Scopes: []string{ScopeAttachmentScan},
			DeclarationSchema: json.RawMessage(attachmentScanDeclSchema), Status: StateActive,
		},
		{
			ID: plugingo.ProviderArchiveExport, Kind: ContractKindProvider, Mode: ContractModeCallable,
			Export: "on_archive_export", TimeoutMS: 30000, Scopes: []string{ScopeArchiveExport},
			DeclarationSchema: json.RawMessage(archiveExportDeclSchema), Status: StateActive,
		},
	}
}

// ErrPipelineFloor 表示清单使用了邮件管线契约却没有声明足够高的 urmail_version 下限。
var ErrPipelineFloor = errors.New("contracts: manifest uses mail pipeline contracts newer than its urmail_version floor")

// ValidatePipelineFloor 校验使用了管线契约（used 非空）的清单声明了不低于
// PipelineMinCoreVersion 的 compatibility.urmail_version 下限。used 为空时恒通过。
func ValidatePipelineFloor(urmailVersionRange string, used []string) error {
	if len(used) == 0 {
		return nil
	}
	list := strings.Join(used, ", ")
	if strings.TrimSpace(urmailVersionRange) == "" {
		return fmt.Errorf("%w: %s require compatibility.urmail_version \">=%s\" or higher", ErrPipelineFloor, list, PipelineMinCoreVersion)
	}
	ok, err := RangeExcludesBelow(urmailVersionRange, PipelineMinCoreVersion)
	if err != nil {
		return fmt.Errorf("compatibility.urmail_version %q: %w", urmailVersionRange, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s require compatibility.urmail_version to exclude cores older than %s (got %q)",
			ErrPipelineFloor, list, PipelineMinCoreVersion, urmailVersionRange)
	}
	return nil
}
