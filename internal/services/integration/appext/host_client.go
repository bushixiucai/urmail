package appext

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// 与 internal/pluginhost/ext_calls.go 保持一致的线路常量（本包不导入 pluginhost，避免把 WASM 运行时链接进网关；
// 一致性由 wire_consistency_test.go 保证）。
const (
	HostHeaderCapability    = "X-Urmail-Capability"
	HostHeaderCallDepth     = "X-Urmail-Call-Depth"
	HostHeaderCallTimeoutMS = "X-Urmail-Call-Timeout-Ms"
	HostHeaderMailboxID     = "X-Urmail-Mailbox-Id"
	HostHeaderTenantID      = "X-Urmail-Tenant-Id"
	HostHeaderCallerPlugin  = "X-Urmail-Caller-Plugin"

	hostCodeExportMissing  = "EXPORT_MISSING"
	hostCodePluginNotFound = "PLUGIN_NOT_FOUND"
	hostCodeJobTimeout     = "JOB_TIMEOUT"
	hostCodeJobFailed      = "JOB_FAILED"
)

// MaxCapabilityResponseBytes 是能力调用响应体上限（EX-14）：超过则拒绝，避免提供方把大块数据经核心中转。
const MaxCapabilityResponseBytes = 1 << 20

// MaxCapabilityRequestBytes 是能力调用请求体上限。
const MaxCapabilityRequestBytes = 1 << 20

// HostClient 经控制面（控制密钥）调用插件宿主：任务执行与能力调用。
// 它只能由核心使用；应用永远拿不到控制密钥。
type HostClient struct {
	BaseURL       string
	ControlSecret string
	HTTP          *http.Client
}

func (c *HostClient) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *HostClient) do(ctx context.Context, path string, headers map[string]string, body []byte, timeout time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Secret", c.ControlSecret)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	// 2 MiB 上限足以容纳 1 MiB 响应体的 base64 与信封；多读一字节用于判断超限。
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(raw) > 2<<20 {
		return resp.StatusCode, nil, errResponseTooLarge
	}
	return resp.StatusCode, raw, nil
}

var errResponseTooLarge = errors.New("appext: host response too large")

// RunJob 让宿主执行一次 on_job，并把结果归类为状态机的 Outcome。
func (c *HostClient) RunJob(ctx context.Context, pluginID string, req plugingo.JobRequest, timeout time.Duration) Outcome {
	body, err := json.Marshal(req)
	if err != nil {
		return Outcome{Kind: OutcomePermanent, Code: CodeInternal}
	}
	status, raw, err := c.do(ctx, "/_internal/jobs/"+url.PathEscape(pluginID), nil, body, timeout)
	if err != nil {
		return Outcome{Kind: OutcomeDefer, Code: CodeHostUnavailable, Msg: "plugin host unreachable"}
	}
	return ClassifyJobResponse(status, raw)
}

// ClassifyJobResponse 把宿主对 on_job 的 HTTP 响应归类为 Outcome（纯函数，便于测试）。
//
// 应用返回的错误码会被记录，但不会记录应用给出的任何自由文本。
func ClassifyJobResponse(status int, raw []byte) Outcome {
	var resp plugingo.JobResponse
	_ = json.Unmarshal(raw, &resp)
	code := sanitizeCode(resp.Error)
	switch status {
	case http.StatusOK:
		if code == hostCodeExportMissing {
			return Outcome{Kind: OutcomePermanent, Code: CodeExportMissing, Msg: "application does not export on_job"}
		}
		if resp.OK {
			return Outcome{Kind: OutcomeSuccess}
		}
		if code == "" {
			code = "JOB_FAILED"
		}
		if resp.Retry != nil && !*resp.Retry {
			return Outcome{Kind: OutcomePermanent, Code: code}
		}
		return Outcome{Kind: OutcomeRetry, Code: code}
	case http.StatusNotFound:
		return Outcome{Kind: OutcomeDefer, Code: hostCodePluginNotFound, Msg: "application is not loaded"}
	case http.StatusTooManyRequests:
		return Outcome{Kind: OutcomeDefer, Code: CodeRateLimited, Msg: "application is at its concurrency limit"}
	case http.StatusServiceUnavailable:
		return Outcome{Kind: OutcomeDefer, Code: CodeProviderDegraded, Msg: "application circuit breaker is open"}
	case http.StatusUnauthorized, http.StatusForbidden:
		return Outcome{Kind: OutcomeDefer, Code: CodeHostUnavailable, Msg: "plugin host rejected the control credential"}
	case http.StatusGatewayTimeout:
		return Outcome{Kind: OutcomeRetry, Code: hostCodeJobTimeout}
	default:
		if code == "" {
			code = hostCodeJobFailed
		}
		return Outcome{Kind: OutcomeRetry, Code: code}
	}
}

