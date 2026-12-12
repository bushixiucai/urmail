package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/batchgate"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/engine"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// WorkspaceSyncHandler 是可写来源链路的成员 / 管理员 API（设计 §14、C.0.4·A 与 D）。
//
// 权限模型：成员路由要求邮箱会话 + CSRF，且只作用于会话自己的邮箱（租户 / 邮箱只取自会话；引擎每条 SQL 都带
// tenant_id / mailbox_id 谓词，他人条目一律表现为 404）。管理员路由要求 plugins 权限，敏感写操作再要求
// 超级管理员 + Step-Up。插件主体（委托令牌）没有邮箱会话，到不了成员路由。
type WorkspaceSyncHandler struct {
	// Engine 为空（后台任务关闭的进程 / 测试）时，路由返回 503，sync 块省略。
	Engine *engine.Engine
	// Pool 用于 T7 批量闸的 USER_REVIEW 放行 / 保留上游（引擎不暴露内部 pool）。
	Pool *db.Pool
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
	// Auth 用于问题列表「确认批量删除」的重新验证密码（与日程调度确认同一实现 verifyMailboxReauth）；
	// 为空时 confirm 一律不接受 reauth_password（超过阈值的批量确认会被拒绝）。
	Auth MailboxNativeAuth
}

// RegisterSyncRoutes 是 router.go 的单行注册入口（M5 T2）：member 为成员分组，console 为 /console 分组（可为 nil）。
func RegisterSyncRoutes(member, console gin.IRouter, h *WorkspaceSyncHandler) {
	if h == nil {
		return
	}
	if member != nil {
		h.RegisterMemberRoutes(member)
	}
	if console != nil {
		h.RegisterConsoleRoutes(console)
	}
}

// RegisterMemberRoutes 注册成员链路路由（前缀 /api/v1/workspace）。
func (h *WorkspaceSyncHandler) RegisterMemberRoutes(r gin.IRouter) {
	r.PATCH("/workspace/dav-sources/:id/sync", h.Patch)
	r.POST("/workspace/dav-sources/:id/sync/run", h.Run)
	r.POST("/workspace/dav-sources/:id/sync/pause", h.Pause)
	r.POST("/workspace/dav-sources/:id/sync/resume", h.Resume)
	r.GET("/workspace/sync/issues", h.Issues)
	r.POST("/workspace/sync/issues/:id/:action", h.IssueAction)
	r.POST("/workspace/sync/outbox/:id/undo", h.Undo)
	r.POST("/workspace/sync/outbox/:id/release", h.ReleaseUserReview)
	r.POST("/workspace/sync/outbox/:id/keep-upstream", h.KeepUpstream)
}

// RegisterConsoleRoutes 注册管理员路由（r 为 /console 分组）。
func (h *WorkspaceSyncHandler) RegisterConsoleRoutes(r gin.IRouter) {
	r.GET("/workspace-sync/policy", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.GetPolicy)
	r.PUT("/workspace-sync/policy", middleware.RequirePermission(rbac.PermPluginsWrite), h.PutPolicy)
	r.GET("/workspace-sync/links", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.AdminLinks)
	r.POST("/workspace-sync/links/:id/suspend", middleware.RequirePermission(rbac.PermPluginsWrite), h.AdminSuspend)
	r.GET("/workspace-sync/diagnostics", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.AdminDiagnostics)
	r.POST("/workspace-sync/dead-letters/:id/replay", middleware.RequirePermission(rbac.PermPluginsWrite), h.AdminReplayDeadLetter)
	r.POST("/plugins/:id/sync/pause", middleware.RequirePermission(rbac.PermPluginsWrite), h.AdminPausePlugin)
}

// ---- 成员 ----

// SyncBlocks 返回来源 id → sync 块（供 GET /workspace/dav-sources 扩展响应）；引擎不可用时返回 nil。
func (h *WorkspaceSyncHandler) SyncBlocks(ctx context.Context, owner synctypes.Owner, ids []int64) map[int64]engine.SyncView {
	if h == nil || h.Engine == nil || len(ids) == 0 {
		return nil
	}
	views, err := h.Engine.SyncViews(ctx, owner, ids)
	if err != nil {
		return nil
	}
	return views
}

