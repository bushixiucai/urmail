package handlers

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// 声明式应用的槽位视图必须在 GET /workspace/ui-actions 里以 `view`（与 `title`）下发：
// 前端只凭 `view` 决定「用 DSL 渲染器打开面板」而不是加载 iframe 页面。
func TestDeclarativeSlotActionsCarryViewPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 214)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// 一个已批准、运行中的声明式应用：一个带 slot 的视图、一个普通整页视图、一个不在白名单里的 slot。
	manifest := `{"schema_version":5,"kind":"plugin","runtime":"declarative","id":"local.crm","publisher":"local","delegated_scopes":["collections:read"],
	 "views":[
	  {"id":"card","title":"客户卡","dsl":{"dsl":1,"slot":"contacts.card","root":{"type":"text","value":"x"}}},
	  {"id":"page","title":"整页","dsl":{"dsl":1,"root":{"type":"text","value":"x"}}},
	  {"id":"cmd","title":"命令","dsl":{"dsl":1,"slot":"command.actions","root":{"type":"text","value":"x"}}}]}`
	_, err = pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,publisher,image_digest,manifest,enabled,approved_by_operator,approved_scopes,status)
	 VALUES('local.crm','1.0.0','local','test',$1,true,true,ARRAY['collections:read'],'running')`, manifest)
	if err != nil {
		t.Fatal(err)
	}
	h := WorkspacePlatformHandler{PlatformPool: pool, Access: &workspaceAnyScopeAccess{}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 9, Address: "member@example.test"})
		c.Next()
	})
	h.RegisterMemberRoutes(r)

	list := func(path string) []map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, strings.NewReader("")))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		var out struct {
			Actions []map[string]any `json:"actions"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Actions
	}
	got := list("/workspace/ui-actions")
	if len(got) != 1 {
		t.Fatalf("only the slot view with a whitelisted slot is listed: %v", got)
	}
	a := got[0]
	if a["plugin_id"] != "local.crm" || a["point"] != "contacts.card" || a["view"] != "card" || a["title"] != "客户卡" || a["id"] != "view-card" {
		t.Fatalf("slot action = %v", a)
	}
	if _, hasPage := a["page"]; hasPage {
		t.Fatalf("a declarative slot action never carries an iframe page: %v", a)
	}
	// 安全模式下不出现。
	if got := list("/workspace/ui-actions?safe_mode=1"); len(got) != 0 {
		t.Fatalf("safe mode must hide declarative slot views: %v", got)
	}
	// 声明式槽位动作不是可调用的导出：invoke 不能把它当 provider 调用。
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, "POST", "/workspace/ui-actions/local.crm/view-card", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code < 400 {
		t.Fatalf("slot views must not be invokable: %d %s", w.Code, w.Body)
	}
}

type workspaceAnyScopeAccess struct{}

func (*workspaceAnyScopeAccess) IsEnabled(_ context.Context, _, _ string, _, _ int64) (bool, error) {
	return true, nil
}

func (*workspaceAnyScopeAccess) HasDelegatedScopes(_ context.Context, _, _ int64, _ string, _ []string) (bool, error) {
	return true, nil
}
