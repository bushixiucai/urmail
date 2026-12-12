package declarative_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/appext"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/declarative"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 声明式运行时的数据库夹具：真实的迁移、RLS、集合服务、任务队列与通知，不使用任何内存替身。
//
//	m1, m2 : 域名 d1，同属部门 dept
//	m3     : 域名 d2，不在部门内；未授予应用任何 scope
const appID = "local.crm"

type noopBinder struct{}

func (noopBinder) BindClient(context.Context, int64, string, []string) (string, string, error) {
	return "", "", nil
}

// fakeWorkspace 记录工作台调用（工作台 API 自身在 pluginapi 包里测试；这里只验证数据面传给它的主体与载荷）。
type fakeWorkspace struct {
	calls []workspaceCall
}

type workspaceCall struct {
	caller pluginapi.Caller
	op     string
	req    pluginapi.Request
}

func (f *fakeWorkspace) Execute(_ context.Context, c pluginapi.Caller, op string, req pluginapi.Request) (pluginapi.Result, error) {
	f.calls = append(f.calls, workspaceCall{c, op, req})
	return pluginapi.Result{Data: json.RawMessage(`{"id":1}`)}, nil
}

type harness struct {
	t        *testing.T
	ctx      context.Context
	platform *db.Pool
	store    *plugin.PGStore
	svc      *plugin.Service
	coll     *collectionsvc.Service
	access   *plugin.PGWorkspaceAccessStore
	rt       *declarative.Runtime
	ws       *fakeWorkspace
	tenant   int64
	m1, m2   int64
	m3       int64
	dept     int64
	d1, d2   int64
}

func (h *harness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.platform.Pool.Exec(h.ctx, q, args...); err != nil {
		h.t.Fatalf("%s: %v", q, err)
	}
}

func (h *harness) id(q string, args ...any) int64 {
	h.t.Helper()
	var v int64
	if err := h.platform.Pool.QueryRow(h.ctx, q, args...).Scan(&v); err != nil {
		h.t.Fatalf("%s: %v", q, err)
	}
	return v
}

