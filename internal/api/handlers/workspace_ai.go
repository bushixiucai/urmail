package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/aitask"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// WorkspaceAIHandler serves member AI actions and administrator policies.
type WorkspaceAIHandler struct{ Platform *WorkspacePlatformHandler }

// RegisterMemberRoutes registers authenticated mailbox endpoints.
func (h *WorkspaceAIHandler) RegisterMemberRoutes(r gin.IRouter) {
	r.GET("/workspace/ai/tasks", h.Available)
	r.POST("/workspace/ai/tasks/:task", h.Run)
	r.PUT("/workspace/ai/consents/:app", h.Consent)
	r.POST("/workspace/ai/summaries", h.Summaries)
	r.PUT("/workspace/ai/summaries/:id/default", h.SelectSummary)
	r.DELETE("/workspace/ai/summaries/:id", h.DeleteSummary)
	r.GET("/workspace/ai/usage", h.Usage)
}

// RegisterAdminRoutes registers protected administrator endpoints.
func (h *WorkspaceAIHandler) RegisterAdminRoutes(r gin.IRouter) {
	read := middleware.RequirePermission(rbac.PermPluginsRead, rbac.PermPluginsWrite)
	write := middleware.RequirePermission(rbac.PermPluginsWrite)
	r.GET("/workspace/ai/policy", read, h.GetPolicies)
	r.GET("/workspace/ai/scope/:task", read, h.Scope)
	r.PUT("/workspace/ai/scope/:task", write, h.Scope)
	r.PUT("/workspace/ai/policy/:task", write, h.SetPolicy)
	r.GET("/workspace/ai/budgets/:mailbox", read, h.GetBudget)
	r.PUT("/workspace/ai/budgets/:mailbox", write, h.Budget)
	r.GET("/workspace/ai/audit/:mailbox", read, h.Audit)
}

var aiTypes = []string{aitask.Summary, aitask.Translate, aitask.Improve, aitask.Draft, aitask.Classify, aitask.Risk}

func aiError(c *gin.Context, e error) {
	if c.Writer.Written() {
		return
	}
	switch {
	case errors.Is(e, aitask.ErrInvalid):
		authError(c, 400, "INVALID_PARAMS")
	case errors.Is(e, pgx.ErrNoRows), errors.Is(e, aitask.ErrDeleted):
		authError(c, 404, "NOT_FOUND")
	case errors.Is(e, aitask.ErrDenied):
		authError(c, 403, "FORBIDDEN")
	case errors.Is(e, aitask.ErrConsent):
		authError(c, 403, "AI_CLOUD_CONSENT_REQUIRED")
	case errors.Is(e, aitask.ErrBudgetImport):
		authError(c, 503, "AI_BUDGET_IMPORT_REQUIRED")
	case errors.Is(e, aitask.ErrBudget):
		authError(c, 429, "AI_QUOTA_EXCEEDED")
	case errors.Is(e, aitask.ErrDisabled):
		authError(c, 404, "AI_UNAVAILABLE")
	case errors.Is(e, aitask.ErrConflict):
		authError(c, 409, "CONFLICT")
	case errors.Is(e, aitask.ErrReadOnly):
		authError(c, 409, "AI_SUMMARY_DELETED")
	default:
		authError(c, 503, "AI_UNAVAILABLE")
	}
}

func aiBody(c *gin.Context, out any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
	if err := c.ShouldBindJSON(out); err != nil {
		aiError(c, aitask.ErrInvalid)
		return false
	}
	return true
}
func (h *WorkspaceAIHandler) ready(c *gin.Context) bool {
	if h == nil || h.Platform == nil || h.Platform.PlatformPool == nil || h.Platform.PlatformPool.Pool == nil {
		aiError(c, aitask.ErrProvider)
		return false
	}
	return true
}
func (h *WorkspaceAIHandler) member(c *gin.Context) (aitask.Owner, bool) {
	s, ok := requireWorkspaceMailboxSession(c)
	if !ok || !h.ready(c) {
		return aitask.Owner{}, false
	}
	return aitask.Owner{TenantID: s.TenantID, MailboxID: s.MailboxID}, true
}
func (h *WorkspaceAIHandler) service() *aitask.Service {
	return aitask.NewMailboxService(h.Platform.PlatformPool, aitask.HostProvider{Client: h.Platform.Provider}, h.Platform.access())
}

