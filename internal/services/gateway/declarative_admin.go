package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/catalog"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// 声明式应用（kind:"plugin"、runtime:"declarative"，ID 恒为 local.<slug>）的管理员接口（M2-B，EX-30）。
//
// 它们与 .urplug 轨道的 /plugins/* 并行存在、互不借用：通用的 enable / approve / restore / rollback 对 local.*
// 一律拒绝（plugin.ErrDeclarativeManaged），因此批准与启用只能走这里、且必须带摘要。
//
// 权限矩阵：
//
//	预览（dry-run） / 导出 / 列表 / 详情 / 版本    管理员 + plugins:read（预览需要 plugins:write）
//	导入（落库，未批准、不生效）                    超级管理员 + plugins:write
//	批准 / 启用 / 回滚 / 卸载                       超级管理员 + plugins:write + Step-Up
//	停用                                          管理员 + plugins:write
//
// 物理删除数据不在这里：沿用 M1-E 的 DELETE /plugins/:id/data?confirm=<id>（超管 + Step-Up + 确认）。
// 响应永远不含集合记录内容；审计只记应用 ID、版本与摘要。

// maxDeclarativeRequestBytes 在清单上限之外留出信封开销。
const maxDeclarativeRequestBytes = plugin.MaxDeclarativeManifestBytes + 8<<10

