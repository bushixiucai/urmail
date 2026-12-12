// Package synctypes 是 M5「可写来源与双向同步」的冻结类型包（设计文档附录 C.0.3，T0 交付）。
//
// 本包只有类型、常量与接口，没有任何逻辑，也不依赖数据库 / HTTP：
// 唯一的非标准库依赖是 internal/domain/collab（本地日程 / 联系人模型）。
// 引擎（T2）、调度闸（T2b）、CalDAV / Provider 适配器（T3a / T3b）、补丁器（T3a / T7）
// 与回收站（T4）都以这里的签名为并行编码基线；**不得改动签名**，需要改动先在设计文档
// C.5「变更记录」登记并通知主代理。
package synctypes

import (
	"context"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
)

// Kind 是同步的数据种类。
type Kind string

const (
	// KindCalendar 日历（iCalendar VEVENT）。
	KindCalendar Kind = "calendar"
	// KindContacts 通讯录（vCard）。
	KindContacts Kind = "contacts"
)

// Owner 标识一个邮箱；所有服务入口都带它，并最终经 db.Pool.MailboxTx(ctx, TenantID, MailboxID) 落库。
type Owner struct{ TenantID, MailboxID int64 }

// LinkRef 是引擎打开适配器时看到的链路快照（来自 workspace.dav_sources 一行）。
type LinkRef struct {
	SourceID, CollectionID, Generation, CursorEpoch int64
	Owner                                           Owner
	Kind                                            Kind
	Endpoint                                        string // "https://…" 或 "provider://<plugin_id>/<source_id>"
	Direction                                       string // pull | push | both
	CursorKind, RemoteCursor                        string // none|ctag|sync_token|provider
}

// SchedulingCaps 是来源的调度能力（日历专用；探测结果缓存于 capabilities.scheduling）。
type SchedulingCaps struct {
	Upstream                string   // "server" | "none"（缺省 none）
	SelfAddresses           []string // 小写、不含 "mailto:"、≤20
	ScheduleStatusInContent bool
	SuppressNotifications   bool // 仅提供方声明；直连 DAV 恒 false（§15.2.5）
}

// Capabilities 是 SpokeAdapter.Describe 的结果。
type Capabilities struct {
	CanWrite        bool
	Features        []string // changes|etag|delete|multiget
	MaxItemBytes    int      // ≤262144
	MaxBatch        int      // ≤50
	MaxOpsPerMinute int
	CursorKind      string
	AccountHint     string
	VCardVersion    string // "", "3.0", "4.0"（contacts）
	Scheduling      SchedulingCaps
}

// RemoteItem 是来源侧的一个条目。
type RemoteItem struct {
	Key        string // href（DAV）或提供方 key，≤2048、无控制字符
	ETag       string // ≤256；弱 etag 以 "W/" 前缀原样保留
	Content    []byte // 可空（仅在 Changes 里给 etag 时）
	ModifiedAt *time.Time
}

// Delta 是 Changes 的结果。
type Delta struct {
	Mode         string // "delta" | "full"
	Items        []RemoteItem
	Removed      []string
	NextCursor   string // ≤2048
	HasMore      bool
	FullComplete bool // mode=full 且为 false ⇒ 禁止据此推导任何删除
	CursorReset  bool
}

// SchedulingIntent 是推送调度类条目时附带的通知意图（仅调度类条目出现）。
type SchedulingIntent struct {
	Notify    string // "default" | "suppress"（suppress 仅在 Capabilities.Scheduling.SuppressNotifications 时允许）
	Scope     string // "this" | "all"
	ConfirmID int64
}

// UpsertOp 是一次幂等写入（创建 / 更新）。
type UpsertOp struct {
	Key, IfMatch string
	IfNoneMatch  bool
	Content      []byte
	RequestID    string // 同一出站项各次重试复用
	Scheduling   *SchedulingIntent
}

// ScheduleResult 是上游对某位参会人的投递结果（地址只以哈希出现，不含明文）。
type ScheduleResult struct {
	AddressHash [32]byte // sha256(租户盐 || 小写地址)
	Status      string   // 原样码（如 "1.1" "2.0" "3.7" "5.1"），空 = 未知
}

// UpsertResult 是 Upsert 的结果。
type UpsertResult struct {
	Key, ETag       string
	Content         []byte // 读回的规范化内容（可空；空则引擎自行 Fetch）
	Status          string // created | updated | unchanged
	ScheduleResults []ScheduleResult
}

