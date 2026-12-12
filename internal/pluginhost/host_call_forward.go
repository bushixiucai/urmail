package pluginhost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
)

// host_call 转发（M1-F，EX-20 / EX-31）。
//
// core:workspace@1 / core:collections@1 / core:jobs@1 / core:broker@1 的实现都在核心网关
// （POST /api/plugin/v1/call，由各自的 PluginCallHandler 处理）。插件宿主进程没有数据库，
// 因此为这些能力注册「转发处理器」：它只提供 op 元数据（静态表，由各能力在 init 中经
// RegisterForwardedOps 登记），把请求经现有的 gateway 客户端路径转发给网关，并附带核心签名的
// 调用上下文头 X-Urmail-Call-Context。授权判定全部在网关完成，宿主侧不信任任何应用断言。

// gatewayCallPath 是网关调用分发器路由；host_api_call 禁止直接访问它。
const gatewayCallPath = "/api/plugin/v1/call"

// HostGateway 让转发型处理器经宿主的网关客户端调用核心。*HostEnv 实现它。
type HostGateway interface {
	// CallCore 把 host_call 请求转发到网关，返回响应 data；失败返回 *HostCallError。
	CallCore(ctx context.Context, req HostCallRequest) (json.RawMessage, error)
}

// ---------------------------------------------------------------------------
// 核心调用上下文（由核心 → 插件宿主的调用设置，应用无法伪造）
// ---------------------------------------------------------------------------

// CoreCallContext 描述一次由核心发起的应用调用的主体信息。它只能由插件宿主在处理
// 经 hook / control 密钥鉴权的核心请求时设置（如 Provider 调度携带的 mailbox_id），
// 随 ctx 传递到该次调用内的 host_call，并在转发时被签名；应用代码无法设置或修改它。
type CoreCallContext struct {
	// MailboxID > 0 表示该调用代表该邮箱的成员（成员委托，PrincipalDelegated）。
	MailboxID int64
	// Depth 是 broker 调用深度（0 表示非 broker 调用）。
	Depth int
}

type coreCallContextKey struct{}

// WithCoreCallContext 在 ctx 上附加核心调用上下文。
func WithCoreCallContext(ctx context.Context, c CoreCallContext) context.Context {
	return context.WithValue(ctx, coreCallContextKey{}, c)
}

// CoreCallContextFrom 读取核心调用上下文。
func CoreCallContextFrom(ctx context.Context) (CoreCallContext, bool) {
	if ctx == nil {
		return CoreCallContext{}, false
	}
	c, ok := ctx.Value(coreCallContextKey{}).(CoreCallContext)
	return c, ok
}

// SetCallContextSecret 设置转发 host_call 时签名调用上下文的密钥（应传入 control 密钥，
// 与网关验签使用的 PluginHostControlSecret 相同）。对之后加载 / 更新的应用生效。
func (m *HostManager) SetCallContextSecret(secret []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.callContextSecret = append([]byte(nil), secret...)
}

// ---------------------------------------------------------------------------
// 转发 op 静态表与转发处理器
// ---------------------------------------------------------------------------

var (
	forwardMu  sync.RWMutex
	forwardOps = map[string]map[string]HostCallOpMeta{}
)

// forwardableCapabilities 是核心提供网关侧实现的占位能力。
func forwardableCapabilities() []string {
	return []string{HostCapWorkspace, HostCapCollections, HostCapJobs, HostCapBroker}
}

// RegisterForwardedOps 登记 capability 的转发 op 元数据（ReadOnly 决定同步钩子放行与 request_id 要求，
// 须与网关处理器的 Op() 元数据一致）。各能力的实现在自己文件的 init 中调用，避免互相改同一个文件。
// 首次登记某能力时，会把该能力的转发处理器注册到默认注册表；尚无任何 op 登记的能力保持
// CAPABILITY_UNAVAILABLE。capability 必须是 core:workspace@1 / core:collections@1 /
// core:jobs@1 / core:broker@1 之一；重复登记同一 op 会 panic（启动期编程错误）。
func RegisterForwardedOps(capability string, ops map[string]HostCallOpMeta) {
	if !isForwardableCapability(capability) {
		panic("pluginhost: RegisterForwardedOps: not a forwardable capability: " + capability)
	}
	if addForwardedOps(capability, ops) {
		if _, exists := defaultHostCapabilityRegistry.Lookup(capability); !exists {
			defaultHostCapabilityRegistry.Register(capability, NewForwardingHandler(capability))
		}
	}
}

