package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestPluginServiceGrantsLifecycle(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	var brand int64
	if err := platform.Pool.QueryRow(ctx, "INSERT INTO brands(slug,name) VALUES('sg','SG') RETURNING id").Scan(&brand); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.Pool.Exec(ctx, "INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES(1,$1,'SG','sg','active')", brand); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.Pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes)
		VALUES('sg-app','1.0.0','sha256:' || repeat('a',64),'{}',true,'running','all',ARRAY['app:workspace.tasks.read'])`); err != nil {
		t.Fatal(err)
	}
	_ = app
	h := &PluginServiceGrantsHandler{
		PlatformPool: platform,
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok != "good" {
				return "", errors.New("bad token")
			}
			return "password", nil
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// 模拟 RequireAuth + AttachAdminAccess：X-Test-Role 决定管理员类型。
	r.Use(func(c *gin.Context) {
		switch c.GetHeader("X-Test-Role") {
		case "super":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 1, IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
		case "plain":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 2, Permissions: []string{rbac.PermPluginsWrite}, DomainScope: rbac.DomainScopeAll})
		}
		c.Next()
	})
	r.GET("/plugins/:id/service-grant", h.Get)
	r.PUT("/plugins/:id/service-grant", h.Put)
	r.DELETE("/plugins/:id/service-grant", h.Delete)
	do := func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw))
		req.Header.Set("X-Test-Role", "super")
		req.Header.Set("X-UrMail-Step-Up", "good")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const path = "/plugins/sg-app/service-grant"

	if w := do(http.MethodGet, path, nil); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"grant":null`)) {
		t.Fatalf("empty get: %d %s", w.Code, w.Body)
	}
	cases := map[string]map[string]any{
		"scope the admin never approved": {"range_kind": "all", "allowed_scopes": []string{"app:workspace.notes.read"}},
		"member scope is not org scope":  {"range_kind": "all", "allowed_scopes": []string{"workspace.tasks:read"}},
		"all with ids":                   {"range_kind": "all", "domain_ids": []int64{1}, "allowed_scopes": []string{"app:workspace.tasks.read"}},
		"domains without ids":            {"range_kind": "domains", "allowed_scopes": []string{"app:workspace.tasks.read"}},
		"unknown range":                  {"range_kind": "everyone", "allowed_scopes": []string{"app:workspace.tasks.read"}},
		"no scopes":                      {"range_kind": "all"},
	}
	for name, body := range cases {
		if w := do(http.MethodPut, path, body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := do(http.MethodPut, "/plugins/ghost/service-grant", map[string]any{"range_kind": "all", "allowed_scopes": []string{"app:workspace.tasks.read"}}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin: %d", w.Code)
	}
	// 非超管、缺少 / 错误的 Step-Up 令牌一律拒绝，且不产生任何写入。
	rawOK, _ := json.Marshal(map[string]any{"range_kind": "all", "allowed_scopes": []string{"app:workspace.tasks.read"}})
	deny := func(method, role, token, wantCode string, wantStatus int) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(rawOK))
		if role != "" {
			req.Header.Set("X-Test-Role", role)
		}
		if token != "" {
			req.Header.Set("X-UrMail-Step-Up", token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != wantStatus || !bytes.Contains(w.Body.Bytes(), []byte(wantCode)) {
			t.Fatalf("%s role=%q token=%q: want %d %s, got %d %s", method, role, token, wantStatus, wantCode, w.Code, w.Body)
		}
	}
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		deny(m, "", "good", "FORBIDDEN", http.StatusForbidden)
		deny(m, "plain", "good", "FORBIDDEN", http.StatusForbidden)
		deny(m, "super", "", "STEP_UP_REQUIRED", http.StatusForbidden)
		deny(m, "super", "stale", "STEP_UP_INVALID", http.StatusForbidden)
	}
	if w := do(http.MethodGet, path, nil); !bytes.Contains(w.Body.Bytes(), []byte(`"grant":null`)) {
		t.Fatalf("denied writes must not create a grant: %s", w.Body)
	}
	ok := map[string]any{"range_kind": "domains", "domain_ids": []int64{7}, "allowed_scopes": []string{"app:workspace.tasks.read"}}
	if w := do(http.MethodPut, path, ok); w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if w := do(http.MethodGet, path, nil); w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte(`"domain_ids":[7]`)) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if w := do(http.MethodDelete, path, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := do(http.MethodGet, path, nil); !bytes.Contains(w.Body.Bytes(), []byte(`"grant":null`)) {
		t.Fatalf("after revoke: %s", w.Body)
	}
}
