package plugingo

import "encoding/json"

// 邮件管线（core >= 2.7.0，M4）：邮件到达后的异步通知、规则扩展、写信模板、附件扫描与归档导出。
// 所有契约都通过 manifest 的 providers.ext[<契约 ID>] 声明，核心经 Provider RPC（on_<export>）调用应用；
// 契约 ID 与导出函数名见下面的常量。

const (
	// ProviderAfterStore 邮件落盘后的异步通知（导出 on_after_store）。
	ProviderAfterStore = "message.after_store@1"
	// ProviderRuleCondition 规则自定义条件（导出 on_rule_condition，受限同步，严格超时，失败即不匹配）。
	ProviderRuleCondition = "mail.rule.condition@1"
	// ProviderRuleAction 规则自定义动作（导出 on_rule_action，异步安全动作）。
	ProviderRuleAction = "mail.rule.action@1"
	// ProviderComposeTemplate 写信模板/片段（声明式；动态模板经 ui.action@1 的 on_ui_action 生成）。
	ProviderComposeTemplate = "mail.compose.template@1"
	// ProviderAttachmentScan 附件扫描（deferred 模式经导出 on_attachment_scan；inline 模式走 hooks[] 阶段 HookStageAttachmentScan）。
	ProviderAttachmentScan = "attachment.scan@1"
	// ProviderArchiveExport 归档导出（导出 on_archive_export）。
	ProviderArchiveExport = "archive.export@1"

	// HookStageAttachmentScan 是同步（inline）附件扫描的 hooks[] 阶段；仅 security_critical 钩子可终止投递。
	HookStageAttachmentScan = "attachment.scan@1"

	// RuleTypePrefix 是应用自定义规则条件/动作类型的命名空间：plugin.<app_id>.<name>。
	RuleTypePrefix = "plugin."
)

// 附件扫描裁决。
const (
	ScanVerdictClean      = "clean"
	ScanVerdictSuspicious = "suspicious"
	ScanVerdictInfected   = "infected"
	ScanVerdictError      = "error"
)

// 规则动作可以返回的安全效果；核心只把它们作用于触发规则的那一封邮件、那一个邮箱。
const (
	EffectMarkRead = "mark_read"
	EffectStar     = "star"
	EffectLabel    = "label"
	EffectMove     = "move"
)

// PipelineMessage 是管线各契约共用的邮件元数据；不含正文。Snippet 仅在应用被授予 mail.snippet:read 时出现。
type PipelineMessage struct {
	// MessageID 是 RFC 5322 Message-ID；缺失时核心用 "uid:<uidvalidity>:<uid>" 兜底，保证幂等键稳定。
	MessageID      string   `json:"message_id"`
	MailboxID      int64    `json:"mailbox_id"`
	Folder         string   `json:"folder"`
	UID            uint32   `json:"uid"`
	UIDValidity    uint32   `json:"uid_validity"`
	From           string   `json:"from,omitempty"`
	To             []string `json:"to,omitempty"`
	Subject        string   `json:"subject,omitempty"`
	ReceivedAt     string   `json:"received_at,omitempty"`
	Size           int64    `json:"size,omitempty"`
	HasAttachments bool     `json:"has_attachments,omitempty"`
	Flags          []string `json:"flags,omitempty"`
	Snippet        string   `json:"snippet,omitempty"`
}

// AfterStoreRequest 是 message.after_store@1 的 Provider 载荷（Operation = "deliver"）。
// IdempotencyKey 对同一封邮件 + 同一个钩子恒定：应用应据此去重（核心保证至少一次，重试会复用同一键）。
type AfterStoreRequest struct {
	IdempotencyKey string          `json:"idempotency_key"`
	Attempt        int             `json:"attempt"`
	Message        PipelineMessage `json:"message"`
}

// AfterStoreResult 放在 ProviderResponse.Data：Retry=false 表示永久失败，直接进入死信。
type AfterStoreResult struct {
	Retry *bool `json:"retry,omitempty"`
}

// RuleConditionRequest 是 mail.rule.condition@1 的载荷（Operation = "evaluate"）。Type 是声明里的 id（不含命名空间前缀）。
type RuleConditionRequest struct {
	Type    string          `json:"type"`
	Params  json.RawMessage `json:"params,omitempty"`
	Message PipelineMessage `json:"message"`
}

// RuleConditionResult 放在 ProviderResponse.Data；任何错误/超时在核心侧都按「不匹配」处理并记录日志。
type RuleConditionResult struct {
	Match bool `json:"match"`
}

// RuleActionRequest 是 mail.rule.action@1 的载荷（Operation = "apply"）。
type RuleActionRequest struct {
	Type           string          `json:"type"`
	Params         json.RawMessage `json:"params,omitempty"`
	IdempotencyKey string          `json:"idempotency_key"`
	Attempt        int             `json:"attempt"`
	Message        PipelineMessage `json:"message"`
}

