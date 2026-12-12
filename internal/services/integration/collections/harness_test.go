package collections_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/db"
	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// 集合测试夹具：两个租户、三个邮箱（两个同属一个部门）、两个启用应用与一个未启用应用。
//
//	tenant            : 主租户（t1）；另有 t2 的邮箱 other（跨租户用）
//	m1, m2            : 域名 d1；同属部门 dept；m1 还在群组 grp
//	m3                : 域名 d2；不在任何部门 / 群组
//	appA, appB        : 已启用并对全员开放
//	appOff            : 未启用
type harness struct {
	t        *testing.T
	ctx      context.Context
	platform *db.Pool
	svc      *collections.Service
	tenant   int64
	other    int64 // t2 的邮箱
	tenant2  int64
	m1, m2   int64
	m3       int64
	d1, d2   int64
	dept     int64
	grp      int64
}

const (
	appA   = "notes-app"
	appB   = "other-app"
	appOff = "off-app"
)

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

// newHarness 迁移到最新版本并构造夹具。
func newHarness(t *testing.T) *harness {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	return buildHarness(t, platform)
}

// newHarnessAt 只迁移到指定版本（迁移往返测试用）。
func newHarnessAt(t *testing.T, version uint) (*harness, string) {
	t.Helper()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, version)
	platform, err := db.OpenPlatform(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platform.Close)
	return buildHarness(t, platform), dsn
}

