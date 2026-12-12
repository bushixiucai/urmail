package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// Host Bridge 的服务端桥接路由（M2-C，EX-09 / §5.7）：
//
//	POST /api/v1/mailbox/plugins/:plugin_id/bridge/data.query
//	POST /api/v1/mailbox/plugins/:plugin_id/bridge/data.write
//
// 只有工作台宿主页（持有成员会话）会调用它们，代不透明源 iframe 页面转发 `data.query` / `data.write`：
// iframe 本身没有会话、没有应用令牌，也没有任何可直连的网络出口。本处理器因此是「成员委托」的
// 唯一执行点：邮箱与租户只来自成员会话，请求体里的任何邮箱参数一律视为越权；应用必须已启用、
// 已获管理员批准，且所需 scope 同时满足「管理员批准 ∩ 清单声明 ∩ 成员授予」。
//
// 数据面不另起一套：工作台数据走 pluginapi（core:workspace@1，与 UI 同一服务层），集合走
// collections 服务（RLS 兜底）。写入另有三道闸：①必须带用户激活（宿主据 user activation 置位）；
// ②高风险写入（批量 / 删除）必须带宿主确认框的结果；③限速与载荷上限。

const (
	bridgeTargetWorkspace   = "workspace"
	bridgeTargetCollections = "collections"

	// bridgeMaxBodyBytes 是单次桥接请求体上限（含 payload）。
	bridgeMaxBodyBytes = 256 << 10
	// bridgeQueriesPerMinute / bridgeWritesPerMinute 是同一 (邮箱, 应用) 的桥接限速。
	bridgeQueriesPerMinute = 120
	bridgeWritesPerMinute  = 30
)

// bridgeAccess 是复核启用范围与成员授予 scope 的最小接口（*plugin.PGWorkspaceAccessStore 满足）。
type bridgeAccess interface {
	IsEnabled(ctx context.Context, kind, id string, tenantID, mailboxID int64) (bool, error)
	HasDelegatedScopes(ctx context.Context, tenantID, mailboxID int64, pluginID string, requiredScopes []string) (bool, error)
}

// bridgeWorkspaceAPI 是 *pluginapi.API 的子集。
type bridgeWorkspaceAPI interface {
	Execute(ctx context.Context, c pluginapi.Caller, opName string, req pluginapi.Request) (pluginapi.Result, error)
}

// bridgeCollections 执行集合 op；写 op 的 requestID 是幂等键。
type bridgeCollections interface {
	Call(ctx context.Context, caller collectionsvc.Caller, op, requestID string, payload json.RawMessage) (any, error)
}

// WorkspaceBridgeHandler 服务 data.query / data.write 桥接路由。
type WorkspaceBridgeHandler struct {
	recovery     recoveryHolder
	PlatformPool *db.Pool
	// Plugins 解析应用记录；为空时按 PlatformPool 构造。
	Plugins PluginResolver
	// Access 复核启用范围与成员授予 scope；为空时按 PlatformPool 构造。
	Access bridgeAccess
	// Workspace 是工作台数据 API；为空时按 PlatformPool 构造。
	Workspace bridgeWorkspaceAPI
	// Collections 是集合执行器；为空时按 PlatformPool 构造。
	Collections bridgeCollections

	buildOnce sync.Once
	limiter   bridgeLimiter
}

// RegisterRoutes 挂载到已通过成员鉴权的 `/api/v1/mailbox` 分组。
func (h *WorkspaceBridgeHandler) RegisterRoutes(r gin.IRouter) {
	r.POST("/plugins/:plugin_id/bridge/data.query", h.dataQuery)
	r.POST("/plugins/:plugin_id/bridge/data.write", h.dataWrite)
}

