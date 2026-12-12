package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

type collectionsAdminHarness struct {
	t        *testing.T
	platform *db.Pool
	svc      *collectionsvc.Service
	router   *gin.Engine
	tenant   int64
	m1       int64
}

func newCollectionsAdminHarness(t *testing.T) *collectionsAdminHarness {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	ctx := t.Context()
	h := &collectionsAdminHarness{t: t, platform: platform}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := platform.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := platform.Pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	brand := id("INSERT INTO brands(slug,name) VALUES('ca','CA') RETURNING id")
	h.tenant = id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'CA','ca','active') RETURNING id", plugin.BuiltinTenantID, brand)
	d := id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'a.test','active','x',now()) RETURNING id", h.tenant)
	h.m1 = id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'one','one@a.test','x') RETURNING id", h.tenant, d)
	adminID := id(`INSERT INTO users(email,password_hash) VALUES('root@ca.test','x') RETURNING id`)
	// crm：写入数据后停用；live：保持启用。
	for _, app := range []struct {
		id      string
		enabled bool
	}{{"crm", true}, {"live", true}} {
		status := "running"
		exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),'{}',$2,$3,'all',ARRAY[]::text[],true)`, app.id, app.enabled, status)
		if _, err := plugin.NewPGWorkspaceAccessStore(platform.Pool).SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: app.id, VisibilityMode: plugin.VisibilityAll}); err != nil {
			t.Fatal(err)
		}
	}
	h.svc = collectionsvc.NewService(platform.Pool)
	decl := func(name string, maxRecords int64) *dc.Collection {
		c, err := dc.ParseDeclaration(dc.Declaration{
			Name: name, SchemaVersion: 1,
			Schema:     json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string","maxLength":100}}}`),
			Visibility: []dc.Visibility{dc.VisibilityOwner, dc.VisibilityApp},
			Quota:      &dc.Quota{MaxRecords: maxRecords},
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, app := range []string{"crm", "live"} {
		if _, err := h.svc.Reconcile(ctx, h.tenant, app, "1.0.0", []*dc.Collection{decl("deals", 100), decl("notes", 100)}); err != nil {
			t.Fatal(err)
		}
	}
	h.insert("crm", "deals", "r1", "private payload ZEBRA-1")
	h.insert("crm", "deals", "r2", "private payload ZEBRA-2")
	h.insert("crm", "notes", "r3", "private payload ZEBRA-3")
	h.insert("live", "deals", "r4", "live payload")
	// 写入完成后停用 crm（停用保留数据）。
	exec(`UPDATE integration.plugins SET enabled = false, status = 'stopped' WHERE id = 'crm'`)

	handler := &PluginCollectionsAdminHandler{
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
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, adminID)
		switch c.GetHeader("X-Test-Role") {
		case "super":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: adminID, IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
		case "plugins_write":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 2, Permissions: []string{rbac.PermPluginsWrite}, DomainScope: rbac.DomainScopeAll})
		case "plugins_read":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 3, Permissions: []string{rbac.PermPluginsRead}, DomainScope: rbac.DomainScopeAll})
		case "nobody":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 4, DomainScope: rbac.DomainScopeAll})
		}
		c.Next()
	})
	handler.RegisterConsoleRoutes(r)
	h.router = r
	return h
}

func (h *collectionsAdminHarness) insert(app, collection, req, title string) {
	h.t.Helper()
	_, err := h.svc.Insert(h.t.Context(), collectionsvc.Caller{TenantID: h.tenant, AppID: app, MailboxID: h.m1}, collectionsvc.InsertInput{
		RequestID: req, Collection: collection, Visibility: dc.VisibilityApp, Data: json.RawMessage(`{"title":"` + title + `"}`),
	})
	if err != nil {
		h.t.Fatalf("insert: %v", err)
	}
}

