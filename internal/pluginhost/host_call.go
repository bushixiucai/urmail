package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// host_call（ABI 3.1.0，EX-20）：通用宿主入口。
//
// 新宿主能力一律通过 HostCapabilityHandler 注册，不再新增 WASM 导出函数。
// 输入 {capability, op, request_id, payload}，输出 {ok, data, error, message_key}。
// 设计见 docs/urmailcn-app-extensibility-design.md §5.2。

const (
	// maxHostCallResponseBytes 是 host_call 序列化响应的上限（含信封）。
	maxHostCallResponseBytes = 8 * 1024 * 1024
	// maxHostCallRequestIDLen 限制幂等键长度。
	maxHostCallRequestIDLen = 128
)

// 占位宿主能力（M0 返回 CAPABILITY_UNAVAILABLE，M1 增加处理器）。
// 常量值与 internal/platform/contracts 中的能力注册保持一致。
const (
	HostCapWorkspace   = "core:workspace@1"
	HostCapCollections = "core:collections@1"
	HostCapJobs        = "core:jobs@1"
	HostCapBroker      = "core:broker@1"
)

// host_call 错误码（响应体 error 字段）。
const (
	HostCallCodeCapabilityDenied      = "HOST_CAPABILITY_DENIED" // 能力未声明或未获管理员批准（语义同 ErrHostCapabilityDenied）
	HostCallCodeCapabilityUnavailable = "CAPABILITY_UNAVAILABLE" // 能力已批准，但核心尚未提供处理器
	HostCallCodeSyncHookForbidden     = "SYNC_HOOK_FORBIDDEN"    // 同步钩子阶段内禁止的调用（EX-32）
	HostCallCodeRateLimited           = "RATE_LIMITED"           // 每应用并发在途上限已满
	HostCallCodeExportMissing         = "EXPORT_MISSING"         // 插件未导出对应的可选导出函数
	HostCallCodeInvalidRequest        = "INVALID_REQUEST"        // 请求 JSON / 字段非法
	HostCallCodeOpUnknown             = "OP_UNKNOWN"             // 能力不支持该 op
	HostCallCodeResponseTooLarge      = "RESPONSE_TOO_LARGE"     // 响应超过 8 MiB
	HostCallCodeForbidden             = "FORBIDDEN"              // 网关拒绝：主体 / scope / 授权 / 启用范围不满足（M1）
	HostCallCodeInternal              = "INTERNAL"               // 处理器返回未分类错误（细节只写宿主日志）
)

// ErrExportMissing 表示插件缺少调用方所需的可选导出函数（错误码 EXPORT_MISSING）。
var ErrExportMissing = errors.New("pluginhost: optional export missing")

// HostCallError 是 host_call 处理器与宿主辅助函数使用的结构化错误。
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

// Is 让 errors.Is 能把对应错误码映射到既有哨兵错误。
func (e *HostCallError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target { //nolint:errorlint // 哨兵错误按身份比较
	case ErrHostCapabilityDenied:
		return e.Code == HostCallCodeCapabilityDenied
	case ErrExportMissing:
		return e.Code == HostCallCodeExportMissing
	}
	return false
}

func newHostCallError(code, messageKey, message string) *HostCallError {
	return &HostCallError{Code: code, MessageKey: messageKey, Message: message}
}