// DeleteOp 是一次幂等删除。
type DeleteOp struct {
	Key, IfMatch, RequestID string
	Scheduling              *SchedulingIntent
}

// DeleteResult 是 Delete 的结果。
type DeleteResult struct {
	Status          string // deleted | already_deleted
	ScheduleResults []ScheduleResult
}

// ErrorCode 是适配器错误的稳定码。
type ErrorCode string

// 适配器错误码（冻结）。Provider 线上协议的 AUTH_EXPIRED 由适配器映射为 ErrAuthFailed。
const (
	ErrAuthFailed         ErrorCode = "AUTH_FAILED"
	ErrWriteForbidden     ErrorCode = "WRITE_FORBIDDEN"
	ErrSourceForbidden    ErrorCode = "SOURCE_FORBIDDEN"
	ErrPreconditionFailed ErrorCode = "PRECONDITION_FAILED"
	ErrRateLimited        ErrorCode = "RATE_LIMITED"
	ErrTooLarge           ErrorCode = "TOO_LARGE"
	ErrRejected           ErrorCode = "REJECTED"
	ErrUnsupported        ErrorCode = "UNSUPPORTED"
	ErrTemporary          ErrorCode = "TEMPORARY"
	ErrTimeout            ErrorCode = "TIMEOUT" // Uncertain=true
	ErrRedirect           ErrorCode = "REDIRECT"
	ErrIncomplete         ErrorCode = "INCOMPLETE"
	ErrCursorReset        ErrorCode = "CURSOR_RESET"
)

// AdapterError 是适配器返回的唯一错误类型。
type AdapterError struct {
	Code       ErrorCode
	RetryAfter time.Duration
	Uncertain  bool // 写请求可能已被上游应用
	Cause      error
}

// Error 返回稳定码（不含任何内容 / URL / 凭据）。
func (e *AdapterError) Error() string { return string(e.Code) }

// Unwrap 返回底层原因。
func (e *AdapterError) Unwrap() error { return e.Cause }

// SpokeAdapter 是引擎与来源之间的唯一接口（dav / provider 两个实现）。实现必须：限长读取、不跟随写请求的重定向、
// 对 RequestID 幂等、把一切失败映射为 *AdapterError。
type SpokeAdapter interface {
	Describe(ctx context.Context) (Capabilities, error)
	Changes(ctx context.Context, cursor string, limit int) (Delta, error)
	Fetch(ctx context.Context, keys []string) ([]RemoteItem, error)
	Upsert(ctx context.Context, op UpsertOp) (UpsertResult, error)
	Delete(ctx context.Context, op DeleteOp) (DeleteResult, error)
}

// AdapterFactory 按链路快照打开适配器。
type AdapterFactory interface {
	Open(ctx context.Context, link LinkRef) (SpokeAdapter, error)
}

// ---- 补丁器（T3a 实现 ical，T7 实现 vcard；引擎与 T2b 只依赖此接口）----

// Classification 是事件分类结果。
type Classification struct {
	Class       string // personal|organizer|attendee|foreign（contacts 恒 personal）
	LockReason  string // 稳定码，见正文 §15.2.1 / §5.4；空 = 可编辑
	OthersCount int    // 除本人外的参会人数
}

// Diff 描述一次补丁相对基线的变化。
type Diff struct {
	Fields           []string // 变化的字段名（稳定集合：summary,description,location,starts_at,ends_at,all_day,timezone,rrule,status,attendees,reminders,partstat,…）
	Significant      bool     // RFC 5546 重要变更
	SequenceBumped   bool
	AddedAttendees   []string
	RemovedAttendees []string
	OwnPartStat      string // 非空 = 本人 PARTSTAT 的新值
	NoChange         bool
}

// PatchInput 是 Patcher.Patch 的输入。
type PatchInput struct {
	Kind                      Kind
	BaseRaw                   []byte
	BaseEvent, LocalEvent     *collab.Event
	BaseContact, LocalContact *collab.Contact
	Class                     string
	Self                      []string
	Now                       time.Time
	Scope, RecurrenceID       string // calendar：this|all|""（thisandfuture 走 Split）
}

// PatchOutput 是补丁 / 新建的结果。
type PatchOutput struct {
	Raw  []byte
	Diff Diff
}

// NewInput 是 Patcher.New 的输入。
type NewInput struct {
	Kind     Kind
	Event    *collab.Event
	Contact  *collab.Contact
	UID      string
	Self     []string // 首个元素作 ORGANIZER（日历）
	Now      time.Time
	VCardVer string
}

