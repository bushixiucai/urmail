package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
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
			actions = append(actions, memberUIAction{action, rec.ID, rec.Manifest.DelegatedScopes})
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
	c.JSON(200, gin.H{"actions": actions})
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
	var input struct {
		Folder      string `json:"folder,omitempty"`
		UID         uint32 `json:"uid,omitempty"`
		UIDValidity uint32 `json:"uid_validity,omitempty"`
		NoteID      int64  `json:"note_id,omitempty"`
		TaskID      int64  `json:"task_id,omitempty"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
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