// sanitizeCode 只保留形如 UPPER_SNAKE 的短错误码，其它内容一律丢弃（应用输出不可信，也不得带内容）。
func sanitizeCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 48 {
		return ""
	}
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return ""
		}
	}
	return s
}

// CapabilityCallMeta 是一次能力调用传给提供方应用的、由核心注入的元数据。
type CapabilityCallMeta struct {
	Capability   string
	CallerPlugin string
	TenantID     int64
	MailboxID    int64
	// Depth 是提供方所处的调用链深度（调用方深度 + 1）。
	Depth   int
	Timeout time.Duration
}

// CallCapability 经宿主调用提供方的 handle_http（带能力头）。错误统一为 *Error。
func (c *HostClient) CallCapability(ctx context.Context, providerID string, meta CapabilityCallMeta, req plugingo.HTTPRequest) (plugingo.HTTPResponse, *Error) {
	body, err := json.Marshal(req)
	if err != nil {
		return plugingo.HTTPResponse{}, NewError(CodeInvalidRequest, "request is not serializable")
	}
	headers := map[string]string{
		HostHeaderCapability:    meta.Capability,
		HostHeaderCallerPlugin:  meta.CallerPlugin,
		HostHeaderCallDepth:     strconv.Itoa(meta.Depth),
		HostHeaderCallTimeoutMS: strconv.FormatInt(meta.Timeout.Milliseconds(), 10),
		HostHeaderTenantID:      strconv.FormatInt(max(meta.TenantID, 1), 10),
	}
	if meta.MailboxID > 0 {
		headers[HostHeaderMailboxID] = strconv.FormatInt(meta.MailboxID, 10)
	}
	// 宿主侧超时 = 能力超时；HTTP 层多留 2 秒用于排队 / 往返。
	status, raw, err := c.do(ctx, "/_internal/call/"+url.PathEscape(providerID), headers, body, meta.Timeout+2*time.Second)
	switch {
	case errors.Is(err, errResponseTooLarge):
		return plugingo.HTTPResponse{}, NewError(CodeResponseTooLarge, "capability response exceeds %d bytes", MaxCapabilityResponseBytes)
	case errors.Is(err, context.DeadlineExceeded):
		return plugingo.HTTPResponse{}, NewError(CodeProviderTimeout, "capability call timed out")
	case err != nil:
		return plugingo.HTTPResponse{}, NewError(CodeHostUnavailable, "plugin host unreachable")
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return plugingo.HTTPResponse{}, NewError(CodeCapabilityUnavailable, "provider application is not loaded")
	case http.StatusTooManyRequests:
		return plugingo.HTTPResponse{}, NewError(CodeRateLimited, "provider application is at its concurrency limit")
	case http.StatusServiceUnavailable:
		return plugingo.HTTPResponse{}, NewError(CodeProviderDegraded, "provider application circuit breaker is open")
	case http.StatusGatewayTimeout:
		return plugingo.HTTPResponse{}, NewError(CodeProviderTimeout, "capability call timed out")
	default:
		return plugingo.HTTPResponse{}, NewError(CodeProviderFailed, "provider application failed to handle the call")
	}
	var resp plugingo.HTTPResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return plugingo.HTTPResponse{}, NewError(CodeProviderFailed, "provider returned an invalid response")
	}
	if base64.StdEncoding.DecodedLen(len(resp.BodyB64)) > MaxCapabilityResponseBytes+3 {
		return plugingo.HTTPResponse{}, NewError(CodeResponseTooLarge, "capability response exceeds %d bytes", MaxCapabilityResponseBytes)
	}
	return resp, nil
}
