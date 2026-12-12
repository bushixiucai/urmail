package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// 工作台数据 API（core:workspace@1，M1-B，EX-10 / EX-11 / EX-31）的网关接入层。
//
// 业务与授权全部在 internal/services/workspace/pluginapi；本文件只做三件事：
//  1. 把 pluginapi 注册为 PluginCallHandler（经 RegisterPluginCallFactory，host_call 走 /call）；
//  2. 提供等价的 REST 入口 POST /api/plugin/v1/workspace/:op（host_api_call 走它）；
//  3. 把组织级 scope 判定接入分发器的 IsOrgScope。
//
// 应用服务主体在 /call 里使用 `service.<op>` 的操作名：分发器的 scope 语义是「全部满足」，
// 成员 scope 与组织级 scope 无法在同一个 op 上二选一，因此同一业务操作暴露为两个 op，
// 前者只接受成员委托 / 应用发起，后者只接受应用服务主体（只读）。

const (
	workspaceServiceOpPrefix = "service."
	maxWorkspaceRESTBody     = 1 << 20
)

func init() {
	prev := IsOrgScope
	IsOrgScope = func(scope string) bool { return plugin.IsOrgScope(scope) || prev(scope) }
	RegisterPluginCallFactory(func(env PluginCallBuildEnv) (PluginCallHandler, error) {
		if env.Pool == nil {
			return nil, ErrPluginCallHandlerUnavailable
		}
		return newWorkspaceCallHandler(env.Pool)
	})
}

// newWorkspaceCallHandler 用平台库连接池装配 pluginapi（与工作台 UI 共用同一套服务层）。
func newWorkspaceCallHandler(pool *pgxpool.Pool) (*workspaceCallHandler, error) {
	orgSvc, err := org.NewService(org.NewPGStore(pool))
	if err != nil {
		return nil, err
	}
	api := pluginapi.New(pluginapi.Deps{
		Apps:      pluginapi.PluginAppDirectory{Plugins: plugin.NewPGStore(pool)},
		Access:    plugin.NewPGWorkspaceAccessStore(pool),
		Mailboxes: pluginapi.NewPGMailboxDirectory(pool),
		Grants:    pluginapi.NewPGGrantStore(pool),
		Idem:      pluginapi.NewPGIdempotencyStore(pool),
		Audit:     &pluginapi.PGAuditSink{Pool: pool},
		Workspace: workspace.NewService(workspace.NewPGStore(pool)),
		Org:       orgSvc,
		OrgStore:  org.NewPGStore(pool),
		Scoper:    &db.Pool{Pool: pool},
	})
	return &workspaceCallHandler{api: api}, nil
}

// workspaceCallHandler 实现 PluginCallHandler。
type workspaceCallHandler struct{ api *pluginapi.API }

var _ PluginCallHandler = (*workspaceCallHandler)(nil)

// Capability implements PluginCallHandler.
func (h *workspaceCallHandler) Capability() string { return pluginapi.Capability }

// Op implements PluginCallHandler。
func (h *workspaceCallHandler) Op(name string) (PluginCallOpMeta, bool) {
	if base, isService := strings.CutPrefix(name, workspaceServiceOpPrefix); isService {
		m, ok := pluginapi.LookupOp(base)
		// 应用服务主体只开放读；写 op 没有 service 变体。
		if !ok || !m.ReadOnly || m.OrgScope == "" {
			return PluginCallOpMeta{}, false
		}
		return PluginCallOpMeta{ReadOnly: true, RequiredScopes: []string{m.OrgScope}, HighRisk: true}, true
	}
	m, ok := pluginapi.LookupOp(name)
	if !ok {
		return PluginCallOpMeta{}, false
	}
	return PluginCallOpMeta{ReadOnly: m.ReadOnly, RequiredScopes: slices.Clone(m.RequiredScopes), HighRisk: m.HighRisk}, true
}

// Handle implements PluginCallHandler。主体、邮箱已由分发器解析（邮箱只来自核心签名上下文
// 或经 authorizeMailboxScope 校验的应用发起请求）；pluginapi 仍会逐次复核（纵深防御）。
func (h *workspaceCallHandler) Handle(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error) {
	caller := pluginapi.Caller{AppID: call.PluginID, TenantID: plugin.BuiltinTenantID}
	base, isService := strings.CutPrefix(op, workspaceServiceOpPrefix)
	switch call.Principal {
	case PrincipalAppService:
		if !isService {
			return nil, workspaceCallError(pluginapi.ErrForbidden)
		}
		caller.Kind = pluginapi.PrincipalAppService
	case PrincipalDelegated:
		if isService {
			return nil, workspaceCallError(pluginapi.ErrForbidden)
		}
		caller.Kind, caller.MailboxID = pluginapi.PrincipalDelegated, call.MailboxID
	case PrincipalAppInitiated:
		if isService {
			return nil, workspaceCallError(pluginapi.ErrForbidden)
		}
		// 分发器已对该邮箱逐项执行 authorizeMailboxScope。
		caller.Kind, caller.MailboxID, caller.GateChecked = pluginapi.PrincipalAppInitiated, call.MailboxID, true
	default:
		return nil, workspaceCallError(pluginapi.ErrForbidden)
	}
	res, err := h.api.Execute(ctx, caller, base, pluginapi.Request{RequestID: call.RequestID, Payload: payload})
	if err != nil {
		return nil, workspaceCallError(err)
	}
	return res.Data, nil
}