func buildHarness(t *testing.T, platform *db.Pool) *harness {
	h := &harness{t: t, ctx: t.Context(), platform: platform}
	h.svc = collections.NewService(platform.Pool)
	brand := h.id("INSERT INTO brands(slug,name) VALUES('coll','Coll') RETURNING id")
	h.tenant = h.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'T1','coll-t1','active') RETURNING id", plugin.BuiltinTenantID, brand)
	h.tenant2 = h.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'T2','coll-t2','active') RETURNING id", plugin.BuiltinTenantID+1, brand)
	h.d1 = h.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'a.test','active','x',now()) RETURNING id", h.tenant)
	h.d2 = h.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'b.test','active','x',now()) RETURNING id", h.tenant)
	d3 := h.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'c.test','active','x',now()) RETURNING id", h.tenant2)
	mk := func(tenant, domain int64, local, fqdn string) int64 {
		return h.id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,$3,$4,'x') RETURNING id", tenant, domain, local, local+"@"+fqdn)
	}
	h.m1 = mk(h.tenant, h.d1, "one", "a.test")
	h.m2 = mk(h.tenant, h.d1, "two", "a.test")
	h.m3 = mk(h.tenant, h.d2, "three", "b.test")
	h.other = mk(h.tenant2, d3, "other", "c.test")
	h.dept = h.id("INSERT INTO identity.departments(tenant_id,name,slug) VALUES($1,'Dept','dept') RETURNING id", h.tenant)
	h.exec("INSERT INTO identity.department_members(department_id,mailbox_id) VALUES($1,$2),($1,$3)", h.dept, h.m1, h.m2)
	h.grp = h.id("INSERT INTO identity.groups(tenant_id,name,slug) VALUES($1,'Grp','grp') RETURNING id", h.tenant)
	h.exec("INSERT INTO identity.group_members(group_id,mailbox_id) VALUES($1,$2)", h.grp, h.m1)
	access := plugin.NewPGWorkspaceAccessStore(platform.Pool)
	for _, app := range []struct {
		id      string
		enabled bool
	}{{appA, true}, {appB, true}, {appOff, false}} {
		status := "running"
		if !app.enabled {
			status = "stopped"
		}
		h.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator)
			VALUES($1,'1.0.0','sha256:' || repeat('a',64),'{}',$2,$3,'all',ARRAY[]::text[],true)`, app.id, app.enabled, status)
		if _, err := access.SetAppPolicy(h.ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: app.id, VisibilityMode: plugin.VisibilityAll}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *harness) caller(app string, mailbox int64) collections.Caller {
	tenant := h.tenant
	if mailbox == h.other {
		tenant = h.tenant2
	}
	return collections.Caller{TenantID: tenant, AppID: app, MailboxID: mailbox}
}

const tasksSchema = `{
  "type": "object",
  "required": ["title", "status"],
  "properties": {
    "title":  {"type": "string", "maxLength": 200, "searchable": true},
    "status": {"type": "string", "enum": ["open", "done", "later"]},
    "due":    {"type": "string", "format": "date-time"},
    "amount": {"type": "integer", "minimum": 0, "maximum": 1000000},
    "code":   {"type": "string", "maxLength": 40},
    "note":   {"type": "string"}
  }
}`

// declare 解析并 reconcile 一个集合声明。
func (h *harness) declare(app string, version int, mutate func(*dc.Declaration)) (*collections.ReconcileResult, error) {
	h.t.Helper()
	d := dc.Declaration{
		Name: "tasks", SchemaVersion: version, Schema: json.RawMessage(tasksSchema),
		Indexes: []dc.IndexDecl{
			{Name: "by_status_due", Fields: []string{"status", "due"}},
			{Name: "by_amount", Fields: []string{"amount"}},
			{Name: "by_code", Fields: []string{"code"}, Unique: true},
		},
		Visibility: []dc.Visibility{dc.VisibilityOwner, dc.VisibilityApp, dc.VisibilityScoped},
	}
	if mutate != nil {
		mutate(&d)
	}
	c, err := dc.ParseDeclaration(d)
	if err != nil {
		h.t.Fatalf("ParseDeclaration: %v", err)
	}
	return h.svc.Reconcile(h.ctx, h.tenant, app, "1.0."+fmt.Sprint(version), []*dc.Collection{c})
}

func (h *harness) mustDeclare(app string, version int, mutate func(*dc.Declaration)) {
	h.t.Helper()
	if _, err := h.declare(app, version, mutate); err != nil {
		h.t.Fatalf("Reconcile: %v", err)
	}
}

func (h *harness) insert(app string, mailbox int64, reqID, data string, vis dc.Visibility, scope *collections.Scope) (*collections.Record, error) {
	return h.svc.Insert(h.ctx, h.caller(app, mailbox), collections.InsertInput{
		RequestID: reqID, Collection: "tasks", Data: json.RawMessage(data), Visibility: vis, Scope: scope,
	})
}

func (h *harness) mustInsert(app string, mailbox int64, reqID, data string, vis dc.Visibility, scope *collections.Scope) *collections.Record {
	h.t.Helper()
	rec, err := h.insert(app, mailbox, reqID, data, vis, scope)
	if err != nil {
		h.t.Fatalf("Insert: %v", err)
	}
	return rec
}

// pgCode 提取数据库错误的 SQLSTATE。
func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func code(err error) string {
	if e, ok := dc.AsError(err); ok {
		return e.Code
	}
	if err == nil {
		return ""
	}
	return "NOT_A_COLLECTION_ERROR: " + err.Error()
}

func expectCode(t *testing.T, err error, want string) {
	t.Helper()
	if got := code(err); got != want {
		t.Fatalf("error code = %q (%v), want %q", got, err, want)
	}
}

// asMember 在受限角色（urmail_app）事务里执行 fn，结束后总是回滚：
// 用来模拟「绕过服务层直接写 SQL」。连接池很小，所以事务必须及时释放。
func (h *harness) asMember(tenant, mailbox int64, fn func(tx pgx.Tx)) {
	h.t.Helper()
	tx, err := h.platform.Pool.Begin(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err = tx.Exec(h.ctx, `SELECT set_config('urmail.tenant_id',$1,true), set_config('urmail.mailbox_id',$2,true)`, fmt.Sprint(tenant), fmt.Sprint(mailbox)); err != nil {
		h.t.Fatal(err)
	}
	if _, err = tx.Exec(h.ctx, `SET LOCAL ROLE urmail_app`); err != nil {
		h.t.Fatal(err)
	}
	fn(tx)
}
