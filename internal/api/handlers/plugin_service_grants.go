package handlers

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
)

// PluginServiceGrantsHandler 管理应用服务主体的组织级授权（EX-31，M1-B）：
// 管理员为应用批准「范围（全部 / 域名 / 部门 / 群组）+ 允许使用的组织级 scope」。
// 应用服务主体每次访问都会重新读取这里的有效授权，撤销立即生效。
type PluginServiceGrantsHandler struct {
	PlatformPool *db.Pool
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器（测试可注入）。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
}

type serviceGrantBody struct {
	RangeKind     string   `json:"range_kind"`
	DomainIDs     []int64  `json:"domain_ids"`
	DepartmentIDs []int64  `json:"department_ids"`
	GroupIDs      []int64  `json:"group_ids"`
	AllowedScopes []string `json:"allowed_scopes"`
}

type serviceGrantView struct {
	serviceGrantBody
	ApprovedByUserID int64  `json:"approved_by_user_id"`
	ApprovedAt       string `json:"approved_at"`
}

func viewServiceGrant(g *pluginapi.Grant) serviceGrantView {
	return serviceGrantView{
		serviceGrantBody: serviceGrantBody{
			RangeKind: g.RangeKind, DomainIDs: nonNilIDs(g.DomainIDs), DepartmentIDs: nonNilIDs(g.DepartmentIDs),
			GroupIDs: nonNilIDs(g.GroupIDs), AllowedScopes: g.AllowedScopes,
		},
		ApprovedByUserID: g.ApprovedByUserID, ApprovedAt: g.ApprovedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
}

func nonNilIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// RegisterConsoleRoutes 挂载 /plugins/:id/service-grant。
func (h *PluginServiceGrantsHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/plugins/:id/service-grant", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.Get)
	r.PUT("/plugins/:id/service-grant", middleware.RequirePermission(rbac.PermPluginsWrite), h.Put)
	r.DELETE("/plugins/:id/service-grant", middleware.RequirePermission(rbac.PermPluginsWrite), h.Delete)
}

func (h *PluginServiceGrantsHandler) store() *pluginapi.PGGrantStore {
	if h == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return pluginapi.NewPGGrantStore(h.PlatformPool.Pool)
}

// requireSuperAdminStepUp 是写入 / 撤销授权的门槛：仅超级管理员，且必须携带有效的 Step-Up 令牌
// （请求头 X-UrMail-Step-Up，沿用控制台敏感操作的二次验证）。授权会让应用以服务主体身份跨邮箱读写组织数据，
// 因此不允许仅凭 plugins:write 放行。失败时已写入响应并返回 false（fail-closed）。
func (h *PluginServiceGrantsHandler) requireSuperAdminStepUp(c *gin.Context) bool {
	return requirePluginSuperAdminStepUp(c, h.StepUpVerifier)
}

// requirePluginSuperAdminStepUp 是应用平台敏感写操作的共用门槛（服务主体授权、集合配额 / 清除）：
// 仅超级管理员 + 有效的 Step-Up 令牌。verifier 为空时使用本地签发的令牌校验器。
func requirePluginSuperAdminStepUp(c *gin.Context, verifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)) bool {
	access := middleware.GetAdminAccess(c)
	if access == nil || !access.IsSuperAdmin {
		authError(c, http.StatusForbidden, "FORBIDDEN")
		return false
	}
	tok := strings.TrimSpace(c.GetHeader("X-UrMail-Step-Up"))
	if tok == "" {
		tok = strings.TrimSpace(c.GetHeader("X-Step-Up-Token"))
	}
	if tok == "" {
		authError(c, http.StatusForbidden, "STEP_UP_REQUIRED")
		return false
	}
	if verifier == nil {
		verifier = NewLocalStepUpVerifier()
	}
	userID, _ := middleware.GetUserID(c)
	if _, err := verifier(WithStepUpUserID(c.Request.Context(), userID), c.Request, tok); err != nil {
		authError(c, http.StatusForbidden, "STEP_UP_INVALID")
		return false
	}
	return true
}

func serviceGrantTenant(c *gin.Context) int64 {
	if tid, ok := middleware.GetTenantID(c); ok && tid > 0 {
		return tid
	}
	return plugin.BuiltinTenantID
}

// Get 返回当前有效授权；没有时 grant 为 null。
func (h *PluginServiceGrantsHandler) Get(c *gin.Context) {
	st := h.store()
	if st == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}
	g, err := st.ActiveGrant(c.Request.Context(), serviceGrantTenant(c), strings.TrimSpace(c.Param("id")))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load service grant"})
		return
	}
	if g == nil {
		c.JSON(http.StatusOK, gin.H{"grant": nil})
		return
	}
	c.JSON(http.StatusOK, gin.H{"grant": viewServiceGrant(g)})
}

// Put 创建或替换授权（仅超级管理员 + Step-Up）。组织级 scope 必须同时在应用已被管理员批准的 scopes 内；
// 范围覆盖整个组织的授权只允许不受域名范围限制的管理员设置。
func (h *PluginServiceGrantsHandler) Put(c *gin.Context) {
	if !h.requireSuperAdminStepUp(c) || !requireAllDomainsScope(c) {
		return
	}
	st := h.store()
	if st == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}
	pluginID := strings.TrimSpace(c.Param("id"))
	var body serviceGrantBody
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := plugin.NewPGStore(h.PlatformPool.Pool).GetPlugin(ctx, pluginID)
	if errors.Is(err, plugin.ErrPluginNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "plugin not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load plugin"})
		return
	}
	for _, s := range body.AllowedScopes {
		if !plugin.IsOrgScope(s) || !slices.Contains(rec.ApprovedScopes, s) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "scope is not an approved organization scope: " + s})
			return
		}
	}
	userID, _ := middleware.GetUserID(c)
	saved, err := st.UpsertGrant(ctx, pluginapi.Grant{
		TenantID: serviceGrantTenant(c), AppID: pluginID, RangeKind: body.RangeKind, DomainIDs: body.DomainIDs,
		DepartmentIDs: body.DepartmentIDs, GroupIDs: body.GroupIDs, AllowedScopes: body.AllowedScopes, ApprovedByUserID: userID,
	})
	if err != nil {
		// Validate 的错误是调用方输入问题；其余视为存储失败。
		if strings.HasPrefix(err.Error(), "pluginapi:") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save service grant"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"grant": viewServiceGrant(&saved)})
}

// Delete 撤销授权（仅超级管理员 + Step-Up），立即对后续访问生效。
func (h *PluginServiceGrantsHandler) Delete(c *gin.Context) {
	if !h.requireSuperAdminStepUp(c) || !requireAllDomainsScope(c) {
		return
	}
	st := h.store()
	if st == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "plugin store unavailable"})
		return
	}
	if err := st.RevokeGrant(c.Request.Context(), serviceGrantTenant(c), strings.TrimSpace(c.Param("id"))); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to revoke service grant"})
		return
	}
	c.Status(http.StatusNoContent)
}