func (h *WorkspaceSyncHandler) member(c *gin.Context) (synctypes.Owner, bool) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return synctypes.Owner{}, false
	}
	if h == nil || h.Engine == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return synctypes.Owner{}, false
	}
	return synctypes.Owner{TenantID: sess.TenantID, MailboxID: sess.MailboxID}, true
}

var sha256Hex = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// Patch 修改链路同步配置：PATCH /workspace/dav-sources/{id}/sync。
func (h *WorkspaceSyncHandler) Patch(c *gin.Context) {
	owner, ok := h.member(c)
	if !ok {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	var body struct {
		Direction      *string `json:"direction"`
		ConflictPolicy *string `json:"conflict_policy"`
		DeletePolicy   *string `json:"delete_policy"`
		Consent        *struct {
			Version string `json:"version"`
			SHA256  string `json:"sha256"`
		} `json:"consent"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	if c.ShouldBindJSON(&body) != nil {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	p := engine.PatchSyncParams{Direction: body.Direction, ConflictPolicy: body.ConflictPolicy, DeletePolicy: body.DeletePolicy}
	if body.Consent != nil {
		v := strings.TrimSpace(body.Consent.Version)
		if v == "" || len(v) > 32 || !sha256Hex.MatchString(body.Consent.SHA256) {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		// 同意哈希由服务端权威定义（C.5：m5-v1）：未知版本或摘要不符 = 没有有效同意，
		// 不接受「任意 64 位十六进制」充当同意证据。
		if !synctypes.ValidConsent(v, body.Consent.SHA256) {
			authError(c, http.StatusForbidden, "SYNC_NOT_CONSENTED")
			return
		}
		p.Consent = synctypes.ConsentRecord(v, body.Consent.SHA256)
	}
	ctx := platformRequestContext(c)
	if err := h.Engine.PatchSync(ctx, owner, id, p); err != nil {
		writeSyncError(c, err)
		return
	}
	views, err := h.Engine.SyncViews(ctx, owner, []int64{id})
	if err != nil {
		writeSyncError(c, err)
		return
	}
	view, found := views[id]
	if !found {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	c.JSON(http.StatusOK, view)
}

// Run 手动「立即同步」：POST /workspace/dav-sources/{id}/sync/run → 202；10 秒冷却内 429 SYNC_RATE_LIMITED。
func (h *WorkspaceSyncHandler) Run(c *gin.Context) {
	owner, id, ok := h.memberLink(c)
	if !ok {
		return
	}
	if err := h.Engine.RunNowAsync(platformRequestContext(c), owner, id); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"accepted": true})
}

// Pause 暂停链路。
func (h *WorkspaceSyncHandler) Pause(c *gin.Context) {
	owner, id, ok := h.memberLink(c)
	if !ok {
		return
	}
	if err := h.Engine.Pause(platformRequestContext(c), owner, id, false); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// Resume 恢复链路（挂起的需授权重新通过）。
func (h *WorkspaceSyncHandler) Resume(c *gin.Context) {
	owner, id, ok := h.memberLink(c)
	if !ok {
		return
	}
	if err := h.Engine.Resume(platformRequestContext(c), owner, id); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (h *WorkspaceSyncHandler) memberLink(c *gin.Context) (synctypes.Owner, int64, bool) {
	owner, ok := h.member(c)
	if !ok {
		return owner, 0, false
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return owner, 0, false
	}
	return owner, id, true
}

// Issues 列出同步问题：GET /workspace/sync/issues?kind=failed|conflict|held&source_id=&cursor=&limit=
func (h *WorkspaceSyncHandler) Issues(c *gin.Context) {
	owner, ok := h.member(c)
	if !ok {
		return
	}
	var sourceID int64
	if raw := strings.TrimSpace(c.Query("source_id")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		sourceID = n
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	items, next, err := h.Engine.Issues(platformRequestContext(c), owner, c.Query("kind"), sourceID, c.Query("cursor"), limit)
	if err != nil {
		writeSyncError(c, err)
		return
	}
	if items == nil {
		items = []engine.Issue{}
	}
	resp := gin.H{"items": items}
	if next != "" {
		resp["next_cursor"] = next
	}
	c.JSON(http.StatusOK, resp)
}

// IssueAction 处理问题：POST /workspace/sync/issues/{id}/retry|discard|restore|confirm|dismiss。
//
// confirm 的 body 为 {batch_ids?, reauth_password?}：
//   - reauth_password 只要出现就必须核验通过（与日程调度确认同一实现，同一限流桶），错误一律 403 FORBIDDEN；
//   - 一次确认放行的批量删除超过 engine.MassDeleteReauthThreshold（200）项时必须带密码，缺失 → 403 FORBIDDEN；
//   - batch_ids 目前仅作兼容占位：确认以链路为单位放行全部被熔断保留的删除，不支持按批挑选。
//
// 只有 confirm 读取 body；其余动作忽略 body。
func (h *WorkspaceSyncHandler) IssueAction(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	owner, ok := h.member(c)
	if !ok {
		return
	}
	issueID, action := c.Param("id"), c.Param("action")
	ctx := platformRequestContext(c)
	if action == "confirm" {
		var body struct {
			BatchIDs       []string `json:"batch_ids"`
			ReauthPassword string   `json:"reauth_password"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
		if c.Request.ContentLength != 0 {
			if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
				authError(c, http.StatusBadRequest, "INVALID_PARAMS")
				return
			}
		}
		need, err := h.Engine.ConfirmNeedsReauth(ctx, owner, issueID)
		if err != nil {
			writeSyncError(c, err)
			return
		}
		if need || body.ReauthPassword != "" {
			if !verifyMailboxReauth(c, h.Auth, sess, body.ReauthPassword) {
				return
			}
		}
	} else {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	}
	if err := h.Engine.IssueAction(ctx, owner, issueID, action); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// ReleaseUserReview 放行一条 USER_REVIEW 保留项：POST /workspace/sync/outbox/{id}/release（T7 批量闸）。
func (h *WorkspaceSyncHandler) ReleaseUserReview(c *gin.Context) {
	owner, ok := h.member(c)
	if !ok {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	if err := batchgate.Confirm(platformRequestContext(c), h.Pool, owner.TenantID, owner.MailboxID, id); err != nil {
		if errors.Is(err, batchgate.ErrNotFound) {
			authError(c, http.StatusNotFound, "NOT_FOUND")
			return
		}
		authError(c, http.StatusBadGateway, "SYNC_UNAVAILABLE")
		return
	}
	c.JSON(http.StatusOK, gin.H{"released": true})
}

// KeepUpstream 放弃一条 USER_REVIEW 保留的删除（本地保持软删，上游保留）：POST /workspace/sync/outbox/{id}/keep-upstream。
func (h *WorkspaceSyncHandler) KeepUpstream(c *gin.Context) {
	owner, ok := h.member(c)
	if !ok {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if h.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	if err := batchgate.KeepUpstream(platformRequestContext(c), h.Pool, owner.TenantID, owner.MailboxID, id); err != nil {
		switch {
		case errors.Is(err, batchgate.ErrNotFound):
			authError(c, http.StatusNotFound, "NOT_FOUND")
		case errors.Is(err, batchgate.ErrInvalidState):
			authError(c, http.StatusConflict, "INVALID_STATE")
		default:
			authError(c, http.StatusBadGateway, "SYNC_UNAVAILABLE")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"kept_upstream": true})
}

// Undo 撤销撤销窗口内的删除：POST /workspace/sync/outbox/{id}/undo。
func (h *WorkspaceSyncHandler) Undo(c *gin.Context) {
	owner, ok := h.member(c)
	if !ok {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := h.Engine.Undo(platformRequestContext(c), owner, id); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"undone": true})
}

// ---- 管理员 ----

func (h *WorkspaceSyncHandler) admin(c *gin.Context) bool {
	if h == nil || h.Engine == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return false
	}
	return true
}

func syncAdminTenant(c *gin.Context) int64 {
	if tid, ok := middleware.GetTenantID(c); ok && tid > 0 {
		return tid
	}
	return plugin.BuiltinTenantID
}

// GetPolicy 返回租户策略：GET /console/workspace-sync/policy。
func (h *WorkspaceSyncHandler) GetPolicy(c *gin.Context) {
	if !h.admin(c) {
		return
	}
	p, err := h.Engine.Policy(platformRequestContext(c), syncAdminTenant(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, policyJSON(p))
}

// PutPolicy 局部更新租户策略（超级管理员 + Step-Up）：PUT /console/workspace-sync/policy。
func (h *WorkspaceSyncHandler) PutPolicy(c *gin.Context) {
	if !h.admin(c) || !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	var patch map[string]any
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if c.ShouldBindJSON(&patch) != nil || len(patch) == 0 {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	userID, _ := middleware.GetUserID(c)
	tenant := syncAdminTenant(c)
	ctx := platformRequestContext(c)
	if err := h.Engine.SavePolicy(ctx, tenant, userID, patch); err != nil {
		writeSyncError(c, err)
		return
	}
	p, err := h.Engine.Policy(ctx, tenant)
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, policyJSON(p))
}

func policyJSON(p synctypes.Policy) gin.H {
	hosts := p.DirectDAVHosts
	if hosts == nil {
		hosts = []string{}
	}
	return gin.H{
		"writable_enabled": p.WritableEnabled, "direct_dav_writable": p.DirectDAVWritable, "direct_dav_hosts": hosts,
		"max_items_per_link": p.MaxItemsPerLink, "max_pending_per_link": p.MaxPendingPerLink,
		"mass_delete_percent": p.MassDeletePercent, "mass_delete_floor": p.MassDeleteFloor, "daily_delete_cap": p.DailyDeleteCap,
		"delete_grace_seconds": p.DeleteGraceSeconds, "poll_interval_seconds": p.PollIntervalSeconds,
		"scheduling_edit_enabled": p.SchedulingEditEnabled, "notify_grace_seconds": p.NotifyGraceSeconds,
		"notify_daily_recipients_mailbox": p.NotifyDailyRecipientsMailbox, "notify_daily_recipients_tenant": p.NotifyDailyRecipientsTenant,
		"notify_cold_recipients_daily": p.NotifyColdRecipientsDaily, "notify_burst_recipients_10m": p.NotifyBurstRecipients10m,
		"notify_breaker_recipients_1h": p.NotifyBreakerRecipients1h, "notify_batch_max_events": p.NotifyBatchMaxEvents,
	}
}

// AdminLinks 返回脱敏的可写链路列表：GET /console/workspace-sync/links。
func (h *WorkspaceSyncHandler) AdminLinks(c *gin.Context) {
	if !h.admin(c) {
		return
	}
	links, err := h.Engine.AdminLinks(platformRequestContext(c), syncAdminTenant(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, gin.H{"links": links})
}

// AdminSuspend 由管理员挂起链路：POST /console/workspace-sync/links/{id}/suspend（超级管理员 + Step-Up）。
func (h *WorkspaceSyncHandler) AdminSuspend(c *gin.Context) {
	if !h.admin(c) || !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := h.Engine.AdminSuspend(platformRequestContext(c), syncAdminTenant(c), id); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminDiagnostics 返回熔断状态与死信摘要：GET /console/workspace-sync/diagnostics?plugin_id=&cursor=&limit=
// （plugins:read；只读；只含标识 / 码 / 计数 / 时间，不含明文收件人、条目内容或凭据；限定当前租户）。
func (h *WorkspaceSyncHandler) AdminDiagnostics(c *gin.Context) {
	if !h.admin(c) {
		return
	}
	var cursor int64
	if v := c.Query("cursor"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		cursor = n
	}
	limit := 50
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > engine.DiagnosticsMaxDeadLetters {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		limit = n
	}
	d, err := h.Engine.AdminDiagnostics(platformRequestContext(c), syncAdminTenant(c), c.Query("plugin_id"), cursor, limit)
	if err != nil {
		writeSyncError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, d)
}

// AdminReplayDeadLetter 重放一条死信：POST /console/workspace-sync/dead-letters/{id}/replay（超级管理员 + Step-Up，写审计）。
// 涉及调度通知的死信返回 409（须由成员重新编辑后重发）。
func (h *WorkspaceSyncHandler) AdminReplayDeadLetter(c *gin.Context) {
	if !h.admin(c) || !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	id, ok := parseWorkspaceID(c.Param("id"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	actor, _ := middleware.GetUserID(c)
	if err := h.Engine.AdminReplayDeadLetter(platformRequestContext(c), syncAdminTenant(c), id, actor); err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// AdminPausePlugin 暂停某插件的全部可写链路：POST /console/plugins/{id}/sync/pause（超级管理员 + Step-Up）。
func (h *WorkspaceSyncHandler) AdminPausePlugin(c *gin.Context) {
	if !h.admin(c) || !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	n, err := h.Engine.AdminPausePlugin(platformRequestContext(c), syncAdminTenant(c), strings.TrimSpace(c.Param("id")))
	if err != nil {
		writeSyncError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"paused": n})
}

// writeSyncError 把引擎错误映射为冻结的错误码与 HTTP 状态。
func writeSyncError(c *gin.Context, err error) {
	var ae *engine.AuthError
	var adapterErr *synctypes.AdapterError
	switch {
	case errors.Is(err, engine.ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		authError(c, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, engine.ErrCooldown):
		c.Header("Retry-After", "10")
		authError(c, http.StatusTooManyRequests, "SYNC_RATE_LIMITED")
	case errors.Is(err, engine.ErrBusy), errors.Is(err, engine.ErrInvalidState), errors.Is(err, engine.ErrSuperseded):
		authError(c, http.StatusConflict, "CONFLICT")
	case errors.Is(err, engine.ErrInvalidArgument), errors.Is(err, engine.ErrPolicyBounds):
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
	case errors.Is(err, engine.ErrConsentRequired):
		authError(c, http.StatusForbidden, "SYNC_NOT_CONSENTED")
	case errors.As(err, &ae):
		if ae.Reason == engine.ReasonConsentMissing {
			authError(c, http.StatusForbidden, "SYNC_NOT_CONSENTED")
		} else {
			authError(c, http.StatusForbidden, "SYNC_DISABLED")
		}
	case errors.Is(err, engine.ErrNotWritable):
		authError(c, http.StatusForbidden, "SYNC_DISABLED")
	case errors.Is(err, engine.ErrSourceReadOnly):
		authError(c, http.StatusUnprocessableEntity, "SYNC_SOURCE_READ_ONLY")
	case errors.Is(err, engine.ErrTooLarge):
		authError(c, http.StatusUnprocessableEntity, "SYNC_TOO_LARGE")
	case errors.Is(err, engine.ErrTopologyUnsupported):
		authError(c, http.StatusUnprocessableEntity, "SYNC_TOPOLOGY_UNSUPPORTED")
	case errors.Is(err, synctypes.ErrUndoExpired):
		authError(c, http.StatusConflict, "SYNC_UNDO_EXPIRED")
	case errors.Is(err, engine.ErrNoAdapter):
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
	case errors.As(err, &adapterErr) && adapterErr.Code == synctypes.ErrAuthFailed:
		authError(c, http.StatusUnprocessableEntity, "SYNC_AUTH_FAILED")
	case collab.IsSyncConfirmRequired(err):
		authError(c, http.StatusPreconditionRequired, "SYNC_CONFIRM_REQUIRED")
	case errors.Is(err, db.ErrNilPool):
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}
