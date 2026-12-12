package davfixture

import (
	"crypto/sha256"
	"strings"
	"time"
)

// Kind 名称（与 davsource.Calendar / davsource.Contacts 一致）。
const (
	KindCalendar = "calendar"
	KindContacts = "contacts"
)

// CursorKind 是夹具对外宣称并实际支持的变更游标档位。
type CursorKind int

// 三档游标。
const (
	SyncToken CursorKind = iota // RFC 6578 sync-collection（同时提供 getctag）
	CTag                        // 仅 getctag
	None                        // 都没有，只能轮询 etag 列表
)

// ETagKind 决定夹具如何给出 ETag。
type ETagKind int

// ETag 档位。
const (
	// Strong：每次内容变更产生新的强 ETag。
	Strong ETagKind = iota
	// Weak：W/"…" 弱 ETag。
	Weak
	// Churning：内容不变时，每次列出该条目 ETag 也会变化（If-Match 仍接受当前内容版本发过的任一 ETag）。
	Churning
)

// SchedMode 是 RFC 6638 调度行为四模式（设计文档 §15.2.9）。
type SchedMode int

// 调度模式。
const (
	// SchedAuto：声明 calendar-auto-schedule，并真实调度、读回写 SCHEDULE-STATUS。
	SchedAuto SchedMode = iota
	// SchedNone：不声明、不调度（Radicale 类）。
	SchedNone
	// SchedLiar：不声明，却真实调度并写 SCHEDULE-STATUS（用于双发探测）。
	SchedLiar
	// SchedSilent：声明，也真实调度，但从不写 SCHEDULE-STATUS（用于 unverified 路径）。
	SchedSilent
)

// String 返回模式名。
func (m SchedMode) String() string {
	switch m {
	case SchedAuto:
		return "auto"
	case SchedNone:
		return "none"
	case SchedLiar:
		return "liar"
	case SchedSilent:
		return "silent"
	}
	return "unknown"
}

// declares 报告该模式是否向客户端声明 calendar-auto-schedule / schedule-outbox-URL。
func (m SchedMode) declares() bool { return m == SchedAuto || m == SchedSilent }

// schedules 报告该模式是否真实向参会人调度。
func (m SchedMode) schedules() bool { return m != SchedNone }

// writesStatus 报告该模式是否在读回里写 SCHEDULE-STATUS。
func (m SchedMode) writesStatus() bool { return m == SchedAuto || m == SchedLiar }

// AttendeePolicy 是参会人修改非 PARTSTAT 字段时的服务器行为。
type AttendeePolicy int

// 参会人编辑策略。
const (
	// RejectNonPartstat：拒绝（403 allowed-attendee-scheduling-object-change）。
	RejectNonPartstat AttendeePolicy = iota
	// AcceptThenOverwrite：返回成功，但静默丢弃除本人 PARTSTAT 外的改动（后被组织者副本覆盖）。
	AcceptThenOverwrite
)

// NotifyPolicy 决定组织者编辑时服务器对「已有参会人」是否发送更新。
type NotifyPolicy int

// 通知策略。
const (
	// NotifyAll：任何内容变化都给每位（可调度的）参会人发 REQUEST。
	NotifyAll NotifyPolicy = iota
	// NotifySignificant：仅 RFC 5546 重要变更（时间 / RRULE / 状态 / 参会人名单）才发。
	NotifySignificant
)

// Item 是夹具里的一个资源。
type Item struct {
	// Key 是集合内的资源名，例如 "evt-1.ics"（也接受以集合路径开头的完整路径，会被规范化）。
	Key string
	// Raw 是资源原文（iCalendar / vCard）。
	Raw []byte
	// ETag 仅输出：条目当前的 ETag（弱 ETag 含 W/ 前缀）。Seed 时忽略。
	ETag string
	// ModifiedAt：Seed 时可指定（零值 = 取逻辑时钟）；输出为最后修改时间。
	ModifiedAt time.Time
	// ReadOnly：该条目对当前用户只读（current-user-privilege-set 仅 read，PUT / DELETE → 403）。
	ReadOnly bool
}

// ITIPMessage 是服务器自己产生的 iTIP 消息（隐式调度，RFC 6638）。
type ITIPMessage struct {
	Seq          int    // 夹具内的全局序号（自 1 起）
	Method       string // REQUEST | CANCEL | REPLY
	UID          string
	Sequence     int    // 触发该消息的客户端请求里的 SEQUENCE（读回 SEQUENCE 另见 StoredSequence）
	RecurrenceID string // 空 = 整个系列
	From, To     string // 小写地址（便于调试）
	FromHash     [32]byte
	ToHash       [32]byte
	Key          string // 触发它的资源名
	PartStat     string // REPLY 时的 PARTSTAT（含 DECLINED）
	At           time.Time
}

// RecordedRequest 是夹具收到的一个 HTTP 请求（不含正文，仅摘要）。
type RecordedRequest struct {
	Seq         int
	Method      string
	Path        string
	Kind        string // calendar | contacts | ""
	Key         string // 资源名（集合级请求为空）
	Report      string // REPORT 的类型（根元素本地名）
	Depth       string
	IfMatch     string
	IfNoneMatch string
	// ScheduleReply 是 Schedule-Reply 请求头原值。
	ScheduleReply string
	ContentType   string
	User          string // Basic 认证用户名（从不记录口令）
	BodyLen       int
	BodyDigest    string // sha256 十六进制
	Body          []byte // 仅 WithRecordBodies(true)
	Status        int    // 实际返回给客户端的状态码；响应丢失时为 0
	Faults        []string
}

// IMIPMessage 是 IMIPSink 收到的一封 urMail 自己发出的邀请 / 更新 / 取消 / 答复。
type IMIPMessage struct {
	Seq          int
	Method       string // REQUEST | CANCEL | REPLY（取自 text/calendar 的 METHOD）
	UID          string
	Sequence     int
	RecurrenceID string
	From, To     string
	FromHash     [32]byte
	ToHash       [32]byte
	Subject      string
}

// hashSaltDefault 是未指定盐时的默认「租户盐」。
var hashSaltDefault = []byte("urmail-davfixture-salt")

// AddressHash 返回 sha256(盐 || 小写地址)；地址允许带 mailto: 前缀。salt 为空时用默认盐。
func AddressHash(salt []byte, address string) [32]byte {
	if len(salt) == 0 {
		salt = hashSaltDefault
	}
	buf := make([]byte, 0, len(salt)+len(address))
	buf = append(buf, salt...)
	buf = append(buf, normalizeAddress(address)...)
	return sha256.Sum256(buf)
}

// normalizeAddress 去掉 mailto: 前缀与空白并转小写。
func normalizeAddress(address string) string {
	address = strings.TrimSpace(address)
	// RFC 5322 显示名形式 "Name <addr>"：取尖括号内的地址。
	if i := strings.LastIndex(address, "<"); i >= 0 {
		if j := strings.Index(address[i:], ">"); j > 0 {
			address = strings.TrimSpace(address[i+1 : i+j])
		}
	}
	if len(address) >= 7 && strings.EqualFold(address[:7], "mailto:") {
		address = address[7:]
	}
	return strings.ToLower(strings.TrimSpace(address))
}