// registerDeclarativeAppRoutes 在 /api/open/v1 的已认证路由组上挂载声明式应用接口。
func registerDeclarativeAppRoutes(authed *gin.RouterGroup, deps *OpenAPIDeps) {
	// 预览：只解析与评估，不写任何数据。无效清单返回 200 + valid=false + issues，便于控制台逐条展示。
	authed.POST("/declarative-apps/preview", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:write") {
			writeForbidden(c)
			return
		}
		raw, _, ok := readDeclarativeBody(c, deps)
		if !ok {
			return
		}
		prev, err := deps.Plugins.PreviewDeclarative(c.Request.Context(), raw)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"preview": prev})
	})

	authed.POST("/declarative-apps", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		raw, digest, ok := readDeclarativeBody(c, deps)
		if !ok {
			return
		}
		if strings.TrimSpace(digest) == "" {
			problem.Write(c, problem.BadRequest("DIGEST_REQUIRED", "Bad Request", "digest from the preview is required"))
			return
		}
		res, err := deps.Plugins.ImportDeclarative(c.Request.Context(), raw, digest)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		auditDeclarative(c, deps, p, "declarative_import", res.Plugin.ID, res.Package.Digest, "")
		status := http.StatusCreated
		if res.Unchanged {
			status = http.StatusOK
		}
		c.JSON(status, gin.H{"plugin": res.Plugin, "package": declarativePackageView(res.Package), "staged": res.Staged, "unchanged": res.Unchanged})
	})

	authed.GET("/declarative-apps", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:read") {
			writeForbidden(c)
			return
		}
		if !declarativeAvailable(c, deps) {
			return
		}
		items, err := deps.Plugins.ListDeclarative(c.Request.Context())
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"apps": items})
	})

	authed.GET("/declarative-apps/:id", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:read") {
			writeForbidden(c)
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		rec, err := deps.Plugins.GetDeclarative(c.Request.Context(), id)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		out := gin.H{"plugin": rec, "unsigned": true}
		// 待批准的版本（有暂存版本取暂存版本，否则是尚未批准的当前版本）：给出其版本号、摘要与它所请求的全部权限，
		// 管理员据此审阅并批准（批准必须回传该摘要）。plugin.manifest 在暂存期间仍是正在运行的旧版本，
		// 所以审阅内容必须取自 pending_permissions，而不是 plugin.manifest。
		if pm, pendingDigest, perr := deps.Plugins.PendingDeclarativeManifest(c.Request.Context(), id); perr == nil {
			out["pending_digest"] = pendingDigest
			out["pending_version"] = pm.Version
			out["pending_permissions"] = pm.PermissionSnapshot()
		}
		c.JSON(http.StatusOK, out)
	})

	authed.POST("/declarative-apps/:id/approve", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		authMethod, ok := requireStepUp(c, deps)
		if !ok {
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		var req struct {
			Digest string `json:"digest"`
		}
		if !decodeStrict(c, &req, 4<<10) {
			return
		}
		rec, err := deps.Plugins.ApproveDeclarative(c.Request.Context(), id, strings.TrimSpace(req.Digest))
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		auditDeclarative(c, deps, p, "declarative_approve", rec.ID, req.Digest, authMethod)
		c.JSON(http.StatusOK, gin.H{"plugin": rec})
	})

	authed.POST("/declarative-apps/:id/enable", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		authMethod, ok := requireStepUp(c, deps)
		if !ok {
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		rec, err := deps.Plugins.EnableDeclarative(c.Request.Context(), id)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		auditDeclarative(c, deps, p, "declarative_enable", rec.ID, rec.ImageDigest, authMethod)
		c.JSON(http.StatusOK, gin.H{"plugin": rec})
	})

	authed.POST("/declarative-apps/:id/disable", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:write") {
			writeForbidden(c)
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		rec, err := deps.Plugins.DisableDeclarative(c.Request.Context(), id)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		auditDeclarative(c, deps, p, "declarative_disable", rec.ID, rec.ImageDigest, "")
		c.JSON(http.StatusOK, gin.H{"plugin": rec})
	})

	authed.GET("/declarative-apps/:id/versions", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:read") {
			writeForbidden(c)
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		versions, err := deps.Plugins.DeclarativeVersions(c.Request.Context(), id)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"versions": versions})
	})

	authed.POST("/declarative-apps/:id/rollback", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		authMethod, ok := requireStepUp(c, deps)
		if !ok {
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		var req struct {
			Version string `json:"version"`
		}
		if !decodeStrict(c, &req, 4<<10) {
			return
		}
		if strings.TrimSpace(req.Version) == "" {
			problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "version is required"))
			return
		}
		rec, err := deps.Plugins.RollbackDeclarative(c.Request.Context(), id, strings.TrimSpace(req.Version))
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		auditDeclarative(c, deps, p, "declarative_rollback", rec.ID, rec.ActiveVersion, authMethod)
		c.JSON(http.StatusOK, gin.H{"plugin": rec})
	})

	// 卸载：保留集合数据、版本历史与配置（EX-22）。物理删除走 DELETE /plugins/:id/data（M1-E）。
	authed.DELETE("/declarative-apps/:id", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !requirePluginSuperAdmin(c, p) {
			return
		}
		authMethod, ok := requireStepUp(c, deps)
		if !ok {
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		if err := deps.Plugins.UninstallDeclarative(c.Request.Context(), id); err != nil {
			writeDeclarativeError(c, err)
			return
		}
		auditDeclarative(c, deps, p, "declarative_uninstall", id, "", authMethod)
		c.JSON(http.StatusOK, gin.H{"plugin_id": id, "uninstalled": true, "data_kept": true})
	})

	authed.GET("/declarative-apps/:id/export", func(c *gin.Context) {
		p, _ := principal.FromContext(c.Request.Context())
		if !isAdminRole(p) || !p.HasScope("plugins:read") {
			writeForbidden(c)
			return
		}
		id, ok := declarativeID(c, deps)
		if !ok {
			return
		}
		raw, version, digest, err := deps.Plugins.ExportDeclarative(c.Request.Context(), id)
		if err != nil {
			writeDeclarativeError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"plugin_id": id, "version": version, "digest": digest, "manifest": json.RawMessage(raw)})
	})
}