func (h *WorkspaceBridgeHandler) build() {
	h.buildOnce.Do(func() {
		if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
			return
		}
		pool := h.PlatformPool
		if h.Plugins == nil {
			h.Plugins = &pgPluginResolver{pool: pool, store: plugin.NewPGStore(pool.Pool)}
		}
		access := plugin.NewPGWorkspaceAccessStore(pool.Pool)
		if h.Access == nil {
			h.Access = access
		}
		if h.Workspace == nil {
			if orgSvc, err := org.NewService(org.NewPGStore(pool.Pool)); err == nil {
				h.Workspace = pluginapi.New(pluginapi.Deps{
					Apps:      pluginapi.PluginAppDirectory{Plugins: plugin.NewPGStore(pool.Pool)},
					Access:    access,
					Mailboxes: pluginapi.NewPGMailboxDirectory(pool.Pool),
					Grants:    pluginapi.NewPGGrantStore(pool.Pool),
					Idem:      pluginapi.NewPGIdempotencyStore(pool.Pool),
					Audit:     &pluginapi.PGAuditSink{Pool: pool.Pool},
					Workspace: workspace.NewService(workspace.NewPGStore(pool.Pool)),
					Org:       orgSvc,
					OrgStore:  org.NewPGStore(pool.Pool),
					Scoper:    pool,
				})
			}
		}
		if h.Collections == nil {
			h.Collections = collectionsBridge{svc: collectionsvc.NewService(pool.Pool)}
		}
	})
}

