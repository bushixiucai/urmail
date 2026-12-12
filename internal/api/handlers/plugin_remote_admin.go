package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/mcptools"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
)

// PluginRemoteHandler 是应用「远程服务」（M3）的控制台管理接口。
//
// 权限分层：
//   - 读取（总览 / 凭据列表）：plugins:read 或 plugins:write；
//   - 收紧类写操作（停用、删除白名单规则、撤销凭据、测试）：plugins:write；
//   - 放宽 / 改变数据流向的写操作（改端点、启用、加白名单、轮换 / 撤销密钥、创建凭据）：
//     仅超级管理员 + 有效 Step-Up 令牌（requirePluginSuperAdminStepUp）。
type PluginRemoteHandler struct {
	Remote       *remote.Service
	PlatformPool *db.Pool
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器（测试可注入）。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
}

// PluginRemoteAuditFunc 返回写入平台审计日志的 remote.AuditFunc（detail 不含请求 / 响应内容、令牌或密钥）。
func PluginRemoteAuditFunc(pool *db.Pool) remote.AuditFunc {
	return func(ctx context.Context, actorUserID int64, action, pluginID string, detail map[string]any) {
		recordPlatformAudit(ctx, pool, nil, plugin.BuiltinTenantID, actorUserID, action, "plugin", pluginID, gin.H(detail))
	}
}

// MCPToolAuditFunc 返回 MCP 应用工具调用的审计写入器。
func MCPToolAuditFunc(pool *db.Pool) func(ctx context.Context, e mcptools.Event) {
	return func(ctx context.Context, e mcptools.Event) {
		recordPlatformAudit(ctx, pool, nil, plugin.BuiltinTenantID, 0, e.Action, "plugin", e.PluginID, gin.H{
			"tool_id": e.ToolID, "risk": e.Risk, "mailbox_id": e.MailboxID, "auth_type": e.AuthType,
			"outcome": e.Outcome, "duration_ms": e.DurationM, "output_bytes": e.OutBytes,
		})
	}
}

// RegisterConsoleRoutes 挂载 /plugins/:id/remote/*。
func (h *PluginRemoteHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	read := middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite)
	write := middleware.RequirePermission(rbac.PermPluginsWrite)
	r.GET("/plugins/:id/remote", read, h.Overview)
	r.PUT("/plugins/:id/remote/services/:sid/endpoint", write, h.SetEndpoint)
	r.PUT("/plugins/:id/remote/services/:sid/enabled", write, h.SetEnabled)
	r.POST("/plugins/:id/remote/services/:sid/test", write, h.Test)
	r.GET("/plugins/:id/remote/services/:sid/credentials", read, h.ListCredentials)
	r.POST("/plugins/:id/remote/services/:sid/credentials", write, h.CreateCredential)
	r.POST("/plugins/:id/remote/services/:sid/credentials/revoke-all", write, h.RevokeAllCredentials)
	r.DELETE("/plugins/:id/remote/credentials/:cid", write, h.RevokeCredential)
	r.POST("/plugins/:id/remote/allowlist", write, h.AddAllow)
	r.DELETE("/plugins/:id/remote/allowlist/:rid", write, h.DeleteAllow)
	r.POST("/plugins/:id/remote/keys/rotate", write, h.RotateKey)
	r.POST("/plugins/:id/remote/keys/:kid/revoke", write, h.RevokeKey)
}

func (h *PluginRemoteHandler) ready(c *gin.Context) bool {
	if h == nil || h.Remote == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "REMOTE_UNAVAILABLE"})
		return false
	}
	return true
}

// sensitive 是放宽类写操作的共用门槛。失败时已写入响应。
func (h *PluginRemoteHandler) sensitive(c *gin.Context) bool {
	return requirePluginSuperAdminStepUp(c, h.StepUpVerifier) && requireAllDomainsScope(c)
}

func writeRemoteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, remote.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "NOT_FOUND"})
	case errors.Is(err, remote.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS", "message": err.Error()})
	case errors.Is(err, remote.ErrNotConfigured):
		c.JSON(http.StatusConflict, gin.H{"error": "REMOTE_NOT_CONFIGURED"})
	case errors.Is(err, remote.ErrUnsupported):
		c.JSON(http.StatusConflict, gin.H{"error": "REMOTE_UNSUPPORTED"})
	case errors.Is(err, remote.ErrOfficialOnly):
		c.JSON(http.StatusForbidden, gin.H{"error": "REMOTE_OFFICIAL_ONLY"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR"})
	}
}

func (h *PluginRemoteHandler) actor(c *gin.Context) int64 {
	id, _ := middleware.GetUserID(c)
	return id
}

// Overview 返回应用的远程服务总览（服务、密钥、白名单、24 小时统计、熔断状态）。
func (h *PluginRemoteHandler) Overview(c *gin.Context) {
	if !h.ready(c) || !requireAllDomainsScope(c) {
		return
	}
	ov, err := h.Remote.Overview(c.Request.Context(), strings.TrimSpace(c.Param("id")))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, ov)
}

