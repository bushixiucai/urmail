package handlers

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

// PluginPipelineHandler 是 M4 邮件管线的控制台接口：
//   - 应用「邮件管线」配置面板（阶段启用 / 超时 / 失败策略 / 内容授权 / 统计 / 死信 / 扫描发现）；
//   - 租户管理员的归档导出（发起 / 列表 / 取消 / 受限下载）。
//
// 写入设置与重放死信仅限超级管理员 + Step-Up；归档导出需要 archive:content + Step-Up，
// 且管理员不能受域名范围限制（导出会跨邮箱读取成员邮件正文）。
type PluginPipelineHandler struct {
	PlatformPool *db.Pool
	// StepUpVerifier 校验 Step-Up 令牌；为空时使用本地签发的令牌校验器（测试可注入）。
	StepUpVerifier func(ctx context.Context, r *http.Request, stepUpToken string) (string, error)
	// HostURL / ControlSecret 指向插件宿主；为空时读环境变量（与路由装配一致）。
	HostURL       string
	ControlSecret string

	once sync.Once
	svc  *pipeline.Service
}

func pipelineRuntimeService(pool *db.Pool, hostURL, secret string) *pipeline.Service {
	if pool == nil || pool.Pool == nil {
		return nil
	}
	if hostURL == "" {
		hostURL = os.Getenv("URMAIL_PLUGIN_HOST_URL")
	}
	if secret == "" {
		secret = pluginsecret.HostControl(os.Getenv, nil)
	}
	return pipeline.NewRuntimeService(pool.Pool, pipeline.RuntimeConfig{HostURL: hostURL, ControlSecret: secret})
}

func (h *PluginPipelineHandler) service() *pipeline.Service {
	if h == nil {
		return nil
	}
	h.once.Do(func() { h.svc = pipelineRuntimeService(h.PlatformPool, h.HostURL, h.ControlSecret) })
	return h.svc
}

// RegisterConsoleRoutes 挂载控制台路由。
func (h *PluginPipelineHandler) RegisterConsoleRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/plugins/:id/pipeline", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.Get)
	r.PUT("/plugins/:id/pipeline", middleware.RequirePermission(rbac.PermPluginsWrite), h.Put)
	r.POST("/plugins/:id/pipeline/requeue", middleware.RequirePermission(rbac.PermPluginsWrite), h.Requeue)
	r.GET("/plugins/:id/pipeline/findings", middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite), h.Findings)

	r.GET("/archive-exports", middleware.RequirePermission(rbac.PermArchiveContent), h.ListExports)
	r.GET("/archive-exports/targets", middleware.RequirePermission(rbac.PermArchiveContent), h.ExportTargets)
	r.POST("/archive-exports", middleware.RequirePermission(rbac.PermArchiveContent), h.CreateExport)
	r.DELETE("/archive-exports/:id", middleware.RequirePermission(rbac.PermArchiveContent), h.CancelExport)
	// 下载用 POST：状态变更类请求才会进入平台审计并受 CSRF 保护；产物是受限内容。
	r.POST("/archive-exports/:id/download", middleware.RequirePermission(rbac.PermArchiveContent), h.DownloadExport)
}

type pipelineView struct {
	PluginID       string             `json:"plugin_id"`
	DeclaredStages []string           `json:"declared_stages"`
	Settings       pipeline.Settings  `json:"settings"`
	Stats          pipeline.Stats     `json:"stats"`
	Scopes         pipelineScopeState `json:"scopes"`
}

// pipelineScopeState 告诉控制台哪些阶段 scope 已被批准（未批准的阶段不可启用，避免空转）。
type pipelineScopeState struct {
	ContentApproved bool `json:"content_approved"`
}

func (h *PluginPipelineHandler) load(c *gin.Context) (*pipeline.Service, plugin.PluginRecord, bool) {
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return nil, plugin.PluginRecord{}, false
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rec, err := plugin.NewPGStore(h.PlatformPool.Pool).GetPlugin(ctx, strings.TrimSpace(c.Param("id")))
	if errors.Is(err, plugin.ErrPluginNotFound) {
		pipelineAbort(c, http.StatusNotFound, "plugin not found")
		return nil, rec, false
	}
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to load plugin")
		return nil, rec, false
	}
	return svc, rec, true
}

