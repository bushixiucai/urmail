package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

// TrashBackfillAdminHandler 是控制台「运维 → 回收站存量清理」（设计 §9.3.1 / §17 / C.0.4·D），与
// `urmailctl trash backfill status|pause|resume|abort` 等价：
//   - GET  /console/workspace-sync/trash-backfill          聚合状态（超管；只含阶段与计数，不含条目内容）；
//   - POST /console/workspace-sync/trash-backfill/{pause|resume|abort}  控制（超管 + Step-Up + 全域范围）。
//
// 清理是不可逆的平台级操作，因此状态与控制都限于超级管理员；操作者以 admin:<user id> 写入 trash.backfill.* 审计。
type TrashBackfillAdminHandler struct {
	PlatformPool *db.Pool
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器（测试可注入）。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
	// Backfill 可在测试里注入；为空时由 PlatformPool 构造。
	Backfill *trash.Backfill
}

// RegisterConsoleRoutes 注册控制台路由（r 为 /console 分组）。
func (h *TrashBackfillAdminHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/workspace-sync/trash-backfill", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.Status)
	r.POST("/workspace-sync/trash-backfill/:action", middleware.RequirePermission(rbac.PermPluginsWrite), h.Control)
}

func (h *TrashBackfillAdminHandler) backfill() *trash.Backfill {
	if h == nil {
		return nil
	}
	if h.Backfill != nil {
		return h.Backfill
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return trash.NewBackfill(h.PlatformPool, 0)
}

func trashAdminActor(c *gin.Context) string {
	if id, ok := middleware.GetUserID(c); ok && id > 0 {
		return "admin:" + strconv.FormatInt(id, 10)
	}
	if access := middleware.GetAdminAccess(c); access != nil && access.UserID > 0 {
		return "admin:" + strconv.FormatInt(access.UserID, 10)
	}
	return "admin"
}

// Status 返回存量墓碑清理器的聚合状态。
func (h *TrashBackfillAdminHandler) Status(c *gin.Context) {
	access := middleware.GetAdminAccess(c)
	if access == nil || !access.IsSuperAdmin {
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return
	}
	b := h.backfill()
	if b == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	st, err := b.Status(platformRequestContext(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, st)
}

// Control 暂停 / 继续 / 中止（Step-Up）。
func (h *TrashBackfillAdminHandler) Control(c *gin.Context) {
	if !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	b := h.backfill()
	if b == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if c.Request.ContentLength != 0 {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
		if err := c.ShouldBindJSON(&body); err != nil {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
	}
	ctx := trash.WithActor(platformRequestContext(c), trashAdminActor(c))
	var err error
	switch c.Param("action") {
	case "pause":
		err = b.Pause(ctx, body.Reason)
	case "resume":
		err = b.Resume(ctx)
	case "abort":
		err = b.Abort(ctx)
	default:
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	switch {
	case err == nil:
	case errors.Is(err, trash.ErrNotStarted), errors.Is(err, trash.ErrBadState):
		authError(c, http.StatusConflict, "CONFLICT")
		return
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	st, err := b.Status(platformRequestContext(c))
	if err != nil {
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return
	}
	c.JSON(http.StatusOK, st)
}
