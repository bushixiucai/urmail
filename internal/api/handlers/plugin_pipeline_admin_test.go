package handlers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
)

func TestArchiveExportsRequireArchiveContentPermission(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeRouter := func(isSuper bool, perms []string, domainScope string) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(middleware.ContextUserID, int64(42))
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{
				UserID:       42,
				IsSuperAdmin: isSuper,
				Permissions:  perms,
				DomainScope:  domainScope,
			})
			c.Next()
		})
		h := &PluginPipelineHandler{
			StepUpVerifier: func(_ context.Context, _ *http.Request, _ string) (string, error) {
				return "ok", nil
			},
		}
		h.RegisterConsoleRoutes(r)
		return r
	}

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/archive-exports"},
		{http.MethodGet, "/archive-exports/targets"},
		{http.MethodPost, "/archive-exports"},
		{http.MethodDelete, "/archive-exports/1"},
		{http.MethodPost, "/archive-exports/1/download"},
	}

	// ops_admin holds system:manage + domain_scope=all + valid Step-Up, but NOT archive:content.
	opsRouter := makeRouter(false, rbac.PresetPermissions(rbac.PresetOpsAdmin), rbac.DomainScopeAll)
	for _, ep := range endpoints {
		req := httptest.NewRequestWithContext(t.Context(), ep.method, ep.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-token")
		w := httptest.NewRecorder()
		opsRouter.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("ops_admin %s %s: status=%d, want 403", ep.method, ep.path, w.Code)
		}
	}

	// Custom admin with archive:content + selected domain scope must be rejected on mutating/download endpoints.
	scopedRouter := makeRouter(false, []string{rbac.PermArchiveContent}, rbac.DomainScopeSelected)
	for _, ep := range endpoints[2:] {
		req := httptest.NewRequestWithContext(t.Context(), ep.method, ep.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-token")
		w := httptest.NewRecorder()
		scopedRouter.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("domain-scoped archive:content %s %s: status=%d, want 403", ep.method, ep.path, w.Code)
		}
	}

	// Custom admin with archive:content + all domain scope + valid Step-Up passes permission & Step-Up gate
	// (reaches handler, which returns 503 because PlatformPool is nil in this unit test).
	contentRouter := makeRouter(false, []string{rbac.PermArchiveContent}, rbac.DomainScopeAll)
	for _, ep := range endpoints {
		req := httptest.NewRequestWithContext(t.Context(), ep.method, ep.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-UrMail-Step-Up", "valid-token")
		w := httptest.NewRecorder()
		contentRouter.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("authorized archive:content %s %s: status=%d, want 503 (reached handler)", ep.method, ep.path, w.Code)
		}
	}
}
