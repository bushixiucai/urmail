package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const declHandlerManifest = `{
  "schema_version": 5, "kind": "plugin", "runtime": "declarative",
  "id": "local.crm", "name": "CRM", "version": "1.0.0", "publisher": "local",
  "compatibility": {"urmail_version": ">=2.7.0", "dsl": ">=1.0.0"},
  "collections": [{"name": "customers", "schema_version": 1,
    "schema": {"type": "object", "required": ["name"], "properties": {"name": {"type": "string", "maxLength": 100}}},
    "indexes": [], "visibility": ["owner", "app"]}],
  "views": [{"id": "customers", "title": "客户", "dsl": {"dsl": 1,
    "data": {"rows": {"kind": "collection", "collection": "customers", "limit": 5}},
    "root": {"type": "table", "source": "rows", "columns": [{"label": "名称", "value": {"$expr": "row.name"}}]}}}],
  "operations": [
    {"id": "add_customer", "kind": "collection.insert", "collection": "customers", "fields": ["name"]},
    {"id": "drop_customer", "kind": "collection.delete", "collection": "customers"}
  ]
}`

type declPlugins struct{ rec plugin.PluginRecord }

func (p declPlugins) GetPlugin(context.Context, string) (plugin.PluginRecord, error) {
	return p.rec, nil
}

type declAccess struct {
	enabled bool
	granted bool
}

func (a declAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return a.enabled, nil
}

func (a declAccess) HasDelegatedScopes(context.Context, int64, int64, string, []string) (bool, error) {
	return a.granted, nil
}

// declColl 只实现数据面会用到的方法并计数：断言「被拒绝的请求从未触达集合服务」。
type declColl struct {
	declarative.Collections
	queries, writes atomic.Int32
}

func (c *declColl) Query(context.Context, collectionsvc.Caller, string, dc.QuerySpec) (*collectionsvc.QueryResult, error) {
	c.queries.Add(1)
	return &collectionsvc.QueryResult{}, nil
}

func (c *declColl) Delete(context.Context, collectionsvc.Caller, collectionsvc.DeleteInput) (*collectionsvc.Record, error) {
	c.writes.Add(1)
	return &collectionsvc.Record{}, nil
}

func (c *declColl) Insert(context.Context, collectionsvc.Caller, collectionsvc.InsertInput) (*collectionsvc.Record, error) {
	c.writes.Add(1)
	return &collectionsvc.Record{}, nil
}

type declWorkspace struct{}

func (declWorkspace) Execute(context.Context, pluginapi.Caller, string, pluginapi.Request) (pluginapi.Result, error) {
	return pluginapi.Result{}, nil
}

type declFixture struct {
	t      *testing.T
	router *gin.Engine
	coll   *declColl
	access *declAccess
	plugin *declPlugins
}

func newDeclFixture(t *testing.T, session bool) *declFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	m, err := plugin.ParseDeclarativeManifest([]byte(declHandlerManifest))
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	f := &declFixture{t: t, coll: &declColl{}, access: &declAccess{enabled: true, granted: true}}
	approved := append([]string(nil), m.DelegatedScopes...)
	f.plugin = &declPlugins{rec: plugin.PluginRecord{
		ID: "local.crm", Publisher: plugin.LocalPublisher, Enabled: true, Status: plugin.StatusRunning,
		ApprovedByOperator: true, ActiveVersion: "1.0.0", ApprovedScopes: approved, Manifest: m,
	}}
	h := &DeclarativeRuntimeHandler{Runtime: &declarative.Runtime{
		Plugins: f.plugin, Access: f.access, Collections: f.coll, Workspace: declWorkspace{},
	}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if session {
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "alice@example.com"})
		}
		c.Next()
	})
	h.RegisterRoutes(r.Group("/api/v1/mailbox"))
	f.router = r
	return f
}

