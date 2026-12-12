// Package engine 是 M5「可写来源与双向同步」的引擎核心（设计文档 §5–§10、§13、§14，任务 T2）。
//
// 引擎在核心进程内运行（SY-01），以 PostgreSQL 租约 + generation 栅栏认领链路
// （workspace.dav_sources 一行 = 一条链路），一次运行（Run）依次执行：
// 授权复核 → 变更检测 → 拉取分类并应用 → 推送出站队列 → 收尾。
//
// 设计约束（与任务书冻结点一致）：
//   - 只经 synctypes 的接口与来源 / 调度闸 / 补丁器交互；不改迁移；
//   - 引擎写本地数据时一律在事务内 set_config('urmail.dav_source_id', <链路>, true)（事务级 GUC），
//     由 DB 触发器识别「写者 = 链路」：放行写入、跳过捕获（回环抑制，SY-08）；
//   - 所有 DB 写入都带 generation 栅栏（失配即 ErrSuperseded，立即退出）；
//   - 日志 / 审计 / 指标 / 通知参数里不得出现日程 / 联系人内容、收件人地址、令牌、来源 URL 全量与凭据。
package engine

import (
	"context"
	"errors"
	"time"
)

// 链路状态（dav_sources.sync_state，§5.3）。
const (
	StateInitialSync    = "initial_sync"
	StateActive         = "active"
	StateDegraded       = "degraded"
	StateNeedsAttention = "needs_attention"
	StatePaused         = "paused"
	StateSuspended      = "suspended"
)

// 条目状态（dav_source_items.item_state，§5.4）。
const (
	ItemSynced        = "synced"
	ItemPendingCreate = "pending_create"
	ItemPendingUpdate = "pending_update"
	ItemPendingDelete = "pending_delete"
	ItemHeldDelete    = "held_delete"
	ItemHeldSched     = "held_sched"
	ItemReadonly      = "readonly_item"
	ItemBlocked       = "blocked"
	ItemSuppressed    = "suppressed"
	ItemRemoteGone    = "remote_gone"
	ItemDeleted       = "deleted"
)

// 出站项状态（sync_outbox.status）。
const (
	OutboxPending  = "pending"
	OutboxInflight = "inflight"
	OutboxRetry    = "retry"
	OutboxHeld     = "held"
	OutboxDead     = "dead"
)

// state_reason / hold_reason 稳定码。
const (
	ReasonAuthFailed         = "AUTH_FAILED"
	ReasonRestoreReconcile   = "RESTORE_RECONCILE"
	ReasonMassDeleteHold     = "MASS_DELETE_HOLD"
	ReasonRemoteMassDelete   = "REMOTE_MASS_DELETE"
	ReasonIncompleteListing  = "INCOMPLETE_LISTING"
	ReasonClockAnomaly       = "CLOCK_ANOMALY"
	ReasonInstanceDisabled   = "INSTANCE_DISABLED"
	ReasonPolicyDisabled     = "POLICY_DISABLED"
	ReasonWriteScopeRevoked  = "WRITE_SCOPE_REVOKED"
	ReasonGrantRevoked       = "GRANT_REVOKED"
	ReasonConsentMissing     = "CONSENT_MISSING"
	ReasonWriteForbidden     = "WRITE_FORBIDDEN"
	ReasonHostNotAllowed     = "HOST_NOT_ALLOWED"
	ReasonContactsDisabled   = "CONTACTS_DISABLED"
	ReasonSourceReadOnly     = "SOURCE_READ_ONLY"
	ReasonTooLarge           = "SYNC_TOO_LARGE"
	ReasonAdminPause         = "ADMIN_PAUSE"
	ReasonUserPause          = "USER_PAUSE"
	ReasonRedirect           = "REDIRECT"
	ReasonUnreachable24h     = "UNREACHABLE_24H"
	ReasonTemporary          = "TEMPORARY"
	ReasonBreakerOpen        = "BREAKER_OPEN"
	ReasonSafeMode           = "SAFE_MODE"
	ReasonNoAdapter          = "NO_ADAPTER"
	ReasonSourceForbidden    = "SOURCE_FORBIDDEN"
	holdMassDelete           = "MASS_DELETE"
	holdRestore              = "RESTORE"
	holdUserReview           = "USER_REVIEW"
	holdSchedRebase          = "SCHED_REBASE"
	holdSchedLocked          = "SCHED_LOCKED"
	holdConfirmMissing       = "CONFIRM_MISSING"
	holdSuspended            = "SUSPENDED"
	markMissingOnce          = "REMOTE_MISSING_1"
	itemCodePingPong         = "PING_PONG"
	itemCodeUnpatchable      = "UNPATCHABLE"
	itemCodeItemACL          = "ITEM_ACL"
	itemCodeRejected         = "REJECTED"
	itemCodeTooLarge         = "TOO_LARGE"
	itemCodeUnsupported      = "UNSUPPORTED"
	itemCodeRedirect         = "REDIRECT"
	itemCodeUnparseable      = "UNPARSEABLE"
	itemCodeUnpatchableLocal = "LOCAL_UNPATCHABLE"
	itemCodeApplyFailed      = "APPLY_FAILED"
)

