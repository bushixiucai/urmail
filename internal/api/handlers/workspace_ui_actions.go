package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func (h *WorkspacePlatformHandler) externalRecovery(c *gin.Context) bool {
	global, request := extRecoveryActive(c, h.recovery.get(nil, h.PlatformPool))
	return global || request
}

type memberUIAction struct {
	contracts.UIActionProvider
	PluginID string   `json:"plugin_id"`
	Scopes   []string `json:"granted_scopes,omitempty"`
	// View / Title 只在声明式应用（local.*）的插槽视图上出现：核心前端按 View 渲染 DSL 视图（不加载 iframe、
	// 不执行应用代码），Title 是清单里的字面标题。这类动作只出现在列表里，不能被 invoke / badges 调用。
	View  string `json:"view,omitempty"`
	Title string `json:"title,omitempty"`
}

// declarativeSlotActions 把「声明了 slot 的声明式视图」投影为插槽动作。授权判定与 memberUIActions 一致
// （已批准、应用对该邮箱启用、委托 scope 已授予），并要求应用仍是可对外服务的声明式自建应用。
func (h *WorkspacePlatformHandler) declarativeSlotActions(ctx context.Context, sess webmail.Session) ([]memberUIAction, error) {
	records, err := h.installed(ctx)
	if err != nil {
		return nil, err
	}
	var out []memberUIAction
	for _, rec := range records {
		if !declarative.IsActive(rec) {
			continue
		}
		views := rec.Manifest.DeclarativeSlotViews()
		if len(views) == 0 {
			continue
		}
		ok, err := h.memberProviderAllowed(ctx, sess, rec)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, v := range views {
			out = append(out, memberUIAction{
				UIActionProvider: contracts.UIActionProvider{ID: "view-" + v.ViewID, Point: v.Slot, LabelKey: "view." + v.ViewID},
				PluginID:         rec.ID, Scopes: rec.Manifest.DelegatedScopes, View: v.ViewID, Title: v.Title,
			})
		}
	}
	return out, nil
}

func (h *WorkspacePlatformHandler) memberProviderAllowed(ctx context.Context, sess webmail.Session, rec plugin.PluginRecord) (bool, error) {
	if !rec.ApprovedByOperator || !hasAllApprovedScopes(rec.ApprovedScopes, rec.Manifest.DelegatedScopes) {
		return false, nil
	}
	access := h.access()
	if access == nil {
		return false, nil
	}
	ok, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, sess.TenantID, sess.MailboxID)
	if !ok || err != nil {
		return false, err
	}
	return access.HasDelegatedScopes(ctx, sess.TenantID, sess.MailboxID, rec.ID, rec.Manifest.DelegatedScopes)
}

func (h *WorkspacePlatformHandler) memberUIActions(ctx context.Context, sess webmail.Session, filterPlugin string) ([]memberUIAction, error) {
	records, err := h.installed(ctx)
	if err != nil {
		return nil, err
	}
	actions := []memberUIAction{}
	for _, rec := range records {
		if (filterPlugin != "" && rec.ID != filterPlugin) || rec.Manifest.Providers == nil || len(rec.Manifest.Providers.UIActions) == 0 {
			continue
		}
		ok, err := h.memberProviderAllowed(ctx, sess, rec)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, action := range rec.Manifest.Providers.UIActions {
			actions = append(actions, memberUIAction{UIActionProvider: action, PluginID: rec.ID, Scopes: rec.Manifest.DelegatedScopes})
		}
	}
	return actions, nil
}

func (h *WorkspacePlatformHandler) listUIActions(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "private, no-store")
	if h.externalRecovery(c) {
		c.JSON(200, gin.H{"actions": []memberUIAction{}})
		return
	}
	actions, err := h.memberUIActions(platformRequestContext(c), sess, "")
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	slotViews, err := h.declarativeSlotActions(platformRequestContext(c), sess)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	c.JSON(200, gin.H{"actions": append(actions, slotViews...)})
}

// uiActionContext 是直接型 ui.action（无 page）可接收的宿主上下文白名单，字段与
// sdk/ui-contract.json 的 uiSlots[].context 一一对应。只增不删；未知字段被丢弃，
// 请求体中的 mailbox_id 等主体字段永远不会被信任（邮箱来自成员会话）。
type uiActionContext struct {
	Folder      string `json:"folder,omitempty"`
	UID         uint32 `json:"uid,omitempty"`
	UIDValidity uint32 `json:"uid_validity,omitempty"`
	NoteID      int64  `json:"note_id,omitempty"`
	SpaceID     int64  `json:"space_id,omitempty"`
	TaskID      int64  `json:"task_id,omitempty"`
	ContactID   string `json:"contact_id,omitempty"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	EventUID    string `json:"event_uid,omitempty"`
	CalendarID  int64  `json:"calendar_id,omitempty"`
	StartsAt    string `json:"starts_at,omitempty"`
	EndsAt      string `json:"ends_at,omitempty"`
	ResultType  string `json:"result_type,omitempty"`
	ResultID    string `json:"result_id,omitempty"`
}

const maxUIActionContextField = 256

func (in uiActionContext) valid() bool {
	for _, v := range []string{in.Folder, in.ContactID, in.Email, in.DisplayName, in.EventUID, in.StartsAt, in.EndsAt, in.ResultType, in.ResultID} {
		if len(v) > maxUIActionContextField || !utf8.ValidString(v) {
			return false
		}
	}
	return true
}

func (h *WorkspacePlatformHandler) invokeUIAction(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	if h.externalRecovery(c) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	ctx := platformRequestContext(c)
	actions, err := h.memberUIActions(ctx, sess, c.Param("plugin_id"))
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	index := slices.IndexFunc(actions, func(a memberUIAction) bool { return a.ID == c.Param("action") && a.Page == "" })
	if index < 0 {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	if h.Provider == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input uiActionContext
	if err := c.ShouldBindJSON(&input); err != nil || !input.valid() {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	payload, err := json.Marshal(input)
	if err != nil {
		authError(c, 400, "INVALID_PARAMS")
		return
	}
	a := actions[index]
	res, err := h.Provider.Call(ctx, a.PluginID, plugingo.ProviderRequest{ID: a.ID, Contract: plugingo.ProviderUIAction, Operation: "invoke", MailboxID: sess.MailboxID, Payload: payload})
	if err != nil || !res.OK {
		authError(c, http.StatusBadGateway, "PLUGIN_REQUEST_FAILED")
		return
	}
	c.Status(http.StatusNoContent)
}