// SetEndpoint 覆盖服务端点（超级管理员 + Step-Up）。空串清除覆盖。
func (h *PluginRemoteHandler) SetEndpoint(c *gin.Context) {
	if !h.ready(c) || !h.sensitive(c) {
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	st, err := h.Remote.SetEndpoint(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("sid")), body.Endpoint, h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"service": st})
}

// SetEnabled 启停服务。启用需超级管理员 + Step-Up；停用只需 plugins:write（收紧类操作）。
func (h *PluginRemoteHandler) SetEnabled(c *gin.Context) {
	if !h.ready(c) {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	if body.Enabled {
		if !h.sensitive(c) {
			return
		}
	} else if !requireAllDomainsScope(c) {
		return
	}
	st, err := h.Remote.SetEnabled(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("sid")), body.Enabled, h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"service": st})
}

// Test 发起一次签名的连通性测试（POST /urmail/v1/ping）。
func (h *PluginRemoteHandler) Test(c *gin.Context) {
	if !h.ready(c) || !requireAllDomainsScope(c) {
		return
	}
	res, err := h.Remote.TestConnection(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("sid")), h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// ListCredentials 列出服务的回调凭据（不含密钥）。
func (h *PluginRemoteHandler) ListCredentials(c *gin.Context) {
	if !h.ready(c) || !requireAllDomainsScope(c) {
		return
	}
	creds, err := h.Remote.ListCredentials(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("sid")))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"credentials": creds})
}