type aiMessageRef struct {
	Folder      string `json:"folder"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uid_validity"`
}

func (h *WorkspaceAIHandler) readSource(c *gin.Context, r aiMessageRef) (*aitask.Message, aitask.Input, error) {
	if h.Platform.Native == nil || r.UID == 0 || r.UIDValidity == 0 || r.Folder == "" || len(r.Folder) > 1024 || strings.ContainsAny(r.Folder, "\r\n\x00") {
		return nil, aitask.Input{}, aitask.ErrInvalid
	}
	cli, session, ok := h.Platform.Native.dialIMAP(c)
	if !ok {
		return nil, aitask.Input{}, aitask.ErrDenied
	}
	defer cli.Close() //nolint:errcheck
	ref := aitask.NativeMessage(r.Folder, r.UID, r.UIDValidity)
	msg, err := cli.GetMessage(c.Request.Context(), r.Folder, r.UID)
	if errors.Is(err, webmail.ErrMessageNotFound) || (err == nil && msg.UIDValidity != r.UIDValidity) {
		e := h.service().PurgeMessage(c.Request.Context(), aitask.Owner{TenantID: session.TenantID, MailboxID: session.MailboxID}, ref)
		if e != nil {
			return nil, aitask.Input{}, e
		}
		return nil, aitask.Input{}, aitask.ErrDeleted
	}
	if err != nil {
		return nil, aitask.Input{}, err
	}
	input := aitask.Input{Body: msg.Text, Subject: msg.Subject}
	if input.Body == "" {
		input.Body = msg.HTML
	}
	if len(msg.From) > 0 {
		input.From = msg.From[0].Email
	}
	return &ref, input, nil
}

// Run executes a task on authorized mailbox content.
func (h *WorkspaceAIHandler) Run(c *gin.Context) {
	if _, ok := requireWorkspaceMailboxSession(c); !ok {
		return
	}
	if h.Platform != nil && h.Platform.externalRecovery(c) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	who, ok := h.member(c)
	if !ok {
		return
	}
	body := struct {
		Message        *aiMessageRef `json:"message"`
		Draft          string        `json:"draft"`
		Instruction    string        `json:"instruction"`
		TargetLanguage string        `json:"target_language"`
		Regenerate     bool          `json:"regenerate"`
		RequestID      string        `json:"request_id"`
	}{}
	if !aiBody(c, &body) {
		return
	}
	req := aitask.RunRequest{Owner: who, Task: c.Param("task"), RequestID: body.RequestID, Regenerate: body.Regenerate}
	if body.Message != nil {
		var err error
		req.Message, req.Input, err = h.readSource(c, *body.Message)
		if err != nil {
			aiError(c, err)
			return
		}
	}
	if req.Message == nil && req.Task != aitask.Improve && req.Task != aitask.Draft {
		aiError(c, aitask.ErrInvalid)
		return
	}
	req.Input.Draft, req.Input.Instruction, req.Input.TargetLanguage = body.Draft, body.Instruction, body.TargetLanguage
	out, err := h.service().Run(platformRequestContext(c), req)
	if err != nil && out.Status != "uncertain" {
		aiError(c, err)
		return
	}
	if out.Status == "completed" && req.Task == aitask.Risk && body.Message != nil && h.Platform.Native != nil {
		h.Platform.Native.RenderCache.InvalidateMessage(who.MailboxID, body.Message.Folder, body.Message.UID, body.Message.UIDValidity)
	}
	status := http.StatusOK
	if out.Status == "reserved" || out.Status == "uncertain" {
		status = http.StatusAccepted
	}
	c.JSON(status, out)
}