func (f *declFixture) do(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(f.t.Context(), method, "/api/v1/mailbox/apps/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	f.router.ServeHTTP(w, req)
	return w
}

func TestDeclarativeRuntimeRequiresMemberSession(t *testing.T) {
	f := newDeclFixture(t, false)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "local.crm/views"}, {http.MethodPost, "local.crm/query"}, {http.MethodPost, "local.crm/actions"},
	} {
		if w := f.do(tc.method, tc.path, `{}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s = %d, want 401", tc.method, tc.path, w.Code)
		}
	}
}

func TestDeclarativeRuntimeViewsAreUnsignedAndNoStore(t *testing.T) {
	f := newDeclFixture(t, true)
	w := f.do(http.MethodGet, "local.crm/views", "")
	if w.Code != http.StatusOK {
		t.Fatalf("views = %d: %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
	if !strings.Contains(w.Body.String(), `"unsigned":true`) {
		t.Fatalf("views must mark the app unsigned: %s", w.Body)
	}
}

// 客户端提交的集合名 / 过滤器 / 主体字段一律 400（不是被忽略），且不触达集合服务。
func TestDeclarativeRuntimeRejectsClientChosenTargets(t *testing.T) {
	f := newDeclFixture(t, true)
	for name, tc := range map[string]struct{ path, body string }{
		"query collection":  {"local.crm/query", `{"view":"customers","source":"rows","collection":"secrets"}`},
		"query filter":      {"local.crm/query", `{"view":"customers","source":"rows","filter":[{"field":"name","op":"eq","value":"x"}]}`},
		"query tenant":      {"local.crm/query", `{"view":"customers","source":"rows","tenant_id":2}`},
		"action collection": {"local.crm/actions", `{"operation":"add_customer","params":{"name":"x"},"collection":"secrets","request_id":"r1"}`},
		"action mailbox":    {"local.crm/actions", `{"operation":"add_customer","params":{"name":"x"},"mailbox_id":7,"request_id":"r1"}`},
		"trailing data":     {"local.crm/query", `{"view":"customers","source":"rows"}{"x":1}`},
	} {
		w := f.do(http.MethodPost, tc.path, tc.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "INVALID_PARAMS") {
			t.Fatalf("%s: %d %s, want 400 INVALID_PARAMS", name, w.Code, w.Body)
		}
	}
	if f.coll.queries.Load() != 0 || f.coll.writes.Load() != 0 {
		t.Fatalf("rejected requests reached the collection service: q=%d w=%d", f.coll.queries.Load(), f.coll.writes.Load())
	}
}

func TestDeclarativeRuntimeBodyLimit(t *testing.T) {
	f := newDeclFixture(t, true)
	big := `{"view":"customers","source":"rows","state":{"a":"` + strings.Repeat("x", declarativeMaxBodyBytes) + `"}}`
	if w := f.do(http.MethodPost, "local.crm/query", big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d, want 413", w.Code)
	}
}

func TestDeclarativeRuntimeAuthorizationDenials(t *testing.T) {
	query := `{"view":"customers","source":"rows"}`
	t.Run("not a declarative app id", func(t *testing.T) {
		f := newDeclFixture(t, true)
		if w := f.do(http.MethodPost, "crm/query", query); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "INVALID_PLUGIN_ID") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("disabled app", func(t *testing.T) {
		f := newDeclFixture(t, true)
		f.plugin.rec.Enabled = false
		if w := f.do(http.MethodPost, "local.crm/query", query); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "APP_DISABLED") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("unapproved app", func(t *testing.T) {
		f := newDeclFixture(t, true)
		f.plugin.rec.ApprovedByOperator = false
		if w := f.do(http.MethodPost, "local.crm/query", query); w.Code != http.StatusForbidden {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("not enabled for this mailbox", func(t *testing.T) {
		f := newDeclFixture(t, true)
		f.access.enabled = false
		if w := f.do(http.MethodPost, "local.crm/query", query); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "APP_DISABLED") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("member has not granted the scope", func(t *testing.T) {
		f := newDeclFixture(t, true)
		f.access.granted = false
		if w := f.do(http.MethodPost, "local.crm/query", query); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "DELEGATED_SCOPE_DENIED") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("admin did not approve the scope", func(t *testing.T) {
		f := newDeclFixture(t, true)
		f.plugin.rec.ApprovedScopes = nil
		if w := f.do(http.MethodPost, "local.crm/query", query); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "SCOPE_DENIED") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("unknown view and source", func(t *testing.T) {
		f := newDeclFixture(t, true)
		if w := f.do(http.MethodPost, "local.crm/query", `{"view":"nope","source":"rows"}`); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "UNKNOWN_VIEW") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if w := f.do(http.MethodPost, "local.crm/query", `{"view":"customers","source":"nope"}`); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "UNKNOWN_SOURCE") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

func TestDeclarativeRuntimeActionGates(t *testing.T) {
	f := newDeclFixture(t, true)
	// 写入必须带 request_id。
	if w := f.do(http.MethodPost, "local.crm/actions", `{"operation":"add_customer","params":{"name":"x"}}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "REQUEST_ID_REQUIRED") {
		t.Fatalf("missing request_id: %d %s", w.Code, w.Body)
	}
	// 未登记的操作。
	if w := f.do(http.MethodPost, "local.crm/actions", `{"operation":"evil","request_id":"r"}`); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "UNKNOWN_OPERATION") {
		t.Fatalf("unknown op: %d %s", w.Code, w.Body)
	}
	// 删除必须经确认：428，且未触达集合服务。
	w := f.do(http.MethodPost, "local.crm/actions", `{"operation":"drop_customer","params":{"id":"x"},"request_id":"r2"}`)
	if w.Code != http.StatusPreconditionRequired || !strings.Contains(w.Body.String(), "CONFIRMATION_REQUIRED") {
		t.Fatalf("unconfirmed delete: %d %s", w.Code, w.Body)
	}
	if f.coll.writes.Load() != 0 {
		t.Fatal("unconfirmed delete reached the collection service")
	}
	// 合法写入通过。
	if w := f.do(http.MethodPost, "local.crm/actions", `{"operation":"add_customer","params":{"name":"x"},"request_id":"r3"}`); w.Code != http.StatusOK {
		t.Fatalf("insert: %d %s", w.Code, w.Body)
	}
	if f.coll.writes.Load() != 1 {
		t.Fatalf("writes = %d, want 1", f.coll.writes.Load())
	}
}