// addForwardedOps 写静态表；首次为该能力登记返回 true。
func addForwardedOps(capability string, ops map[string]HostCallOpMeta) (first bool) {
	forwardMu.Lock()
	table := forwardOps[capability]
	first = table == nil
	if first {
		table = make(map[string]HostCallOpMeta, len(ops))
		forwardOps[capability] = table
	}
	for op, meta := range ops {
		if !validHostCallToken(op) {
			forwardMu.Unlock()
			panic("pluginhost: RegisterForwardedOps: invalid op name " + op)
		}
		if _, dup := table[op]; dup {
			forwardMu.Unlock()
			panic("pluginhost: forwarded op already registered: " + capability + " " + op)
		}
		table[op] = meta
	}
	forwardMu.Unlock()
	return first
}

// ForwardedOps 返回 capability 已登记的 op 名（有序，诊断 / 测试用）。
func ForwardedOps(capability string) []string {
	forwardMu.RLock()
	defer forwardMu.RUnlock()
	out := make([]string, 0, len(forwardOps[capability]))
	for op := range forwardOps[capability] {
		out = append(out, op)
	}
	sort.Strings(out)
	return out
}

func isForwardableCapability(capability string) bool {
	for _, c := range forwardableCapabilities() {
		if c == capability {
			return true
		}
	}
	return false
}

// RegisterForwardingHandlers 向 reg 注册四个占位能力的转发处理器（即使其 op 表为空）。
// 默认注册表通过 RegisterForwardedOps 惰性注册；本函数用于自定义注册表（如测试）。
func RegisterForwardingHandlers(reg *HostCapabilityRegistry) {
	for _, c := range forwardableCapabilities() {
		reg.Register(c, NewForwardingHandler(c))
	}
}

// NewForwardingHandler 返回 capability 的转发处理器：Op 元数据来自静态表，Handle 经网关转发。
func NewForwardingHandler(capability string) HostCapabilityHandler {
	return &forwardingHandler{capability: capability}
}

type forwardingHandler struct{ capability string }

func (f *forwardingHandler) Op(op string) (HostCallOpMeta, bool) {
	forwardMu.RLock()
	defer forwardMu.RUnlock()
	meta, ok := forwardOps[f.capability][op]
	return meta, ok
}

func (f *forwardingHandler) Handle(ctx context.Context, call HostCallContext, req HostCallRequest) (json.RawMessage, error) {
	if call.Gateway == nil {
		return nil, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", "")
	}
	return call.Gateway.CallCore(ctx, req)
}

// ---------------------------------------------------------------------------
// HostEnv.CallCore：构造请求、签名调用上下文、经 gateway 客户端发送并映射响应
// ---------------------------------------------------------------------------

// 网关响应信封（与 internal/services/gateway 的 pluginCallResponse 对齐）。
type gatewayCallEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error *struct {
		Code       string `json:"code"`
		MessageKey string `json:"message_key"`
		Message    string `json:"message"`
	} `json:"error,omitempty"`
}

