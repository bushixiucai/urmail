package handlers

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// PluginCollectionsAdminHandler 是控制台「应用 → 集合」管理面（M1-E，EX-12 / EX-22）：
//   - 集合清单、记录数 / 字节数、配额与覆盖值、状态（active / readonly / retired）；
//   - 配额覆盖（超管 + Step-Up）；
//   - 显式清除（超管 + Step-Up + confirm=<应用 ID>，写审计）。
//
// 全部响应只含计数、状态与配额，不含任何记录内容；审计只记应用 ID、集合名与计数。
type PluginCollectionsAdminHandler struct {
	PlatformPool *db.Pool
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器（测试可注入）。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
	// Service 可注入（测试）；为空时由 PlatformPool 构造。
	Service *collectionsvc.Service
}

const (
	// 配额覆盖的合理上限：防止误填天文数字使配额形同虚设；0 表示恢复声明值。
	maxQuotaOverrideRecords int64 = 1_000_000_000
	maxQuotaOverrideBytes   int64 = 1 << 40 // 1 TiB
)

var (
	collectionAppIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)
	collectionNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// RegisterConsoleRoutes 挂载 /plugins/:id/collections*。
//
// 读取沿用 plugins:read / plugins:write；写入与清除路由在处理器内再强制「超级管理员 + Step-Up」，
// 并要求不受域名范围限制（与服务主体授权一致）。
func (h *PluginCollectionsAdminHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/plugins/:id/collections", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.List)
	r.PUT("/plugins/:id/collections/:name/quota", middleware.RequirePermission(rbac.PermPluginsWrite), h.PutQuota)
	r.DELETE("/plugins/:id/collections/:name/data", middleware.RequirePermission(rbac.PermPluginsWrite), h.PurgeCollection)
	r.DELETE("/plugins/:id/data", middleware.RequirePermission(rbac.PermPluginsWrite), h.PurgeApp)
}

func (h *PluginCollectionsAdminHandler) svc() *collectionsvc.Service {
	if h == nil {
		return nil
	}
	if h.Service != nil {
		return h.Service
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		return nil
	}
	return collectionsvc.NewService(h.PlatformPool.Pool)
}

// collectionsAdminError 把集合领域错误映射为统一的控制台错误体（message 为 i18n key）。
func collectionsAdminError(c *gin.Context, err error) {
	var ce *dc.Error
	if errors.As(err, &ce) && ce != nil {
		switch ce.Code {
		case dc.CodeCollectionNotFound:
			authError(c, http.StatusNotFound, "COLLECTION_NOT_FOUND")
		case dc.CodeInvalidRequest:
			authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		case dc.CodeForbidden:
			authError(c, http.StatusForbidden, "FORBIDDEN")
		default:
			authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		}
		return
	}
	authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
}