// 工作台应用列表把声明式自建应用标为 render_mode=declarative + unsigned，前端据此走 /mailbox/apps/:id/*。
func TestWorkspaceAppsMarksDeclarativeAppsUnsigned(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m, err := plugin.ParseDeclarativeManifest([]byte(declHandlerManifest))
	if err != nil {
		t.Fatal(err)
	}
	catalog := &stubWorkspacePluginCatalogStore{
		mailboxDomain: 10,
		plugins: map[string]plugin.PluginRecord{
			"local.crm": {ID: "local.crm", Version: "1.0.0", Publisher: plugin.LocalPublisher, Enabled: true, Status: plugin.StatusRunning, Manifest: m},
		},
	}
	h := &WorkspacePluginsHandler{PluginStore: catalog, AccessStore: newStubWorkspaceAccessStore()}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 101, Address: "u@example.com"})
		c.Next()
	})
	h.RegisterMailboxRoutes(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/apps", nil))
	var resp struct {
		Apps []WorkspaceAppItem `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Apps) != 1 {
		t.Fatalf("apps: %v %s", err, w.Body)
	}
	if got := resp.Apps[0]; got.RenderMode != "declarative" || !got.Unsigned || got.Entry != "" {
		t.Fatalf("declarative app item = %+v", got)
	}
}
