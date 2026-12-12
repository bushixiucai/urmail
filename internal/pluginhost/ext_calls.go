package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

// M1-C：core:jobs@1 的 on_job 执行入口、core:broker@1 的能力调用入口、自定义事件的并发闸门。
//
// 这些入口都在控制面（控制密钥）之后，只有核心（urmaild）能调用。三者与 host_call 共用
// 同一个每应用并发在途额度（PluginRuntime.Inflight，默认 max_instances 的一半，EX-32），
// 防止广播 / 能力调用耗尽 WASM 实例池。

// 核心 → 宿主的能力调用头（经 /_internal/call/{plugin_id}，仅控制面可达；
// 公共路由会剥离全部 X-Urmail-*，所以应用可以信任 handle_http 收到的这些头）。
const (
	// HeaderCapability 标记这是一次 broker 能力调用，值为能力 ID（cap:<app_id>.<name>@N）。
	HeaderCapability = "X-Urmail-Capability"
	// HeaderCallDepth 是被调用方所处的调用链深度（调用方深度 + 1）。
	HeaderCallDepth = "X-Urmail-Call-Depth"
	// HeaderCallTimeoutMS 是本次调用的超时（毫秒，宿主钳制到 [100, 30000]）。
	HeaderCallTimeoutMS = "X-Urmail-Call-Timeout-Ms"
	// HeaderMailboxID 是被传播的邮箱主体（由核心注入；没有成员委托时缺省）。
	HeaderMailboxID = "X-Urmail-Mailbox-Id"
	// HeaderTenantID 是被传播的租户（内置租户恒为 1）。
	HeaderTenantID = "X-Urmail-Tenant-Id"
	// HeaderCallerPlugin 是调用方应用 ID（沿用既有头名）。
	HeaderCallerPlugin = "X-Urmail-Caller-Plugin"

	minCapabilityTimeout = 100 * time.Millisecond
	maxCapabilityTimeout = 30 * time.Second
)

// 失败熔断作用域：只让对应入口退避，不拖垮应用的其它功能（沿用 WithFailureScope）。
const (
	// FailureScopeJob 是 on_job 的熔断作用域。
	FailureScopeJob = "job"
	// FailureScopeCapabilityPrefix + 能力 ID 是该能力调用的熔断作用域。
	FailureScopeCapabilityPrefix = "capability:"
)

// 宿主返回给核心的错误码（响应体 error 字段）。
const (
	ErrCodeRateLimited      = "RATE_LIMITED"
	ErrCodeProviderDegraded = "PROVIDER_DEGRADED"
	ErrCodeProviderTimeout  = "PROVIDER_TIMEOUT"
	ErrCodeProviderFailed   = "PROVIDER_FAILED"
	ErrCodePluginNotFound   = "PLUGIN_NOT_FOUND"
	ErrCodeJobTimeout       = "JOB_TIMEOUT"
	ErrCodeJobFailed        = "JOB_FAILED"
)

// 核心调用上下文复用 M1-F 的 CoreCallContext（邮箱主体 + 调用链深度）：核心在调用应用
// （能力调用 / 任务 / 事件）时注入，应用处理期间再发起的 host_call 由宿主签名后转发给网关，
// 应用无法伪造。本文件只负责把它从控制面请求里还原出来。

// capabilityCallMeta 是 handleCapabilityCall 从请求头解析出的调用元数据。
type capabilityCallMeta struct {
	CallerPlugin string
	Capability   string
	TenantID     int64
	MailboxID    int64
	Depth        int
}

func propagatedFromHeaders(r *http.Request) capabilityCallMeta {
	pc := capabilityCallMeta{
		CallerPlugin: strings.TrimSpace(r.Header.Get(HeaderCallerPlugin)),
		Capability:   strings.TrimSpace(r.Header.Get(HeaderCapability)),
	}
	pc.TenantID, _ = strconv.ParseInt(r.Header.Get(HeaderTenantID), 10, 64)
	pc.MailboxID, _ = strconv.ParseInt(r.Header.Get(HeaderMailboxID), 10, 64)
	pc.Depth, _ = strconv.Atoi(r.Header.Get(HeaderCallDepth))
	pc.Depth = max(pc.Depth, 0)
	return pc
}

// CallHTTPScoped 以指定的熔断作用域与超时调用 handle_http（能力调用用）。
// 与 CallHTTP 的区别只有：失败记到 scope 而不是整个应用，且超时由调用方指定。
func (m *HostManager) CallHTTPScoped(ctx context.Context, pluginID string, req plugingo.HTTPRequest, scope string, timeout time.Duration) (plugingo.HTTPResponse, error) {
	rt, ok := m.Get(pluginID)
	if !ok {
		return plugingo.HTTPResponse{}, ErrPluginNotFound
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return plugingo.HTTPResponse{}, err
	}
	if scope != "" {
		ctx = WithFailureScope(ctx, scope)
	}
	out, err := rt.Call(ctx, "handle_http", raw, timeout)
	if err != nil {
		return plugingo.HTTPResponse{}, err
	}
	var resp plugingo.HTTPResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return plugingo.HTTPResponse{}, errors.New("pluginhost: decode handle_http response: " + err.Error())
	}
	return resp, nil
}

// registerExtRoutes 挂载 M1-C 新增的控制面入口。
func (s *Server) registerExtRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /_internal/jobs/{plugin_id}", s.handleJobRun)
}

