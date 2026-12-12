package pluginapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/services/identity/org"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const testApp = "wsapp"

var memberScopes = []string{
	"workspace.tasks:read", "workspace.tasks:write", "workspace.tasks:delete", "workspace.tasks:bulk_write",
	"workspace.notes:read", "workspace.notes:write", "workspace.notes:delete",
	"workspace.calendar:read", "workspace.calendar:write", "workspace.calendar:delete",
	"workspace.contacts:read", "workspace.contacts:write", "workspace.contacts:delete",
	"workspace.directory:read",
}

var orgScopes = []string{
	"app:workspace.tasks.read", "app:workspace.notes.read", "app:workspace.directory.read",
}

type fixture struct {
	t        *testing.T
	ctx      context.Context
	platform *db.Pool
	app      *db.Pool
	pool     *pgxpool.Pool
	tenant   int64
	d1, d2   int64
	m1, m2   int64 // m1 在 d1，m2 在 d2
	m3       int64 // d1，未授予任何 delegated scope
	access   *plugin.PGWorkspaceAccessStore
	api      *pluginapi.API
	grants   *pluginapi.PGGrantStore
	gate     *fakeGate
}

type fakeGate struct{ deny error }

func (g *fakeGate) AuthorizeMailbox(context.Context, string, int64, string) error { return g.deny }

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) id(query string, args ...any) int64 {
	f.t.Helper()
	var v int64
	if err := f.pool.QueryRow(f.ctx, query, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return v
}

func newFixture(t *testing.T, limits pluginapi.Limits) *fixture {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	f := &fixture{t: t, ctx: t.Context(), platform: platform, app: app, pool: platform.Pool, gate: &fakeGate{}}
	// 网关侧固定使用内置租户 ID，夹具必须与之一致。
	brand := f.id("INSERT INTO brands(slug,name) VALUES('ws-api','WS API') RETURNING id")
	f.tenant = f.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'WS API','ws-api','active') RETURNING id",
		plugin.BuiltinTenantID, brand)
	dom := func(name string) int64 {
		return f.id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,$2,'active','x',now()) RETURNING id", f.tenant, name)
	}
	f.d1, f.d2 = dom("first.test"), dom("second.test")
	mb := func(d int64, local, domain string) int64 {
		return f.id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,$3,$4,'x') RETURNING id",
			f.tenant, d, local, local+"@"+domain)
	}
	f.m1, f.m2, f.m3 = mb(f.d1, "m1", "first.test"), mb(f.d2, "m2", "second.test"), mb(f.d1, "m3", "first.test")

	manifest, _ := json.Marshal(map[string]any{
		"scopes":           append(append([]string{}, memberScopes...), orgScopes...),
		"delegated_scopes": memberScopes,
	})
	approved := append(append([]string{}, memberScopes...), orgScopes...)
	f.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator)
		VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',$3,true)`, testApp, string(manifest), approved)
	f.access = plugin.NewPGWorkspaceAccessStore(f.pool)
	f.setPolicy(plugin.VisibilityPolicy{PluginID: testApp, VisibilityMode: plugin.VisibilityAll})
	for _, m := range []int64{f.m1, f.m2} {
		f.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES($1,$2,$3,$4)`,
			f.tenant, m, testApp, memberScopes)
	}
	// m3 加入了应用，但没有授予任何 delegated scope。
	f.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES($1,$2,$3,'{}')`,
		f.tenant, f.m3, testApp)

	orgSvc, err := org.NewService(org.NewPGStore(f.pool))
	if err != nil {
		t.Fatal(err)
	}
	f.grants = pluginapi.NewPGGrantStore(f.pool)
	f.api = pluginapi.New(pluginapi.Deps{
		Apps:      pluginapi.PluginAppDirectory{Plugins: plugin.NewPGStore(f.pool)},
		Access:    f.access,
		Gate:      f.gate,
		Mailboxes: pluginapi.NewPGMailboxDirectory(f.pool),
		Grants:    f.grants,
		Idem:      pluginapi.NewPGIdempotencyStore(f.pool),
		Audit:     &pluginapi.PGAuditSink{Pool: f.pool},
		Workspace: workspace.NewService(workspace.NewPGStore(f.pool)),
		Org:       orgSvc,
		OrgStore:  org.NewPGStore(f.pool),
		Scoper:    platform,
		Limits:    limits,
	})
	return f
}

