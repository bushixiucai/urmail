package synctypes

// M5 新增的 API 错误码（设计文档 §17.4 与附录 C.0.4，冻结）。
//
// 失败响应统一为 {"error":{"code":"<CODE>","message":"error.<CODE>"}}（authError 既有格式）；
// 每个码在 internal/i18n/locales/{zh-CN,en}.json 里都有 error.<CODE> 键（T0 一次性登记，后续任务只润色文案，
// 不再新增 error.SYNC_* / error.TRASH_* / error.SYNC_CONFIRM_* 键）。
//
// 这些常量是处理器与测试引用错误码的唯一来源；HTTP 状态只对附录 C.0.4 已冻结的码给出（见 APIErrorStatus），
// 其余码的状态由各任务书在实现时按既有约定（4xx）选择，不属于冻结点。

// 同步 / 链路。
const (
	CodeSyncDisabled            = "SYNC_DISABLED"             // 实例 / 租户未开放写回
	CodeSyncNotConsented        = "SYNC_NOT_CONSENTED"        // 开启写回缺少 consent
	CodeSyncSourceReadOnly      = "SYNC_SOURCE_READ_ONLY"     // 探测无写权限
	CodeSyncBacklogFull         = "SYNC_BACKLOG_FULL"         // 出站积压已满（DB ERRCODE 54000）
	CodeSyncTooLarge            = "SYNC_TOO_LARGE"            // 条目数 / 大小超限
	CodeSyncItemLocked          = "SYNC_ITEM_LOCKED"          // 响应带 details.lock_reason
	CodeSyncAuthFailed          = "SYNC_AUTH_FAILED"          // 来源认证失败（链路转 needs_attention，不吊销）
	CodeSyncRedirect            = "SYNC_REDIRECT"             // 写请求遇 3xx，直接失败
	CodeSyncMassDeleteHold      = "SYNC_MASS_DELETE_HOLD"     // 批量删除熔断，待确认
	CodeSyncTopologyUnsupported = "SYNC_TOPOLOGY_UNSUPPORTED" // topology<>'dedicated'（Q2=A，GA 只开放 1:1）
	CodeSyncRateLimited         = "SYNC_RATE_LIMITED"         // 手动运行 10 秒冷却
	CodeSyncUndoExpired         = "SYNC_UNDO_EXPIRED"         // 撤销窗口已过（对应 ErrUndoExpired）
)

// 回收站。
const (
	CodeTrashRestoreConflict = "TRASH_RESTORE_CONFLICT"
	CodeTrashExpired         = "TRASH_EXPIRED"
)

// 调度确认（Q1=C）。
const (
	CodeSyncConfirmRequired   = "SYNC_CONFIRM_REQUIRED"     // DB 守卫 sync_confirm_required
	CodeSyncConfirmStale      = "SYNC_CONFIRM_STALE"        // 内容 / 名单已变
	CodeSyncConfirmUsed       = "SYNC_CONFIRM_USED"         // 令牌已消费
	CodeSyncConfirmExpired    = "SYNC_CONFIRM_EXPIRED"      // 令牌过期
	CodeSyncConfirmTooEarly   = "SYNC_CONFIRM_TOO_EARLY"    // 未过最短停留
	CodeSyncConfirmAckNeeded  = "SYNC_CONFIRM_ACK_REQUIRED" // 响应带 details.required_ack
	CodeSyncSchedulingManaged = "SYNC_SCHEDULING_MANAGED"   // 既有 iMIP 入口在可写链路事件上被收敛
	CodeSyncScopeUnsupported  = "SYNC_SCOPE_UNSUPPORTED"
	CodeSyncBatchTooLarge     = "SYNC_BATCH_TOO_LARGE"
	CodeSyncNotifyRateLimited = "SYNC_NOTIFY_RATE_LIMITED" // 带 Retry-After
	CodeSyncSchedulingLocked  = "SYNC_SCHEDULING_LOCKED"   // DB 守卫 sync_scheduling_locked
)

// APICodes 是本任务新增的全部 API 错误码（每个都必须有 zh-CN / en 的 error.<CODE> 键）。
var APICodes = []string{
	CodeSyncDisabled, CodeSyncNotConsented, CodeSyncSourceReadOnly, CodeSyncBacklogFull, CodeSyncTooLarge,
	CodeSyncItemLocked, CodeSyncAuthFailed, CodeSyncRedirect, CodeSyncMassDeleteHold, CodeSyncTopologyUnsupported,
	CodeSyncRateLimited, CodeSyncUndoExpired,
	CodeTrashRestoreConflict, CodeTrashExpired,
	CodeSyncConfirmRequired, CodeSyncConfirmStale, CodeSyncConfirmUsed, CodeSyncConfirmExpired, CodeSyncConfirmTooEarly,
	CodeSyncConfirmAckNeeded, CodeSyncSchedulingManaged, CodeSyncScopeUnsupported, CodeSyncBatchTooLarge,
	CodeSyncNotifyRateLimited, CodeSyncSchedulingLocked,
}

// APIErrorStatus 是附录 C.0.4 已冻结 HTTP 状态的错误码。
var APIErrorStatus = map[string]int{
	CodeSyncConfirmRequired:   428,
	CodeSyncConfirmStale:      409,
	CodeSyncConfirmUsed:       409,
	CodeSyncConfirmExpired:    410,
	CodeSyncConfirmTooEarly:   425,
	CodeSyncConfirmAckNeeded:  422,
	CodeSyncSchedulingManaged: 409,
	CodeSyncScopeUnsupported:  422,
	CodeSyncBatchTooLarge:     422,
	CodeSyncNotifyRateLimited: 429,
	CodeSyncSchedulingLocked:  423,
	CodeSyncItemLocked:        403,
	CodeSyncUndoExpired:       409,
	CodeSyncRateLimited:       429,
	CodeTrashRestoreConflict:  409,
	CodeTrashExpired:          410,
}

// 数据库守卫错误识别（ERRCODE 42501 + CONSTRAINT 名；SYNC_BACKLOG_FULL 为 ERRCODE 54000）。
const (
	ConstraintSyncConfirmRequired  = "sync_confirm_required"
	ConstraintSyncItemLocked       = "sync_item_locked"
	ConstraintSyncSchedulingLocked = "sync_scheduling_locked"
	ConstraintDAVSourceReadOnly    = "dav_sources_readonly" // 既有
)

// 事务级 GUC（set_config(..., true)）；严禁 session 级。
const (
	GUCDAVSourceID = "urmail.dav_source_id" // 既有：写入者 = 链路
	GUCSyncConfirm = "urmail.sync_confirm_id"
	GUCTrashPurge  = "urmail.trash_purge"
	GUCTrashMaint  = "urmail.trash_maintenance"
	GUCTrashActor  = "urmail.trash_actor" // member|source|device|plugin|bulk|system，默认 member
)

// 环境变量（读取集中在 internal/config，T2 加字段）。
const (
	EnvSyncWritableEnabled     = "URMAIL_SYNC_WRITABLE_ENABLED"
	EnvSyncContactsWritable    = "URMAIL_SYNC_CONTACTS_WRITABLE"
	EnvTrashBackfillRowsPerSec = "URMAIL_TRASH_BACKFILL_ROWS_PER_SEC"
)

// HTTPHeaderSyncConfirm 是落地写端点携带确认令牌的请求头。
const HTTPHeaderSyncConfirm = "X-Urmail-Sync-Confirm"
