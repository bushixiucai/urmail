// Package appext 实现应用扩展性 M1-C：core:jobs@1（任务队列与调度器）、自定义事件的发布与投递授权、
// core:broker@1（能力绑定与经核心中转的能力调用）。
//
// 设计见 docs/urmailcn-app-extensibility-design.md §5.5（EX-14、EX-21、EX-28、EX-31、EX-32）。
// 本包不依赖 HTTP 框架与 pluginhost：对插件宿主的调用通过 HostClient（HTTP，复用既有控制面密钥），
// 对应用启用范围 / scope 的判定复用 plugin.PGWorkspaceAccessStore。
package appext

import "fmt"

// 稳定错误码。与 host_call / PluginCall 的错误码空间一致：调用方只依赖 Code，MessageKey 用于 i18n（由应用语言包提供）。
const (
	CodeInvalidRequest           = "INVALID_REQUEST"
	CodeAccessDenied             = "ACCESS_DENIED"
	CodeQuotaExceeded            = "QUOTA_EXCEEDED"
	CodeNotFound                 = "NOT_FOUND"
	CodeDepthExceeded            = "DEPTH_EXCEEDED"
	CodeCapabilityUnbound        = "CAPABILITY_UNBOUND"
	CodeCapabilityNotRequired    = "CAPABILITY_NOT_REQUIRED"
	CodeCapabilityUnavailable    = "CAPABILITY_UNAVAILABLE"
	CodeProviderTimeout          = "PROVIDER_TIMEOUT"
	CodeProviderFailed           = "PROVIDER_FAILED"
	CodeProviderDegraded         = "PROVIDER_DEGRADED"
	CodeRateLimited              = "RATE_LIMITED"
	CodeResponseTooLarge         = "RESPONSE_TOO_LARGE"
	CodeRequestTooLarge          = "REQUEST_TOO_LARGE"
	CodeEventNotDeclared         = "EVENT_NOT_DECLARED"
	CodeNamespaceViolation       = "NAMESPACE_VIOLATION"
	CodePayloadInvalid           = "PAYLOAD_INVALID"
	CodePayloadTooLarge          = "PAYLOAD_TOO_LARGE"
	CodeExportMissing            = "EXPORT_MISSING"
	CodeSubjectInvalid           = "SUBJECT_INVALID"
	CodeInternal                 = "INTERNAL"
	CodeHostUnavailable          = "HOST_UNAVAILABLE"
	CodeConflict                 = "CONFLICT"
	codeMessageKeyPrefix         = "plugin.ext."
	maxErrorMessageLen           = 240
	errorMessageTruncationNotice = "…"
)

// Error 是本包所有面向调用方的结构化错误。Message 是面向开发者的诊断文本，不含任何载荷内容。
type Error struct {
	Code       string
	MessageKey string
	Message    string
}

// Error 实现 error。
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

// NewError 构造带稳定 MessageKey 的错误。
func NewError(code, format string, args ...any) *Error {
	msg := fmt.Sprintf(format, args...)
	if len(msg) > maxErrorMessageLen {
		msg = msg[:maxErrorMessageLen] + errorMessageTruncationNotice
	}
	return &Error{Code: code, MessageKey: codeMessageKeyPrefix + lowerCode(code), Message: msg}
}

func lowerCode(code string) string {
	b := []byte(code)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