// bridgeRequest 是两条路由共用的请求体。
type bridgeRequest struct {
	// Target 取 "workspace"（pluginapi 的 op，如 contacts.list）或 "collections"（describe/get/query/...）。
	Target string `json:"target"`
	Op     string `json:"op"`
	// RequestID 是写入的幂等键。
	RequestID string          `json:"request_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	// UserActivation 由工作台宿主在确认 iframe 内发生了用户手势后置位（仅 data.write）。
	UserActivation bool `json:"user_activation,omitempty"`
	// Confirmed 由宿主在用户于核心确认框点击确认后置位（仅高风险写入）。
	Confirmed bool `json:"confirmed,omitempty"`
}

// bridgeOp 描述一个桥接 op 的授权要求。
type bridgeOp struct {
	Scopes   []string
	ReadOnly bool
	HighRisk bool
}

var collectionBridgeOps = map[string]bridgeOp{
	"describe":  {Scopes: []string{"collections:read"}, ReadOnly: true},
	"get":       {Scopes: []string{"collections:read"}, ReadOnly: true},
	"query":     {Scopes: []string{"collections:read"}, ReadOnly: true},
	"count":     {Scopes: []string{"collections:read"}, ReadOnly: true},
	"aggregate": {Scopes: []string{"collections:read"}, ReadOnly: true},
	"insert":    {Scopes: []string{"collections:write"}},
	"update":    {Scopes: []string{"collections:read", "collections:write"}},
	"delete":    {Scopes: []string{"collections:write"}, HighRisk: true},
}

func lookupBridgeOp(target, op string) (bridgeOp, bool) {
	switch target {
	case bridgeTargetWorkspace:
		meta, ok := pluginapi.LookupOp(op)
		if !ok {
			return bridgeOp{}, false
		}
		return bridgeOp{Scopes: meta.RequiredScopes, ReadOnly: meta.ReadOnly, HighRisk: meta.HighRisk}, true
	case bridgeTargetCollections:
		meta, ok := collectionBridgeOps[op]
		return meta, ok
	}
	return bridgeOp{}, false
}

// bridgeForbiddenParams 是不允许出现在 payload 顶层的主体类字段：邮箱与租户只来自成员会话。
var bridgeForbiddenParams = []string{"tenant_id", "mailbox", "mailbox_email", "on_behalf_of"}

func (h *WorkspaceBridgeHandler) dataQuery(c *gin.Context) { h.serve(c, false) }
func (h *WorkspaceBridgeHandler) dataWrite(c *gin.Context) { h.serve(c, true) }

func (h *WorkspaceBridgeHandler) serve(c *gin.Context, write bool) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	pluginID := strings.TrimSpace(c.Param("plugin_id"))
	if !pluginSlugPattern.MatchString(pluginID) {
		authError(c, http.StatusBadRequest, "INVALID_PLUGIN_ID")
		return
	}
	if global, request := extRecoveryActive(c, h.recovery.get(nil, h.PlatformPool)); global || request {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	h.build()
	if h.Plugins == nil || h.Access == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, bridgeMaxBodyBytes+1))
	if err != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if len(raw) > bridgeMaxBodyBytes {
		authError(c, http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE")
		return
	}
	var req bridgeRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil || dec.More() {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	op, known := lookupBridgeOp(req.Target, req.Op)
	if !known {
		authError(c, http.StatusNotFound, "UNKNOWN_OP")
		return
	}
	// 路由与 op 的读写性必须一致：data.query 不能执行写 op，data.write 不能借读 op 绕过激活与限速。
	if op.ReadOnly == write {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if !h.limiter.allow(sess.MailboxID, pluginID, write) {
		c.Header("Retry-After", "60")
		authError(c, http.StatusTooManyRequests, "RATE_LIMITED")
		return
	}
	payload, perr := checkBridgePayload(req.Payload, sess.MailboxID)
	if perr != "" {
		status := http.StatusBadRequest
		if perr == "CROSS_MAILBOX_DENIED" {
			status = http.StatusForbidden
		}
		authError(c, status, perr)
		return
	}

	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if code, status := h.authorize(ctx, sess.TenantID, sess.MailboxID, pluginID, op); code != "" {
		authError(c, status, code)
		return
	}

	if write {
		if !req.UserActivation {
			authError(c, http.StatusForbidden, "USER_ACTIVATION_REQUIRED")
			return
		}
		if strings.TrimSpace(req.RequestID) == "" {
			authError(c, http.StatusBadRequest, "REQUEST_ID_REQUIRED")
			return
		}
		if op.HighRisk && !req.Confirmed {
			c.JSON(http.StatusPreconditionRequired, gin.H{"error": gin.H{"code": "CONFIRMATION_REQUIRED", "message": "error.CONFIRMATION_REQUIRED", "params": gin.H{"op": req.Op}}})
			return
		}
		// 审计线索只含标识符，不含载荷。
		slog.Info("plugin bridge write", "plugin_id", pluginID, "mailbox_id", sess.MailboxID, "target", req.Target, "op", req.Op, "high_risk", op.HighRisk)
	}

	var data json.RawMessage
	replayed := false
	switch req.Target {
	case bridgeTargetWorkspace:
		if h.Workspace == nil {
			authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
			return
		}
		res, err := h.Workspace.Execute(ctx, pluginapi.Caller{
			Kind: pluginapi.PrincipalDelegated, AppID: pluginID, TenantID: sess.TenantID, MailboxID: sess.MailboxID,
		}, req.Op, pluginapi.Request{RequestID: req.RequestID, Payload: payload})
		if err != nil {
			var pe *pluginapi.Error
			if errors.As(err, &pe) && pe != nil {
				if pe.RetryAfter > 0 {
					c.Header("Retry-After", strconv.Itoa(int(pe.RetryAfter/time.Second)+1))
				}
				authError(c, pe.Status, pe.Code)
				return
			}
			authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
			return
		}
		data, replayed = res.Data, res.Replayed
	case bridgeTargetCollections:
		if h.Collections == nil {
			authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
			return
		}
		out, err := h.Collections.Call(ctx, collectionsvc.Caller{TenantID: sess.TenantID, AppID: pluginID, MailboxID: sess.MailboxID}, req.Op, req.RequestID, payload)
		if err != nil {
			var ce *dc.Error
			if errors.As(err, &ce) && ce != nil {
				status := ce.Status
				if status < 400 || status > 599 {
					status = http.StatusInternalServerError
				}
				if ce.Code == dc.CodeUnavailable {
					status = http.StatusServiceUnavailable
				}
				authError(c, status, ce.Code)
				return
			}
			authError(c, http.StatusServiceUnavailable, "WORKSPACE_UNAVAILABLE")
			return
		}
		if data, err = json.Marshal(out); err != nil {
			authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
			return
		}
	}
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	c.JSON(http.StatusOK, gin.H{"data": data, "replayed": replayed})
}

// authorize 复核应用与授权：应用存在、运行中且获批；scope 为「管理员批准 ∩ 清单声明 ∩ 成员授予」；
// 应用对该邮箱启用。返回非空 code 表示拒绝（以及 HTTP 状态）。每次调用都重新校验。
func (h *WorkspaceBridgeHandler) authorize(ctx context.Context, tenantID, mailboxID int64, pluginID string, op bridgeOp) (string, int) {
	rec, err := h.Plugins.GetPlugin(ctx, pluginID)
	if err != nil {
		if errors.Is(err, plugin.ErrPluginNotFound) {
			return "APP_DISABLED", http.StatusForbidden
		}
		return "APP_ACCESS_UNAVAILABLE", http.StatusServiceUnavailable
	}
	if !isPluginRunningAndEnabled(rec) || !rec.ApprovedByOperator {
		return "APP_DISABLED", http.StatusForbidden
	}
	// 声明式应用（local.*）没有 iframe 页面，它的数据面只有 declarative.Runtime：那里按清单里已批准的
	// 操作白名单 / DSL 文档执行（fixed 字段、字段白名单、删除确认、限速）。通用桥接口会让成员绕开这些约束
	// 直接调用任意集合 op，因此对声明式应用一律拒绝。
	if plugin.IsLocalAppID(pluginID) || rec.Manifest.IsDeclarative() {
		return "DECLARATIVE_USE_RUNTIME", http.StatusForbidden
	}
	for _, scope := range op.Scopes {
		if !slices.Contains(rec.ApprovedScopes, scope) || !slices.Contains(rec.Manifest.DelegatedScopes, scope) {
			return "SCOPE_DENIED", http.StatusForbidden
		}
	}
	enabled, err := h.Access.IsEnabled(ctx, plugin.AppPlugin, pluginID, tenantID, mailboxID)
	if err != nil {
		return "APP_ACCESS_UNAVAILABLE", http.StatusServiceUnavailable
	}
	if !enabled {
		return "APP_DISABLED", http.StatusForbidden
	}
	granted, err := h.Access.HasDelegatedScopes(ctx, tenantID, mailboxID, pluginID, op.Scopes)
	if err != nil {
		return "APP_ACCESS_UNAVAILABLE", http.StatusServiceUnavailable
	}
	if !granted {
		return "DELEGATED_SCOPE_DENIED", http.StatusForbidden
	}
	return "", 0
}

// checkBridgePayload 要求 payload 是 JSON 对象（缺省为 {}），并拒绝任何指向其他邮箱 / 租户的参数。
// 返回的错误码为空表示通过。
func checkBridgePayload(raw json.RawMessage, sessionMailboxID int64) (json.RawMessage, string) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return json.RawMessage(`{}`), ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, "INVALID_PARAMS"
	}
	for _, key := range bridgeForbiddenParams {
		if _, present := fields[key]; present {
			return nil, "CROSS_MAILBOX_DENIED"
		}
	}
	if v, present := fields["mailbox_id"]; present {
		var id int64
		if err := json.Unmarshal(v, &id); err != nil || id != sessionMailboxID {
			return nil, "CROSS_MAILBOX_DENIED"
		}
		// 与会话一致也不透传：委托主体的邮箱由会话决定。
		delete(fields, "mailbox_id")
		out, err := json.Marshal(fields)
		if err != nil {
			return nil, "INVALID_PARAMS"
		}
		return out, ""
	}
	return raw, ""
}

// bridgeLimiter 是按 (邮箱, 应用, 读/写) 的固定窗口限速，进程内。
type bridgeLimiter struct {
	mu      sync.Mutex
	windows map[string]*bridgeWindow
	now     func() time.Time
}

type bridgeWindow struct {
	start time.Time
	count int
}

func (l *bridgeLimiter) allow(mailboxID int64, pluginID string, write bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now
	if l.now != nil {
		now = l.now
	}
	t := now()
	if l.windows == nil {
		l.windows = map[string]*bridgeWindow{}
	}
	kind, limit := "q", bridgeQueriesPerMinute
	if write {
		kind, limit = "w", bridgeWritesPerMinute
	}
	key := strconv.FormatInt(mailboxID, 10) + "\x00" + pluginID + "\x00" + kind
	w := l.windows[key]
	if w == nil || t.Sub(w.start) >= time.Minute {
		if len(l.windows) >= 4096 {
			for k, v := range l.windows {
				if t.Sub(v.start) >= time.Minute {
					delete(l.windows, k)
				}
			}
		}
		w = &bridgeWindow{start: t}
		l.windows[key] = w
	}
	if w.count >= limit {
		return false
	}
	w.count++
	return true
}
