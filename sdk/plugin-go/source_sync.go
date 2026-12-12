package plugingo

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// 可写来源（core >= 2.7.0，M5）：把外部日历 / 通讯录与 urMail 的本地集合双向同步。
//
// 两个契约都走开放契约注册表，声明在 providers.ext，核心经 Provider RPC 调用导出函数 on_source_sync：
//
//	source.calendar.sync@1  scope source.calendar:write（高风险）
//	source.contacts.sync@1  scope source.contacts:write（高风险）
//
// 它们不改变 source.calendar@1 / source.contacts@1（只读镜像）；同一应用通常同时声明只读来源与可写来源
// （source_id 引用同清单 providers.sources[] 中同 kind 的条目）。
// 核心从链路写入 ProviderRequest.MailboxID，应用不能指定邮箱；应用不得在核心未确认时自行向参会人发送任何通知。
//
// 线上格式与限制见 sdk/DEVELOPER_GUIDE.md「可写来源契约」。

const (
	// ProviderCalendarSync 是日历可写来源契约（导出 on_source_sync）。
	ProviderCalendarSync = "source.calendar.sync@1"
	// ProviderContactsSync 是通讯录可写来源契约（导出 on_source_sync）。
	ProviderContactsSync = "source.contacts.sync@1"

	// ScopeSourceCalendarWrite / ScopeSourceContactsWrite 是高风险 scope：
	// 清单必须同时在 scopes[] 与 delegated_scopes[] 声明它们以及对应的 :read。
	ScopeSourceCalendarWrite = "source.calendar:write"
	ScopeSourceContactsWrite = "source.contacts:write"
)

// ProviderRequest.Operation 的取值。
const (
	SourceSyncOpDescribe = "describe"
	SourceSyncOpChanges  = "changes"
	SourceSyncOpFetch    = "fetch"
	SourceSyncOpUpsert   = "upsert"
	SourceSyncOpDelete   = "delete"
)

// ProviderResponse.Error 的稳定错误码（核心把 AUTH_EXPIRED 视为 AUTH_FAILED，始终使链路进入 needs_attention）。
const (
	SourceSyncErrSourceForbidden    = "SOURCE_FORBIDDEN"
	SourceSyncErrWriteForbidden     = "WRITE_FORBIDDEN"
	SourceSyncErrAuthExpired        = "AUTH_EXPIRED"
	SourceSyncErrPreconditionFailed = "PRECONDITION_FAILED"
	SourceSyncErrRateLimited        = "RATE_LIMITED"
	SourceSyncErrTooLarge           = "TOO_LARGE"
	SourceSyncErrRejected           = "REJECTED"
	SourceSyncErrUnsupported        = "UNSUPPORTED"
	SourceSyncErrTemporary          = "TEMPORARY"
)

// 声明 features 的封闭枚举。
const (
	SourceSyncFeatureChanges  = "changes"
	SourceSyncFeatureETag     = "etag"
	SourceSyncFeatureDelete   = "delete"
	SourceSyncFeatureMultiget = "multiget"
)

// 宿主 / 引擎侧限制（任一违反整批拒收，不部分应用）。
const (
	SourceSyncMaxResponseBytes = 8 << 20   // 整个响应
	SourceSyncMaxItemBytes     = 256 << 10 // 单条内容
	SourceSyncMaxKeyBytes      = 2048
	SourceSyncMaxETagBytes     = 256
	SourceSyncMaxCursorBytes   = 2048
	SourceSyncMaxChangesLimit  = 200 // 每响应项数
	SourceSyncMaxFetchKeys     = 50
	SourceSyncMaxBatch         = 50
	SourceSyncMaxSelfAddresses = 20
)

// SourceSyncDecl 是 providers.ext["source.calendar.sync@1" | "source.contacts.sync@1"] 的声明对象。
type SourceSyncDecl struct {
	ID string `json:"id"`
	// SourceID 引用同一清单 providers.sources[] 中同 kind 的来源 ID。
	SourceID string `json:"source_id"`
	// Features 取 SourceSyncFeature*（封闭枚举）。
	Features        []string `json:"features,omitempty"`
	MaxBatch        int      `json:"max_batch,omitempty"`          // ≤50
	MaxOpsPerMinute int      `json:"max_ops_per_minute,omitempty"` // 核心另有每链路 120 次/分的上限
	ItemMaxBytes    int      `json:"item_max_bytes,omitempty"`     // ≤262144
}

// SourceSyncScheduling 是 describe 返回的调度能力（仅日历）。
// Mode="server" 表示该来源后端自己向参会人发送邀请 / 更新 / 取消（urMail 因此永不自发）；缺省视为 "none"。
type SourceSyncScheduling struct {
	Mode string `json:"mode,omitempty"` // server | none
	// SelfAddresses 是本邮箱在该来源中的地址（≤20；不含 mailto:）。只用于分类与发件身份判断，不是授权依据。
	SelfAddresses           []string `json:"self_addresses,omitempty"`
	ScheduleStatusInContent bool     `json:"schedule_status_in_content,omitempty"`
	// SuppressNotifications=true 才会让确认框出现「仅保存不通知」选项。
	SuppressNotifications bool `json:"suppress_notifications,omitempty"`
}