// HostCallRequest 是 host_call 的输入信封。
type HostCallRequest struct {
	Capability string          `json:"capability"`
	Op         string          `json:"op"`
	RequestID  string          `json:"request_id,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	// MailboxID 可选：应用发起（app_initiated）调用时指明邮箱；核心发起的调用邮箱来自核心签名
	// 的调用上下文，此处若给出必须与之一致。网关对该邮箱做完整的授权复核（EX-31）。
	MailboxID int64 `json:"mailbox_id,omitempty"`
}

// HostCallResponse 是 host_call 的输出信封。
// Message 与 RequestID 为可选附加字段：Message 仅用于诊断，RequestID 原样回显幂等键。
type HostCallResponse struct {
	OK         bool            `json:"ok"`
	Data       json.RawMessage `json:"data,omitempty"`
	Error      string          `json:"error,omitempty"`
	MessageKey string          `json:"message_key,omitempty"`
	Message    string          `json:"message,omitempty"`
	RequestID  string          `json:"request_id,omitempty"`
}

// Err 把失败响应转换为 *HostCallError；成功时返回 nil。
func (r HostCallResponse) Err() error {
	if r.OK {
		return nil
	}
	code := r.Error
	if code == "" {
		code = HostCallCodeInternal
	}
	return &HostCallError{Code: code, MessageKey: r.MessageKey, Message: r.Message}
}

// HostCallOpMeta 描述处理器声明的单个 op。
type HostCallOpMeta struct {
	// ReadOnly 为 true 才允许在同步钩子阶段调用；写 op 必须携带 request_id。
	ReadOnly bool
}

// HostCallContext 是处理器收到的调用上下文（身份与审计信息由核心注入，不来自 payload）。
type HostCallContext struct {
	PluginID string
	// SyncHook 表示调用发生在同步钩子阶段（此时仅只读 op 会到达处理器）。
	SyncHook bool
	// Gateway 让转发型处理器经宿主的网关客户端调用核心（附带签名调用上下文）；测试里的假处理器可忽略。
	Gateway HostGateway
}

// HostCapabilityHandler 实现一个 `capability@N`。M1 的 workspace / collections / jobs / broker
// 只需实现该接口并 Register，不再改 ABI。
type HostCapabilityHandler interface {
	// Op 返回 op 元数据；不支持的 op 返回 ok=false。
	Op(op string) (meta HostCallOpMeta, ok bool)
	// Handle 执行 op。返回的 data 必须是合法 JSON；错误优先返回 *HostCallError。
	Handle(ctx context.Context, call HostCallContext, req HostCallRequest) (json.RawMessage, error)
}

// HostCapabilityRegistry 保存 capability → 处理器。并发安全。
type HostCapabilityRegistry struct {
	mu       sync.RWMutex
	handlers map[string]HostCapabilityHandler
}

// NewHostCapabilityRegistry 创建空注册表。
func NewHostCapabilityRegistry() *HostCapabilityRegistry {
	return &HostCapabilityRegistry{handlers: make(map[string]HostCapabilityHandler)}
}

// Register 注册处理器；capability 形如 `core:workspace@1`，重复注册或空参数会 panic（启动期编程错误）。
func (r *HostCapabilityRegistry) Register(capability string, h HostCapabilityHandler) {
	capability = strings.TrimSpace(capability)
	if capability == "" || h == nil {
		panic("pluginhost: Register requires a capability and a handler")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.handlers[capability]; dup {
		panic("pluginhost: host capability handler already registered: " + capability)
	}
	r.handlers[capability] = h
}

// Lookup 返回已注册的处理器。
func (r *HostCapabilityRegistry) Lookup(capability string) (HostCapabilityHandler, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[capability]
	return h, ok
}

// Capabilities 返回已注册能力的有序列表（诊断 / 测试用）。
func (r *HostCapabilityRegistry) Capabilities() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.handlers))
	for c := range r.handlers {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

var defaultHostCapabilityRegistry = NewHostCapabilityRegistry()

// DefaultHostCapabilityRegistry 返回进程级默认注册表；HostEnv.HostCalls 为空时使用它。
func DefaultHostCapabilityRegistry() *HostCapabilityRegistry { return defaultHostCapabilityRegistry }

// RegisterHostCapability 向默认注册表注册处理器（M1 在核心启动路径调用）。
func RegisterHostCapability(capability string, h HostCapabilityHandler) {
	defaultHostCapabilityRegistry.Register(capability, h)
}

// syncHookForbiddenCapabilities 在同步钩子阶段整体禁止（EX-32），无论 op 是否只读。
func syncHookForbiddenCapability(capability string) bool {
	return capability == HostCapJobs || capability == HostCapBroker
}

// InflightLimiter 是每应用并发在途上限（EX-32）。host_call、broker 与事件广播共用同一个实例，
// 防止实例池被耗尽。零值不可用，请用 NewInflightLimiter。
type InflightLimiter struct {
	limit int64
	cur   atomic.Int64
}

// DefaultInflightLimit 返回默认上限：max_instances 的一半，至少 1。
func DefaultInflightLimit(maxInstances int) int {
	return max(1, maxInstances/2)
}

// NewInflightLimiter 创建上限为 limit（≥1）的限流器。
func NewInflightLimiter(limit int) *InflightLimiter {
	return &InflightLimiter{limit: int64(max(1, limit))}
}

// TryAcquire 尝试占用一个额度；成功返回幂等的 release 函数，超额返回 ok=false。
func (l *InflightLimiter) TryAcquire() (release func(), ok bool) {
	if l == nil {
		return func() {}, true
	}
	for {
		cur := l.cur.Load()
		if cur >= l.limit {
			return nil, false
		}
		if l.cur.CompareAndSwap(cur, cur+1) {
			var once sync.Once
			return func() { once.Do(func() { l.cur.Add(-1) }) }, true
		}
	}
}

// Limit 返回上限。
func (l *InflightLimiter) Limit() int {
	if l == nil {
		return 0
	}
	return int(l.limit)
}

// InUse 返回当前在途数。
func (l *InflightLimiter) InUse() int {
	if l == nil {
		return 0
	}
	return int(l.cur.Load())
}

func (e *HostEnv) hostCallRegistry() *HostCapabilityRegistry {
	if e.HostCalls != nil {
		return e.HostCalls
	}
	return defaultHostCapabilityRegistry
}

func hostCallFailure(req HostCallRequest, err *HostCallError) HostCallResponse {
	return HostCallResponse{
		Error:      err.Code,
		MessageKey: err.MessageKey,
		Message:    err.Message,
		RequestID:  req.RequestID,
	}
}

func validHostCallToken(s string) bool {
	return s != "" && len(s) <= 128 && utf8.ValidString(s) && !strings.ContainsAny(s, " \t\r\n\x00")
}

func validRequestID(s string) bool {
	if len(s) > maxHostCallRequestIDLen || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// handleHostCall 实现 host_call 宿主函数的业务逻辑（便于单元测试直接驱动）。
// 判定顺序：请求合法性 → 能力批准 → 同步钩子整体禁止 → 处理器存在 → op 存在 →
// 同步钩子写 op 禁止 / 写 op 必须带 request_id → 并发在途上限 → 执行 → 响应上限。
func (e *HostEnv) handleHostCall(ctx context.Context, raw []byte) HostCallResponse {
	var req HostCallRequest
	if len(raw) > maxHostRequestBodyBytes {
		return hostCallFailure(req, newHostCallError(HostCallCodeInvalidRequest, "plugin.host_call.invalid_request", "request too large"))
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return hostCallFailure(HostCallRequest{}, newHostCallError(HostCallCodeInvalidRequest, "plugin.host_call.invalid_request", "invalid request JSON"))
	}
	invalid := func(msg string) HostCallResponse {
		return hostCallFailure(req, newHostCallError(HostCallCodeInvalidRequest, "plugin.host_call.invalid_request", msg))
	}
	if !validHostCallToken(req.Capability) {
		return invalid("capability is required")
	}
	if !validHostCallToken(req.Op) {
		return invalid("op is required")
	}
	if !validRequestID(req.RequestID) {
		return invalid("request_id is invalid")
	}
	if req.MailboxID < 0 {
		return invalid("mailbox_id is invalid")
	}

	if !e.HasHostCapability(req.Capability) {
		return hostCallFailure(req, newHostCallError(HostCallCodeCapabilityDenied,
			"plugin.host_call.capability_denied", e.hostCapabilityDeniedError(req.Capability)))
	}

	syncHook := IsSyncHookContext(ctx)
	if syncHook && syncHookForbiddenCapability(req.Capability) {
		return hostCallFailure(req, newHostCallError(HostCallCodeSyncHookForbidden,
			"plugin.host_call.sync_hook_forbidden", req.Capability+" is not allowed inside a synchronous hook"))
	}

	handler, ok := e.hostCallRegistry().Lookup(req.Capability)
	if !ok {
		return hostCallFailure(req, newHostCallError(HostCallCodeCapabilityUnavailable,
			"plugin.host_call.capability_unavailable", req.Capability+" is not available yet"))
	}
	meta, ok := handler.Op(req.Op)
	if !ok {
		return hostCallFailure(req, newHostCallError(HostCallCodeOpUnknown,
			"plugin.host_call.op_unknown", "unknown op: "+req.Op))
	}
	if syncHook && !meta.ReadOnly {
		return hostCallFailure(req, newHostCallError(HostCallCodeSyncHookForbidden,
			"plugin.host_call.sync_hook_forbidden", "write op "+req.Op+" is not allowed inside a synchronous hook"))
	}
	if !meta.ReadOnly && req.RequestID == "" {
		return invalid("request_id is required for write ops")
	}

	release, ok := e.Inflight.TryAcquire()
	if !ok {
		return hostCallFailure(req, newHostCallError(HostCallCodeRateLimited,
			"plugin.host_call.rate_limited", "too many in-flight host calls"))
	}
	defer release()

	data, err := e.invokeHostCallHandler(ctx, handler, HostCallContext{PluginID: e.PluginID, SyncHook: syncHook, Gateway: e}, req)
	if err != nil {
		var hce *HostCallError
		if errors.As(err, &hce) && hce.Code != "" {
			return hostCallFailure(req, hce)
		}
		e.logger().Warn("host_call handler failed", "plugin_id", e.PluginID, "capability", req.Capability, "op", req.Op, "err", err)
		return hostCallFailure(req, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", ""))
	}
	if len(data) > 0 && !json.Valid(data) {
		e.logger().Warn("host_call handler returned invalid JSON", "plugin_id", e.PluginID, "capability", req.Capability, "op", req.Op)
		return hostCallFailure(req, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", ""))
	}
	resp := HostCallResponse{OK: true, Data: data, RequestID: req.RequestID}
	// 8 MiB 上限针对序列化后的完整响应。
	if b, mErr := json.Marshal(resp); mErr != nil || len(b) > maxHostCallResponseBytes {
		return hostCallFailure(req, newHostCallError(HostCallCodeResponseTooLarge,
			"plugin.host_call.response_too_large", fmt.Sprintf("response exceeds %d bytes", maxHostCallResponseBytes)))
	}
	return resp
}

// invokeHostCallHandler 隔离处理器 panic，避免拖垮宿主函数栈。
func (e *HostEnv) invokeHostCallHandler(ctx context.Context, h HostCapabilityHandler, call HostCallContext, req HostCallRequest) (data json.RawMessage, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("host_call handler panic: %v", rec)
		}
	}()
	return h.Handle(ctx, call, req)
}

// ---------------------------------------------------------------------------
// 可选导出函数探测（on_provider / on_job / on_mcp_tool / on_rule_* 等）
// ---------------------------------------------------------------------------

// 可选导出函数名（ABI 3.1.0 起新增）。缺少某导出即视为未声明对应能力。
const (
	ExportOnProvider      = "on_provider"
	ExportOnJob           = "on_job"
	ExportOnMCPTool       = "on_mcp_tool"
	ExportOnRuleCondition = "on_rule_condition"
	ExportOnRuleAction    = "on_rule_action"
)

// OptionalExports 返回 ABI 3.1.0 新增的可选导出函数名（副本）。
func OptionalExports() []string {
	return []string{ExportOnProvider, ExportOnJob, ExportOnMCPTool, ExportOnRuleCondition, ExportOnRuleAction}
}

// ExportMissingError 构造统一的 EXPORT_MISSING 错误。
func ExportMissingError(export string) *HostCallError {
	return newHostCallError(HostCallCodeExportMissing, "plugin.host_call.export_missing", "plugin does not export "+export)
}

// AsExportMissing 把运行时的 ErrFunctionNotExport 统一映射为 EXPORT_MISSING；其它错误原样返回。
func AsExportMissing(export string, err error) error {
	if err != nil && errors.Is(err, ErrFunctionNotExport) {
		return ExportMissingError(export)
	}
	return err
}

// CallOptionalExport 调用可选导出；插件缺少该导出时返回 *HostCallError{Code: EXPORT_MISSING}
// （errors.Is(err, ErrExportMissing) 为 true），不计入插件失败 / 熔断统计。
func (r *PluginRuntime) CallOptionalExport(ctx context.Context, export string, input []byte, timeout time.Duration) ([]byte, error) {
	out, err := r.Call(ctx, export, input, timeout)
	if err != nil {
		return nil, AsExportMissing(export, err)
	}
	return out, nil
}

// HasExport 探测插件是否导出了 export。探测占用一个实例槽并在结束后归还；
// 运行时已关闭或实例化失败时返回错误。
func (r *PluginRuntime) HasExport(ctx context.Context, export string) (bool, error) {
	if r == nil || r.closed.Load() {
		return false, ErrPoolClosed
	}
	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	defer func() { <-r.sem }()
	inst, err := r.acquireInstance(ctx)
	if err != nil {
		return false, err
	}
	ok := inst.FunctionExists(export)
	r.releaseInstance(inst)
	return ok, nil
}

// Inflight 返回该应用共享的并发在途限流器（host_call / broker / 事件广播共用）。
func (r *PluginRuntime) Inflight() *InflightLimiter {
	if r == nil {
		return nil
	}
	return r.inflight
}