// handleJobRun 执行一次 on_job（core:jobs@1 调度器调用）。
//
// 响应契约（核心据此归类）：200 + plugingo.JobResponse（应用的回答，含 EXPORT_MISSING）；
// 404 PLUGIN_NOT_FOUND / 429 RATE_LIMITED / 503 PROVIDER_DEGRADED 表示「暂时无法执行」，核心顺延而不消耗重试次数；
// 504 / 502 表示执行失败，核心按退避重试。
func (s *Server) handleJobRun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.verifyControlSecret(r) {
		writeJSON(w, http.StatusUnauthorized, plugingo.JobResponse{Error: "UNAUTHORIZED"})
		return
	}
	pluginID := r.PathValue("plugin_id")
	rt, ok := s.manager.Get(pluginID)
	if !ok {
		writeJSON(w, http.StatusNotFound, plugingo.JobResponse{Error: ErrCodePluginNotFound})
		return
	}
	body, err := readCapped(r.Body, s.maxBodyBytes)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, plugingo.JobResponse{Error: "INVALID_BODY"})
		return
	}
	var req plugingo.JobRequest
	if json.Unmarshal(body, &req) != nil || req.JobID <= 0 {
		writeJSON(w, http.StatusBadRequest, plugingo.JobResponse{Error: "INVALID_JOB_REQUEST"})
		return
	}
	release, ok := rt.Inflight().TryAcquire()
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, plugingo.JobResponse{Error: ErrCodeRateLimited})
		return
	}
	defer release()

	ctx := WithFailureScope(r.Context(), FailureScopeJob)
	ctx = WithCoreCallContext(ctx, CoreCallContext{MailboxID: req.MailboxID, Depth: req.Depth})
	out, err := rt.CallOptionalExport(ctx, ExportOnJob, body, rt.tickTimeout)
	switch {
	case errors.Is(err, ErrExportMissing):
		f := false
		writeJSON(w, http.StatusOK, plugingo.JobResponse{OK: false, Error: HostCallCodeExportMissing, Retry: &f})
	case errors.Is(err, ErrPluginDegraded):
		writeJSON(w, http.StatusServiceUnavailable, plugingo.JobResponse{Error: ErrCodeProviderDegraded})
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusGatewayTimeout, plugingo.JobResponse{Error: ErrCodeJobTimeout})
	case err != nil:
		writeJSON(w, http.StatusBadGateway, plugingo.JobResponse{Error: ErrCodeJobFailed})
	default:
		resp := plugingo.JobResponse{OK: true}
		if len(strings.TrimSpace(string(out))) > 0 {
			if json.Unmarshal(out, &resp) != nil {
				writeJSON(w, http.StatusBadGateway, plugingo.JobResponse{Error: ErrCodeJobFailed})
				return
			}
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// handleCapabilityCall 处理带 HeaderCapability 的 /_internal/call 请求（core:broker@1 的能力调用）。
// 不带该头的 /_internal/call 保持原有行为（含旧 /capabilities 转发路径）。
func (s *Server) handleCapabilityCall(w http.ResponseWriter, r *http.Request, pluginID string, req plugingo.HTTPRequest) {
	rt, ok := s.manager.Get(pluginID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrCodePluginNotFound})
		return
	}
	pc := propagatedFromHeaders(r)
	if !contracts.IsExtensionCapabilityID(pc.Capability) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid capability"})
		return
	}
	timeout := capabilityTimeoutFromHeader(r)
	release, ok := rt.Inflight().TryAcquire()
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": ErrCodeRateLimited})
		return
	}
	defer release()

	ctx := WithCoreCallContext(r.Context(), CoreCallContext{MailboxID: pc.MailboxID, Depth: pc.Depth})
	resp, err := s.manager.CallHTTPScoped(ctx, pluginID, req, FailureScopeCapabilityPrefix+pc.Capability, timeout)
	switch {
	case errors.Is(err, ErrPluginNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": ErrCodePluginNotFound})
	case errors.Is(err, ErrPluginDegraded):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrCodeProviderDegraded})
	case errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{"error": ErrCodeProviderTimeout})
	case err != nil:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": ErrCodeProviderFailed})
	default:
		writeJSON(w, http.StatusOK, resp)
	}
}

func capabilityTimeoutFromHeader(r *http.Request) time.Duration {
	ms, err := strconv.Atoi(strings.TrimSpace(r.Header.Get(HeaderCallTimeoutMS)))
	if err != nil || ms <= 0 {
		return 5 * time.Second
	}
	return min(max(time.Duration(ms)*time.Millisecond, minCapabilityTimeout), maxCapabilityTimeout)
}

// beginExtensionEvent 为自定义事件（plugin.<app>.<name>.v<N>）的投递占用并发额度，并把事件深度传播给应用。
// 内建事件保持原有行为（不占用额度、不改 ctx）。额度不足时 ok=false，核心按投递退避重试。
func (s *Server) beginExtensionEvent(ctx context.Context, rt *PluginRuntime, env plugingo.EventEnvelope) (context.Context, func(), bool) {
	if !contracts.IsExtensionEventID(env.EventType) {
		return ctx, func() {}, true
	}
	release, ok := rt.Inflight().TryAcquire()
	if !ok {
		return ctx, nil, false
	}
	var meta struct {
		Depth   int `json:"depth"`
		Subject struct {
			MailboxID int64 `json:"mailbox_id"`
		} `json:"subject"`
	}
	_ = json.Unmarshal(env.Payload, &meta)
	return WithCoreCallContext(ctx, CoreCallContext{MailboxID: meta.Subject.MailboxID, Depth: max(meta.Depth, 0)}), release, true
}