func (h *collectionsAdminHarness) do(method, path, role, stepUp string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequestWithContext(h.t.Context(), method, path, bytes.NewReader(raw))
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	if stepUp != "" {
		req.Header.Set("X-UrMail-Step-Up", stepUp)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return w
}

func (h *collectionsAdminHarness) count(q string, args ...any) int64 {
	h.t.Helper()
	var n int64
	if err := h.platform.Pool.QueryRow(h.t.Context(), q, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func TestPluginCollectionsAdminList(t *testing.T) {
	h := newCollectionsAdminHarness(t)

	for _, role := range []string{"plugins_read", "plugins_write", "super"} {
		w := h.do(http.MethodGet, "/plugins/crm/collections", role, "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", role, w.Code, w.Body)
		}
	}
	for _, role := range []string{"nobody", ""} {
		if w := h.do(http.MethodGet, "/plugins/crm/collections", role, "", nil); w.Code != http.StatusForbidden {
			t.Fatalf("role %q must be forbidden: %d %s", role, w.Code, w.Body)
		}
	}
	w := h.do(http.MethodGet, "/plugins/crm/collections", "plugins_read", "", nil)
	var out struct {
		PluginID    string `json:"plugin_id"`
		Installed   bool   `json:"installed"`
		Collections []struct {
			Name            string `json:"name"`
			Status          string `json:"status"`
			RecordCount     int64  `json:"record_count"`
			ByteCount       int64  `json:"byte_count"`
			MaxRecords      int64  `json:"max_records"`
			DeclaredRecords int64  `json:"declared_max_records"`
			QuotaOverridden bool   `json:"quota_overridden"`
		} `json:"collections"`
		Totals struct {
			Collections int   `json:"collections"`
			RecordCount int64 `json:"record_count"`
		} `json:"totals"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.PluginID != "crm" || !out.Installed || len(out.Collections) != 2 || out.Totals.Collections != 2 || out.Totals.RecordCount != 3 {
		t.Fatalf("list: %s", w.Body)
	}
	deals := out.Collections[0]
	if deals.Name != "deals" || deals.Status != "active" || deals.RecordCount != 2 || deals.ByteCount <= 0 || deals.MaxRecords != 100 || deals.QuotaOverridden {
		t.Fatalf("deals: %+v", deals)
	}
	// 响应绝不含记录内容。
	if strings.Contains(w.Body.String(), "ZEBRA") || strings.Contains(w.Body.String(), "payload") {
		t.Fatalf("list leaked record content: %s", w.Body)
	}

	// 退役 / 只读状态。
	if _, err := h.svc.Reconcile(t.Context(), h.tenant, "crm", "2.0.0", nil); err != nil {
		t.Fatal(err)
	}
	w = h.do(http.MethodGet, "/plugins/crm/collections", "plugins_read", "", nil)
	if !strings.Contains(w.Body.String(), `"status":"retired"`) {
		t.Fatalf("retired: %s", w.Body)
	}

	if w = h.do(http.MethodGet, "/plugins/ghost/collections", "plugins_read", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown app: %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{"/plugins/Bad_ID/collections", "/plugins/a/collections", "/plugins/%27%3B--/collections"} {
		if w = h.do(http.MethodGet, bad, "plugins_read", "", nil); w.Code != http.StatusBadRequest && w.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
}

func TestPluginCollectionsAdminQuota(t *testing.T) {
	h := newCollectionsAdminHarness(t)
	path := "/plugins/live/collections/deals/quota"
	ok := map[string]any{"max_records": 4, "max_bytes": 4096}

	// 缺少超管 / Step-Up 一律拒绝，且不产生任何写入。
	cases := []struct {
		role, token string
		want        int
		code        string
	}{
		{"", "good", http.StatusForbidden, "FORBIDDEN_PERMISSION"},
		{"plugins_read", "good", http.StatusForbidden, "FORBIDDEN_PERMISSION"},
		{"plugins_write", "good", http.StatusForbidden, "FORBIDDEN"},
		{"super", "", http.StatusForbidden, "STEP_UP_REQUIRED"},
		{"super", "stale", http.StatusForbidden, "STEP_UP_INVALID"},
	}
	for _, tc := range cases {
		w := h.do(http.MethodPut, path, tc.role, tc.token, ok)
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("role=%q token=%q: %d %s", tc.role, tc.token, w.Code, w.Body)
		}
	}
	if h.count(`SELECT count(*) FROM integration.collection_usage WHERE app_id='live' AND quota_overridden`) != 0 {
		t.Fatal("denied requests must not change quota")
	}
	for name, body := range map[string]any{
		"missing field":  map[string]any{"max_records": 5},
		"negative":       map[string]any{"max_records": -1, "max_bytes": 1},
		"above cap":      map[string]any{"max_records": int64(1) << 50, "max_bytes": 1},
		"wrong type":     map[string]any{"max_records": "5", "max_bytes": 1},
		"unknown fields": map[string]any{"max_records": 5, "max_bytes": 1, "x": 1},
	} {
		w := h.do(http.MethodPut, path, "super", "good", body)
		// 未知字段被忽略（与控制台其它接口一致），其余必须 400。
		if name == "unknown fields" {
			if w.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", name, w.Code, w.Body)
			}
			continue
		}
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "COLLECTION_QUOTA_INVALID") {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}

	w := h.do(http.MethodPut, path, "super", "good", ok)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"max_records":4`) || !strings.Contains(w.Body.String(), `"quota_overridden":true`) {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	// 已有 1 条，配额 4：再写 3 条后第 5 条被配额拒绝。
	for i, title := range []string{"a", "b", "c"} {
		h.insert("live", "deals", "q"+string(rune('0'+i)), title)
	}
	if _, err := h.svc.Insert(t.Context(), collectionsvc.Caller{TenantID: h.tenant, AppID: "live", MailboxID: h.m1}, collectionsvc.InsertInput{
		RequestID: "over", Collection: "deals", Visibility: dc.VisibilityApp, Data: json.RawMessage(`{"title":"x"}`),
	}); err == nil {
		t.Fatal("quota override must be enforced")
	}
	// 0 恢复声明值。
	w = h.do(http.MethodPut, path, "super", "good", map[string]any{"max_records": 0, "max_bytes": 0})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"quota_overridden":false`) || !strings.Contains(w.Body.String(), `"max_records":100`) {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if w = h.do(http.MethodPut, "/plugins/live/collections/ghost/quota", "super", "good", ok); w.Code != http.StatusNotFound {
		t.Fatalf("unknown collection: %d %s", w.Code, w.Body)
	}
	if w = h.do(http.MethodPut, "/plugins/live/collections/Bad-Name/quota", "super", "good", ok); w.Code != http.StatusBadRequest {
		t.Fatalf("bad name: %d %s", w.Code, w.Body)
	}
	// 审计：只记应用、集合与数值，不含内容。
	if n := h.count(`SELECT count(*) FROM audit_logs WHERE action = 'plugin.collection.quota_override' AND target_id = 'live'`); n < 2 {
		t.Fatalf("quota audit rows = %d", n)
	}
}

func TestPluginCollectionsAdminPurge(t *testing.T) {
	h := newCollectionsAdminHarness(t)
	records := func(app string) int64 {
		return h.count(`SELECT count(*) FROM integration.collection_records WHERE app_id = $1`, app)
	}

	// 门槛：权限 / 超管 / Step-Up / 二次确认。
	for _, p := range []string{"/plugins/crm/collections/deals/data", "/plugins/crm/data"} {
		for _, tc := range []struct {
			role, token, query string
			want               int
			code               string
		}{
			{"plugins_write", "good", "?confirm=crm", http.StatusForbidden, "FORBIDDEN"},
			{"plugins_read", "good", "?confirm=crm", http.StatusForbidden, "FORBIDDEN_PERMISSION"},
			{"super", "", "?confirm=crm", http.StatusForbidden, "STEP_UP_REQUIRED"},
			{"super", "stale", "?confirm=crm", http.StatusForbidden, "STEP_UP_INVALID"},
			{"super", "good", "", http.StatusBadRequest, "COLLECTION_CONFIRM_MISMATCH"},
			{"super", "good", "?confirm=live", http.StatusBadRequest, "COLLECTION_CONFIRM_MISMATCH"},
			{"super", "good", "?confirm=CRM", http.StatusBadRequest, "COLLECTION_CONFIRM_MISMATCH"},
			{"super", "good", "?confirm=", http.StatusBadRequest, "COLLECTION_CONFIRM_MISMATCH"},
		} {
			w := h.do(http.MethodDelete, p+tc.query, tc.role, tc.token, nil)
			if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("%s role=%q token=%q q=%q: %d %s", p, tc.role, tc.token, tc.query, w.Code, w.Body)
			}
		}
	}
	if records("crm") != 3 || records("live") != 1 {
		t.Fatal("rejected purges must not delete anything")
	}

	// 已启用的应用拒绝清除。
	if w := h.do(http.MethodDelete, "/plugins/live/data?confirm=live", "super", "good", nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "COLLECTION_APP_ENABLED") {
		t.Fatalf("enabled app: %d %s", w.Code, w.Body)
	}
	if records("live") != 1 {
		t.Fatal("enabled app data must be preserved")
	}

	// 单集合清除：只影响该集合。
	w := h.do(http.MethodDelete, "/plugins/crm/collections/deals/data?confirm=crm", "super", "good", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"records":2`) || !strings.Contains(w.Body.String(), `"collections":1`) {
		t.Fatalf("purge collection: %d %s", w.Code, w.Body)
	}
	if records("crm") != 1 || h.count(`SELECT count(*) FROM integration.collection_defs WHERE app_id='crm'`) != 1 || records("live") != 1 {
		t.Fatal("single-collection purge must be scoped")
	}
	if w = h.do(http.MethodDelete, "/plugins/crm/collections/deals/data?confirm=crm", "super", "good", nil); w.Code != http.StatusNotFound {
		t.Fatalf("second purge: %d %s", w.Code, w.Body)
	}

	// 整应用清除（应用仍在已停用状态）。
	w = h.do(http.MethodDelete, "/plugins/crm/data?confirm=crm", "super", "good", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"records":1`) {
		t.Fatalf("purge app: %d %s", w.Code, w.Body)
	}
	if records("crm") != 0 || h.count(`SELECT count(*) FROM integration.collection_defs WHERE app_id='crm'`) != 0 ||
		h.count(`SELECT count(*) FROM integration.collection_usage WHERE app_id='crm'`) != 0 ||
		h.count(`SELECT count(*) FROM integration.collection_requests WHERE app_id='crm'`) != 0 ||
		h.count(`SELECT count(*) FROM integration.collection_unique_keys WHERE app_id='crm'`) != 0 {
		t.Fatal("app purge must remove definitions, usage, ledger and records")
	}
	if records("live") != 1 {
		t.Fatal("other apps must be untouched")
	}

	// 卸载后仍保留数据的应用也可清除：先删除插件记录再造数据。
	if _, err := h.platform.Pool.Exec(t.Context(), `DELETE FROM integration.plugins WHERE id = 'live'`); err != nil {
		t.Fatal(err)
	}
	if w = h.do(http.MethodGet, "/plugins/live/collections", "plugins_read", "", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"installed":false`) {
		t.Fatalf("uninstalled list: %d %s", w.Code, w.Body)
	}
	if w = h.do(http.MethodDelete, "/plugins/live/data?confirm=live", "super", "good", nil); w.Code != http.StatusOK {
		t.Fatalf("uninstalled purge: %d %s", w.Code, w.Body)
	}
	if w = h.do(http.MethodDelete, "/plugins/live/data?confirm=live", "super", "good", nil); w.Code != http.StatusNotFound {
		t.Fatalf("nothing left: %d %s", w.Code, w.Body)
	}

	// 审计：记录动作与计数，且不含任何内容。
	if h.count(`SELECT count(*) FROM audit_logs WHERE action IN ('plugin.collection.purge','plugin.data.purge') AND detail->>'outcome' = 'succeeded'`) < 3 {
		t.Fatal("purge must be audited")
	}
	if h.count(`SELECT count(*) FROM audit_logs WHERE detail::text ILIKE '%ZEBRA%' OR detail::text ILIKE '%payload%'`) != 0 {
		t.Fatal("audit must not contain collection content")
	}
}

// 服务层必须独立强制授权证明（不依赖 HTTP 层）。
func TestCollectionsPurgeServiceRequiresAuthorization(t *testing.T) {
	h := newCollectionsAdminHarness(t)
	for _, auth := range []collectionsvc.PurgeAuthorization{
		{}, {ActorUserID: 1, SuperAdmin: true}, {ActorUserID: 1, StepUpVerified: true}, {SuperAdmin: true, StepUpVerified: true},
	} {
		if _, err := h.svc.PurgeApp(t.Context(), auth, h.tenant, "crm"); err == nil {
			t.Fatalf("PurgeApp must reject %+v", auth)
		}
		if _, err := h.svc.PurgeCollection(t.Context(), auth, h.tenant, "crm", "deals"); err == nil {
			t.Fatalf("PurgeCollection must reject %+v", auth)
		}
	}
	if h.count(`SELECT count(*) FROM integration.collection_records`) != 4 {
		t.Fatal("nothing may be deleted")
	}
}