// resolveApp 校验路径参数并确认应用「存在或仍保留集合数据」；返回插件记录（卸载后为 nil）。
// 失败时已写入响应并返回 ok=false。
func (h *PluginCollectionsAdminHandler) resolveApp(c *gin.Context, svc *collectionsvc.Service) (appID string, rec *plugin.PluginRecord, cols []collectionsvc.AdminCollection, ok bool) {
	appID = strings.TrimSpace(c.Param("id"))
	if !collectionAppIDPattern.MatchString(appID) {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return "", nil, nil, false
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	got, err := plugin.NewPGStore(h.PlatformPool.Pool).GetPlugin(ctx, appID)
	switch {
	case err == nil:
		rec = &got
	case errors.Is(err, plugin.ErrPluginNotFound):
		rec = nil
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
		return "", nil, nil, false
	}
	cols, err = svc.ListAdmin(ctx, serviceGrantTenant(c), appID)
	if err != nil {
		collectionsAdminError(c, err)
		return "", nil, nil, false
	}
	if rec == nil && len(cols) == 0 {
		authError(c, http.StatusNotFound, "PLUGIN_NOT_FOUND")
		return "", nil, nil, false
	}
	return appID, rec, cols, true
}

// List 返回应用的集合清单（只读，plugins:read 即可）。
//
// 响应：{"plugin_id","installed","collections":[{name,status,record_count,byte_count,max_records,max_bytes,
// declared_max_records,declared_max_bytes,quota_overridden,...}],"totals":{collections,record_count,byte_count}}。
func (h *PluginCollectionsAdminHandler) List(c *gin.Context) {
	svc := h.svc()
	if svc == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	appID, rec, cols, ok := h.resolveApp(c, svc)
	if !ok {
		return
	}
	var records, bytes int64
	for _, col := range cols {
		records += col.RecordCount
		bytes += col.ByteCount
	}
	c.JSON(http.StatusOK, gin.H{
		"plugin_id":   appID,
		"installed":   rec != nil,
		"collections": cols,
		"totals":      gin.H{"collections": len(cols), "record_count": records, "byte_count": bytes},
	})
}

type collectionQuotaBody struct {
	// 0 表示恢复清单声明值；两个字段都必须显式给出，避免部分更新意外重置另一项。
	MaxRecords *int64 `json:"max_records"`
	MaxBytes   *int64 `json:"max_bytes"`
}

// PutQuota 覆盖集合的生效配额（超管 + Step-Up）。已有数据超出新配额时不会被删除，只是后续写入被拒。
func (h *PluginCollectionsAdminHandler) PutQuota(c *gin.Context) {
	if !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	svc := h.svc()
	if svc == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	name := strings.TrimSpace(c.Param("name"))
	if !collectionNamePattern.MatchString(name) {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	var body collectionQuotaBody
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
	if err := c.ShouldBindJSON(&body); err != nil || body.MaxRecords == nil || body.MaxBytes == nil ||
		*body.MaxRecords < 0 || *body.MaxBytes < 0 ||
		*body.MaxRecords > maxQuotaOverrideRecords || *body.MaxBytes > maxQuotaOverrideBytes {
		authError(c, http.StatusBadRequest, "COLLECTION_QUOTA_INVALID")
		return
	}
	appID := strings.TrimSpace(c.Param("id"))
	if !collectionAppIDPattern.MatchString(appID) {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	tenantID := serviceGrantTenant(c)
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	if err := svc.SetQuotaOverride(ctx, tenantID, appID, name, *body.MaxRecords, *body.MaxBytes); err != nil {
		collectionsAdminError(c, err)
		return
	}
	actor, _ := middleware.GetUserID(c)
	recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, tenantID, actor, "plugin.collection.quota_override", "plugin", appID, gin.H{
		"outcome": "succeeded", "collection": name, "max_records": *body.MaxRecords, "max_bytes": *body.MaxBytes,
	})
	cols, err := svc.ListAdmin(ctx, tenantID, appID)
	if err != nil {
		collectionsAdminError(c, err)
		return
	}
	for _, col := range cols {
		if col.Name == name {
			c.JSON(http.StatusOK, gin.H{"collection": col})
			return
		}
	}
	authError(c, http.StatusNotFound, "COLLECTION_NOT_FOUND")
}

// confirmPurge 校验二次确认参数：必须带 confirm=<应用 ID>，且与路径中的应用 ID 完全一致。
func confirmPurge(c *gin.Context, appID string) bool {
	if strings.TrimSpace(c.Query("confirm")) != appID {
		authError(c, http.StatusBadRequest, "COLLECTION_CONFIRM_MISMATCH")
		return false
	}
	return true
}

// purgeAuth 在通过超管 + Step-Up 校验后构造服务层所需的授权证明。
func purgeAuth(c *gin.Context) collectionsvc.PurgeAuthorization {
	actor, _ := middleware.GetUserID(c)
	return collectionsvc.PurgeAuthorization{ActorUserID: actor, SuperAdmin: true, StepUpVerified: true}
}

// PurgeCollection 清除单个集合的定义与全部数据（超管 + Step-Up + confirm=<应用 ID>）。
// 已启用的应用拒绝清除（409），须先停用或卸载。
func (h *PluginCollectionsAdminHandler) PurgeCollection(c *gin.Context) {
	h.purge(c, true)
}

// PurgeApp 清除应用的全部集合数据（超管 + Step-Up + confirm=<应用 ID>）。
func (h *PluginCollectionsAdminHandler) PurgeApp(c *gin.Context) {
	h.purge(c, false)
}

func (h *PluginCollectionsAdminHandler) purge(c *gin.Context, single bool) {
	if !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	svc := h.svc()
	if svc == nil || h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
		return
	}
	appID := strings.TrimSpace(c.Param("id"))
	if !collectionAppIDPattern.MatchString(appID) {
		authError(c, http.StatusBadRequest, "INVALID_REQUEST")
		return
	}
	name := ""
	if single {
		name = strings.TrimSpace(c.Param("name"))
		if !collectionNamePattern.MatchString(name) {
			authError(c, http.StatusBadRequest, "INVALID_REQUEST")
			return
		}
	}
	if !confirmPurge(c, appID) {
		return
	}
	_, rec, cols, ok := h.resolveApp(c, svc)
	if !ok {
		return
	}
	if rec != nil && rec.Enabled {
		// 清除会删除集合定义；已启用的应用此后将找不到自己的集合，因此要求先停用 / 卸载。
		authError(c, http.StatusConflict, "COLLECTION_APP_ENABLED")
		return
	}
	if single {
		found := false
		for _, col := range cols {
			found = found || col.Name == name
		}
		if !found {
			authError(c, http.StatusNotFound, "COLLECTION_NOT_FOUND")
			return
		}
	}
	tenantID := serviceGrantTenant(c)
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	var (
		res *collectionsvc.PurgeResult
		err error
	)
	if single {
		res, err = svc.PurgeCollection(ctx, purgeAuth(c), tenantID, appID, name)
	} else {
		res, err = svc.PurgeApp(ctx, purgeAuth(c), tenantID, appID)
	}
	action, detail := "plugin.data.purge", gin.H{"outcome": "succeeded"}
	if single {
		action, detail = "plugin.collection.purge", gin.H{"outcome": "succeeded", "collection": name}
	}
	actor, _ := middleware.GetUserID(c)
	if err != nil {
		detail["outcome"] = "failed"
		recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, tenantID, actor, action, "plugin", appID, detail)
		collectionsAdminError(c, err)
		return
	}
	detail["collections"], detail["records"] = res.Collections, res.Records
	recordPlatformAudit(c.Request.Context(), h.PlatformPool, c, tenantID, actor, action, "plugin", appID, detail)
	c.JSON(http.StatusOK, gin.H{"plugin_id": appID, "purged": res})
}
