package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/bushixiucai/urmail/internal/api/middleware"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/workspace/davsource"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// ReconcileDAVGrants applies pending source revocations before serving local mirrors.
func ReconcileDAVGrants(svc davsource.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		usesMirror := strings.Contains(path, "/carddav") || strings.Contains(path, "/caldav") || strings.Contains(path, "/contacts") ||
			strings.Contains(path, "/calendars") || strings.Contains(path, "/dav-sources") || path == "/Microsoft-Server-ActiveSync" || path == "/api/v1/eas" || path == "/api/v1/workspace/search"
		if svc.Pool == nil || !usesMirror {
			return
		}
		if session, ok := middleware.GetMailboxSession(c); ok {
			err := svc.ReconcileGrants(platformRequestContext(c), collab.Principal{TenantID: session.TenantID, MailboxID: session.MailboxID})
			if err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
			}
		}
	}
}

// RegisterDAVSourceRoutes exposes the mailbox-owned mirror lifecycle.
func (h *WorkspacePlatformHandler) RegisterDAVSourceRoutes(r gin.IRouter, svc davsource.Service) {
	r.GET("/workspace/dav-sources/providers", func(c *gin.Context) {
		session, ok := requireWorkspaceMailboxSession(c)
		if !ok {
			return
		}
		if h.externalRecovery(c) {
			c.JSON(http.StatusOK, gin.H{"providers": []davsource.ProviderSource{}})
			return
		}
		items, err := svc.Providers(platformRequestContext(c), collab.Principal{TenantID: session.TenantID, MailboxID: session.MailboxID})
		if err != nil {
			writeDAVSourceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"providers": items})
	})
	r.GET("/workspace/dav-sources", func(c *gin.Context) {
		sess, ok := requireWorkspaceMailboxSession(c)
		if !ok {
			return
		}
		items, err := svc.List(platformRequestContext(c), collab.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID})
		if err != nil {
			writeDAVSourceError(c, err)
			return
		}
		if blocks := h.syncBlocks(c, sess.TenantID, sess.MailboxID, items); blocks != nil {
			c.JSON(http.StatusOK, gin.H{"sources": blocks})
			return
		}
		c.JSON(http.StatusOK, gin.H{"sources": items})
	})
	r.POST("/workspace/dav-sources", func(c *gin.Context) {
		sess, ok := requireWorkspaceMailboxSession(c)
		if !ok {
			return
		}
		var body struct {
			Name       string `json:"name"`
			Kind       string `json:"kind"`
			Endpoint   string `json:"endpoint"`
			Username   string `json:"username"`
			Password   string `json:"password"`
			PluginID   string `json:"plugin_id"`
			ProviderID string `json:"provider_id"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
		if c.ShouldBindJSON(&body) != nil {
			writeDAVSourceError(c, davsource.ErrInvalid)
			return
		}
		owner := collab.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID}
		var item davsource.Source
		var err error
		if body.PluginID != "" || body.ProviderID != "" {
			if h.externalRecovery(c) {
				authError(c, http.StatusForbidden, "APP_DISABLED")
				return
			}
			if body.Endpoint != "" || body.Username != "" || body.Password != "" {
				writeDAVSourceError(c, davsource.ErrInvalid)
				return
			}
			item, err = svc.BindProvider(platformRequestContext(c), owner, body.Name, davsource.ProviderSource{Kind: body.Kind, PluginID: body.PluginID, ID: body.ProviderID})
		} else {
			item, err = svc.Bind(platformRequestContext(c), owner, body.Name, davsource.Collection{
				Kind: body.Kind, URL: body.Endpoint, Username: body.Username, Password: body.Password,
			})
		}
		if err != nil {
			writeDAVSourceError(c, err)
			return
		}
		c.JSON(http.StatusCreated, item)
	})
	r.POST("/workspace/dav-sources/:id/refresh", func(c *gin.Context) {
		sess, ok := requireWorkspaceMailboxSession(c)
		if !ok {
			return
		}
		id, ok := parseWorkspaceID(c.Param("id"))
		if !ok {
			writeDAVSourceError(c, davsource.ErrInvalid)
			return
		}
		ctx := platformRequestContext(c)
		owner := collab.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID}
		safeMode := h.externalRecovery(c)
		if err := svc.RefreshMember(ctx, owner, id, safeMode); err != nil {
			if safeMode && errors.Is(err, pgx.ErrNoRows) {
				if sources, listErr := svc.List(ctx, owner); listErr == nil {
					for _, src := range sources {
						if src.ID == id && strings.HasPrefix(src.Endpoint, "provider://") {
							authError(c, http.StatusForbidden, "APP_DISABLED")
							return
						}
					}
				}
			}
			writeDAVSourceError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	r.DELETE("/workspace/dav-sources/:id", func(c *gin.Context) {
		sess, ok := requireWorkspaceMailboxSession(c)
		if !ok {
			return
		}
		id, ok := parseWorkspaceID(c.Param("id"))
		if !ok {
			writeDAVSourceError(c, davsource.ErrInvalid)
			return
		}
		if err := svc.Revoke(platformRequestContext(c), collab.Principal{TenantID: sess.TenantID, MailboxID: sess.MailboxID}, id); err != nil {
			writeDAVSourceError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}

// syncBlocks 给每个来源追加 sync 块（C.0.4·A）；引擎不可用或读取失败时返回 nil（保持既有响应不变）。
func (h *WorkspacePlatformHandler) syncBlocks(c *gin.Context, tenantID, mailboxID int64, items []davsource.Source) []map[string]any {
	if h.Sync == nil || len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	views := h.Sync.SyncBlocks(platformRequestContext(c), synctypes.Owner{TenantID: tenantID, MailboxID: mailboxID}, ids)
	if views == nil {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		raw, err := json.Marshal(it)
		if err != nil {
			return nil
		}
		m := map[string]any{}
		if json.Unmarshal(raw, &m) != nil {
			return nil
		}
		if v, ok := views[it.ID]; ok {
			m["sync"] = v
		}
		out = append(out, m)
	}
	return out
}

func writeDAVSourceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, davsource.ErrInvalid):
		authError(c, http.StatusBadRequest, "INVALID_PARAMS")
	case errors.Is(err, davsource.ErrForbidden):
		authError(c, http.StatusForbidden, "FORBIDDEN")
	case errors.Is(err, pgx.ErrNoRows):
		authError(c, http.StatusNotFound, "NOT_FOUND")
	case errors.Is(err, davsource.ErrSuperseded), collab.IsConflict(err):
		authError(c, http.StatusConflict, "CONFLICT")
	case errors.Is(err, davsource.ErrIncomplete), errors.Is(err, davsource.ErrUnavailable), errors.Is(err, db.ErrNilPool):
		authError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
	default:
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR")
	}
}
