// Package remote 实现应用「远程 Provider」（M3，EX-06 / EX-07）：
// 核心把 callable 契约 / MCP 工具的调用代理给应用声明的远程 HTTPS 服务，并负责
// Ed25519 请求签名、SSRF 防护的出站、回调凭据、熔断 / 并发 / 体积限制与统计。
package remote

import "errors"

// 对外错误。调用方（Provider 调度 / MCP）只依赖 errors.Is / Code，不向应用或成员泄露内部细节。
var (
	ErrNotConfigured   = errors.New("remote: service is not configured")
	ErrDisabled        = errors.New("remote: service is disabled")
	ErrUnsupported     = errors.New("remote: protocol version is not supported by this core")
	ErrBlocked         = errors.New("remote: destination blocked by the outbound policy")
	ErrBreakerOpen     = errors.New("remote: circuit breaker is open")
	ErrBusy            = errors.New("remote: too many concurrent calls")
	ErrBadResponse     = errors.New("remote: invalid response from the remote service")
	ErrNotFound        = errors.New("remote: not found")
	ErrInvalid         = errors.New("remote: invalid request")
	ErrTokenInvalid    = errors.New("remote: invalid credential or token")
	ErrOfficialOnly    = errors.New("remote: only officially signed applications may use remote services")
	ErrNoActiveKey     = errors.New("remote: no active signing key")
	ErrRateLimited     = errors.New("remote: rate limited")
	ErrUnauthorized    = errors.New("remote: remote.service:use scope is not approved")
	ErrConsentRequired = errors.New("remote: member cloud consent is required")
)

// 稳定的错误码（写入统计 / 审计 / ProviderResponse.Error）。
const (
	CodeNotConfigured   = "REMOTE_NOT_CONFIGURED"
	CodeDisabled        = "REMOTE_DISABLED"
	CodeUnsupported     = "REMOTE_UNSUPPORTED"
	CodeBlocked         = "REMOTE_BLOCKED"
	CodeBreakerOpen     = "REMOTE_BREAKER_OPEN"
	CodeBusy            = "REMOTE_BUSY"
	CodeTimeout         = "REMOTE_TIMEOUT"
	CodeUpstream        = "REMOTE_UPSTREAM_ERROR"
	CodeBadResponse     = "REMOTE_BAD_RESPONSE"
	CodeTooLarge        = "REMOTE_RESPONSE_TOO_LARGE"
	CodeInternal        = "REMOTE_INTERNAL"
	CodeUnauthorized    = "REMOTE_UNAUTHORIZED"
	CodeConsentRequired = "REMOTE_CONSENT_REQUIRED"
)

// CodeOf 把错误映射为稳定错误码。
func CodeOf(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotConfigured):
		return CodeNotConfigured
	case errors.Is(err, ErrDisabled):
		return CodeDisabled
	case errors.Is(err, ErrUnsupported):
		return CodeUnsupported
	case errors.Is(err, ErrUnauthorized):
		return CodeUnauthorized
	case errors.Is(err, ErrConsentRequired):
		return CodeConsentRequired
	case errors.Is(err, ErrBlocked):
		return CodeBlocked
	case errors.Is(err, ErrBreakerOpen):
		return CodeBreakerOpen
	case errors.Is(err, ErrBusy):
		return CodeBusy
	case errors.Is(err, ErrBadResponse):
		return CodeBadResponse
	default:
		return CodeUpstream
	}
}
