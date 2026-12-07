package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConsoleRouterLegacyRoutesDeletedAndNewRoutesRegistered(t *testing.T) {
	engine := New(Options{DevMode: true})

	legacyRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/platform/overview"},
		{http.MethodGet, "/api/v1/platform/tenants"},
		{http.MethodGet, "/api/v1/tenants/current"},
		{http.MethodPost, "/api/v1/auth/switch-tenant"},
		{http.MethodGet, "/api/v1/ai/budget"},
		{http.MethodGet, "/api/v1/marketing/channels"},
	}

	for _, tc := range legacyRoutes {
		t.Run("deleted "+tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("%s %s = %d, want 404", tc.method, tc.path, w.Code)
			}
		})
	}

	registeredRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/console/overview"},
		{http.MethodGet, "/api/v1/system/caddy-sites"},
		{http.MethodGet, "/api/v1/system/certificates"},
		{http.MethodGet, "/api/v1/system/backup/runs"},
		{http.MethodGet, "/api/v1/mailbox/workspace/apps"},
		{http.MethodGet, "/api/v1/mailbox/directory/tree"},
	}

	for _, tc := range registeredRoutes {
		t.Run("registered "+tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code == http.StatusNotFound {
				t.Fatalf("%s %s = 404, expected registered route (non-404)", tc.method, tc.path)
			}
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("%s %s = %d, expected 401 when unauthenticated", tc.method, tc.path, w.Code)
			}
		})
	}
}