// 引擎对外的错误。
var (
	// ErrSuperseded 表示租约 / generation 栅栏失配：本次运行被更新的运行或撤销取代，应立即退出（不是故障）。
	ErrSuperseded = errors.New("sync run superseded")
	// ErrNotFound 表示链路不存在、已吊销或不属于该邮箱。
	ErrNotFound = errors.New("sync link not found")
	// ErrBusy 表示链路正被另一个运行持有租约。
	ErrBusy = errors.New("sync link is leased by another run")
	// ErrCooldown 表示手动运行处于 10 秒冷却内（SYNC_RATE_LIMITED）。
	ErrCooldown = errors.New("sync run cooldown")
	// ErrNoAdapter 表示没有可用的来源适配器。
	ErrNoAdapter = errors.New("no source adapter available")
	// ErrNotWritable 表示该链路当前不允许推送。
	ErrNotWritable = errors.New("sync link is not writable")
	// ErrInvalidState 表示操作与当前状态不符（如恢复非暂停链路）。
	ErrInvalidState = errors.New("invalid sync link state")
)

// Auditor 记录审计事件（§13.1）。detail 只含标识 / 计数 / 码，绝不含内容。
type Auditor interface {
	Record(ctx context.Context, e AuditEvent)
}

// AuditEvent 是一条审计事件。
type AuditEvent struct {
	TenantID   int64
	MailboxID  int64
	Action     string // sync.link.state_changed 等
	TargetType string
	TargetID   string
	Detail     map[string]any
}

// Notifier 向成员发送通知中心通知（§12：sync.attention、sync.mass_delete_hold、sync.conflict_digest …）。
type Notifier interface {
	Notify(ctx context.Context, n Notification)
}

// Notification 是一条通知（参数只含码 / 计数）。
type Notification struct {
	TenantID, MailboxID int64
	Type                string // sync.attention | sync.mass_delete_hold | sync.conflict_digest | sync.notify_failed | sync.scheduling_locked
	SourceID            int64
	Kind                string // calendar | contacts
	Reason              string
	Count               int
}

// Metrics 是引擎使用的指标出口（§13.2）；标签均为低基数、无 PII。
type Metrics interface {
	Run(kind, adapter, result string, d time.Duration)
	Items(op, result string, n int)
	Conflict(policy, winner string)
	OutboxDepth(state string, n int)
	OutboxOldestAge(seconds float64)
	Links(state string, n int)
	BreakerTrip(kind string)
	Backoff(d time.Duration)
	EchoSuppressed()
	PingPong()
	ClockAnomaly(adapter string)
	RemoteRequest(adapter, codeClass string)
}

type nopMetrics struct{}

func (nopMetrics) Run(string, string, string, time.Duration) {}
func (nopMetrics) Items(string, string, int)                 {}
func (nopMetrics) Conflict(string, string)                   {}
func (nopMetrics) OutboxDepth(string, int)                   {}
func (nopMetrics) OutboxOldestAge(float64)                   {}
func (nopMetrics) Links(string, int)                         {}
func (nopMetrics) BreakerTrip(string)                        {}
func (nopMetrics) Backoff(time.Duration)                     {}
func (nopMetrics) EchoSuppressed()                           {}
func (nopMetrics) PingPong()                                 {}
func (nopMetrics) ClockAnomaly(string)                       {}
func (nopMetrics) RemoteRequest(string, string)              {}