func (f *fixture) setPolicy(p plugin.VisibilityPolicy) {
	f.t.Helper()
	if _, err := f.access.SetAppPolicy(f.ctx, plugin.AppPlugin, p); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) delegated(m int64) pluginapi.Caller {
	return pluginapi.Caller{Kind: pluginapi.PrincipalDelegated, AppID: testApp, TenantID: f.tenant, MailboxID: m}
}

func (f *fixture) service() pluginapi.Caller {
	return pluginapi.Caller{Kind: pluginapi.PrincipalAppService, AppID: testApp, TenantID: f.tenant}
}

func (f *fixture) call(c pluginapi.Caller, op, requestID string, payload any) (pluginapi.Result, error) {
	f.t.Helper()
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			f.t.Fatal(err)
		}
		raw = b
	}
	return f.api.Execute(f.ctx, c, op, pluginapi.Request{RequestID: requestID, Payload: raw})
}

func (f *fixture) mustCall(c pluginapi.Caller, op, requestID string, payload any) map[string]any {
	f.t.Helper()
	res, err := f.call(c, op, requestID, payload)
	if err != nil {
		f.t.Fatalf("%s: %v", op, err)
	}
	var out map[string]any
	if err := json.Unmarshal(res.Data, &out); err != nil {
		f.t.Fatalf("%s: decode %s: %v", op, res.Data, err)
	}
	return out
}

func wantCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	var e *pluginapi.Error
	if !errors.As(err, &e) {
		t.Fatalf("want error %s, got %v", code, err)
	}
	if e.Status != status || e.Code != code {
		t.Fatalf("want %d %s, got %d %s", status, code, e.Status, e.Code)
	}
}

// notOwned 判定错误是「不存在 / 无权访问」而不是参数错误等无关失败，避免否定断言因错误原因而虚假通过。
func notOwned(err error) bool {
	var e *pluginapi.Error
	return errors.As(err, &e) && (e.Status == 403 || e.Status == 404 || e.Status == 409)
}

func idOf(t *testing.T, m map[string]any) int64 {
	t.Helper()
	v, ok := m["id"].(float64)
	if !ok {
		t.Fatalf("no id in %v", m)
	}
	return int64(v)
}