// Available lists the tasks available to the current mailbox.
func (h *WorkspaceAIHandler) Available(c *gin.Context) {
	if _, ok := requireWorkspaceMailboxSession(c); !ok {
		return
	}
	if h.Platform != nil && h.Platform.externalRecovery(c) {
		c.JSON(http.StatusOK, gin.H{"tasks": []gin.H{}})
		return
	}
	who, ok := h.member(c)
	if !ok {
		return
	}
	ctx := platformRequestContext(c)
	svc := h.service()
	items := []gin.H{}
	for _, task := range aiTypes {
		app, err := svc.DefaultProvider(ctx, task)
		if errors.Is(err, aitask.ErrDisabled) {
			continue
		}
		if err != nil {
			aiError(c, err)
			return
		}
		access := h.Platform.access()
		active, err := access.IsEnabled(ctx, plugin.AppAITask, task, who.TenantID, who.MailboxID)
		if err != nil {
			aiError(c, err)
			return
		}
		if !active {
			continue
		}
		active, err = access.IsEnabled(ctx, plugin.AppPlugin, app, who.TenantID, who.MailboxID)
		if err != nil {
			aiError(c, err)
			return
		}
		if !active {
			continue
		}
		grant, err := access.HasDelegatedScopes(ctx, who.TenantID, who.MailboxID, app, []string{"mail:read"})
		if err != nil {
			aiError(c, err)
			return
		}
		consent, err := svc.GetCloudConsent(ctx, who, app)
		if err != nil {
			aiError(c, err)
			return
		}
		items = append(items, gin.H{"task": task, "app": app, "delegated": grant, "cloud_consent": consent})
	}
	c.JSON(200, gin.H{"tasks": items})
}

// Consent records the mailbox decision for one application.
func (h *WorkspaceAIHandler) Consent(c *gin.Context) {
	who, ok := h.member(c)
	if !ok {
		return
	}
	var body struct {
		Granted *bool `json:"granted"`
	}
	if !aiBody(c, &body) {
		return
	}
	if body.Granted == nil {
		aiError(c, aitask.ErrInvalid)
		return
	}
	ctx := platformRequestContext(c)
	if *body.Granted {
		ok, err := h.Platform.access().IsEnabled(ctx, plugin.AppPlugin, c.Param("app"), who.TenantID, who.MailboxID)
		if err != nil {
			aiError(c, err)
			return
		}
		if !ok {
			aiError(c, aitask.ErrDenied)
			return
		}
	}
	if err := h.service().SetCloudConsent(ctx, who, c.Param("app"), *body.Granted); err != nil {
		aiError(c, err)
		return
	}
	c.Status(204)
}
func (h *WorkspaceAIHandler) summarySource(c *gin.Context) (aitask.Owner, *aitask.Message, bool) {
	who, ok := h.member(c)
	if !ok {
		return who, nil, false
	}
	var body aiMessageRef
	if !aiBody(c, &body) {
		return who, nil, false
	}
	msg, _, err := h.readSource(c, body)
	if err != nil {
		aiError(c, err)
		return who, nil, false
	}
	return who, msg, true
}

// Summaries lists saved versions for a verified message.
func (h *WorkspaceAIHandler) Summaries(c *gin.Context) {
	who, msg, ok := h.summarySource(c)
	if !ok {
		return
	}
	rows, err := h.service().Summaries(platformRequestContext(c), who, *msg)
	if err != nil {
		aiError(c, err)
		return
	}
	list := make([]gin.H, 0, len(rows))
	for _, v := range rows {
		list = append(list, gin.H{"operation_id": v.OperationID, "result": json.RawMessage(v.Result), "is_default": v.IsDefault, "created_at": v.CreatedAt})
	}
	c.JSON(200, gin.H{"summaries": list})
}

