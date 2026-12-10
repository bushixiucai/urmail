package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// RegisterMailSourceRoutes exposes declared source providers to authenticated members.
func (h *WorkspacePlatformHandler) RegisterMailSourceRoutes(r gin.IRouter) {
	r.GET("/sources/mail", h.listMailSources)
	r.POST("/sources/mail/:plugin_id/:source_id/:operation", h.callMailSource)
}

func sourceOperationScope(operation string) string {
	switch operation {
	case "accounts", "folders", "list", "read", "attachment":
		return "source.mail:read"
	case "mark_read", "mark_starred", "delete":
		return "source.mail:write"
	case "send":
		return "source.mail:send"
	}
	return ""
}

func (h *WorkspacePlatformHandler) mailSourceAllowed(ctx context.Context, sess webmail.Session, rec plugin.PluginRecord, scope string) (bool, error) {
	access := h.access()
	if access == nil || rec.Manifest.Providers == nil || !slices.Contains(rec.ApprovedScopes, scope) || !slices.Contains(rec.Manifest.DelegatedScopes, scope) {
		return false, nil
	}
	enabled, err := access.IsEnabled(ctx, plugin.AppPlugin, rec.ID, sess.TenantID, sess.MailboxID)
	if err != nil || !enabled {
		return false, err
	}
	return access.HasDelegatedScopes(ctx, sess.TenantID, sess.MailboxID, rec.ID, []string{scope})
}

func (h *WorkspacePlatformHandler) listMailSources(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	if h.externalRecovery(c) {
		c.JSON(http.StatusOK, gin.H{"sources": []any{}})
		return
	}
	ctx := platformRequestContext(c)
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	records, err := plugin.NewPGStore(h.PlatformPool.Pool).ListPlugins(ctx)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	type source struct {
		PluginID string `json:"plugin_id"`
		ID       string `json:"id"`
		Name     string `json:"name"`
	}
	sources := []source{}
	for _, record := range records {
		allowed, err := h.mailSourceAllowed(ctx, sess, record, sourceOperationScope("list"))
		if err != nil {
			authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
			return
		}
		if !allowed {
			continue
		}
		for _, declaration := range record.Manifest.Providers.Sources {
			if declaration.Contract() == plugingo.ProviderMailSource {
				sources = append(sources, source{record.ID, declaration.ID, record.Manifest.Name})
			}
		}
	}
	c.JSON(http.StatusOK, gin.H{"sources": sources})
}

func (h *WorkspacePlatformHandler) callMailSource(c *gin.Context) {
	sess, ok := requireWorkspaceMailboxSession(c)
	if !ok {
		return
	}
	if h.externalRecovery(c) {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	operation := c.Param("operation")
	scope := sourceOperationScope(operation)
	if scope == "" {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	if h.PlatformPool == nil || h.PlatformPool.Pool == nil || h.Provider == nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	ctx := platformRequestContext(c)
	record, err := plugin.NewPGStore(h.PlatformPool.Pool).GetPlugin(ctx, c.Param("plugin_id"))
	if err != nil && !errors.Is(err, plugin.ErrPluginNotFound) {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	if err != nil || record.Manifest.Providers == nil || !record.Manifest.Providers.Declares(plugingo.ProviderMailSource, c.Param("source_id")) {
		authError(c, http.StatusNotFound, "NOT_FOUND")
		return
	}
	allowed, err := h.mailSourceAllowed(ctx, sess, record, scope)
	if err != nil {
		authError(c, http.StatusServiceUnavailable, "APP_ACCESS_UNAVAILABLE")
		return
	}
	if !allowed {
		authError(c, http.StatusForbidden, "APP_DISABLED")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
	var payload json.RawMessage
	if err := c.ShouldBindJSON(&payload); err != nil || len(payload) == 0 || payload[0] != '{' {
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
		return
	}
	output, err := h.Provider.Call(ctx, record.ID, plugingo.ProviderRequest{
		Contract: plugingo.ProviderMailSource, ID: c.Param("source_id"), Operation: operation, MailboxID: sess.MailboxID, Payload: payload,
	})
	if err == nil && !output.OK {
		switch output.Error {
		case "INVALID_PARAMS", "UNKNOWN_OPERATION":
			authError(c, http.StatusBadRequest, "INVALID_PARAMS")
			return
		case "NOT_FOUND":
			authError(c, http.StatusNotFound, "NOT_FOUND")
			return
		case "SOURCE_FORBIDDEN":
			authError(c, http.StatusForbidden, "APP_DISABLED")
			return
		}
	}
	if err != nil || !output.OK || !json.Valid(output.Data) {
		authError(c, http.StatusBadGateway, "SOURCE_UNAVAILABLE")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, "application/json", output.Data)
}
