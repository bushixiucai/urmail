// Package sched 实现 M5 的「调度确认与单一发送方」（附录 C.2 T2b / 设计文档 §15.2）。
//
// 职责：
//   - 事件分类（personal / organizer / attendee / foreign）与锁因，与 synctypes 共享向量一致；
//   - Decide：任何会向他人发邮件的入口（既有 iMIP 发信、回复、取消通知、RSVP、CalDAV / API 写入）的唯一闸；
//   - 确认令牌：预览签发（256 位、只存 sha256、绑定会话 / 事件 / 版本 / 载荷摘要 / 收件人名单摘要，10 分钟、一次性），
//     与写入同事务消费；数据库守卫触发器 workspace.sync_sched_guard 是越过 Go 层的最后防线；
//   - 外发账本、限额、熔断、撤销窗口内的取消；
//   - 单一发送方：effective_mode = server | client | none，保证同一次调度变更只有一方发信；
//   - 重复事件 this / all / thisandfuture、导入剥离 ORGANIZER / ATTENDEE。
//
// 日志、审计与指标一律不含日历 / 联系人内容、收件人地址、令牌、完整来源 URL、凭据与本地备注；收件人只以
// 哈希出现（盐与 ical 补丁器的 ParseScheduleStatus 同源）。
package sched

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// Mode 是一次调度变更的有效发送方。
type Mode string

// 调度通知发送模式。
const (
	ModeServer Mode = "server" // 上游服务器按 RFC 6638 自动调度
	ModeClient Mode = "client" // 由 urMail 经既有 iMIP 管道发信（上游不调度）
	ModeNone   Mode = "none"   // 无人发信（上游不调度，且本邮箱无法 / 不能代发）
)

// Op 是被确认的操作类型（与 workspace.sync_confirmations.op 一致，另含只在 Decide 里出现的入口）。
type Op string

// 调度确认操作类型。
const (
	OpCreate Op = "create"
	OpUpdate Op = "update"
	OpDelete Op = "delete"
	OpRSVP   Op = "rsvp"
	OpResend Op = "resend"
)

// Scope 是重复事件的编辑范围。
const (
	ScopeThis          = "this"
	ScopeAll           = "all"
	ScopeThisAndFuture = "thisandfuture"
)

// 事件类别。
const (
	ClassPersonal  = "personal"
	ClassOrganizer = "organizer"
	ClassAttendee  = "attendee"
	ClassForeign   = "foreign"
)

// 锁因（与 classify_vectors.json 的 lock_precedence 一致）。
const (
	LockDelegated        = "DELEGATED"
	LockResourceAttendee = "RESOURCE_ATTENDEE"
	LockTooManyAttendees = "TOO_MANY_ATTENDEES"
	LockTooManyOverrides = "TOO_MANY_OVERRIDES"
	LockForeign          = "FOREIGN"
)

// 链路级调度锁（workspace.dav_sources.sched_lock）。
const (
	SchedLockBreaker = "NOTIFY_BREAKER"
	SchedLockDouble  = "DOUBLE_SEND_SUSPECTED"
	SchedLockAdmin   = "ADMIN"
)

// 需要用户逐项确认的显式确认标志（plan.required_ack / 请求体 sync_ack.flags；§15.2.4）。
const (
	AckNoNotification = "no_notification" // effective_mode=none 且有参会人
	AckUnverified     = "unverified"      // 链路 scheduling_unverified
	AckExternal       = "external"        // 含外部域或冷收件人
	AckRetypedCount   = "retyped_count"   // 收件人 ≥10 / 含冷收件人 / thisandfuture / 批量：须手工输入人数
	AckReauth         = "reauth"          // 批量总收件人 ≥30 或命中熔断预警线：须重新输入邮箱密码
)

// 内部常量。
const (
	TokenTTL          = 10 * time.Minute
	TokenMinDwell     = time.Second
	MaxRecipients     = 20 // sync_confirmations.recipient_count 的 CHECK 上限
	MaxOthers         = 19 // |participants| > 19 ⇒ TOO_MANY_ATTENDEES
	MaxOverrides      = 50
	MaxBatchPeople    = 100
	PreviewPerHour    = 30
	cooldownThreshold = 5
	cooldownWindow    = 2 * time.Minute
	cooldownDuration  = 5 * time.Minute

	// 须手工输入人数的收件人阈值与须重新输入密码的批量收件人阈值（O-2：已存在可复用的口令核验，故启用真实 reauth）。
	RetypeRecipients = 10
	ReauthRecipients = 30
	coldLookbackDays = 90
)

const confirmDigestDomain = "urmail.sync.confirm.v1"

// Error 是 sched 包的统一错误：Code 是 error.<CODE> 键（synctypes.Code*），Status 为 HTTP 状态。
type Error struct {
	Code       string
	Status     int
	Details    map[string]any
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Err.Error()
	}
	return e.Code
}

func (e *Error) Unwrap() error { return e.Err }

// genericStatus 是 sched 用到的、非 M5 冻结的通用错误码状态。
var genericStatus = map[string]int{
	"INVALID_PARAMS":       http.StatusBadRequest,
	"EVENT_NOT_FOUND":      http.StatusNotFound,
	"EVENT_CONFLICT":       http.StatusConflict,
	"CALENDAR_UNAVAILABLE": http.StatusServiceUnavailable,
	"FORBIDDEN":            http.StatusForbidden,
	"REAUTH_REQUIRED":      http.StatusForbidden,
	"INTERNAL_ERROR":       http.StatusInternalServerError,
}

// NewError 构造一个带冻结 HTTP 状态的错误。
func NewError(code string) *Error {
	if st, ok := synctypes.APIErrorStatus[code]; ok {
		return &Error{Code: code, Status: st}
	}
	if st, ok := genericStatus[code]; ok {
		return &Error{Code: code, Status: st}
	}
	return &Error{Code: code, Status: http.StatusBadRequest}
}

func errWith(code string, kv ...any) *Error {
	e := NewError(code)
	if len(kv) > 0 {
		e.Details = map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			e.Details[fmt.Sprint(kv[i])] = kv[i+1]
		}
	}
	return e
}

func wrapInternal(err error) *Error {
	if err == nil {
		return nil
	}
	var se *Error
	if errors.As(err, &se) {
		return se
	}
	e := NewError("INTERNAL_ERROR")
	e.Err = err
	return e
}

// Session 是令牌绑定所需的会话信息（只用哈希，不保存会话令牌）。
type Session struct {
	TenantID  int64
	MailboxID int64
	Address   string // 邮箱主地址
	TokenHash string // 会话令牌哈希（来自 webmail.Session.TokenHash 之类，仅作绑定）
}

func (s Session) hash() []byte {
	h := sha256.Sum256([]byte("urmail.sync.session.v1\x00" + s.TokenHash))
	return h[:]
}

func (s Session) owner() synctypes.Owner {
	return synctypes.Owner{TenantID: s.TenantID, MailboxID: s.MailboxID}
}

// normAddr 小写并去掉 mailto: 前缀。
func normAddr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 7 && strings.EqualFold(s[:7], "mailto:") {
		s = s[7:]
	}
	return strings.ToLower(strings.TrimSpace(s))
}