// CreateCredential 创建回调凭据（超级管理员 + Step-Up）。密钥只在此响应中出现一次。
func (h *PluginRemoteHandler) CreateCredential(c *gin.Context) {
	if !h.ready(c) || !h.sensitive(c) {
		return
	}
	var body struct {
		Label   string   `json:"label"`
		Scopes  []string `json:"scopes"`
		TTLDays int      `json:"ttl_days"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	out, err := h.Remote.CreateCredential(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("sid")),
		strings.TrimSpace(body.Label), body.Scopes, time.Duration(body.TTLDays)*24*time.Hour, h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"credential": out})
}

// RevokeCredential 撤销单个凭据（立即生效，包括其已换取的令牌）。
func (h *PluginRemoteHandler) RevokeCredential(c *gin.Context) {
	if !h.ready(c) || !requireAllDomainsScope(c) {
		return
	}
	if err := h.Remote.RevokeCredential(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("cid")), h.actor(c)); err != nil {
		writeRemoteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// RevokeAllCredentials 撤销服务的全部凭据并使所有已签发令牌失效。
func (h *PluginRemoteHandler) RevokeAllCredentials(c *gin.Context) {
	if !h.ready(c) || !requireAllDomainsScope(c) {
		return
	}
	n, err := h.Remote.RevokeAllCredentials(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("sid")), h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"revoked": n})
}

// AddAllow 添加出站白名单规则（超级管理员 + Step-Up）。
func (h *PluginRemoteHandler) AddAllow(c *gin.Context) {
	if !h.ready(c) || !h.sensitive(c) {
		return
	}
	var body remote.AllowInput
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	entry, err := h.Remote.AddAllow(c.Request.Context(), strings.TrimSpace(c.Param("id")), body, h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"rule": entry})
}

// DeleteAllow 删除白名单规则（收紧类操作）。
func (h *PluginRemoteHandler) DeleteAllow(c *gin.Context) {
	if !h.ready(c) || !requireAllDomainsScope(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("rid"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_PARAMS"})
		return
	}
	if err := h.Remote.DeleteAllow(c.Request.Context(), strings.TrimSpace(c.Param("id")), id, h.actor(c)); err != nil {
		writeRemoteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// RotateKey 轮换签名密钥（超级管理员 + Step-Up）。旧公钥在宽限期内仍被列出。
func (h *PluginRemoteHandler) RotateKey(c *gin.Context) {
	if !h.ready(c) || !h.sensitive(c) {
		return
	}
	var body struct {
		GraceHours int `json:"grace_hours"`
	}
	_ = c.ShouldBindJSON(&body) // 缺省使用默认宽限期
	grace := time.Duration(0)
	if body.GraceHours > 0 {
		grace = min(time.Duration(body.GraceHours)*time.Hour, 30*24*time.Hour)
	}
	k, err := h.Remote.RotateKey(c.Request.Context(), strings.TrimSpace(c.Param("id")), grace, h.actor(c))
	if err != nil {
		writeRemoteError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"key": k})
}

// RevokeKey 立即撤销密钥（超级管理员 + Step-Up）。
func (h *PluginRemoteHandler) RevokeKey(c *gin.Context) {
	if !h.ready(c) || !h.sensitive(c) {
		return
	}
	if err := h.Remote.RevokeKey(c.Request.Context(), strings.TrimSpace(c.Param("id")), strings.TrimSpace(c.Param("kid")), h.actor(c)); err != nil {
		writeRemoteError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// MCPToolConfirmHandler 是成员在工作台确认 / 拒绝 MCP 破坏性工具调用的接口。
// 只挂在邮箱会话（webmail 会话 + CSRF）下：MCP 客户端的 PAT / OAuth 令牌无法自己批准自己的调用。
type MCPToolConfirmHandler struct {
	Store *mcptools.ConfirmStore
	Now   func() time.Time
	// Audit 记录成员的批准 / 拒绝决定（不含参数内容）。
	Audit func(ctx context.Context, e mcptools.Event)
}

func (h *MCPToolConfirmHandler) now() time.Time {
	if h != nil && h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// RegisterMailboxRoutes 挂载 /workspace/mcp-confirmations*。
func (h *MCPToolConfirmHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/workspace/mcp-confirmations", h.List)
	r.POST("/workspace/mcp-confirmations/:id/approve", h.Approve)
	r.POST("/workspace/mcp-confirmations/:id/deny", h.Deny)
}

// writeMCPConfirmError 以结构化错误体（code + 目录键）返回，前端据此区分「已处理 / 已过期」「不存在」「不可用」。
func writeMCPConfirmError(c *gin.Context, status int, code string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": "error." + code}})
}

func (h *MCPToolConfirmHandler) ready(c *gin.Context) (int64, bool) {
	if h == nil || h.Store == nil {
		writeMCPConfirmError(c, http.StatusServiceUnavailable, "CONFIRMATIONS_UNAVAILABLE")
		return 0, false
	}
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return 0, false
	}
	return sess.MailboxID, true
}

// List 返回本邮箱未过期的待确认 / 已批准调用（含参数明文，成员需要看到自己在批准什么）。
func (h *MCPToolConfirmHandler) List(c *gin.Context) {
	mailboxID, ok := h.ready(c)
	if !ok {
		return
	}
	items, err := h.Store.ListOpen(c.Request.Context(), mailboxID, h.now())
	if err != nil {
		writeMCPConfirmError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"confirmations": items})
}

func (h *MCPToolConfirmHandler) decide(c *gin.Context, approve bool) {
	mailboxID, ok := h.ready(c)
	if !ok {
		return
	}
	item, err := h.Store.Decide(c.Request.Context(), mailboxID, strings.TrimSpace(c.Param("id")), approve, h.now())
	switch {
	case errors.Is(err, mcptools.ErrConfirmNotFound):
		writeMCPConfirmError(c, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, mcptools.ErrConfirmState):
		writeMCPConfirmError(c, http.StatusConflict, "CONFIRMATION_NOT_PENDING")
	case err != nil:
		writeMCPConfirmError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	default:
		if h.Audit != nil {
			action := "mcp.tool.confirm_denied"
			if approve {
				action = "mcp.tool.confirm_approved"
			}
			h.Audit(c.Request.Context(), mcptools.Event{Action: action, PluginID: item.PluginID, ToolID: item.ToolID,
				Risk: item.Risk, MailboxID: mailboxID, AuthType: "session", Outcome: item.Status})
		}
		c.JSON(http.StatusOK, gin.H{"confirmation": item})
	}
}

// Approve 批准（一次性，10 分钟内由 MCP 客户端携带 confirmation_id 重试时执行）。
func (h *MCPToolConfirmHandler) Approve(c *gin.Context) { h.decide(c, true) }

// Deny 拒绝。
func (h *MCPToolConfirmHandler) Deny(c *gin.Context) { h.decide(c, false) }