// SelectSummary changes the default version of a message summary.
func (h *WorkspaceAIHandler) SelectSummary(c *gin.Context) {
	who, msg, ok := h.summarySource(c)
	if !ok {
		return
	}
	if err := h.service().SetDefaultSummary(platformRequestContext(c), who, *msg, c.Param("id")); err != nil {
		aiError(c, err)
		return
	}
	c.Status(204)
}

// DeleteSummary removes the selected saved summary.
func (h *WorkspaceAIHandler) DeleteSummary(c *gin.Context) {
	who, msg, ok := h.summarySource(c)
	if !ok {
		return
	}
	if err := h.service().DeleteSummary(platformRequestContext(c), who, *msg, c.Param("id")); err != nil {
		aiError(c, err)
		return
	}
	c.Status(204)
}

// Usage reports current mailbox accounting.
func (h *WorkspaceAIHandler) Usage(c *gin.Context) {
	who, ok := h.member(c)
	if !ok {
		return
	}
	rows, e := h.service().Usage(platformRequestContext(c), who)
	if e != nil {
		aiError(c, e)
		return
	}
	c.JSON(200, gin.H{"usage": rows})
}

// Scope reads or changes the audience for a task.
func (h *WorkspaceAIHandler) Scope(c *gin.Context) {
	if !requireAllDomainsScope(c) || !h.ready(c) {
		return
	}
	task := c.Param("task")
	if !aitask.IsTask(task) {
		aiError(c, aitask.ErrInvalid)
		return
	}
	store := plugin.NewPGWorkspaceAccessStore(h.Platform.PlatformPool.Pool)
	var scope plugin.VisibilityPolicy
	var err error
	if c.Request.Method == http.MethodPut {
		if !aiBody(c, &scope) {
			return
		}
		scope.PluginID = task
		scope, err = store.SetAppPolicy(platformRequestContext(c), plugin.AppAITask, scope)
	} else {
		scope, err = store.GetAppPolicy(platformRequestContext(c), plugin.AppAITask, task)
	}
	if err != nil {
		aiError(c, err)
		return
	}
	c.JSON(200, scope)
}

// GetPolicies lists the installed provider choices and task policies.
func (h *WorkspaceAIHandler) GetPolicies(c *gin.Context) {
	if !requireAllDomainsScope(c) || !h.ready(c) {
		return
	}
	ctx := platformRequestContext(c)
	s := h.service()
	installed, err := h.Platform.installed(ctx)
	if err != nil {
		aiError(c, err)
		return
	}
	choices := map[string][]string{}
	for _, rec := range installed {
		if !rec.Enabled || rec.Manifest.Providers == nil {
			continue
		}
		for _, decl := range rec.Manifest.Providers.AITasks {
			choices[decl.TaskType] = append(choices[decl.TaskType], rec.ID)
		}
	}
	policies := []gin.H{}
	store := plugin.NewPGWorkspaceAccessStore(h.Platform.PlatformPool.Pool)
	for _, task := range aiTypes {
		app, err := s.DefaultProvider(ctx, task)
		if err != nil && !errors.Is(err, aitask.ErrDisabled) {
			aiError(c, err)
			return
		}
		p, e := store.GetAppPolicy(ctx, plugin.AppAITask, task)
		if e != nil {
			aiError(c, e)
			return
		}
		policies = append(policies, gin.H{"task": task, "app": app, "scope": p, "providers": choices[task]})
	}
	c.JSON(200, gin.H{"policies": policies})
}

