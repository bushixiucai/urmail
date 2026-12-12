package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/principal"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const declAdminManifest = `{
  "schema_version": 5, "kind": "plugin", "runtime": "declarative",
  "id": "local.demo", "name": "Demo", "version": "%s", "publisher": "local",
  "compatibility": {"urmail_version": ">=2.7.0", "dsl": ">=1.0.0"},
  "collections": [{"name": "items", "schema_version": 1,
    "schema": {"type": "object", "required": ["name"], "properties": {"name": {"type": "string", "maxLength": 50}}},
    "indexes": [], "visibility": ["owner", "app"]}],
  "views": [{"id": "items", "title": "Items", "dsl": {"dsl": 1,
    "data": {"rows": {"kind": "collection", "collection": "items", "limit": 5}},
    "root": {"type": "table", "source": "rows", "columns": [{"label": "N", "value": {"$expr": "row.name"}}]}}}],
  "nav": [{"id": "home", "label": "Items", "view": "items", "order": 1}]
}`

type declAuditRecorder struct {
	mu      sync.Mutex
	actions []string
}

func (r *declAuditRecorder) LogPluginAction(_ context.Context, _, _ int64, action, pluginID, _, _, _ string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actions = append(r.actions, action+":"+pluginID)
}

func TestDeclarativeAdminRoutesPG(t *testing.T) {
	ctx := context.Background()
	platform, _ := testdb.OpenMigrated(t)
	var brand int64
	if err := platform.Pool.QueryRow(ctx, "INSERT INTO brands(slug,name) VALUES('decl','Decl') RETURNING id").Scan(&brand); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.Pool.Exec(ctx, "INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'T1','decl-t1','active')", plugin.BuiltinTenantID, brand); err != nil {
		t.Fatal(err)
	}
	store := plugin.NewPGStore(platform.Pool)
	pluginSvc, err := plugin.NewService(store, &noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	pluginSvc.SetCoreVersion("2.7.0")
	pluginSvc.SetCollectionReconciler(collectionsvc.PluginReconciler{Service: collectionsvc.NewService(platform.Pool), TenantID: plugin.BuiltinTenantID})

	role, super := "platform_admin", true
	auditor := &declAuditRecorder{}
	svc, err := New(Options{CoreVersion: "2.7.0", OpenAPI: &OpenAPIDeps{
		Plugins:       pluginSvc,
		PluginAuditor: auditor,
		SessionResolver: func(context.Context, *http.Request) (*principal.Principal, error) {
			return &principal.Principal{UserID: 1, TenantID: 1, Role: role, IsSuperAdmin: super, AuthType: principal.AuthTypeSession, Scopes: []string{"plugins:read", "plugins:write"}}, nil
		},
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok != "ok" {
				return "", context.Canceled
			}
			return "totp", nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}

	do := func(method, path, body string, stepUp bool) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "/api/open/v1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer session-tok")
		req.Header.Set("Content-Type", "application/json")
		if stepUp {
			req.Header.Set("X-UrMail-Step-Up", "ok")
		}
		w := httptest.NewRecorder()
		svc.Router().ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	body := func(version, digest string) string {
		b, _ := json.Marshal(map[string]any{"manifest": json.RawMessage(strings.Replace(declAdminManifest, "%s", version, 1)), "digest": digest})
		return string(b)
	}

	// 1. 预览：无效清单（带 http 路由）返回 200 + issues；有效清单给出摘要与「未签名」。
	invalid := `{"manifest":{"schema_version":5,"kind":"plugin","runtime":"declarative","id":"local.bad","name":"B","version":"1.0.0","publisher":"local","routes":[{"kind":"http","path":"/x"}]}}`
	code, out := do(http.MethodPost, "/declarative-apps/preview", invalid, false)
	prev, _ := out["preview"].(map[string]any)
	if code != http.StatusOK || prev["valid"] != false || len(prev["issues"].([]any)) == 0 {
		t.Fatalf("invalid preview: %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/declarative-apps/preview", body("1.0.0", ""), false)
	prev, _ = out["preview"].(map[string]any)
	if code != http.StatusOK || prev["valid"] != true || prev["unsigned"] != true {
		t.Fatalf("valid preview: %d %v", code, out)
	}
	digest, _ := prev["digest"].(string)
	if !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("digest = %q", digest)
	}

	// 2. 非超管不能导入；未带摘要 / 摘要不符不能导入。
	super = false
	if code, _ = do(http.MethodPost, "/declarative-apps", body("1.0.0", digest), false); code != http.StatusForbidden {
		t.Fatalf("non super-admin import = %d, want 403", code)
	}
	super = true
	if code, _ = do(http.MethodPost, "/declarative-apps", body("1.0.0", ""), false); code != http.StatusBadRequest {
		t.Fatalf("import without digest = %d, want 400", code)
	}
	if code, out = do(http.MethodPost, "/declarative-apps", body("1.0.0", "sha256:"+strings.Repeat("0", 64)), false); code != http.StatusConflict && code != http.StatusBadRequest {
		t.Fatalf("import with wrong digest = %d %v", code, out)
	}
	// 无效清单导入 → 422 且带 issues。
	badImport := strings.Replace(invalid, `"manifest"`, `"digest":"sha256:`+strings.Repeat("1", 64)+`","manifest"`, 1)
	if code, out = do(http.MethodPost, "/declarative-apps", badImport, false); code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid import = %d %v", code, out)
	}

	// 3. 导入成功：未批准、未启用，不可被成员使用。
	if code, out = do(http.MethodPost, "/declarative-apps", body("1.0.0", digest), false); code != http.StatusCreated {
		t.Fatalf("import = %d %v", code, out)
	}
	rec, _ := out["plugin"].(map[string]any)
	if rec["enabled"] == true || rec["approved_by_operator"] == true {
		t.Fatalf("imported app must be inert: %v", rec)
	}

	// 4. 通用入口拒绝 local.*；批准需要 Step-Up 与匹配的摘要。
	if code, _ = do(http.MethodPost, "/plugins/local.demo/enable", `{}`, true); code != http.StatusConflict {
		t.Fatalf("generic enable on local.* = %d, want 409", code)
	}
	if code, _ = do(http.MethodPost, "/declarative-apps/local.demo/approve", `{"digest":"`+digest+`"}`, false); code != http.StatusUnauthorized {
		t.Fatalf("approve without step-up = %d, want 401", code)
	}
	if code, _ = do(http.MethodPost, "/declarative-apps/local.demo/approve", `{"digest":"sha256:`+strings.Repeat("2", 64)+`"}`, true); code != http.StatusConflict {
		t.Fatalf("approve with wrong digest = %d, want 409", code)
	}
	if code, _ = do(http.MethodPost, "/declarative-apps/local.demo/approve", `{"digest":"`+digest+`","enabled":true}`, true); code != http.StatusBadRequest {
		t.Fatalf("approve with unknown field = %d, want 400", code)
	}
	if code, out = do(http.MethodPost, "/declarative-apps/local.demo/approve", `{"digest":"`+digest+`"}`, true); code != http.StatusOK {
		t.Fatalf("approve = %d %v", code, out)
	}
	rec, _ = out["plugin"].(map[string]any)
	if rec["enabled"] != true {
		t.Fatalf("approved app must be enabled: %v", rec)
	}

	// 5. 非声明式 ID 在入口就被拒绝。
	if code, _ = do(http.MethodGet, "/declarative-apps/crm", "", false); code != http.StatusBadRequest {
		t.Fatalf("non local id = %d, want 400", code)
	}

	// 6. 新版本暂存：旧版本继续运行，需再次批准。
	prev2Code, out := do(http.MethodPost, "/declarative-apps/preview", body("1.1.0", ""), false)
	digest2 := out["preview"].(map[string]any)["digest"].(string)
	if prev2Code != http.StatusOK {
		t.Fatalf("preview v2 = %d", prev2Code)
	}
	if code, out = do(http.MethodPost, "/declarative-apps", body("1.1.0", digest2), false); code != http.StatusCreated || out["staged"] != true {
		t.Fatalf("import v2 = %d %v", code, out)
	}
	code, out = do(http.MethodGet, "/declarative-apps/local.demo", "", false)
	if code != http.StatusOK || out["pending_digest"] != digest2 {
		t.Fatalf("get with pending = %d %v", code, out)
	}
	// 暂存期间 plugin.manifest 仍是运行中的 1.0.0，待审阅的版本号与权限来自 pending_*。
	if m, _ := out["plugin"].(map[string]any)["manifest"].(map[string]any); m["version"] != "1.0.0" {
		t.Fatalf("running manifest during staging = %v", m["version"])
	}
	if out["pending_version"] != "1.1.0" {
		t.Fatalf("pending_version = %v", out["pending_version"])
	}
	if pp, ok := out["pending_permissions"].(map[string]any); !ok || len(pp["collections"].([]any)) == 0 {
		t.Fatalf("pending_permissions = %v", out["pending_permissions"])
	}
	if code, _ = do(http.MethodPost, "/declarative-apps/local.demo/approve", `{"digest":"`+digest2+`"}`, true); code != http.StatusOK {
		t.Fatalf("approve v2 = %d", code)
	}
	code, out = do(http.MethodGet, "/declarative-apps/local.demo/versions", "", false)
	if vs, _ := out["versions"].([]any); code != http.StatusOK || len(vs) != 2 {
		t.Fatalf("versions = %d %v", code, out)
	}
	if code, _ = do(http.MethodPost, "/declarative-apps/local.demo/rollback", `{"version":"1.0.0"}`, false); code != http.StatusUnauthorized {
		t.Fatalf("rollback without step-up = %d, want 401", code)
	}
	if code, out = do(http.MethodPost, "/declarative-apps/local.demo/rollback", `{"version":"1.0.0"}`, true); code != http.StatusOK {
		t.Fatalf("rollback = %d %v", code, out)
	}

	// 7. 导出、停用、卸载（数据保留）。
	code, out = do(http.MethodGet, "/declarative-apps/local.demo/export", "", false)
	if m, _ := out["manifest"].(map[string]any); code != http.StatusOK || m["id"] != "local.demo" || out["digest"] != digest {
		t.Fatalf("export = %d %v", code, out)
	}
	if code, _ = do(http.MethodPost, "/declarative-apps/local.demo/disable", ``, false); code != http.StatusOK {
		t.Fatalf("disable = %d", code)
	}
	if code, _ = do(http.MethodDelete, "/declarative-apps/local.demo", ``, false); code != http.StatusUnauthorized {
		t.Fatalf("uninstall without step-up = %d, want 401", code)
	}
	if code, out = do(http.MethodDelete, "/declarative-apps/local.demo", ``, true); code != http.StatusOK || out["data_kept"] != true {
		t.Fatalf("uninstall = %d %v", code, out)
	}
	if code, _ = do(http.MethodGet, "/declarative-apps/local.demo", "", false); code != http.StatusNotFound {
		t.Fatalf("get after uninstall = %d, want 404", code)
	}

	// 8. 审计：每个有状态操作都留痕。
	auditor.mu.Lock()
	got := strings.Join(auditor.actions, ",")
	auditor.mu.Unlock()
	for _, want := range []string{"declarative_import:local.demo", "declarative_approve:local.demo", "declarative_rollback:local.demo", "declarative_disable:local.demo", "declarative_uninstall:local.demo"} {
		if !strings.Contains(got, want) {
			t.Fatalf("audit log %q is missing %q", got, want)
		}
	}
}
