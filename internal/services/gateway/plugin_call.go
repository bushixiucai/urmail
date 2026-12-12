package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

// 网关调用分发器（M1-F，EX-20 / EX-31 / EX-32）。
//
// 应用经 host_call(capability@N, …) 访问核心的集合 / 工作台数据 / jobs / broker 能力时，
// pluginhost 把请求转发到 `POST /api/plugin/v1/call`；本文件定义分发器对各能力处理器
// 暴露的接口。分发器统一负责：认证 → 宿主能力批准 → 找处理器与 op → 主体判定 →
// scope 检查 → 幂等键要求 → 调用 → 统一错误码映射。业务处理器（M1-A/B/C）只需实现
// PluginCallHandler 并 Register，不再自行校验主体与 scope。
// 设计见 docs/urmailcn-app-extensibility-design.md §5.2 / §5.5 与 EX-31。

// PluginPrincipalKind 是一次调用的主体种类（EX-31）。
type PluginPrincipalKind string

const (
	// PrincipalDelegated 表示核心发起 / 成员委托：邮箱由核心签名的调用上下文注入，应用无法自行断言。
	PrincipalDelegated PluginPrincipalKind = "delegated"
	// PrincipalAppService 表示应用服务主体：无邮箱，使用管理员批准的组织级 scope。
	PrincipalAppService PluginPrincipalKind = "app_service"
	// PrincipalAppInitiated 表示应用发起并携带邮箱 ID（如 Telegram 现有流程），核心逐项校验授权。
	PrincipalAppInitiated PluginPrincipalKind = "app_initiated"
)

// 分发器统一错误码（响应体 error.code，与 pluginhost 的 host_call 错误码对齐）。
const (
	PluginCallCodeHostCapabilityDenied = "HOST_CAPABILITY_DENIED" // 能力未获管理员批准
	PluginCallCodeCapabilityUnavail    = "CAPABILITY_UNAVAILABLE" // 能力已批准，但核心没有处理器
	PluginCallCodeForbidden            = "FORBIDDEN"              // 主体 / scope / 授权 / 启用范围不满足
	PluginCallCodeRateLimited          = "RATE_LIMITED"           // 限流
	PluginCallCodeInvalidRequest       = "INVALID_REQUEST"        // 请求或字段非法
	PluginCallCodeOpUnknown            = "OP_UNKNOWN"             // 能力不支持该 op
	PluginCallCodeSyncHookForbidden    = "SYNC_HOOK_FORBIDDEN"    // 同步钩子阶段禁止
	PluginCallCodeResponseTooLarge     = "RESPONSE_TOO_LARGE"     // 响应超过 8 MiB
	PluginCallCodeInternal             = "INTERNAL"               // 未分类错误（细节只写日志）
)

// PluginCallContext 是处理器收到的调用上下文。身份、邮箱与权限均由分发器解析并校验，
// 绝不来自 payload；处理器必须只信任这里的字段。
type PluginCallContext struct {
	PluginID string
	// ApprovedScopes 是管理员批准的 scopes[]。
	ApprovedScopes []string
	// DelegatedScopes 是成员授予的 delegated scopes（仅 MailboxID != 0 时有意义；
	// app_service 主体为空）。
	DelegatedScopes          []string
	ApprovedHostCapabilities []string
	// MailboxID 为 0 表示无邮箱主体（app_service）。
	MailboxID int64
	Principal PluginPrincipalKind
	RequestID string
	SyncHook  bool
	// Depth 是 broker 调用深度（0 表示应用直接发起）。
	Depth int
}

// PluginCallOpMeta 描述处理器声明的单个 op。
type PluginCallOpMeta struct {
	// ReadOnly 为 true 才允许在同步钩子阶段调用；写 op（!ReadOnly）必须携带 request_id。
	ReadOnly bool
	// RequiredScopes 是调用所需的全部 scope（交集语义：每一项都必须满足）。
	RequiredScopes []string
	// HighRisk 标记高风险 op；分发器会在审计日志中额外标注，管理员可据此收紧批准。
	HighRisk bool
	// AllowAppService 为 true 时，RequiredScopes 为空的 op 也允许无邮箱的应用服务主体调用。
	// RequiredScopes 非空时无需声明；无论是否声明，应用服务主体的每个 RequiredScope 都必须是
	// 管理员批准的组织级 scope（IsOrgScope），否则 FORBIDDEN。
	AllowAppService bool
}

// PluginCallError 是处理器返回的业务错误；分发器据此生成错误响应。实现 error。
type PluginCallError struct {
	// Code 是机器可读错误码（如 FORBIDDEN / NOT_FOUND / CONFLICT / QUOTA_EXCEEDED）。
	Code string
	// MessageKey 是 i18n key（可选）。
	MessageKey string
	// Message 仅用于诊断，不得包含邮件正文或集合内容。
	Message string
	// Status 是 HTTP 状态码；0 时按 Code 推断。
	Status int
}

// Error 实现 error。
func (e *PluginCallError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Code + ": " + e.Message
	}
	return e.Code
}

// HTTPStatus 返回响应的 HTTP 状态码。
func (e *PluginCallError) HTTPStatus() int {
	if e != nil && e.Status >= 400 && e.Status <= 599 {
		return e.Status
	}
	if e == nil {
		return http.StatusInternalServerError
	}
	return pluginCallStatusForCode(e.Code)
}

