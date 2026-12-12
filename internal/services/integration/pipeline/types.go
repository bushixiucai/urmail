// Package pipeline 实现 M4 邮件管线：message.after_store 异步通知、规则条件/动作扩展、
// 写信模板、附件扫描与归档导出。
//
// 设计要点：
//   - 到达路径只做「入队」：IMAP 水位线推进与任务入队在同一个事务里（保存点保护，入队失败不阻塞投递/通知）；
//   - 所有异步工作走 integration.pipeline_tasks（PostgreSQL 是唯一事实源，SKIP LOCKED 认领，租约回收，
//     指数退避 + 死信，(kind, idempotency_key) 唯一保证同一封邮件同一钩子只会投递一次）；
//   - 每次调用应用前都用当前状态复核授权（应用启用、管理员启用阶段、批准的 scope、邮箱启用范围、成员委托），
//     撤销立即生效；
//   - 载荷只含元数据；摘要片段与附件内容都需要额外的显式授权。
package pipeline

import (
	"errors"
	"slices"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 管线阶段（管理员按应用启用/关闭，存于 plugin_pipeline_settings.stages）。
const (
	StageAfterStore      = "after_store"
	StageRuleExt         = "rule_ext"
	StageComposeTemplate = "compose_template"
	StageAttachmentScan  = "attachment_scan"
	StageArchiveExport   = "archive_export"
)

// AllStages 是全部阶段（顺序即控制台展示顺序）。
var AllStages = []string{StageAfterStore, StageRuleExt, StageComposeTemplate, StageAttachmentScan, StageArchiveExport}

// 任务种类。
const (
	KindAfterStore     = "after_store"
	KindRuleEval       = "rule_eval"
	KindRuleAction     = "rule_action"
	KindAttachmentScan = "attachment_scan"
)

// 任务状态。
const (
	TaskPending   = "pending"
	TaskRunning   = "running"
	TaskSucceeded = "succeeded"
	TaskDead      = "dead"
	TaskCanceled  = "canceled"
)

// 附件扫描失败策略。
const (
	FailOpen   = "open"
	FailClosed = "closed"
)

// 稳定的错误码（写入 last_error_code，也用于控制台展示；不含任何载荷内容）。
const (
	CodeNotAuthorized = "not_authorized"
	CodeTimeout       = "timeout"
	CodeAppError      = "app_error"
	CodeHostError     = "host_error"
	CodeBudget        = "budget_exceeded"
	CodeInvalid       = "invalid_response"
	CodeMailAccess    = "mail_access"
	CodePermanent     = "permanent"
)

var (
	// ErrNotAuthorized 表示应用 / 阶段 / 邮箱 / 成员授权中至少有一项不满足。
	ErrNotAuthorized = errors.New("pipeline: not authorized")
	// ErrInvalid 表示输入不合法（规则、设置、导出申请等）。
	ErrInvalid = errors.New("pipeline: invalid input")
	// ErrNotFound 表示对象不存在（或不属于调用者的租户 / 邮箱）。
	ErrNotFound = errors.New("pipeline: not found")
	// ErrQuota 表示超出数量 / 大小配额。
	ErrQuota = errors.New("pipeline: quota exceeded")
)

// 限额。
const (
	MaxRulesPerMailbox   = 50
	MaxConditionsPerRule = 8
	MaxActionsPerRule    = 5
	MaxParamsBytes       = 2048
	MaxTemplatesPerApp   = 24
	MaxTemplatesListed   = 100
	MaxSnippetRunes      = 240
	MaxAttachmentsScan   = 8
	DefaultScanMaxBytes  = 8 << 20
	ScanCacheTTL         = 24 * time.Hour
	MaxExportMessages    = 100000
	MaxExportBytes       = 32 << 20
	ExportBatchMessages  = 20
	ExportBatchBytes     = 4 << 20
	ExportTTL            = 24 * time.Hour
	MaxExportMailboxes   = 50
)

// DeclaredStages 返回清单声明了的管线阶段。
func DeclaredStages(m plugin.Manifest) []string {
	var out []string
	if m.Providers != nil {
		ext := m.Providers.Ext
		if len(ext[plugingo.ProviderAfterStore]) > 0 {
			out = append(out, StageAfterStore)
		}
		if len(ext[plugingo.ProviderRuleCondition]) > 0 || len(ext[plugingo.ProviderRuleAction]) > 0 {
			out = append(out, StageRuleExt)
		}
		if len(ext[plugingo.ProviderComposeTemplate]) > 0 {
			out = append(out, StageComposeTemplate)
		}
		if len(ext[plugingo.ProviderAttachmentScan]) > 0 {
			out = append(out, StageAttachmentScan)
		}
		if len(ext[plugingo.ProviderArchiveExport]) > 0 {
			out = append(out, StageArchiveExport)
		}
	}
	if !slices.Contains(out, StageAttachmentScan) {
		for _, h := range m.Hooks {
			if h.Stage == contracts.HookStageAttachmentScan {
				out = append(out, StageAttachmentScan)
				break
			}
		}
	}
	return out
}

// Settings 是单个应用的管线设置（实例级，管理员配置）。零值 = 全部关闭。
type Settings struct {
	PluginID       string    `json:"plugin_id"`
	Stages         []string  `json:"stages"`
	TimeoutMS      int       `json:"timeout_ms"`
	ScanFailMode   string    `json:"scan_fail_mode"`
	ContentGranted bool      `json:"content_granted"`
	MaxPerMinute   int       `json:"max_per_minute"`
	DailyBudget    int       `json:"daily_budget"`
	UpdatedBy      string    `json:"updated_by,omitempty"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

// DefaultSettings 返回应用没有设置行时的默认值：所有阶段关闭。
func DefaultSettings(pluginID string) Settings {
	return Settings{PluginID: pluginID, Stages: []string{}, ScanFailMode: FailOpen, MaxPerMinute: 120, DailyBudget: 100000}
}

// StageEnabled 报告阶段是否被管理员启用。
func (s Settings) StageEnabled(stage string) bool { return slices.Contains(s.Stages, stage) }

// Stats 是控制台「邮件管线」面板展示的计数（最近 24 小时）。
type Stats struct {
	AfterStoreDelivered int64 `json:"after_store_delivered"`
	AfterStorePending   int64 `json:"after_store_pending"`
	AfterStoreDead      int64 `json:"after_store_dead"`
	RuleActionsApplied  int64 `json:"rule_actions_applied"`
	RuleActionsFailed   int64 `json:"rule_actions_failed"`
	ScanFindings        int64 `json:"scan_findings"`
	ScanQuarantined     int64 `json:"scan_quarantined"`
	ExportsSucceeded    int64 `json:"exports_succeeded"`
	ExportsFailed       int64 `json:"exports_failed"`
}