func declarativeAvailable(c *gin.Context, deps *OpenAPIDeps) bool {
	if deps == nil || deps.Plugins == nil {
		problem.Write(c, problem.New(http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Service Unavailable", "plugin service is not configured"))
		return false
	}
	return true
}

// declarativeID 校验路径参数必须是 local.<slug>；其他 ID 在这里就被拒绝，不会进入服务层。
func declarativeID(c *gin.Context, deps *OpenAPIDeps) (string, bool) {
	if !declarativeAvailable(c, deps) {
		return "", false
	}
	id := strings.TrimSpace(c.Param("id"))
	if !plugin.IsValidLocalAppID(id) {
		problem.Write(c, problem.BadRequest("INVALID_ID", "Bad Request", "declarative app id must be local.<slug>"))
		return "", false
	}
	return id, true
}

// readDeclarativeBody 读取 {"manifest": <对象>, "digest": "..."}；清单以原始字节交给服务层严格解析。
func readDeclarativeBody(c *gin.Context, deps *OpenAPIDeps) (manifest []byte, digest string, ok bool) {
	if !declarativeAvailable(c, deps) {
		return nil, "", false
	}
	var req struct {
		Manifest json.RawMessage `json:"manifest"`
		Digest   string          `json:"digest"`
	}
	if !decodeStrict(c, &req, maxDeclarativeRequestBytes) {
		return nil, "", false
	}
	trimmed := strings.TrimSpace(string(req.Manifest))
	if trimmed == "" || trimmed == "null" || trimmed[0] != '{' {
		problem.Write(c, problem.BadRequest("MANIFEST_REQUIRED", "Bad Request", "manifest must be a JSON object"))
		return nil, "", false
	}
	return req.Manifest, strings.TrimSpace(req.Digest), true
}

// decodeStrict 以大小上限与「未知字段即错」解码请求体。
func decodeStrict(c *gin.Context, dst any, limit int64) bool {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
	if err != nil || int64(len(body)) > limit {
		problem.Write(c, problem.New(http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "Request Entity Too Large", "request body is too large"))
		return false
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "request body is not valid"))
		return false
	}
	if dec.More() {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "request body has trailing data"))
		return false
	}
	return true
}

func auditDeclarative(c *gin.Context, deps *OpenAPIDeps, p principal.Principal, action, pluginID, digest, authMethod string) {
	if deps.PluginAuditor != nil {
		deps.PluginAuditor.LogPluginAction(c.Request.Context(), p.UserID, p.TenantID, action, pluginID, digest, authMethod, "")
	}
}

// declarativePackageView 只返回包的元数据（不回传存储的清单字节）。
func declarativePackageView(p plugin.PackageRecord) gin.H {
	return gin.H{"plugin_id": p.PluginID, "version": p.Version, "digest": p.Digest, "installed_at": p.InstalledAt}
}

// writeDeclarativeError 把声明式轨道的错误映射为 problem 响应；其余交给通用映射。
func writeDeclarativeError(c *gin.Context, err error) {
	var verr *plugin.DeclarativeValidationError
	switch {
	case errors.As(err, &verr):
		problem.Write(c, problem.New(http.StatusUnprocessableEntity, "DECLARATIVE_INVALID", "Unprocessable Entity", "declarative manifest is invalid").
			WithI18n("plugin.declarative.invalid", map[string]any{"issues": verr.Issues}))
	case errors.Is(err, plugin.ErrDeclarativeIDConflict):
		problem.Write(c, problem.Conflict("DECLARATIVE_ID_CONFLICT", "Conflict", err.Error()))
	case errors.Is(err, plugin.ErrDeclarativeDigestMismatch):
		problem.Write(c, problem.Conflict("DIGEST_MISMATCH", "Conflict", err.Error()))
	case errors.Is(err, plugin.ErrDeclarativeApprovalRequired):
		problem.Write(c, problem.Conflict("APPROVAL_REQUIRED", "Conflict", err.Error()))
	case errors.Is(err, plugin.ErrNotDeclarative):
		problem.Write(c, problem.NotFound("NOT_FOUND", "Not Found", err.Error()))
	default:
		writeDomainError(c, err)
	}
}

// catalogAppIDConflict 报告 appID 是否被已同步的 Catalog 索引占用（声明式应用不得与 Catalog 应用同名）。
func catalogAppIDConflict(svc *catalog.Service) plugin.AppIDConflictChecker {
	return func(ctx context.Context, appID string) (string, error) {
		if svc == nil {
			return "", nil
		}
		sources, err := svc.ListSources(ctx)
		if err != nil {
			return "", err
		}
		for _, src := range sources {
			if len(src.CachedIndex) == 0 {
				continue
			}
			var idx catalog.Index
			if json.Unmarshal(src.CachedIndex, &idx) != nil {
				continue
			}
			for _, item := range append(append([]catalog.CatalogItem{}, idx.Plugins...), idx.Themes...) {
				if strings.EqualFold(strings.TrimSpace(item.ID), appID) {
					return "catalog source " + src.Name + " already publishes " + appID, nil
				}
			}
		}
		return "", nil
	}
}