func pluginCallStatusForCode(code string) int {
	switch code {
	case PluginCallCodeInvalidRequest:
		return http.StatusBadRequest
	case PluginCallCodeHostCapabilityDenied, PluginCallCodeForbidden, PluginCallCodeSyncHookForbidden:
		return http.StatusForbidden
	case PluginCallCodeOpUnknown, "NOT_FOUND":
		return http.StatusNotFound
	case "CONFLICT":
		return http.StatusConflict
	case PluginCallCodeRateLimited:
		return http.StatusTooManyRequests
	case PluginCallCodeCapabilityUnavail:
		return http.StatusNotImplemented
	case PluginCallCodeResponseTooLarge:
		return http.StatusInsufficientStorage
	default:
		return http.StatusInternalServerError
	}
}

// PluginCallHandler 实现一个 `capability@N` 的网关侧处理器（M1-A/B/C 实现）。
type PluginCallHandler interface {
	// Capability 返回能力 ID，如 "core:collections@1"。
	Capability() string
	// Op 返回 op 元数据；不支持的 op 返回 ok=false。
	Op(op string) (PluginCallOpMeta, bool)
	// Handle 执行 op。返回值必须可 JSON 序列化；业务错误返回 *PluginCallError，
	// 其它错误一律映射为 INTERNAL（细节只写网关日志）。
	Handle(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error)
}

// PluginCallRegistry 保存 capability → 处理器。并发安全。
type PluginCallRegistry struct {
	mu       sync.RWMutex
	handlers map[string]PluginCallHandler
}

// NewPluginCallRegistry 创建空注册表。
func NewPluginCallRegistry() *PluginCallRegistry {
	return &PluginCallRegistry{handlers: make(map[string]PluginCallHandler)}
}

// Register 注册处理器；重复注册或 nil / 空能力 ID 会 panic（启动期编程错误）。
func (r *PluginCallRegistry) Register(h PluginCallHandler) {
	if r == nil || h == nil {
		panic("gateway: PluginCallRegistry.Register requires a registry and a handler")
	}
	capability := strings.TrimSpace(h.Capability())
	if capability == "" {
		panic("gateway: PluginCallHandler.Capability must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.handlers[capability]; dup {
		panic("gateway: plugin call handler already registered: " + capability)
	}
	r.handlers[capability] = h
}

// Lookup 返回已注册的处理器。
func (r *PluginCallRegistry) Lookup(capability string) (PluginCallHandler, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[capability]
	return h, ok
}

// Capabilities 返回已注册能力的有序列表（诊断 / 测试用）。
func (r *PluginCallRegistry) Capabilities() []string {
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

// IsOrgScope 判断 scope 是否为管理员批准的「组织级 scope」，只有这类 scope 才可被应用服务主体
// （无邮箱）使用。默认只认前缀 `app:`；M1-B 的 scope 目录会在 init 中替换为完整判定。
// 它是函数变量，仅允许在启动 / init 期替换，运行期并发替换不安全。
var IsOrgScope = func(scope string) bool {
	return strings.HasPrefix(scope, "app:") && len(scope) > len("app:")
}

// opAllowsAppService 判断 op 是否允许应用服务主体（无邮箱）调用：必须显式声明，
// 或至少带一个 RequiredScope（此时由 scope 检查保证全部为已批准的组织级 scope）。
func opAllowsAppService(meta PluginCallOpMeta) bool {
	return meta.AllowAppService || len(meta.RequiredScopes) > 0
}

// PluginCallBuildEnv 是处理器工厂在网关启动时可用的依赖。
type PluginCallBuildEnv struct {
	// Pool 是平台库连接池（可能为 nil，工厂应返回 (nil, nil) 表示跳过注册）。
	Pool *pgxpool.Pool
	// Logger 是网关日志。
	Logger *zap.Logger
}

var (
	pluginCallFactoriesMu sync.Mutex
	pluginCallFactories   []func(env PluginCallBuildEnv) (PluginCallHandler, error)
)

// ErrPluginCallHandlerUnavailable 表示本环境不提供该能力（如无数据库），工厂返回该错误时静默跳过。
var ErrPluginCallHandlerUnavailable = errors.New("plugin call handler unavailable")

// RegisterPluginCallFactory 登记一个处理器工厂（M1-A/B/C 在各自文件的 init 中调用，避免互相改同一个
// 启动文件）。网关启动时对每个工厂调用一次并把返回的处理器注册进 PluginCallRegistry；
// 工厂返回 ErrPluginCallHandlerUnavailable 表示本环境不提供该能力（如无数据库），返回其他 error 只记日志、不阻断启动。
func RegisterPluginCallFactory(f func(env PluginCallBuildEnv) (PluginCallHandler, error)) {
	if f == nil {
		panic("gateway: RegisterPluginCallFactory requires a factory")
	}
	pluginCallFactoriesMu.Lock()
	defer pluginCallFactoriesMu.Unlock()
	pluginCallFactories = append(pluginCallFactories, f)
}

// BuildPluginCallRegistry 用已登记的工厂构造注册表。
func BuildPluginCallRegistry(env PluginCallBuildEnv) *PluginCallRegistry {
	reg := NewPluginCallRegistry()
	pluginCallFactoriesMu.Lock()
	factories := slices.Clone(pluginCallFactories)
	pluginCallFactoriesMu.Unlock()
	for _, f := range factories {
		h, err := f(env)
		if err != nil {
			if !errors.Is(err, ErrPluginCallHandlerUnavailable) && env.Logger != nil {
				env.Logger.Warn("plugin call handler init failed", zap.Error(err))
			}
			continue
		}
		if h != nil {
			reg.Register(h)
		}
	}
	return reg
}