// 成员委托：CRUD 走通，且审计字段正确、不含正文。
func TestDelegatedTasksLifecycleAndAudit(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	c := f.delegated(f.m1)
	created := f.mustCall(c, "tasks.create", "req-1", map[string]any{"title": "SECRET-TITLE-123", "description": "SECRET-BODY-456"})
	tid := idOf(t, created)
	got := f.mustCall(c, "tasks.get", "", map[string]any{"id": tid})
	if got["title"] != "SECRET-TITLE-123" {
		t.Fatalf("get: %v", got)
	}
	list := f.mustCall(c, "tasks.list", "", nil)
	if items, _ := list["items"].([]any); len(items) != 1 {
		t.Fatalf("list: %v", list)
	}
	f.mustCall(c, "tasks.update", "req-2", map[string]any{"id": tid, "status": "done"})
	f.mustCall(c, "tasks.delete", "req-3", map[string]any{"id": tid})
	if _, err := f.call(c, "tasks.get", "", map[string]any{"id": tid}); err == nil {
		t.Fatal("deleted task still readable")
	}

	var n int
	var actingApp, onBehalf, kind, detail string
	err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM compliance.plugin_audit_logs WHERE acting_app=$1`, testApp).Scan(&n)
	if err != nil || n == 0 {
		t.Fatalf("no audit rows: %d %v", n, err)
	}
	err = f.pool.QueryRow(f.ctx, `SELECT acting_app, on_behalf_of, actor_kind, detail FROM compliance.plugin_audit_logs
		WHERE action='workspace.tasks.create' ORDER BY id DESC LIMIT 1`).Scan(&actingApp, &onBehalf, &kind, &detail)
	if err != nil {
		t.Fatal(err)
	}
	if actingApp != testApp || onBehalf != "m1@first.test" || kind != "member" {
		t.Fatalf("audit = %q %q %q", actingApp, onBehalf, kind)
	}
	var all string
	if err := f.pool.QueryRow(f.ctx, `SELECT string_agg(detail,' ') FROM compliance.plugin_audit_logs WHERE acting_app=$1`, testApp).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, "SECRET") {
		t.Fatalf("audit leaked content: %s", all)
	}
}

func TestDelegatedDenials(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	c1 := f.delegated(f.m1)
	other := f.mustCall(f.delegated(f.m2), "tasks.create", "o-1", map[string]any{"title": "m2 private", "scope_type": "personal"})
	otherID := idOf(t, other)

	t.Run("cross mailbox read", func(t *testing.T) {
		_, err := f.call(c1, "tasks.list", "", map[string]any{"mailbox_id": f.m2})
		wantCode(t, err, 403, "CROSS_MAILBOX_DENIED")
	})
	t.Run("cross mailbox write", func(t *testing.T) {
		_, err := f.call(c1, "tasks.create", "x-1", map[string]any{"mailbox_id": f.m2, "title": "x"})
		wantCode(t, err, 403, "CROSS_MAILBOX_DENIED")
	})
	t.Run("other member task is not reachable", func(t *testing.T) {
		for _, op := range []string{"tasks.get", "tasks.update", "tasks.delete"} {
			rid, payload := "", map[string]any{"id": otherID}
			switch op {
			case "tasks.update":
				rid, payload["status"] = "x-"+op, "done"
			case "tasks.delete":
				rid = "x-" + op
			}
			if _, err := f.call(c1, op, rid, payload); !notOwned(err) {
				t.Fatalf("%s reached another mailbox's task", op)
			}
		}
		got := f.mustCall(f.delegated(f.m2), "tasks.get", "", map[string]any{"id": otherID})
		if got["status"] == "done" {
			t.Fatal("task was modified across mailboxes")
		}
	})
	t.Run("team scope is shared exactly as in the UI", func(t *testing.T) {
		team := f.mustCall(f.delegated(f.m2), "tasks.create", "team-1", map[string]any{"title": "team task", "scope_type": "team"})
		if _, err := f.call(c1, "tasks.get", "", map[string]any{"id": idOf(t, team)}); err != nil {
			t.Fatalf("UI lets every active member read team tasks: %v", err)
		}
		// 个人任务不会出现在他人的列表里。
		list := f.mustCall(c1, "tasks.list", "", nil)
		for _, it := range list["items"].([]any) {
			if int64(it.(map[string]any)["id"].(float64)) == otherID {
				t.Fatal("personal task leaked into another mailbox's list")
			}
		}
	})
	t.Run("delegated scope not granted by member", func(t *testing.T) {
		_, err := f.call(f.delegated(f.m3), "tasks.list", "", nil)
		wantCode(t, err, 403, "DELEGATED_SCOPE_DENIED")
	})
	t.Run("scope not approved by admin", func(t *testing.T) {
		f.exec(`UPDATE integration.plugins SET approved_scopes=array_remove(approved_scopes,'workspace.notes:read') WHERE id=$1`, testApp)
		_, err := f.call(c1, "notes.spaces.list", "", nil)
		wantCode(t, err, 403, "SCOPE_DENIED")
	})
	t.Run("member revoked consent", func(t *testing.T) {
		f.exec(`UPDATE integration.mailbox_plugin_grants SET revoked_at=now() WHERE mailbox_id=$1`, f.m1)
		_, err := f.call(c1, "tasks.list", "", nil)
		wantCode(t, err, 403, "DELEGATED_SCOPE_DENIED")
		f.exec(`UPDATE integration.mailbox_plugin_grants SET revoked_at=NULL WHERE mailbox_id=$1`, f.m1)
	})
	t.Run("removed from enable scope", func(t *testing.T) {
		f.setPolicy(plugin.VisibilityPolicy{PluginID: testApp, VisibilityMode: plugin.VisibilityAll, DeniedDomainIDs: []int64{f.d1}})
		_, err := f.call(c1, "tasks.list", "", nil)
		wantCode(t, err, 403, "APP_DISABLED")
		if _, err := f.call(f.delegated(f.m2), "tasks.list", "", nil); err != nil {
			t.Fatalf("other domain must stay enabled: %v", err)
		}
		f.setPolicy(plugin.VisibilityPolicy{PluginID: testApp, VisibilityMode: plugin.VisibilityAll})
	})
	t.Run("domain outside the install domain_scope", func(t *testing.T) {
		f.exec(`UPDATE integration.plugins SET domain_scope='selected' WHERE id=$1`, testApp)
		f.exec(`INSERT INTO integration.plugin_domain_scopes(plugin_id,domain_id) VALUES($1,$2)`, testApp, f.d1)
		_, err := f.call(f.delegated(f.m2), "tasks.list", "", nil)
		wantCode(t, err, 403, "APP_DISABLED")
		if _, err := f.call(c1, "tasks.list", "", nil); err != nil {
			t.Fatalf("in-scope domain must work: %v", err)
		}
		f.exec(`UPDATE integration.plugins SET domain_scope='all' WHERE id=$1`, testApp)
	})
	t.Run("app disabled", func(t *testing.T) {
		f.exec(`UPDATE integration.plugins SET enabled=false WHERE id=$1`, testApp)
		_, err := f.call(c1, "tasks.list", "", nil)
		wantCode(t, err, 403, "APP_DISABLED")
		f.exec(`UPDATE integration.plugins SET enabled=true WHERE id=$1`, testApp)
	})
	t.Run("inactive mailbox", func(t *testing.T) {
		_, err := f.call(f.delegated(999999), "tasks.list", "", nil)
		wantCode(t, err, 403, "MAILBOX_NOT_ALLOWED")
	})
	t.Run("unknown app", func(t *testing.T) {
		c := f.delegated(f.m1)
		c.AppID = "ghost"
		_, err := f.call(c, "tasks.list", "", nil)
		wantCode(t, err, 403, "APP_DISABLED")
	})
	t.Run("strict payload", func(t *testing.T) {
		_, err := f.call(c1, "tasks.create", "s-1", map[string]any{"title": "a", "owner": 7})
		wantCode(t, err, 400, "INVALID_PARAMS")
	})
	t.Run("assignee must be self", func(t *testing.T) {
		_, err := f.call(c1, "tasks.create", "s-2", map[string]any{"title": "a", "assignee_mailbox_id": f.m2})
		wantCode(t, err, 403, "ASSIGNEE_NOT_SELF")
	})
}

func TestAppInitiatedRequiresGate(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	c := pluginapi.Caller{Kind: pluginapi.PrincipalAppInitiated, AppID: testApp, TenantID: f.tenant, MailboxID: f.m1}

	// 没有经 gateway 校验也没有 Gate 实现：fail-closed。
	f.api = pluginapi.New(pluginapi.Deps{
		Apps: pluginapi.PluginAppDirectory{Plugins: plugin.NewPGStore(f.pool)}, Access: f.access,
		Mailboxes: pluginapi.NewPGMailboxDirectory(f.pool), Workspace: workspace.NewService(workspace.NewPGStore(f.pool)),
	})
	_, err := f.call(c, "tasks.list", "", nil)
	wantCode(t, err, 503, "WORKSPACE_UNAVAILABLE")

	f.api = pluginapi.New(pluginapi.Deps{
		Apps: pluginapi.PluginAppDirectory{Plugins: plugin.NewPGStore(f.pool)}, Access: f.access, Gate: f.gate,
		Mailboxes: pluginapi.NewPGMailboxDirectory(f.pool), Workspace: workspace.NewService(workspace.NewPGStore(f.pool)),
	})
	f.gate.deny = pluginapi.ErrForbidden
	_, err = f.call(c, "tasks.list", "", nil)
	wantCode(t, err, 403, "FORBIDDEN")
	f.gate.deny = nil
	if _, err = f.call(c, "tasks.list", "", nil); err != nil {
		t.Fatalf("gate allowed: %v", err)
	}
	// 跨邮箱：应用自述另一个邮箱。
	_, err = f.call(c, "tasks.list", "", map[string]any{"mailbox_id": f.m2})
	wantCode(t, err, 403, "CROSS_MAILBOX_DENIED")
	// gateway 已校验：不再要求 Gate。
	c.GateChecked = true
	f.gate.deny = pluginapi.ErrForbidden
	if _, err = f.call(c, "tasks.list", "", nil); err != nil {
		t.Fatalf("pre-checked: %v", err)
	}
}

func TestAppServicePrincipal(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	svc := f.service()
	t1 := idOf(t, f.mustCall(f.delegated(f.m1), "tasks.create", "a-1", map[string]any{"title": "in d1"}))
	f.mustCall(f.delegated(f.m2), "tasks.create", "a-2", map[string]any{"title": "in d2"})

	// 没有管理员批准的范围记录：拒绝。
	_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
	wantCode(t, err, 403, "SERVICE_GRANT_REQUIRED")

	if _, err := f.grants.UpsertGrant(f.ctx, pluginapi.Grant{
		TenantID: f.tenant, AppID: testApp, RangeKind: pluginapi.RangeDomains, DomainIDs: []int64{f.d1},
		AllowedScopes: []string{"app:workspace.tasks.read", "app:workspace.directory.read"},
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("in range", func(t *testing.T) {
		got := f.mustCall(svc, "tasks.get", "", map[string]any{"mailbox_id": f.m1, "id": t1})
		if got["title"] != "in d1" {
			t.Fatalf("%v", got)
		}
		list := f.mustCall(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
		if items, _ := list["items"].([]any); len(items) != 1 {
			t.Fatalf("%v", list)
		}
	})
	t.Run("mailbox out of range", func(t *testing.T) {
		_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m2})
		wantCode(t, err, 403, "OUT_OF_RANGE")
	})
	t.Run("target mailbox required", func(t *testing.T) {
		_, err := f.call(svc, "tasks.list", "", nil)
		wantCode(t, err, 400, "MAILBOX_ID_REQUIRED")
	})
	t.Run("scope not in granted set", func(t *testing.T) {
		_, err := f.call(svc, "notes.spaces.list", "", map[string]any{"mailbox_id": f.m1})
		wantCode(t, err, 403, "SERVICE_SCOPE_DENIED")
	})
	t.Run("never writes", func(t *testing.T) {
		for _, op := range []string{"tasks.create", "tasks.delete", "contacts.create", "calendar.events.create", "notes.create"} {
			_, err := f.call(svc, op, "w-"+op, map[string]any{"mailbox_id": f.m1})
			wantCode(t, err, 403, "SERVICE_WRITE_DENIED")
		}
	})
	t.Run("directory is filtered to the approved range", func(t *testing.T) {
		got := f.mustCall(svc, "directory.people.list", "", nil)
		items, _ := got["items"].([]any)
		if len(items) == 0 {
			t.Fatalf("empty directory: %v", got)
		}
		for _, it := range items {
			m := it.(map[string]any)
			if int64(m["mailbox_id"].(float64)) == f.m2 {
				t.Fatalf("out-of-range member leaked: %v", m)
			}
		}
		_, err := f.call(svc, "directory.people.get", "", map[string]any{"person_mailbox_id": f.m2})
		wantCode(t, err, 404, "NOT_FOUND")
	})
	t.Run("install domain_scope still applies", func(t *testing.T) {
		f.exec(`UPDATE integration.plugins SET domain_scope='selected' WHERE id=$1`, testApp)
		f.exec(`INSERT INTO integration.plugin_domain_scopes(plugin_id,domain_id) VALUES($1,$2)`, testApp, f.d2)
		_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
		wantCode(t, err, 403, "APP_DISABLED")
		f.exec(`DELETE FROM integration.plugin_domain_scopes WHERE plugin_id=$1`, testApp)
		f.exec(`UPDATE integration.plugins SET domain_scope='all' WHERE id=$1`, testApp)
	})
	t.Run("app disabled", func(t *testing.T) {
		f.exec(`UPDATE integration.plugins SET enabled=false WHERE id=$1`, testApp)
		_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
		wantCode(t, err, 403, "APP_DISABLED")
		f.exec(`UPDATE integration.plugins SET enabled=true WHERE id=$1`, testApp)
	})
	t.Run("org scope not approved", func(t *testing.T) {
		f.exec(`UPDATE integration.plugins SET approved_scopes=array_remove(approved_scopes,'app:workspace.tasks.read') WHERE id=$1`, testApp)
		_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
		wantCode(t, err, 403, "SCOPE_DENIED")
		f.exec(`UPDATE integration.plugins SET approved_scopes=array_append(approved_scopes,'app:workspace.tasks.read') WHERE id=$1`, testApp)
	})
	t.Run("revoked grant", func(t *testing.T) {
		if err := f.grants.RevokeGrant(f.ctx, f.tenant, testApp); err != nil {
			t.Fatal(err)
		}
		_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
		wantCode(t, err, 403, "SERVICE_GRANT_REQUIRED")
	})
	t.Run("service principal cannot carry a mailbox identity", func(t *testing.T) {
		c := svc
		c.MailboxID = f.m1
		_, err := f.call(c, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
		wantCode(t, err, 403, "FORBIDDEN")
	})
	// 审计：服务主体标记 system，不带成员邮箱。
	var kind, onBehalf string
	if err := f.pool.QueryRow(f.ctx, `SELECT actor_kind, coalesce(on_behalf_of,'') FROM compliance.plugin_audit_logs
		WHERE action='workspace.tasks.get' AND actor_kind='system' ORDER BY id DESC LIMIT 1`).Scan(&kind, &onBehalf); err != nil {
		t.Fatal(err)
	}
	if kind != "system" || onBehalf != "" {
		t.Fatalf("service audit = %q %q", kind, onBehalf)
	}
}

func TestGroupRangeGrant(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	group := f.id("INSERT INTO identity.groups(tenant_id,name,slug) VALUES($1,'Pilot','pilot') RETURNING id", f.tenant)
	f.exec("INSERT INTO identity.group_members(group_id,mailbox_id) VALUES($1,$2)", group, f.m2)
	if _, err := f.grants.UpsertGrant(f.ctx, pluginapi.Grant{
		TenantID: f.tenant, AppID: testApp, RangeKind: pluginapi.RangeGroups, GroupIDs: []int64{group},
		AllowedScopes: []string{"app:workspace.tasks.read"},
	}); err != nil {
		t.Fatal(err)
	}
	svc := f.service()
	if _, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m2}); err != nil {
		t.Fatalf("group member: %v", err)
	}
	_, err := f.call(svc, "tasks.list", "", map[string]any{"mailbox_id": f.m1})
	wantCode(t, err, 403, "OUT_OF_RANGE")
}

func TestIdempotency(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	c := f.delegated(f.m1)
	_, err := f.call(c, "tasks.create", "", map[string]any{"title": "no key"})
	wantCode(t, err, 400, "REQUEST_ID_REQUIRED")

	first, err := f.call(c, "tasks.create", "same-key", map[string]any{"title": "once"})
	if err != nil || first.Replayed {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := f.call(c, "tasks.create", "same-key", map[string]any{"title": "once"})
	if err != nil || !again.Replayed {
		t.Fatalf("replay: %+v %v", again, err)
	}
	var a, b map[string]any
	_ = json.Unmarshal(first.Data, &a)
	_ = json.Unmarshal(again.Data, &b)
	if idOf(t, a) != idOf(t, b) {
		t.Fatalf("replay returned a different resource: %v %v", a, b)
	}
	if n := f.id(`SELECT count(*) FROM workspace.tasks WHERE creator_mailbox_id=$1`, f.m1); n != 1 {
		t.Fatalf("task created %d times", n)
	}
	_, err = f.call(c, "tasks.create", "same-key", map[string]any{"title": "different"})
	wantCode(t, err, 422, "IDEMPOTENCY_KEY_REUSED")

	// 幂等键按 租户 + 应用 + 主体邮箱 隔离：邮箱 B 复用邮箱 A 的 request_id（确定性 ID 的应用）
	// 是各自独立的写入，既不是「请求 ID 被复用」，也不是对 A 的重放。
	c2 := f.delegated(f.m2)
	other, err := f.call(c2, "tasks.create", "same-key", map[string]any{"title": "once"})
	if err != nil || other.Replayed {
		t.Fatalf("another mailbox reusing a request_id must write independently: %+v %v", other, err)
	}
	var o map[string]any
	_ = json.Unmarshal(other.Data, &o)
	if idOf(t, o) == idOf(t, a) {
		t.Fatalf("mailbox B received mailbox A's resource: %v", o)
	}
	otherAgain, err := f.call(c2, "tasks.create", "same-key", map[string]any{"title": "once"})
	if err != nil || !otherAgain.Replayed {
		t.Fatalf("mailbox B replay: %+v %v", otherAgain, err)
	}
	// 各邮箱仍然各自校验载荷：B 用同一个键换载荷同样 422，且不影响 A。
	_, err = f.call(c2, "tasks.create", "same-key", map[string]any{"title": "different"})
	wantCode(t, err, 422, "IDEMPOTENCY_KEY_REUSED")
	if n := f.id(`SELECT count(*) FROM workspace.tasks WHERE creator_mailbox_id=$1`, f.m2); n != 1 {
		t.Fatalf("mailbox B task created %d times", n)
	}
	if n := f.id(`SELECT count(*) FROM workspace.tasks WHERE creator_mailbox_id=$1`, f.m1); n != 1 {
		t.Fatalf("mailbox A task count changed to %d", n)
	}
	if n := f.id(`SELECT count(*) FROM workspace.plugin_api_idempotency WHERE plugin_id=$1 AND request_id='same-key'`, testApp); n != 2 {
		t.Fatalf("expected one idempotency record per mailbox, got %d", n)
	}

	// 失败不占用键：修正后可用同一个键重试。
	_, err = f.call(c, "tasks.create", "retry-key", map[string]any{"title": "bad", "due_at": "not-a-time"})
	wantCode(t, err, 400, "INVALID_PARAMS")
	if _, err = f.call(c, "tasks.create", "retry-key", map[string]any{"title": "good"}); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
}

func TestRateLimitAndBatchCap(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{WritePerMinute: 3, ReadPerMinute: 5, MaxBatch: 2})
	c := f.delegated(f.m1)
	for i := range 3 {
		if _, err := f.call(c, "tasks.create", fmt.Sprintf("r-%d", i), map[string]any{"title": "t"}); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	_, err := f.call(c, "tasks.create", "r-4", map[string]any{"title": "t"})
	wantCode(t, err, 429, "RATE_LIMITED")
	var e *pluginapi.Error
	if errors.As(err, &e) && e.RetryAfter <= 0 {
		t.Fatal("rate limit must carry Retry-After")
	}
	// 读写分桶：写被限速不影响读。
	if _, err := f.call(c, "tasks.list", "", nil); err != nil {
		t.Fatalf("read while write-limited: %v", err)
	}

	f2 := newFixture(t, pluginapi.Limits{MaxBatch: 2})
	items := []map[string]any{{"title": "1"}, {"title": "2"}, {"title": "3"}}
	_, err = f2.call(f2.delegated(f2.m1), "tasks.create_batch", "b-1", map[string]any{"items": items})
	wantCode(t, err, 413, "BATCH_TOO_LARGE")
	if _, err = f2.call(f2.delegated(f2.m1), "tasks.create_batch", "b-2", map[string]any{"items": items[:2]}); err != nil {
		t.Fatalf("batch within cap: %v", err)
	}
}

func TestOtherResourcesIsolation(t *testing.T) {
	f := newFixture(t, pluginapi.Limits{})
	c1, c2 := f.delegated(f.m1), f.delegated(f.m2)

	// 联系人
	contact := f.mustCall(c1, "contacts.create", "c-1", map[string]any{
		"display_name": "Alice", "emails": []map[string]any{{"address": "alice@example.com"}},
	})
	cid := idOf(t, contact)
	if got := f.mustCall(c1, "contacts.get", "", map[string]any{"id": cid}); got["display_name"] != "Alice" {
		t.Fatalf("%v", got)
	}
	if _, err := f.call(c2, "contacts.get", "", map[string]any{"id": cid}); !notOwned(err) {
		t.Fatal("contact readable across mailboxes")
	}
	if _, err := f.call(c2, "contacts.delete", "c-del", map[string]any{"id": cid, "version": 1}); !notOwned(err) {
		t.Fatal("contact deletable across mailboxes")
	}
	f.mustCall(c1, "contacts.update", "c-2", map[string]any{"id": cid, "version": 1, "note": "n"})
	if _, err := f.call(c1, "contacts.update", "c-3", map[string]any{"id": cid, "version": 1, "note": "stale"}); !notOwned(err) {
		t.Fatal("stale version accepted")
	}
	f.mustCall(c1, "contacts.delete", "c-4", map[string]any{"id": cid, "version": 2})

	// 日历
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	ev := f.mustCall(c1, "calendar.events.create", "e-1", map[string]any{
		"summary": "Standup", "starts_at": start.Format(time.RFC3339), "ends_at": start.Add(time.Hour).Format(time.RFC3339),
	})
	eid := idOf(t, ev)
	if _, err := f.call(c2, "calendar.events.get", "", map[string]any{"id": eid}); !notOwned(err) {
		t.Fatal("event readable across mailboxes")
	}
	if _, err := f.call(c2, "calendar.events.delete", "e-del", map[string]any{"id": eid, "version": 1}); !notOwned(err) {
		t.Fatal("event deletable across mailboxes")
	}

	// 笔记
	space := f.id("INSERT INTO workspace.note_spaces(tenant_id,name,owner_mailbox_id) VALUES($1,'Mine',$2) RETURNING id", f.tenant, f.m1)
	note := f.mustCall(c1, "notes.create", "n-1", map[string]any{"space_id": space, "title": "N", "content_md": "body"})
	nid := idOf(t, note)
	if _, err := f.call(c2, "notes.get", "", map[string]any{"id": nid}); !notOwned(err) {
		t.Fatal("note readable across mailboxes")
	}
	if _, err := f.call(c2, "notes.update", "n-2", map[string]any{"id": nid, "title": "hijack"}); !notOwned(err) {
		t.Fatal("note writable across mailboxes")
	}
	if _, err := f.call(c2, "notes.delete", "n-3", map[string]any{"id": nid}); !notOwned(err) {
		t.Fatal("note deletable across mailboxes")
	}
	f.mustCall(c1, "notes.update", "n-4", map[string]any{"id": nid, "title": "N2"})

	// 目录（委托）：与 UI 同一可见性策略，至少看得到同事。
	dir := f.mustCall(c1, "directory.people.list", "", nil)
	if items, _ := dir["items"].([]any); len(items) == 0 {
		t.Fatalf("directory: %v", dir)
	}
}

func TestOpTableMatchesMetadata(t *testing.T) {
	ops := pluginapi.Ops()
	if len(ops) == 0 {
		t.Fatal("no ops")
	}
	for _, op := range ops {
		spec, ok := plugin.LookupWorkspaceScope(op.RequiredScopes[0])
		if !ok || spec.Org {
			t.Fatalf("%s: unknown member scope %s", op.Name, op.RequiredScopes[0])
		}
		if op.ReadOnly && op.OrgScope == "" {
			t.Fatalf("%s: read op without org scope", op.Name)
		}
		if strings.HasSuffix(op.Name, ".delete") && !op.HighRisk {
			t.Fatalf("%s must be high risk", op.Name)
		}
	}
}
