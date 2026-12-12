package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
)

// DeclarativeRuntimeHandler 是声明式应用（local.*，M2-B）的成员数据面：
//
//	GET  /api/v1/mailbox/apps/:id/views    视图 / 表单 / 导航 / 仪表盘（已批准清单的只读投影）
//	POST /api/v1/mailbox/apps/:id/query    执行清单里声明的视图数据源
//	POST /api/v1/mailbox/apps/:id/actions  执行白名单动作（集合 CRUD、工作台 task/note/event、通知、导航、写信预填）
//
// 身份只来自成员会话（租户 + 邮箱），以委托身份访问；客户端只能提交「视图 ID / 数据源名 / 操作 ID / 状态与参数」，
// 集合名、过滤器、字段映射一律取自已批准的清单——请求里出现未知字段（如 collection、filter）直接 400，而不是忽略。
// 授权（应用启用、成员启用范围、scope 三方交集）、限速、确认、幂等与审计都在 declarative.Runtime 内，每次调用重新判定。
type DeclarativeRuntimeHandler struct {
	recovery     recoveryHolder
	PlatformPool *db.Pool
	// Runtime 可注入（测试）；为空时由 PlatformPool 装配。
	Runtime *declarative.Runtime

	once     sync.Once
	buildErr bool
}

// declarativeMaxBodyBytes 是单次请求体上限。
const declarativeMaxBodyBytes = 256 << 10

// RegisterRoutes 挂载到已通过成员鉴权的 `/api/v1/mailbox` 分组。
func (h *DeclarativeRuntimeHandler) RegisterRoutes(r gin.IRouter) {
	r.GET("/apps/:id/views", h.views)
	r.POST("/apps/:id/query", h.query)
	r.POST("/apps/:id/actions", h.action)
}

func (h *DeclarativeRuntimeHandler) runtime() *declarative.Runtime {
	h.once.Do(func() {
		if h.Runtime != nil {
			return
		}
		rt, err := declarative.NewPGRuntime(h.PlatformPool)
		if err != nil || rt == nil {
			h.buildErr = true
			return
		}
		h.Runtime = rt
	})
	if h.buildErr {
		return nil
	}
	return h.Runtime
}

// begin 完成三条路由共同的前置：成员会话、禁缓存、恢复期拒绝、运行时就绪。
func (h *DeclarativeRuntimeHandler) begin(c *gin.Context) (rt *declarative.Runtime, tenantID, mailboxID int64, appID string, ok bool) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return nil, 0, 0, "", false
	}
	c.Header("Cache-Control", "private, no-store")
	if global, request := extRecoveryActive(c, h.recovery.get(nil, h.PlatformPool)); global || request {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return nil, 0, 0, "", false
	}
	rt = h.runtime()
	if rt == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return nil, 0, 0, "", false
	}
	return rt, sess.TenantID, sess.MailboxID, strings.TrimSpace(c.Param("id")), true
}

func (h *DeclarativeRuntimeHandler) platformCtx(c *gin.Context) *gin.Context {
	c.Request = c.Request.WithContext(isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform}))
	return c
}

// decode 读取并严格解码请求体：大小上限、未知字段即错、不允许尾随内容。
func (h *DeclarativeRuntimeHandler) decode(c *gin.Context, dst any) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, declarativeMaxBodyBytes+1))
	if err != nil {
		authError(c, http.StatusBadRequest, declarative.CodeInvalidParams)
		return false
	}
	if len(raw) > declarativeMaxBodyBytes {
		authError(c, http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil || dec.More() {
		authError(c, http.StatusBadRequest, declarative.CodeInvalidParams)
		return false
	}
	return true
}

func (h *DeclarativeRuntimeHandler) views(c *gin.Context) {
	rt, tenantID, mailboxID, appID, ok := h.begin(c)
	if !ok {
		return
	}
	res, err := rt.Views(h.platformCtx(c).Request.Context(), tenantID, mailboxID, appID)
	if err != nil {
		writeDeclarativeRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *DeclarativeRuntimeHandler) query(c *gin.Context) {
	rt, tenantID, mailboxID, appID, ok := h.begin(c)
	if !ok {
		return
	}
	var req declarative.QueryRequest
	if !h.decode(c, &req) {
		return
	}
	res, err := rt.Query(h.platformCtx(c).Request.Context(), tenantID, mailboxID, appID, req)
	if err != nil {
		writeDeclarativeRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *DeclarativeRuntimeHandler) action(c *gin.Context) {
	rt, tenantID, mailboxID, appID, ok := h.begin(c)
	if !ok {
		return
	}
	var req declarative.ActionRequest
	if !h.decode(c, &req) {
		return
	}
	res, err := rt.Action(h.platformCtx(c).Request.Context(), tenantID, mailboxID, appID, req)
	if err != nil {
		writeDeclarativeRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// writeDeclarativeRuntimeError 把运行时错误写成统一错误体：{"error":{"code","message":"error.<code>","params"?}}。
func writeDeclarativeRuntimeError(c *gin.Context, err error) {
	e := declarative.AsError(err)
	if e.RetryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(int((e.RetryAfter+time.Second-1)/time.Second)))
	}
	body := gin.H{"code": e.Code, "message": "error." + e.Code}
	if len(e.Params) > 0 {
		body["params"] = e.Params
	}
	c.JSON(e.Status, gin.H{"error": body})
}