// CallCore 实现 HostGateway。
func (e *HostEnv) CallCore(ctx context.Context, req HostCallRequest) (json.RawMessage, error) {
	if _, guarded := aiProviderCallFrom(ctx); guarded {
		return nil, newHostCallError(HostCallCodeForbidden, "plugin.host_call.forbidden", "host_call is unavailable during an AI task")
	}
	cc, hasCC := CoreCallContextFrom(ctx)
	if hasCC && cc.MailboxID > 0 && req.MailboxID != 0 && req.MailboxID != cc.MailboxID {
		return nil, newHostCallError(HostCallCodeForbidden, "plugin.host_call.forbidden", "mailbox_id does not match the core call context")
	}

	body, err := json.Marshal(HostCallRequest{
		Capability: req.Capability,
		Op:         req.Op,
		RequestID:  req.RequestID,
		MailboxID:  req.MailboxID,
		Payload:    req.Payload,
	})
	if err != nil {
		return nil, newHostCallError(HostCallCodeInvalidRequest, "plugin.host_call.invalid_request", "request is not serializable")
	}

	syncHook := IsSyncHookContext(ctx)
	headers := map[string]string{}
	switch {
	case len(e.CallContextSecret) > 0:
		claims := plugincallctx.Claims{
			PluginID:   e.PluginID,
			MailboxID:  cc.MailboxID,
			RequestID:  req.RequestID,
			SyncHook:   syncHook,
			Depth:      cc.Depth,
			BodySHA256: plugincallctx.BodyHash(body),
		}
		if cc.MailboxID > 0 {
			claims.Principal = plugincallctx.PrincipalDelegated
		}
		token, sErr := plugincallctx.Sign(e.CallContextSecret, claims, time.Now())
		if sErr != nil {
			e.logger().Warn("host_call: sign call context failed", "plugin_id", e.PluginID, "err", sErr)
			return nil, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", "")
		}
		headers[plugincallctx.Header] = token
	case hasCC && (cc.MailboxID > 0 || cc.Depth > 0) || syncHook:
		// 需要让网关知道主体 / 同步钩子 / 深度，却无法签名：fail-closed，绝不降级为无上下文调用。
		e.logger().Error("host_call: call context secret is not configured; refusing to forward", "plugin_id", e.PluginID)
		return nil, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", "")
	}

	resp := e.gatewayAPICall(ctx, plugingo.HostAPICallRequest{
		Method:  http.MethodPost,
		Path:    gatewayCallPath,
		Headers: map[string]string{"Content-Type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString(body),
	}, headers, maxHostCallResponseBytes+64<<10)

	if resp.Error != "" {
		// 网关不可达 / 令牌失败 / 响应超限。细节只写宿主日志。
		if resp.Status >= 200 && resp.Status < 300 && strings.Contains(resp.Error, "exceeded limit") {
			return nil, newHostCallError(HostCallCodeResponseTooLarge, "plugin.host_call.response_too_large",
				fmt.Sprintf("response exceeds %d bytes", maxHostCallResponseBytes))
		}
		e.logger().Warn("host_call: gateway request failed", "plugin_id", e.PluginID, "capability", req.Capability, "op", req.Op, "err", resp.Error)
		return nil, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", "")
	}
	raw, dErr := base64.StdEncoding.DecodeString(resp.BodyB64)
	if dErr != nil {
		return nil, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", "")
	}
	return mapGatewayCallResponse(resp.Status, raw)
}

// mapGatewayCallResponse 把网关响应映射为 host_call 语义。
func mapGatewayCallResponse(status int, raw []byte) (json.RawMessage, error) {
	var env gatewayCallEnvelope
	if err := json.Unmarshal(raw, &env); err == nil && (env.OK || env.Error != nil) {
		if env.OK {
			return env.Data, nil
		}
		code := env.Error.Code
		if code == "" {
			code = HostCallCodeInternal
		}
		return nil, &HostCallError{Code: code, MessageKey: env.Error.MessageKey, Message: env.Error.Message}
	}
	// 非信封响应（如认证失败的 problem+json、网关不可用）：只按状态码粗略映射，不透传正文。
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return nil, newHostCallError(HostCallCodeForbidden, "plugin.host_call.forbidden", "gateway rejected the call")
	case status == http.StatusTooManyRequests:
		return nil, newHostCallError(HostCallCodeRateLimited, "plugin.host_call.rate_limited", "gateway rate limited the call")
	case status >= 200 && status < 300:
		return nil, errors.New("pluginhost: gateway returned an unrecognized call response")
	default:
		return nil, newHostCallError(HostCallCodeInternal, "plugin.host_call.internal", "")
	}
}