// testManifest 是夹具应用：两个带索引的集合、一个 DSL 视图（含创建 / 更新 / 删除动作）、白名单操作与两个提醒。
const testManifest = `{
  "schema_version": 5, "kind": "plugin", "runtime": "declarative",
  "id": "local.crm", "name": "轻量 CRM", "version": "1.0.0", "publisher": "local",
  "compatibility": {"urmail_version": ">=2.7.0", "dsl": ">=1.0.0"},
  "collections": [
    {"name": "customers", "schema_version": 1,
     "schema": {"type": "object", "required": ["name"], "properties": {
        "name": {"type": "string", "maxLength": 100, "searchable": true},
        "stage": {"type": "string", "enum": ["lead", "won"]},
        "amount": {"type": "integer", "minimum": 0, "maximum": 1000000}}},
     "indexes": [{"name": "by_stage", "fields": ["stage"]}, {"name": "by_amount", "fields": ["amount"]}],
     "visibility": ["owner", "app"]},
    {"name": "followups", "schema_version": 1,
     "schema": {"type": "object", "required": ["customer", "due_at"], "properties": {
        "customer": {"type": "string", "maxLength": 100},
        "due_at": {"type": "string", "format": "date-time"}}},
     "indexes": [{"name": "by_due", "fields": ["due_at"]}],
     "visibility": ["owner", "app"]},
    {"name": "events", "schema_version": 1,
     "schema": {"type": "object", "required": ["title", "day"], "properties": {
        "title": {"type": "string", "maxLength": 100},
        "day": {"type": "string", "format": "date"}}},
     "indexes": [{"name": "by_day", "fields": ["day"]}],
     "visibility": ["owner", "app", "scoped"]}
  ],
  "views": [
    {"id": "customers", "title": "客户", "dsl": {
       "dsl": 1,
       "state": {"stage": "lead", "sel": ""},
       "data": {
         "rows": {"kind": "collection", "collection": "customers",
                  "filter": [{"field": "stage", "op": "eq", "value": {"$expr": "state.stage"}}],
                  "sort": [{"field": "amount", "dir": "desc"}], "limit": 2},
         "stats": {"kind": "collection", "collection": "customers",
                  "aggregate": {"group_by": ["stage"], "aggregates": [{"fn": "count", "as": "n"}]}},
         "consts": {"kind": "static", "items": [{"label": "x"}]}},
       "root": {"type": "stack", "children": [
         {"type": "table", "source": "rows", "columns": [{"label": "名称", "value": {"$expr": "row.name"}}]},
         {"type": "form", "id": "newc", "fields": [{"name": "name", "type": "text", "label": "名称"}, {"name": "amount", "type": "number", "label": "金额"}],
          "on_submit": [{"type": "submit_form", "form": "newc", "values": {"stage": "lead"},
                         "target": {"kind": "collection", "collection": "customers", "mode": "create"}}]},
         {"type": "button", "label": "赢单", "on_click": [{"type": "submit_form", "values": {"stage": "won"},
                         "target": {"kind": "collection", "collection": "customers", "mode": "update", "id": {"$expr": "state.sel"}}}]},
         {"type": "button", "label": "删除", "tone": "danger", "on_click": [{"type": "submit_form", "values": {"stage": "lead"},
                         "target": {"kind": "collection", "collection": "customers", "mode": "delete", "id": {"$expr": "state.sel"}}}]}
       ]}}}
  ],
  "operations": [
    {"id": "add_customer", "kind": "collection.insert", "collection": "customers", "fields": ["name", "amount"], "fixed": {"stage": "lead"}},
    {"id": "rename_customer", "kind": "collection.update", "collection": "customers", "fields": ["name"]},
    {"id": "drop_customer", "kind": "collection.delete", "collection": "customers"},
    {"id": "add_task", "kind": "workspace.task.create", "fields": ["title", "due_at"]},
    {"id": "ping", "kind": "notify", "notification_type": "followup.due", "title": "你好"},
    {"id": "go", "kind": "navigate", "target": "customers"},
    {"id": "compose", "kind": "open_composer", "fields": ["to", "subject"]}
  ],
  "nav": [{"id": "home", "label": "客户", "view": "customers", "order": 1}],
  "notification_sources": [{"type": "followup.due", "label": "跟进到期", "default_channels": ["inapp"]}],
  "reminders": [
    {"id": "followup_due", "collection": "followups", "date_field": "due_at", "lead": "1d",
     "title_template": "跟进到期：{customer}", "notify": "owner", "notification_type": "followup.due"},
    {"id": "event_day", "collection": "events", "date_field": "day", "lead": "1d",
     "title_template": "活动：{title}", "notify": "scoped"}
  ]
}`

func newBaseHarness(t *testing.T) *harness {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	h := &harness{t: t, ctx: t.Context(), platform: platform, ws: &fakeWorkspace{}}
	pool := platform.Pool
	brand := h.id("INSERT INTO brands(slug,name) VALUES('decl','Decl') RETURNING id")
	h.tenant = h.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'T1','decl-t1','active') RETURNING id", plugin.BuiltinTenantID, brand)
	h.d1 = h.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'a.test','active','x',now()) RETURNING id", h.tenant)
	h.d2 = h.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'b.test','active','x',now()) RETURNING id", h.tenant)
	mk := func(domain int64, local, fqdn string) int64 {
		return h.id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,$3,$4,'x') RETURNING id", h.tenant, domain, local, local+"@"+fqdn)
	}
	h.m1 = mk(h.d1, "one", "a.test")
	h.m2 = mk(h.d1, "two", "a.test")
	h.m3 = mk(h.d2, "three", "b.test")
	h.dept = h.id("INSERT INTO identity.departments(tenant_id,name,slug) VALUES($1,'Dept','dept') RETURNING id", h.tenant)
	h.exec("INSERT INTO identity.department_members(department_id,mailbox_id) VALUES($1,$2),($1,$3)", h.dept, h.m1, h.m2)

	h.store = plugin.NewPGStore(pool)
	svc, err := plugin.NewService(h.store, noopBinder{})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetCoreVersion("2.7.0")
	h.coll = collectionsvc.NewService(pool)
	svc.SetCollectionReconciler(collectionsvc.PluginReconciler{Service: h.coll, TenantID: plugin.BuiltinTenantID})
	h.svc = svc
	h.access = plugin.NewPGWorkspaceAccessStore(pool)

	return h
}

// newHarness 在基础夹具上安装 testManifest（导入 + 批准 + 全员可见 + m1/m2 授权）。
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := newBaseHarness(t)
	h.install(testManifest)
	return h
}