// RuleEffect 是动作返回的一个安全效果（见 Effect* 常量）。
type RuleEffect struct {
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

// RuleActionResult 放在 ProviderResponse.Data。副作用也可以通过 core:workspace@1 / core:jobs@1 的 host_call 完成。
type RuleActionResult struct {
	Effects []RuleEffect `json:"effects,omitempty"`
	Retry   *bool        `json:"retry,omitempty"`
}

// ComposeTemplateRequest 是动态模板经 ui.action@1 生成时的载荷（ProviderRequest.Operation = "compose_template"）。
type ComposeTemplateRequest struct {
	TemplateID string            `json:"template_id"`
	Variables  map[string]string `json:"variables,omitempty"`
}

// ComposeTemplateResult 是动态模板的结果：正文按纯文本处理，核心会转义并限制大小，不执行脚本。
type ComposeTemplateResult struct {
	Subject  string `json:"subject,omitempty"`
	BodyText string `json:"body_text"`
}

// HookAttachment 是 attachment.scan 的单个附件：始终带元数据与 SHA256，只有获得管理员「附件内容」授权的应用才有 ContentBase64。
type HookAttachment struct {
	PartID        string `json:"part_id,omitempty"`
	Filename      string `json:"filename,omitempty"`
	ContentType   string `json:"content_type,omitempty"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

// AttachmentScanRequest 是 deferred 模式下 attachment.scan@1 的载荷（Operation = "scan"）。
type AttachmentScanRequest struct {
	Mode        string           `json:"mode"`
	Message     PipelineMessage  `json:"message"`
	Attachments []HookAttachment `json:"attachments"`
}

// AttachmentVerdict 是单个附件的裁决（按 SHA256 对应）。
type AttachmentVerdict struct {
	SHA256  string `json:"sha256"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason,omitempty"`
}

// AttachmentScanResult 放在 ProviderResponse.Data。
type AttachmentScanResult struct {
	Verdicts []AttachmentVerdict `json:"verdicts"`
}

// ScanHookResponse 把裁决折算成 inline 扫描钩子的 HookResponse：
// infected → reject；suspicious → quarantine（需 security_critical 批准，否则被核心降级为 allow）；其余 allow。
func ScanHookResponse(verdicts []AttachmentVerdict) HookResponse {
	out := HookResponse{Action: "allow"}
	for _, v := range verdicts {
		switch v.Verdict {
		case ScanVerdictInfected:
			return HookResponse{Action: "reject", Reason: "attachment infected"}
		case ScanVerdictSuspicious:
			out = HookResponse{Action: "quarantine", Reason: "attachment suspicious", Tags: []string{"attachment-suspicious"}}
		}
	}
	return out
}

// 归档导出操作。
const (
	ArchiveOpBatch  = "batch"
	ArchiveOpFinish = "finish"
)

// ArchiveItem 是导出批次中的一封邮件（已解析；附件字节仅在导出申请显式包含时出现）。
type ArchiveItem struct {
	PipelineMessage
	Cc          []string            `json:"cc,omitempty"`
	Text        string              `json:"text,omitempty"`
	HTML        string              `json:"html,omitempty"`
	Attachments []ArchiveAttachment `json:"attachments,omitempty"`
}

// ArchiveAttachment 是导出邮件的附件。
type ArchiveAttachment struct {
	Filename      string `json:"filename,omitempty"`
	ContentType   string `json:"content_type,omitempty"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256,omitempty"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

// ArchiveExportRequest 是 archive.export@1 的载荷：Operation = "batch" 带 Items；"finish" 在最后一批之后调用。
type ArchiveExportRequest struct {
	ExportID int64         `json:"export_id"`
	Target   string        `json:"target"`
	Format   string        `json:"format"`
	Sequence int           `json:"sequence"`
	Items    []ArchiveItem `json:"items,omitempty"`
}

// ArchiveDownload 是应用交给核心托管的导出产物；核心把它保存为受限下载（限大小、限时、仅发起导出的租户管理员可下）。
type ArchiveDownload struct {
	Filename      string `json:"filename"`
	ContentType   string `json:"content_type"`
	ContentBase64 string `json:"content_base64"`
}

// ArchiveExportResult 放在 ProviderResponse.Data（finish 操作）。
// Download 与 Reference 二选一：Reference 表示应用已把产物推送到自己的目的地（例如对象存储），Reference 只用于展示。
type ArchiveExportResult struct {
	Download  *ArchiveDownload `json:"download,omitempty"`
	Reference string           `json:"reference,omitempty"`
}