// SourceSyncDescribeResult 是 describe 的 data。CanWrite=false 时核心禁止开启回写。
type SourceSyncDescribeResult struct {
	CanWrite     bool     `json:"can_write"`
	Features     []string `json:"features,omitempty"`
	AccountHint  string   `json:"account_hint,omitempty"` // 仅展示，不得含密钥
	MaxItemBytes int      `json:"max_item_bytes,omitempty"`
	// SupportsRecurrenceOverrides 为 true 表示来源保留重复事件的 RECURRENCE-ID 例外。
	SupportsRecurrenceOverrides *bool                 `json:"supports_recurrence_overrides,omitempty"`
	Scheduling                  *SourceSyncScheduling `json:"scheduling,omitempty"`
}

// SourceSyncChangesRequest 是 changes 的 payload（limit ≤200）。
type SourceSyncChangesRequest struct {
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// SourceSyncItem 是来源侧的一个条目；Content 是 iCalendar VEVENT 文档或 vCard 文档（UTF-8 文本）。
// changes 里可省略 Content，核心会用 fetch 取。ModifiedAt 为 RFC 3339（可选）。
type SourceSyncItem struct {
	Key        string `json:"key"`
	ETag       string `json:"etag,omitempty"`
	Content    string `json:"content,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

// SourceSyncChangesResult 是 changes 的 data。
// Mode="full" 且 FullComplete=false 时核心禁止据此推导任何删除。
type SourceSyncChangesResult struct {
	Mode         string           `json:"mode"` // delta | full
	Items        []SourceSyncItem `json:"items,omitempty"`
	Removed      []string         `json:"removed,omitempty"`
	NextCursor   string           `json:"next_cursor,omitempty"`
	HasMore      bool             `json:"has_more,omitempty"`
	FullComplete bool             `json:"full_complete,omitempty"`
	CursorReset  bool             `json:"cursor_reset,omitempty"`
}

// SourceSyncFetchRequest 是 fetch 的 payload（keys ≤50）。
type SourceSyncFetchRequest struct {
	Keys []string `json:"keys"`
}

// SourceSyncFetchResult 是 fetch 的 data（每条 ≤ item_max_bytes）。
type SourceSyncFetchResult struct {
	Items []SourceSyncItem `json:"items"`
}

// SourceSyncSchedulingIntent 仅在调度类条目的 upsert / delete 中出现。
// Notify="suppress" 只有在 describe.scheduling.suppress_notifications=true 且用户在确认框明确选择时才会出现。
// 提供方不得在核心未确认时自行发送任何通知。
type SourceSyncSchedulingIntent struct {
	Notify    string `json:"notify"`          // default | suppress
	Scope     string `json:"scope,omitempty"` // this | all（delete 无 scope）
	ConfirmID int64  `json:"confirm_id,omitempty"`
}

// SourceSyncUpsertRequest 是 upsert 的 payload。同一出站项的各次重试复用 RequestID，提供方必须对它幂等。
// Key 缺省表示创建，由提供方分配并在响应里返回。
type SourceSyncUpsertRequest struct {
	Key         string                      `json:"key,omitempty"`
	IfMatch     string                      `json:"if_match,omitempty"`
	IfNoneMatch bool                        `json:"if_none_match,omitempty"`
	Content     string                      `json:"content"`
	RequestID   string                      `json:"request_id"`
	Scheduling  *SourceSyncSchedulingIntent `json:"scheduling,omitempty"`
}

// SourceSyncScheduleResult 是提供方对一位参会人的投递结果。
// 提供方没有租户盐，不能自行计算 address_hash：返回小写地址（不含 mailto:）即可，核心适配器负责哈希后丢弃明文。
// Status 取 delivered | failed | unknown。
type SourceSyncScheduleResult struct {
	Address     string `json:"address,omitempty"`
	AddressHash string `json:"address_hash,omitempty"`
	Status      string `json:"status"`
}

// SourceSyncUpsertResult 是 upsert 的 data。Content 为读回的规范化内容（可空；空则核心自行 fetch）。
type SourceSyncUpsertResult struct {
	Key             string                     `json:"key"`
	ETag            string                     `json:"etag,omitempty"`
	Content         string                     `json:"content,omitempty"`
	Status          string                     `json:"status"` // created | updated | unchanged
	ScheduleResults []SourceSyncScheduleResult `json:"schedule_results,omitempty"`
}

// SourceSyncDeleteRequest 是 delete 的 payload，幂等于 RequestID。
type SourceSyncDeleteRequest struct {
	Key        string                      `json:"key"`
	IfMatch    string                      `json:"if_match,omitempty"`
	RequestID  string                      `json:"request_id"`
	Scheduling *SourceSyncSchedulingIntent `json:"scheduling,omitempty"`
}

// SourceSyncDeleteResult 是 delete 的 data。
type SourceSyncDeleteResult struct {
	Status          string                     `json:"status"` // deleted | already_deleted
	ScheduleResults []SourceSyncScheduleResult `json:"schedule_results,omitempty"`
}

// SourceSyncError 让处理器返回稳定错误码。Code 取 SourceSyncErr*；RATE_LIMITED 可带 RetryAfter。
type SourceSyncError struct {
	Code       string
	RetryAfter time.Duration
}

// Error 实现 error。
func (e *SourceSyncError) Error() string { return e.Code }

// SourceSyncHandler 是提供方实现的五个操作。未实现的能力返回 &SourceSyncError{Code: SourceSyncErrUnsupported}。
// 其它 error 在 HandleSourceSync 中按 TEMPORARY 处理，且错误文本不会出现在响应里。
type SourceSyncHandler interface {
	Describe(mailboxID int64) (SourceSyncDescribeResult, error)
	Changes(mailboxID int64, req SourceSyncChangesRequest) (SourceSyncChangesResult, error)
	Fetch(mailboxID int64, req SourceSyncFetchRequest) (SourceSyncFetchResult, error)
	Upsert(mailboxID int64, req SourceSyncUpsertRequest) (SourceSyncUpsertResult, error)
	Delete(mailboxID int64, req SourceSyncDeleteRequest) (SourceSyncDeleteResult, error)
}

// HandleSourceSync 把 on_source_sync 收到的 ProviderRequest 分发给 h，并产出 ProviderResponse。
// 它是纯函数（无宿主依赖），导出函数里这样用：
//
//	//go:wasmexport on_source_sync
//	func onSourceSync() int32 {
//		var req plugingo.ProviderRequest
//		if err := plugingo.InputJSON(&req); err != nil {
//			return plugingo.OutputJSON(plugingo.ProviderResponse{Error: plugingo.SourceSyncErrRejected})
//		}
//		return plugingo.OutputJSON(plugingo.HandleSourceSync(req, myHandler))
//	}
//
// 契约、操作与 payload 非法时返回 REJECTED / UNSUPPORTED，不调用处理器。
func HandleSourceSync(req ProviderRequest, h SourceSyncHandler) ProviderResponse {
	if req.Contract != ProviderCalendarSync && req.Contract != ProviderContactsSync {
		return ProviderResponse{Error: SourceSyncErrUnsupported}
	}
	var (
		data any
		err  error
	)
	switch req.Operation {
	case SourceSyncOpDescribe:
		data, err = h.Describe(req.MailboxID)
	case SourceSyncOpChanges:
		var in SourceSyncChangesRequest
		if err = decodeSyncPayload(req.Payload, &in); err == nil {
			data, err = h.Changes(req.MailboxID, in)
		}
	case SourceSyncOpFetch:
		var in SourceSyncFetchRequest
		if err = decodeSyncPayload(req.Payload, &in); err == nil {
			data, err = h.Fetch(req.MailboxID, in)
		}
	case SourceSyncOpUpsert:
		var in SourceSyncUpsertRequest
		if err = decodeSyncPayload(req.Payload, &in); err == nil {
			if in.RequestID == "" {
				err = &SourceSyncError{Code: SourceSyncErrRejected}
			} else {
				data, err = h.Upsert(req.MailboxID, in)
			}
		}
	case SourceSyncOpDelete:
		var in SourceSyncDeleteRequest
		if err = decodeSyncPayload(req.Payload, &in); err == nil {
			if in.RequestID == "" {
				err = &SourceSyncError{Code: SourceSyncErrRejected}
			} else {
				data, err = h.Delete(req.MailboxID, in)
			}
		}
	default:
		return ProviderResponse{Error: SourceSyncErrUnsupported}
	}
	if err != nil {
		return syncErrorResponse(err)
	}
	raw, mErr := json.Marshal(data)
	if mErr != nil {
		return ProviderResponse{Error: SourceSyncErrTemporary}
	}
	return ProviderResponse{OK: true, Data: raw}
}

func decodeSyncPayload(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return &SourceSyncError{Code: SourceSyncErrRejected}
	}
	return nil
}

func syncErrorResponse(err error) ProviderResponse {
	var se *SourceSyncError
	if !errors.As(err, &se) || se.Code == "" {
		// 不回传任意错误文本（可能含内容 / 凭据）。
		return ProviderResponse{Error: SourceSyncErrTemporary}
	}
	resp := ProviderResponse{Error: se.Code}
	if se.RetryAfter > 0 {
		resp.Data = json.RawMessage(fmt.Sprintf(`{"retry_after_ms":%d}`, se.RetryAfter.Milliseconds()))
	}
	return resp
}