// workspaceCallError 把 pluginapi 错误映射到分发器统一错误码：授权类 → FORBIDDEN（细分码放 message），
// 其余保留稳定码。message 只含错误码，不含用户内容。
func workspaceCallError(err error) *PluginCallError {
	var e *pluginapi.Error
	if !errors.As(err, &e) {
		return pluginCallErr(PluginCallCodeInternal, "plugin.host_call.internal", "")
	}
	out := &PluginCallError{Code: e.Code, MessageKey: e.MessageKey, Message: e.Code, Status: e.Status}
	// 409 IDEMPOTENCY_* 等其余情况保留原始 e.Code，便于客户端区分「稍后重试」。
	switch {
	case e.Status == http.StatusForbidden:
		out.Code = PluginCallCodeForbidden
	case e.Status == http.StatusBadRequest:
		out.Code = PluginCallCodeInvalidRequest
	case e.Code == "UNKNOWN_OP":
		out.Code = PluginCallCodeOpUnknown
	case e.Status == http.StatusTooManyRequests:
		out.Code = PluginCallCodeRateLimited
	}
	return out
}

// workspaceHandler 取出已注册的 core:workspace@1 处理器。
func (h *pluginHostHandler) workspaceHandler() *workspaceCallHandler {
	if h.deps.Calls == nil {
		return nil
	}
	handler, ok := h.deps.Calls.Lookup(pluginapi.Capability)
	if !ok {
		return nil
	}
	wh, _ := handler.(*workspaceCallHandler)
	return wh
}

func writeWorkspaceProblem(c *gin.Context, err error) {
	var e *pluginapi.Error
	if !errors.As(err, &e) {
		e = pluginapi.ErrUnavailable
	}
	if e.RetryAfter > 0 {
		secs := int(e.RetryAfter / time.Second)
		if secs < 1 {
			secs = 1
		}
		c.Header("Retry-After", strconv.Itoa(secs))
	}
	problem.Write(c, problem.New(e.Status, e.Code, http.StatusText(e.Status), e.MessageKey))
}

// workspaceREST 实现 POST /api/plugin/v1/workspace/:op。
//
//   - 请求体即该 op 的 payload（JSON 对象）；
//   - 幂等键：请求头 Idempotency-Key 或查询参数 request_id（写操作必填）；
//   - 主体：默认应用发起，需要查询参数 mailbox_id；`principal=app_service` 为应用服务主体
//     （只读，目标邮箱写在 payload.mailbox_id）。委托主体只存在于核心签名的 /call 路径。
func (h *pluginHostHandler) workspaceREST(c *gin.Context) {
	ident, ok := pluginIdentityFromContext(c)
	if !ok {
		problem.Write(c, problem.Unauthorized("INVALID_PLUGIN_TOKEN", "Unauthorized", "invalid or expired plugin token"))
		return
	}
	wh := h.workspaceHandler()
	if wh == nil {
		problem.Write(c, problem.New(http.StatusNotImplemented, PluginCallCodeCapabilityUnavail, "Not Implemented", "workspace API is not available"))
		return
	}
	if !slices.Contains(ident.ApprovedHostCapabilities, pluginapi.Capability) {
		problem.Write(c, problem.Forbidden(PluginCallCodeHostCapabilityDenied, "Forbidden", "host capability not approved: "+pluginapi.Capability))
		return
	}
	meta, ok := pluginapi.LookupOp(c.Param("op"))
	if !ok {
		writeWorkspaceProblem(c, pluginapi.ErrUnknownOp)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxWorkspaceRESTBody))
	if err != nil {
		writeWorkspaceProblem(c, pluginapi.ErrInvalidParams)
		return
	}
	requestID := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if requestID == "" {
		requestID = strings.TrimSpace(c.Query("request_id"))
	}
	caller := pluginapi.Caller{AppID: ident.PluginID, TenantID: plugin.BuiltinTenantID}
	ctx := c.Request.Context()
	switch c.Query("principal") {
	case "app_service":
		if c.Query("mailbox_id") != "" {
			writeWorkspaceProblem(c, pluginapi.ErrForbidden)
			return
		}
		caller.Kind = pluginapi.PrincipalAppService
	case "", "app_initiated":
		mailboxID, perr := parsePositiveInt64(c.Query("mailbox_id"))
		if perr != nil {
			writeWorkspaceProblem(c, pluginapi.ErrMailboxIDRequired)
			return
		}
		// 与 authorizeMailboxOperation 同一份实现（plugin_call_authz.go），授权语义不漂移。
		if p := h.authorizeMailboxScope(ctx, ident, mailboxID, meta.RequiredScopes[0], ContentPolicyNotifyOnly); p != nil {
			problem.Write(c, *p)
			return
		}
		caller.Kind, caller.MailboxID, caller.GateChecked = pluginapi.PrincipalAppInitiated, mailboxID, true
	default:
		writeWorkspaceProblem(c, pluginapi.ErrInvalidParams)
		return
	}
	res, err := wh.api.Execute(ctx, caller, meta.Name, pluginapi.Request{RequestID: requestID, Payload: body})
	if err != nil {
		writeWorkspaceProblem(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	if res.Replayed {
		c.Header("Idempotent-Replayed", "true")
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", res.Data)
}