// install 走服务层导入并批准清单，开放全员可见，给 m1/m2 授予读写与任务 scope，并装配数据面运行时。
func (h *harness) install(manifest string) {
	h.t.Helper()
	t, svc := h.t, h.svc
	raw := []byte(manifest)
	digest, err := plugin.DeclarativeDigest(raw)
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.ImportDeclarative(h.ctx, raw, digest)
	if err != nil {
		t.Fatalf("ImportDeclarative: %v", err)
	}
	if _, err = svc.ApproveDeclarative(h.ctx, appID, res.Package.Digest); err != nil {
		t.Fatalf("ApproveDeclarative: %v", err)
	}
	if _, err = h.access.SetAppPolicy(h.ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: appID, VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}
	grant := []string{"collections:read", "collections:write", "workspace.tasks:write"}
	for _, m := range []int64{h.m1, h.m2} {
		h.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,added_to_workspace,granted_scopes) VALUES($1,$2,$3,true,$4)`, h.tenant, m, appID, grant)
	}
	h.buildRuntime()
}

// buildRuntime 装配成员数据面运行时（真实服务；工作台 API 用记录型替身）。
func (h *harness) buildRuntime() {
	h.rt = &declarative.Runtime{
		Plugins: h.store, Access: h.access, Collections: h.coll, Workspace: h.ws,
		Notifier:  workspace.Notifications{Pool: h.platform, Access: h.access},
		Directory: declarative.NewPGDirectory(h.platform.Pool),
		Audit:     &pluginapi.PGAuditSink{Pool: h.platform.Pool},
	}
}

func (h *harness) caller(mailbox int64) collectionsvc.Caller {
	return collectionsvc.Caller{TenantID: h.tenant, AppID: appID, MailboxID: mailbox}
}

func (h *harness) insert(mailbox int64, collection, data string, vis dc.Visibility, scope *collectionsvc.Scope) *collectionsvc.Record {
	h.t.Helper()
	rec, err := h.coll.Insert(h.ctx, h.caller(mailbox), collectionsvc.InsertInput{
		RequestID: "seed-" + collection + "-" + data, Collection: collection, Data: json.RawMessage(data), Visibility: vis, Scope: scope,
	})
	if err != nil {
		h.t.Fatalf("seed insert %s: %v", data, err)
	}
	return rec
}

// jobsRunner 构造用真实任务表与真实执行器的调度器（时间可控）。
func (h *harness) jobsRunner(now time.Time) *appext.JobRunner {
	return &appext.JobRunner{
		Store: appext.NewPGJobStore(h.platform.Pool), Plugins: h.store, Access: h.access,
		Host: &declarative.JobExecutor{Runner: &declarative.ReminderRunner{
			Plugins: h.store, Collections: h.coll,
			Notifier:  workspace.Notifications{Pool: h.platform, Access: h.access},
			Directory: declarative.NewPGDirectory(h.platform.Pool),
			Now:       func() time.Time { return now },
		}},
		Now: func() time.Time { return now },
	}
}

func (h *harness) scheduler(now time.Time) *declarative.Scheduler {
	return &declarative.Scheduler{
		Apps: h.store, Scanner: h.coll,
		Jobs:      &appext.JobService{Store: appext.NewPGJobStore(h.platform.Pool), Plugins: h.store, Access: h.access, Now: func() time.Time { return now }},
		Directory: declarative.NewPGDirectory(h.platform.Pool),
		Now:       func() time.Time { return now },
	}
}

func (h *harness) notifications(mailbox int64) []string {
	h.t.Helper()
	rows, err := h.platform.Pool.Query(h.ctx, `SELECT params->>'title' FROM workspace.notifications WHERE mailbox_id=$1 AND source_app=$2 ORDER BY id`, mailbox, "plugin:"+appID)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// drain 反复执行调度器直到没有到期任务（每应用并发上限会让一轮只处理一部分），返回处理的任务总数。
func (h *harness) drain(r *appext.JobRunner) int {
	h.t.Helper()
	total := 0
	for range 20 {
		n, err := r.Tick(h.ctx)
		if err != nil {
			h.t.Fatalf("runner tick: %v", err)
		}
		if n == 0 {
			return total
		}
		total += n
	}
	h.t.Fatal("job runner did not drain")
	return total
}