// SplitInput 是 Patcher.Split 的输入（「此次及以后」的编辑）。
type SplitInput struct {
	BaseRaw      []byte
	Edited       collab.Event // 「此次及以后」的编辑结果
	FromInstance string       // RFC3339 UTC
	NewUID       string
	Self         []string
	Now          time.Time
}

// SplitOutput 是 Split 的结果：截断旧系列 + 新建新 UID 系列。
type SplitOutput struct {
	TruncatedRaw, CreatedRaw   []byte
	TruncatedDiff, CreatedDiff Diff
}

// Patcher 是属性级补丁器。
type Patcher interface {
	Classify(kind Kind, raw []byte, self []string) (Classification, error)
	Patch(in PatchInput) (PatchOutput, error) // 无法无损补丁 ⇒ ErrUnpatchable
	New(in NewInput) (PatchOutput, error)
	Split(in SplitInput) (SplitOutput, error)
	ParseScheduleStatus(raw []byte) map[[32]byte]string // 地址哈希 → 原样码；盐由实现注入
}

// ErrUnpatchable 表示条目无法在不丢失数据的前提下补丁。
var ErrUnpatchable = errorString("sync: item cannot be patched without data loss")

type errorString string

func (e errorString) Error() string { return string(e) }

// ---- 调度闸（T2b 实现；T2 引擎在推送前后调用；T2 内置 NoopGate：对 organizer/attendee 类一律 held）----

// PushRequest 是引擎推送前交给调度闸的请求。
type PushRequest struct {
	Link                  LinkRef
	LocalID, LocalVersion int64
	Op                    string // upsert | delete
	Class                 string // 来自映射 sched_class
	ConfirmIDs            []int64
	UpstreamScheduling    string // server | none
}

// PushPlan 是调度闸给出的推送计划。
type PushPlan struct {
	Mode             string // server | client | none
	Scheduling       *SchedulingIntent
	RecipientsDigest []byte
	RecipientCount   int
	Significant      bool
	HoldReason       string // 非空 ⇒ 不得推送：SCHED_REBASE|SCHED_LOCKED|NOTIFY_RATE|MODE_CHANGED|SCHED_DISABLED|CONFIRM_MISSING
}

// AfterRequest 是上游写入完成后交给调度闸的请求。
type AfterRequest struct {
	Push           PushRequest
	Plan           PushPlan
	ReadBackRaw    []byte
	ScheduleStatus map[[32]byte]string
	UpstreamOK     bool
}

// NotifyOutcome 是调度闸对通知结果的结论。
type NotifyOutcome struct {
	Status         string // sent_server|sent_client|failed|uncertain|unknown|cancelled
	Sent, Failed   int
	EvidenceServer bool
	LockLink       string // "" | NOTIFY_BREAKER | DOUBLE_SEND_SUSPECTED
	MarkUnverified bool
}

// SchedulingGate 是引擎与调度确认 / 单一发送方逻辑之间的接口。
type SchedulingGate interface {
	PreparePush(ctx context.Context, req PushRequest) (PushPlan, error)
	AfterUpstream(ctx context.Context, req AfterRequest) (NotifyOutcome, error)
}

// UndoService 是引擎对外的撤销入口（T2 实现；T2b 的 HTTP 处理器调用）。
type UndoService interface {
	Undo(ctx context.Context, owner Owner, outboxID int64) error // 窗口外 ⇒ ErrUndoExpired
}

// ErrUndoExpired 表示撤销窗口已过。
var ErrUndoExpired = errorString("sync: undo window elapsed")

// ---- 策略读取（T2 / T2b 共用；T0 只给结构，读取实现在 T2）----

// Policy 是租户级同步策略（对应 workspace.sync_policy；管理员 API 字段为其 snake_case）。
type Policy struct {
	WritableEnabled                                           bool
	DirectDAVWritable                                         string // off | allowlist
	DirectDAVHosts                                            []string
	MaxItemsPerLink, MaxPendingPerLink                        int
	MassDeletePercent, MassDeleteFloor, DailyDeleteCap        int
	DeleteGraceSeconds, PollIntervalSeconds                   int
	SchedulingEditEnabled                                     bool
	NotifyGraceSeconds                                        int
	NotifyDailyRecipientsMailbox, NotifyDailyRecipientsTenant int
	NotifyColdRecipientsDaily, NotifyBurstRecipients10m       int
	NotifyBreakerRecipients1h, NotifyBatchMaxEvents           int
}

// PolicyReader 读取租户策略。
type PolicyReader interface {
	Get(ctx context.Context, tenantID int64) (Policy, error)
}
