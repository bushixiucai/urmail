package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

// WorkspaceTrashHandler 是成员回收站 API（设计 §9.3 / C.0.4·C；前缀 /api/v1/workspace）。
//
// 权限模型：所有路由都要求邮箱会话（RequireMailboxAuth），且只作用于该会话自己的邮箱——
// 路径与查询里没有邮箱标识，租户 / 邮箱只取自会话；服务层每条 SQL 都带 tenant_id / mailbox_id 谓词（平台角色绕过 RLS，
// 谓词是边界），他人邮箱的条目一律表现为 404。插件主体（委托令牌）没有邮箱会话，到不了这些路由。
type WorkspaceTrashHandler struct {
	// PlatformPool 是服务使用的数据库池（平台池）。
	PlatformPool *db.Pool
	// Service 可在测试里注入；为空时由 PlatformPool 构造。
	Service *trash.Service
}

func (h *WorkspaceTrashHandler) svc() *trash.Service {
	if h == nil {
		return nil
	}
	if h.Service != nil {
		return h.Service
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return trash.NewService(h.PlatformPool)
}

// RegisterMemberRoutes 注册成员回收站路由。
func (h *WorkspaceTrashHandler) RegisterMemberRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/workspace/trash", h.List)
	r.POST("/workspace/trash/:kind/:id/restore", h.Restore)
	r.DELETE("/workspace/trash/:kind/:id", h.Purge)
	r.DELETE("/workspace/trash", h.Empty)
}

// RegisterTrashRoutes 是 router.go 的单行注册入口（M5 T4）。
func RegisterTrashRoutes(member gin.IRouter, h *WorkspaceTrashHandler) {
	h.RegisterMemberRoutes(member)
}

func trashOwner(c *gin.Context) (trash.Owner, bool) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return trash.Owner{}, false
	}
	return trash.Owner{TenantID: sess.TenantID, MailboxID: sess.MailboxID}, true
}

func parseTrashKind(raw string) (trash.Kind, bool) {
	kind, err := trash.ParseKind(strings.TrimSpace(raw))
	return kind, err == nil
}

// List 返回当前邮箱的回收站条目：GET /workspace/trash?kind=event|contact&cursor=&limit=
func (h *WorkspaceTrashHandler) List(c *gin.Context) {
	owner, ok := trashOwner(c)
	if !ok {
		return
	}
	svc := h.svc()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	kind, ok := parseTrashKind(c.Query("kind"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	limit := 0
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
		limit = n
	}
	page, err := svc.List(platformRequestContext(c), owner, kind, strings.TrimSpace(c.Query("cursor")), limit)
	if err != nil {
		writeTrashError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

// Restore 恢复一条条目：POST /workspace/trash/:kind/:id/restore?as_copy=0|1
func (h *WorkspaceTrashHandler) Restore(c *gin.Context) {
	owner, ok := trashOwner(c)
	if !ok {
		return
	}
	svc := h.svc()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	kind, ok := parseTrashKind(c.Param("kind"))
	id, idOK := parseWorkspaceID(c.Param("id"))
	if !ok || !idOK {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	asCopy := false
	if raw := strings.TrimSpace(c.Query("as_copy")); raw != "" {
		switch raw {
		case "1", "true":
			asCopy = true
		case "0", "false":
		default:
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		}
	}
	res, err := svc.Restore(platformRequestContext(c), owner, kind, id, asCopy)
	if err != nil {
		writeTrashError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// Purge 永久删除一条条目：DELETE /workspace/trash/:kind/:id
func (h *WorkspaceTrashHandler) Purge(c *gin.Context) {
	owner, ok := trashOwner(c)
	if !ok {
		return
	}
	svc := h.svc()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	kind, ok := parseTrashKind(c.Param("kind"))
	id, idOK := parseWorkspaceID(c.Param("id"))
	if !ok || !idOK {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if err := svc.Purge(platformRequestContext(c), owner, kind, id); err != nil {
		writeTrashError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Empty 清空当前邮箱某一类回收站：DELETE /workspace/trash?kind=
func (h *WorkspaceTrashHandler) Empty(c *gin.Context) {
	owner, ok := trashOwner(c)
	if !ok {
		return
	}
	svc := h.svc()
	if svc == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	kind, ok := parseTrashKind(c.Query("kind"))
	if !ok {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if _, err := svc.Empty(platformRequestContext(c), owner, kind); err != nil {
		writeTrashError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// writeTrashError 把服务错误映射为冻结的错误码与 HTTP 状态（C.0.4）。
func writeTrashError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, trash.ErrInvalid):
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
	case errors.Is(err, trash.ErrNotFound):
		authError(c, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, trash.ErrExpired):
		authError(c, http.StatusGone, "TRASH_EXPIRED")
	case errors.Is(err, trash.ErrRestoreConflict):
		authError(c, http.StatusConflict, "TRASH_RESTORE_CONFLICT")
	case errors.Is(err, trash.ErrSourceReadOnly):
		authError(c, http.StatusForbidden, "READ_ONLY_SOURCE")
	case errors.Is(err, trash.ErrConfirmRequired):
		authError(c, http.StatusPreconditionRequired, "SYNC_CONFIRM_REQUIRED")
	case errors.Is(err, trash.ErrItemLocked):
		authError(c, http.StatusForbidden, "SYNC_ITEM_LOCKED")
	case errors.Is(err, trash.ErrSchedulingLocked):
		authError(c, http.StatusLocked, "SYNC_SCHEDULING_LOCKED")
	case errors.Is(err, trash.ErrBacklogFull):
		authError(c, http.StatusServiceUnavailable, "SYNC_BACKLOG_FULL")
	case errors.Is(err, db.ErrNilPool):
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}