// Get 返回应用的管线声明、设置与最近 24 小时统计。
func (h *PluginPipelineHandler) Get(c *gin.Context) {
	svc, rec, ok := h.load(c)
	if !ok {
		return
	}
	settings, err := svc.Settings.Get(c.Request.Context(), rec.ID)
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to load pipeline settings")
		return
	}
	stats, err := svc.Tasks.Stats(c.Request.Context(), rec.ID, time.Now().UTC())
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to load pipeline stats")
		return
	}
	declared := pipeline.DeclaredStages(rec.Manifest)
	if declared == nil {
		declared = []string{}
	}
	approved := false
	for _, sc := range rec.ApprovedScopes {
		if sc == "attachment:scan_content" {
			approved = true
		}
	}
	c.JSON(http.StatusOK, pipelineView{PluginID: rec.ID, DeclaredStages: declared, Settings: settings, Stats: stats, Scopes: pipelineScopeState{ContentApproved: approved}})
}

type pipelineSettingsBody struct {
	Stages         []string `json:"stages"`
	TimeoutMS      int      `json:"timeout_ms"`
	ScanFailMode   string   `json:"scan_fail_mode"`
	ContentGranted bool     `json:"content_granted"`
	MaxPerMinute   int      `json:"max_per_minute"`
	DailyBudget    int      `json:"daily_budget"`
}

// Put 保存设置（仅超级管理员 + Step-Up）。阶段必须是清单声明过的，内容授权必须先有被批准的内容 scope。
func (h *PluginPipelineHandler) Put(c *gin.Context) {
	if !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	svc, rec, ok := h.load(c)
	if !ok {
		return
	}
	var body pipelineSettingsBody
	if err := c.ShouldBindJSON(&body); err != nil {
		pipelineAbort(c, http.StatusBadRequest, "invalid request body")
		return
	}
	checked, err := pipeline.ValidateSettings(rec, pipeline.Settings{
		Stages: body.Stages, TimeoutMS: body.TimeoutMS, ScanFailMode: body.ScanFailMode,
		ContentGranted: body.ContentGranted, MaxPerMinute: body.MaxPerMinute, DailyBudget: body.DailyBudget,
	})
	if err != nil {
		status, msg := pipelineStatus(err)
		pipelineAbort(c, status, msg)
		return
	}
	userID, _ := middleware.GetUserID(c)
	checked.UpdatedBy = "admin:" + strconv.FormatInt(userID, 10)
	saved, err := svc.Settings.Put(c.Request.Context(), checked)
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to save pipeline settings")
		return
	}
	middleware.SetPlatformAuditDetail(c, map[string]any{
		"plugin_id": rec.ID, "stages": saved.Stages, "content_granted": saved.ContentGranted, "scan_fail_mode": saved.ScanFailMode,
	})
	c.JSON(http.StatusOK, gin.H{"settings": saved})
}

// Requeue 把应用的死信任务重新排队（仅超级管理员 + Step-Up）。
func (h *PluginPipelineHandler) Requeue(c *gin.Context) {
	if !requirePluginSuperAdminStepUp(c, h.StepUpVerifier) || !requireAllDomainsScope(c) {
		return
	}
	svc, rec, ok := h.load(c)
	if !ok {
		return
	}
	n, err := svc.Tasks.RequeueDead(c.Request.Context(), rec.ID, 1000)
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to requeue")
		return
	}
	middleware.SetPlatformAuditDetail(c, map[string]any{"plugin_id": rec.ID, "requeued": n})
	c.JSON(http.StatusOK, gin.H{"requeued": n})
}

// Findings 返回当前租户内该应用最近的附件扫描发现。
func (h *PluginPipelineHandler) Findings(c *gin.Context) {
	svc, rec, ok := h.load(c)
	if !ok {
		return
	}
	items, err := svc.RecentFindings(c.Request.Context(), serviceGrantTenant(c), rec.ID, 50)
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to load findings")
		return
	}
	c.JSON(http.StatusOK, gin.H{"findings": items})
}

// requireTenantAdminStepUp 是归档导出的门槛：archive:content（由路由保证）+ 不受域名范围限制 + 有效 Step-Up。
func (h *PluginPipelineHandler) requireTenantAdminStepUp(c *gin.Context) bool {
	if !requireAllDomainsScope(c) {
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
	verifier := h.StepUpVerifier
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

func pipelineStatus(err error) (int, string) {
	switch {
	case errors.Is(err, pipeline.ErrNotAuthorized):
		return http.StatusForbidden, "export is not authorized for this app"
	case errors.Is(err, pipeline.ErrNotFound):
		return http.StatusNotFound, "not found"
	case errors.Is(err, pipeline.ErrQuota):
		return http.StatusTooManyRequests, "quota exceeded"
	case errors.Is(err, pipeline.ErrInvalid):
		return http.StatusBadRequest, strings.TrimPrefix(err.Error(), "pipeline: invalid input: ")
	}
	return http.StatusInternalServerError, "internal error"
}

// ExportTargets 列出已启用归档导出阶段的应用及其声明的目标 / 格式，供控制台发起导出时选择。
func (h *PluginPipelineHandler) ExportTargets(c *gin.Context) {
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return
	}
	targets, err := svc.ExportTargets(c.Request.Context())
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to list targets")
		return
	}
	c.JSON(http.StatusOK, gin.H{"targets": targets})
}

