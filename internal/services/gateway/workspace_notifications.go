package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/platform/problem"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
)

func (h *pluginHostHandler) createMemberNotification(c *gin.Context) {
	identity, ok := pluginIdentityFromContext(c)
	if !ok {
		writePluginStoreError(c, ErrPluginUnauthorized)
		return
	}
	mailbox, err := parsePositiveInt64(c.Param("id"))
	var event workspace.NewNotification
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 24<<10)
	if err != nil || c.ShouldBindJSON(&event) != nil {
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "invalid member notification"))
		return
	}
	if h.deps.Notifications == nil {
		problem.Write(c, problem.New(503, "STORE_UNAVAILABLE", "Service Unavailable", "notification store unavailable"))
		return
	}
	id, err := h.deps.Notifications.CreateFromPlugin(c.Request.Context(), identity.PluginID, mailbox, event)
	switch {
	case errors.Is(err, workspace.ErrInvalidInput):
		problem.Write(c, problem.BadRequest("INVALID_REQUEST", "Bad Request", "invalid notification"))
	case errors.Is(err, workspace.ErrForbidden), errors.Is(err, plugin.ErrPluginNotFound):
		writePluginStoreError(c, ErrPluginDelegationMissing)
	case err != nil:
		problem.Write(c, problem.New(500, "INTERNAL_ERROR", "Internal Server Error", "notification creation failed"))
	default:
		c.JSON(http.StatusCreated, gin.H{"id": id})
	}
}

func (s *Service) runNotificationDeliveries(ctx context.Context, deps *PluginHostDeps) {
	caller := plugin.ProviderClient{BaseURL: deps.PluginHostBaseURL, ControlSecret: deps.PluginHostControlSecret, HTTPClient: deps.HTTPClient}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		for range 32 {
			if config.RestoreQuarantined() {
				break
			}
			work, err := deps.Notifications.DispatchNotification(ctx, caller)
			if err != nil && ctx.Err() == nil {
				s.logger.Warn("notification delivery failed", zap.Error(err))
			}
			if !work || ctx.Err() != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
