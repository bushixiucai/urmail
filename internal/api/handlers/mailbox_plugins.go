package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
)

// ActiveMailboxPlugin describes an enabled WASM plugin visible to Webmail extensions.
type ActiveMailboxPlugin struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// MailboxPluginsHandler serves generic plugin discovery for authenticated Webmail sessions.
type MailboxPluginsHandler struct {
	PlatformPool *db.Pool
}

// ListActive returns all currently enabled plugins from integration.plugins.
func (h *MailboxPluginsHandler) ListActive(c *gin.Context) {
	sess, ok := middleware.GetMailboxSession(c)
	if !ok || sess.TenantID <= 0 || sess.MailboxID <= 0 {
		authError(c, http.StatusUnauthorized, "MAILBOX_AUTHORIZATION_DENIED")
		return
	}
	if h == nil || h.PlatformPool == nil {
		c.JSON(http.StatusOK, gin.H{"plugins": []ActiveMailboxPlugin{}})
		return
	}
	ctx := isolation.WithScope(c.Request.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	rows, err := h.PlatformPool.Query(ctx,
		`SELECT id, version FROM integration.plugins WHERE enabled = true ORDER BY id ASC`,
	)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"plugins": []ActiveMailboxPlugin{}})
		return
	}
	defer rows.Close()

	plugins := make([]ActiveMailboxPlugin, 0)
	for rows.Next() {
		var item ActiveMailboxPlugin
		if scanErr := rows.Scan(&item.ID, &item.Version); scanErr != nil {
			continue
		}
		plugins = append(plugins, item)
	}
	c.JSON(http.StatusOK, gin.H{"plugins": plugins})
}