// ListExports 返回本租户的导出作业。
func (h *PluginPipelineHandler) ListExports(c *gin.Context) {
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return
	}
	items, err := svc.ListExports(c.Request.Context(), serviceGrantTenant(c))
	if err != nil {
		pipelineAbort(c, http.StatusInternalServerError, "failed to list exports")
		return
	}
	c.JSON(http.StatusOK, gin.H{"exports": items})
}

// CreateExport 发起导出：租户管理员显式授权应用读取所选邮箱的邮件（需 Step-Up，写审计）。
func (h *PluginPipelineHandler) CreateExport(c *gin.Context) {
	if !h.requireTenantAdminStepUp(c) {
		return
	}
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return
	}
	var req pipeline.ExportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		pipelineAbort(c, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID := serviceGrantTenant(c)
	userID, _ := middleware.GetUserID(c)
	exp, err := svc.CreateExport(c.Request.Context(), tenantID, "admin:"+strconv.FormatInt(userID, 10), req)
	if err != nil {
		status, msg := pipelineStatus(err)
		pipelineAbort(c, status, msg)
		return
	}
	middleware.SetPlatformAuditTenant(c, tenantID)
	middleware.SetPlatformAuditDetail(c, map[string]any{
		"export_id": exp.ID, "plugin_id": exp.PluginID, "target": exp.Target, "format": exp.Format,
		"mailbox_count": len(exp.MailboxIDs), "include_attachments": exp.IncludeAttachments, "max_messages": exp.MaxMessages,
	})
	c.JSON(http.StatusAccepted, gin.H{"export": exp})
}

// CancelExport 取消并清除导出产物。
func (h *PluginPipelineHandler) CancelExport(c *gin.Context) {
	if !h.requireTenantAdminStepUp(c) {
		return
	}
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		pipelineAbort(c, http.StatusBadRequest, "invalid id")
		return
	}
	tenantID := serviceGrantTenant(c)
	if err := svc.CancelExport(c.Request.Context(), tenantID, id); err != nil {
		status, msg := pipelineStatus(err)
		pipelineAbort(c, status, msg)
		return
	}
	middleware.SetPlatformAuditTenant(c, tenantID)
	middleware.SetPlatformAuditDetail(c, map[string]any{"export_id": id})
	c.Status(http.StatusNoContent)
}

// DownloadExport 返回导出产物：强制 attachment + octet-stream + nosniff，不信任应用给的类型 / 文件名。
func (h *PluginPipelineHandler) DownloadExport(c *gin.Context) {
	if !h.requireTenantAdminStepUp(c) {
		return
	}
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		pipelineAbort(c, http.StatusBadRequest, "invalid id")
		return
	}
	tenantID := serviceGrantTenant(c)
	name, data, err := svc.Download(c.Request.Context(), tenantID, id)
	if err != nil {
		status, msg := pipelineStatus(err)
		pipelineAbort(c, status, msg)
		return
	}
	middleware.SetPlatformAuditTenant(c, tenantID)
	middleware.SetPlatformAuditDetail(c, map[string]any{"export_id": id, "bytes": len(data)})
	c.Header("Content-Disposition", `attachment; filename="`+safeDownloadName(name)+`"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/octet-stream", data)
}

func safeDownloadName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '/' {
			return '_'
		}
		return r
	}, name)
	if name == "" {
		return "export.bin"
	}
	return name
}

// pipelineAbort 以统一的错误信封返回（前端据 error.code 翻译；details 只放给操作者看的非敏感说明）。
func pipelineAbort(c *gin.Context, status int, detail string) {
	code := "PIPELINE_INTERNAL"
	switch status {
	case http.StatusBadRequest:
		code = "PIPELINE_INVALID"
	case http.StatusForbidden:
		code = "PIPELINE_NOT_AUTHORIZED"
	case http.StatusNotFound:
		code = "PIPELINE_NOT_FOUND"
	case http.StatusTooManyRequests:
		code = "PIPELINE_QUOTA"
	case http.StatusServiceUnavailable:
		code = "PIPELINE_UNAVAILABLE"
	}
	body := gin.H{"code": code, "message": "error." + code}
	if status == http.StatusBadRequest && detail != "" {
		body["details"] = detail
	}
	c.AbortWithStatusJSON(status, gin.H{"error": body})
}
