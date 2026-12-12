package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
)

// MailboxPipelineHandler 是 M4 邮件管线的成员（Webmail）接口：应用规则扩展、规则 CRUD、撰写模板。
// 所有数据严格按会话里的 tenant_id + mailbox_id 取，URL 中的 ID 只用于在本邮箱内定位规则。
type MailboxPipelineHandler struct {
	PlatformPool  *db.Pool
	HostURL       string
	ControlSecret string

	once sync.Once
	svc  *pipeline.Service
}

func (h *MailboxPipelineHandler) service() *pipeline.Service {
	if h == nil {
		return nil
	}
	h.once.Do(func() { h.svc = pipelineRuntimeService(h.PlatformPool, h.HostURL, h.ControlSecret) })
	return h.svc
}

// RegisterMailboxRoutes 挂载到已认证的邮箱路由组。
func (h *MailboxPipelineHandler) RegisterMailboxRoutes(r gin.IRouter) {
	if r == nil {
		return
	}
	r.GET("/pipeline/rule-extensions", h.RuleExtensions)
	r.GET("/pipeline/rules", h.ListRules)
	r.POST("/pipeline/rules", h.SaveRule)
	r.PUT("/pipeline/rules/:id", h.SaveRule)
	r.DELETE("/pipeline/rules/:id", h.DeleteRule)
	r.GET("/pipeline/compose-templates", h.ListTemplates)
	r.POST("/pipeline/compose-templates/render", h.RenderTemplate)
}

func (h *MailboxPipelineHandler) session(c *gin.Context) (*pipeline.Service, int64, int64, string, bool) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return nil, 0, 0, "", false
	}
	svc := h.service()
	if svc == nil {
		pipelineAbort(c, http.StatusServiceUnavailable, "pipeline unavailable")
		return nil, 0, 0, "", false
	}
	return svc, sess.TenantID, sess.MailboxID, sess.Address, true
}

func memberPipelineError(c *gin.Context, err error) {
	status, msg := pipelineStatus(err)
	if errors.Is(err, pipeline.ErrNotAuthorized) {
		// 成员侧不暴露「应用存在但未授权」与「不存在」的差别。
		status, msg = http.StatusNotFound, "not found"
	}
	pipelineAbort(c, status, msg)
}

// RuleExtensions 返回对本邮箱可用的应用规则条件 / 动作（含参数 JSON Schema，前端据此渲染表单）。
func (h *MailboxPipelineHandler) RuleExtensions(c *gin.Context) {
	svc, tenantID, mailboxID, _, ok := h.session(c)
	if !ok {
		return
	}
	ext, err := svc.Extensions(c.Request.Context(), tenantID, mailboxID)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	if ext == nil {
		ext = []pipeline.Extension{}
	}
	c.JSON(http.StatusOK, gin.H{"extensions": ext})
}

// ListRules 返回本邮箱的应用规则。
func (h *MailboxPipelineHandler) ListRules(c *gin.Context) {
	svc, tenantID, mailboxID, _, ok := h.session(c)
	if !ok {
		return
	}
	rules, err := pipeline.RuleStore{S: svc}.List(c.Request.Context(), tenantID, mailboxID)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	if rules == nil {
		rules = []pipeline.Rule{}
	}
	c.JSON(http.StatusOK, gin.H{"rules": rules})
}

// SaveRule 创建 / 更新规则；条件与动作都按当前可用扩展及其参数 Schema 严格校验。
func (h *MailboxPipelineHandler) SaveRule(c *gin.Context) {
	svc, tenantID, mailboxID, _, ok := h.session(c)
	if !ok {
		return
	}
	var in pipeline.Rule
	if err := c.ShouldBindJSON(&in); err != nil {
		pipelineAbort(c, http.StatusBadRequest, "invalid request body")
		return
	}
	in.ID = 0
	if raw := c.Param("id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			pipelineAbort(c, http.StatusBadRequest, "invalid id")
			return
		}
		in.ID = id
	}
	ext, err := svc.Extensions(c.Request.Context(), tenantID, mailboxID)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	checked, err := pipeline.ValidateRule(in, ext)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	saved, err := pipeline.RuleStore{S: svc}.Save(c.Request.Context(), tenantID, mailboxID, checked)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	status := http.StatusOK
	if in.ID == 0 {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"rule": saved})
}

// DeleteRule 删除本邮箱内的规则。
func (h *MailboxPipelineHandler) DeleteRule(c *gin.Context) {
	svc, tenantID, mailboxID, _, ok := h.session(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		pipelineAbort(c, http.StatusBadRequest, "invalid id")
		return
	}
	if err := (pipeline.RuleStore{S: svc}).Delete(c.Request.Context(), tenantID, mailboxID, id); err != nil {
		memberPipelineError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ListTemplates 返回对本邮箱可用的撰写模板（来自已启用 compose.template 阶段的应用）。
func (h *MailboxPipelineHandler) ListTemplates(c *gin.Context) {
	svc, tenantID, mailboxID, _, ok := h.session(c)
	if !ok {
		return
	}
	tpls, err := svc.Templates(c.Request.Context(), tenantID, mailboxID)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	if tpls == nil {
		tpls = []pipeline.Template{}
	}
	c.JSON(http.StatusOK, gin.H{"templates": tpls})
}

type renderTemplateBody struct {
	AppID      string            `json:"app_id"`
	TemplateID string            `json:"template_id"`
	Variables  map[string]string `json:"variables"`
}

// RenderTemplate 渲染模板：返回的主题 / 正文纯文本 / 转义后的 HTML 由前端放入撰写器，不含任何可执行内容。
func (h *MailboxPipelineHandler) RenderTemplate(c *gin.Context) {
	svc, tenantID, mailboxID, address, ok := h.session(c)
	if !ok {
		return
	}
	var body renderTemplateBody
	if err := c.ShouldBindJSON(&body); err != nil || body.AppID == "" || body.TemplateID == "" {
		pipelineAbort(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(body.Variables) > 32 {
		pipelineAbort(c, http.StatusBadRequest, "too many variables")
		return
	}
	out, err := svc.RenderTemplate(c.Request.Context(), tenantID, mailboxID, pipeline.TemplateContext{
		MailboxEmail: address, DisplayName: "", Date: time.Now().UTC().Format("2006-01-02"),
	}, body.AppID, body.TemplateID, body.Variables)
	if err != nil {
		memberPipelineError(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
