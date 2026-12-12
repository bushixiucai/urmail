package plugingo

import (
	"encoding/hex"
	"encoding/json"
	"errors"
)

// host_call（ABI 3.1.0）：通用宿主入口，后续宿主能力（core:workspace@1 等）均经它调用。
// 详见 sdk/DEVELOPER_GUIDE.md「host_call（ABI 3.1.0）」。

// host_call 错误码（响应体 error 字段）。
const (
	HostCallCodeCapabilityDenied      = "HOST_CAPABILITY_DENIED"
	HostCallCodeCapabilityUnavailable = "CAPABILITY_UNAVAILABLE"
	HostCallCodeSyncHookForbidden     = "SYNC_HOOK_FORBIDDEN"
	HostCallCodeRateLimited           = "RATE_LIMITED"
	HostCallCodeExportMissing         = "EXPORT_MISSING"
	HostCallCodeInvalidRequest        = "INVALID_REQUEST"
	HostCallCodeOpUnknown             = "OP_UNKNOWN"
	HostCallCodeResponseTooLarge      = "RESPONSE_TOO_LARGE"
	HostCallCodeForbidden             = "FORBIDDEN"
	HostCallCodeInternal              = "INTERNAL"
)

// 可由 errors.Is 匹配的哨兵错误。
var (
	// ErrHostCallUnsupported 表示宿主不支持 host_call（ABI 3.0 宿主，或非 wasip1 构建）。
	// 使用 HostCall 的应用应在清单中声明 compatibility.host_abi 为 ^3.1.0：
	// 导入了 host_call 的模块在 3.0 宿主上无法实例化，由核心的兼容性检查拒绝安装。
	ErrHostCallUnsupported = errors.New("plugingo: host_call is not supported by this host")
	// ErrHostCapabilityDenied 对应 HOST_CAPABILITY_DENIED。
	ErrHostCapabilityDenied = errors.New("plugingo: host capability denied")
	// ErrCapabilityUnavailable 对应 CAPABILITY_UNAVAILABLE。
	ErrCapabilityUnavailable = errors.New("plugingo: host capability unavailable")
	// ErrSyncHookForbidden 对应 SYNC_HOOK_FORBIDDEN。
	ErrSyncHookForbidden = errors.New("plugingo: host_call forbidden in synchronous hook")
	// ErrRateLimited 对应 RATE_LIMITED。
	ErrRateLimited = errors.New("plugingo: host_call rate limited")
	// ErrForbidden 对应 FORBIDDEN：核心拒绝了调用主体（scope 未批准 / 成员未授权 / 应用未对该邮箱启用等）。
	ErrForbidden = errors.New("plugingo: host_call forbidden")
)

// HostCallRequest 是 host_call 的输入信封。
type HostCallRequest struct {
	Capability string          `json:"capability"`
	Op         string          `json:"op"`
	RequestID  string          `json:"request_id,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	// MailboxID 可选：应用发起（app_initiated）的调用指明邮箱，核心会对该邮箱做完整授权校验。
	// 核心发起的调用（Provider / 事件 / jobs）邮箱由核心注入，无需也不应填写。
	MailboxID int64 `json:"mailbox_id,omitempty"`
}

// HostCallResponse 是 host_call 的输出信封。
type HostCallResponse struct {
	OK         bool            `json:"ok"`
	Data       json.RawMessage `json:"data,omitempty"`
	Error      string          `json:"error,omitempty"`
	MessageKey string          `json:"message_key,omitempty"`
	Message    string          `json:"message,omitempty"`
	RequestID  string          `json:"request_id,omitempty"`
}

// HostCallError 是 host_call 失败时返回的错误，Code 为稳定错误码，MessageKey 为 i18n 键。
type HostCallError struct {
	Code       string
	MessageKey string
	Message    string
}

// Error 实现 error。
func (e *HostCallError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

// Is 把错误码映射到包级哨兵错误。
func (e *HostCallError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target { //nolint:errorlint // 哨兵错误按身份比较
	case ErrHostCapabilityDenied:
		return e.Code == HostCallCodeCapabilityDenied
	case ErrCapabilityUnavailable:
		return e.Code == HostCallCodeCapabilityUnavailable
	case ErrSyncHookForbidden:
		return e.Code == HostCallCodeSyncHookForbidden
	case ErrRateLimited:
		return e.Code == HostCallCodeRateLimited
	case ErrForbidden:
		return e.Code == HostCallCodeForbidden
	}
	return false
}

// 可替换的传输与随机源（wasip1 / 非 wasip1 构建分别在各自文件中设置，测试可覆盖）。
var (
	// hostCallTransport 把请求 JSON 交给宿主并返回响应 JSON。
	hostCallTransport func(req []byte) ([]byte, error)
	// hostRandomSource 返回 n 个随机字节。
	hostRandomSource func(n int) []byte
)

// NewRequestID 生成 128 位随机十六进制幂等键。
func NewRequestID() (string, error) {
	if hostRandomSource == nil {
		return "", errors.New("plugingo: no random source")
	}
	b := hostRandomSource(16)
	if len(b) != 16 {
		return "", errors.New("plugingo: random source failed")
	}
	return hex.EncodeToString(b), nil
}

// HostCall 调用宿主能力 capability（形如 "core:workspace@1"）的 op，自动生成 request_id。
// payload 为 nil 表示无参数；out 非 nil 时 data 被解码到 out。
// 失败返回 *HostCallError；宿主不支持 host_call 时返回 ErrHostCallUnsupported。
//
// 需要重试且保证幂等的写操作请使用 HostCallWithRequestID，在各次重试间复用同一个 request_id。
func HostCall(capability, op string, payload any, out any) error {
	id, err := NewRequestID()
	if err != nil {
		return err
	}
	return HostCallWithRequestID(id, capability, op, payload, out)
}

// HostCallWithRequestID 与 HostCall 相同，但由调用方提供幂等键 request_id。
func HostCallWithRequestID(requestID, capability, op string, payload any, out any) error {
	return sendHostCall(HostCallRequest{Capability: capability, Op: op, RequestID: requestID}, payload, out)
}

// HostCallForMailbox 与 HostCallWithRequestID 相同，但以「应用发起」主体对 mailboxID 调用：
// 核心会逐项校验该邮箱对本应用的授权、链接与启用范围（如 Telegram 等由外部事件驱动的流程）。
// 由核心发起的调用（Provider / 事件 / jobs）不要使用它，邮箱由核心注入。
func HostCallForMailbox(requestID string, mailboxID int64, capability, op string, payload any, out any) error {
	return sendHostCall(HostCallRequest{Capability: capability, Op: op, RequestID: requestID, MailboxID: mailboxID}, payload, out)
}

func sendHostCall(req HostCallRequest, payload any, out any) error {
	if hostCallTransport == nil {
		return ErrHostCallUnsupported
	}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		req.Payload = raw
	}
	rawReq, err := json.Marshal(req)
	if err != nil {
		return err
	}
	rawResp, err := hostCallTransport(rawReq)
	if err != nil {
		return err
	}
	if len(rawResp) == 0 {
		// 宿主没有返回任何内容：视为不支持 host_call。
		return ErrHostCallUnsupported
	}
	var resp HostCallResponse
	if err := json.Unmarshal(rawResp, &resp); err != nil {
		return err
	}
	if !resp.OK {
		code := resp.Error
		if code == "" {
			code = HostCallCodeInternal
		}
		return &HostCallError{Code: code, MessageKey: resp.MessageKey, Message: resp.Message}
	}
	if out != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}
