package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"context"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

type memberWidget struct {
	contracts.WidgetProvider
	PluginID string `json:"plugin_id"`
	Name     string `json:"name"`
}

func (h *WorkspacePlatformHandler) listWidgets(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	widgets := []memberWidget{}
	c.Header("Cache-Control", "private, no-store")
	if h.externalRecovery(c) {
		c.JSON(200, gin.H{"widgets": widgets})
		return
	}
	ctx := platformRequestContext(c)
	recs, err := h.installed(ctx)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	for _, r := range recs {
		if r.Manifest.Providers == nil || len(r.Manifest.Providers.Widgets) == 0 {
			continue
		}
		allowed, err := h.memberProviderAllowed(ctx, sess, r)
		if err != nil {
			writeWorkspaceError(c, err)
			return
		}
		if allowed {
			for _, w := range r.Manifest.Providers.Widgets {
				widgets = append(widgets, memberWidget{w, r.ID, r.Manifest.Name})
			}
		}
	}
	c.JSON(200, gin.H{"widgets": widgets})
}

func (h *WorkspacePlatformHandler) readWidget(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	if h.externalRecovery(c) {
		authError(c, 403, "APP_DISABLED")
		return
	}
	ctx, cancel := context.WithTimeout(platformRequestContext(c), 5*time.Second)
	defer cancel()
	recs, err := h.installed(ctx)
	if err != nil {
		writeWorkspaceError(c, err)
		return
	}
	for _, rec := range recs {
		if rec.ID != c.Param("plugin_id") || rec.Manifest.Providers == nil || !slices.ContainsFunc(rec.Manifest.Providers.Widgets, func(w contracts.WidgetProvider) bool { return w.ID == c.Param("widget") }) {
			continue
		}
		allowed, err := h.memberProviderAllowed(ctx, sess, rec)
		if err != nil {
			writeWorkspaceError(c, err)
			return
		}
		if !allowed {
			break
		}
		if h.Provider == nil {
			authError(c, 503, "APP_ACCESS_UNAVAILABLE")
			return
		}
		res, err := h.Provider.Call(ctx, rec.ID, plugingo.ProviderRequest{Contract: plugingo.ProviderWidget, ID: c.Param("widget"), Operation: "read", MailboxID: sess.MailboxID})
		var data plugingo.WidgetData
		if err != nil || !res.OK || len(res.Data) > 64<<10 || json.Unmarshal(res.Data, &data) != nil || data.Title == "" || len(data.Items) > 100 {
			authError(c, 502, "PLUGIN_REQUEST_FAILED")
			return
		}
		for i, v := range data.Items {
			if !workspace.ValidLink(v.Link) {
				data.Items[i].Link = ""
			}
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, data)
		return
	}
	authError(c, 403, "APP_DISABLED")
}
