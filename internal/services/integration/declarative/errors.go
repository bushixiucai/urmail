package declarative

import (
	"errors"
	"net/http"
	"time"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// Error 是数据面的稳定错误：HTTP 状态 + 机器码（前端按 error.<Code> 翻译）。
// 机器码只描述拒绝原因，不含记录内容。
type Error struct {
	Status int
	Code   string
	// Params 是可选的翻译参数（如被拒绝的操作名）。
	Params map[string]any
	// RetryAfter 仅对限速错误有意义。
	RetryAfter time.Duration
}

// Error implements error。
func (e *Error) Error() string { return e.Code }

func newErr(status int, code string) *Error { return &Error{Status: status, Code: code} }

// 稳定错误码。
const (
	CodeAppDisabled          = "APP_DISABLED"
	CodeScopeDenied          = "SCOPE_DENIED"
	CodeDelegatedScopeDenied = "DELEGATED_SCOPE_DENIED"
	CodeAccessUnavailable    = "APP_ACCESS_UNAVAILABLE"
	CodeInvalidParams        = "INVALID_PARAMS"
	CodeUnknownView          = "UNKNOWN_VIEW"
	CodeUnknownSource        = "UNKNOWN_SOURCE"
	CodeUnknownOperation     = "UNKNOWN_OPERATION"
	CodeUnsupportedAction    = "UNSUPPORTED_ACTION"
	CodeRequestIDRequired    = "REQUEST_ID_REQUIRED"
	CodeConfirmationRequired = "CONFIRMATION_REQUIRED"
	CodeRateLimited          = "RATE_LIMITED"
	CodeInternal             = "INTERNAL_ERROR"
	CodeUnavailable          = "WORKSPACE_UNAVAILABLE"
)

// fromCollections 把集合服务错误映射为数据面错误（保持其稳定码与状态）。
func fromCollections(err error) error {
	if err == nil {
		return nil
	}
	var ce *dc.Error
	if errors.As(err, &ce) && ce != nil {
		status := ce.Status
		if status < 400 || status > 599 {
			status = http.StatusInternalServerError
		}
		if ce.Code == dc.CodeUnavailable {
			status = http.StatusServiceUnavailable
		}
		return &Error{Status: status, Code: ce.Code}
	}
	return newErr(http.StatusServiceUnavailable, CodeUnavailable)
}

// fromWorkspace 把工作台 API 错误映射为数据面错误。
func fromWorkspace(err error) error {
	if err == nil {
		return nil
	}
	var pe *pluginapi.Error
	if errors.As(err, &pe) && pe != nil {
		out := &Error{Status: pe.Status, Code: pe.Code, RetryAfter: pe.RetryAfter}
		if out.Status < 400 || out.Status > 599 {
			out.Status = http.StatusInternalServerError
		}
		return out
	}
	return newErr(http.StatusServiceUnavailable, CodeUnavailable)
}

// AsError 提取 *Error；其它错误一律视为内部错误（细节不外泄）。
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e
	}
	return newErr(http.StatusInternalServerError, CodeInternal)
}