// SetPolicy selects the default provider for a task.
func (h *WorkspaceAIHandler) SetPolicy(c *gin.Context) {
	if !requireAllDomainsScope(c) || !h.ready(c) {
		return
	}
	var b struct {
		App   *string                  `json:"app"`
		Scope *plugin.VisibilityPolicy `json:"scope"`
	}
	if !aiBody(c, &b) {
		return
	}
	task := c.Param("task")
	if !aitask.IsTask(task) || (b.App == nil) == (b.Scope == nil) {
		aiError(c, aitask.ErrInvalid)
		return
	}
	ctx := platformRequestContext(c)
	if b.Scope != nil {
		b.Scope.PluginID = task
		if _, err := plugin.NewPGWorkspaceAccessStore(h.Platform.PlatformPool.Pool).SetAppPolicy(ctx, plugin.AppAITask, *b.Scope); err != nil {
			aiError(c, err)
			return
		}
	}
	if b.App != nil {
		if *b.App != "" {
			rec, err := plugin.NewPGStore(h.Platform.PlatformPool.Pool).GetPluginV2(ctx, *b.App)
			if err != nil {
				aiError(c, err)
				return
			}
			support := false
			if rec.Manifest.Providers != nil {
				for _, decl := range rec.Manifest.Providers.AITasks {
					if decl.TaskType == task {
						support = true
						break
					}
				}
			}
			if !support {
				aiError(c, aitask.ErrInvalid)
				return
			}
		}
		if err := h.service().SetDefaultProvider(ctx, task, *b.App); err != nil {
			aiError(c, err)
			return
		}
	}
	c.Status(204)
}
func (h *WorkspaceAIHandler) adminOwner(c *gin.Context) (aitask.Owner, bool) {
	tenant, ok := middleware.GetTenantID(c)
	if !ok || tenant < 1 {
		aiError(c, aitask.ErrDenied)
		return aitask.Owner{}, false
	}
	m, e := strconv.ParseInt(c.Param("mailbox"), 10, 64)
	if e != nil || m < 0 {
		aiError(c, aitask.ErrInvalid)
		return aitask.Owner{}, false
	}
	if m != 0 {
		_, err := store.New(h.Platform.PlatformPool).GetMailboxByID(platformRequestContext(c), store.GetMailboxByIDParams{TenantID: tenant, ID: m})
		if err != nil {
			aiError(c, err)
			return aitask.Owner{}, false
		}
	}
	return aitask.Owner{TenantID: tenant, MailboxID: m}, true
}

// Budget updates a site or mailbox spending ceiling.
func (h *WorkspaceAIHandler) Budget(c *gin.Context) {
	if !requireAllDomainsScope(c) || !h.ready(c) {
		return
	}
	who, ok := h.adminOwner(c)
	if !ok {
		return
	}
	var b struct {
		Calls      *int64 `json:"calls" binding:"required"`
		Tokens     *int64 `json:"tokens" binding:"required"`
		CostMicros *int64 `json:"cost_micros" binding:"required"`
	}
	if !aiBody(c, &b) {
		return
	}
	v := aitask.Budget{Calls: *b.Calls, Tokens: *b.Tokens, CostMicros: *b.CostMicros}
	if err := h.service().SetBudget(platformRequestContext(c), who, v); err != nil {
		aiError(c, err)
		return
	}
	c.Status(204)
}

// GetBudget reads effective limits for the requested mailbox.
func (h *WorkspaceAIHandler) GetBudget(c *gin.Context) {
	if !requireAllDomainsScope(c) || !h.ready(c) {
		return
	}
	who, ok := h.adminOwner(c)
	if !ok {
		return
	}
	v, e := h.service().GetBudget(platformRequestContext(c), who)
	if e != nil {
		aiError(c, e)
		return
	}
	c.JSON(200, v)
}

// Audit serves the administrator operation journal.
func (h *WorkspaceAIHandler) Audit(c *gin.Context) {
	if !requireAllDomainsScope(c) || !h.ready(c) {
		return
	}
	who, ok := h.adminOwner(c)
	if !ok {
		return
	}
	v, e := h.service().Audit(platformRequestContext(c), who, 100)
	if e != nil {
		aiError(c, e)
		return
	}
	c.JSON(200, gin.H{"operations": v})
}
