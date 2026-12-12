package pluginapi_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
	"github.com/bushixiucai/urmail/internal/testdb"
)

var pluginapiLimitsZero = pluginapi.Limits{}

// 0227-0229 的成对迁移：上、下、再上都必须成功，下行后新对象全部消失。
func TestMigrationsRoundTrip(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 229)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	exists := func() (grants, idem, auditCols int) {
		t.Helper()
		q := func(sql string) int {
			var n int
			if err := pool.QueryRow(ctx, sql).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		return q(`SELECT count(*) FROM information_schema.tables WHERE table_schema='integration' AND table_name='app_service_grants'`),
			q(`SELECT count(*) FROM information_schema.tables WHERE table_schema='workspace' AND table_name='plugin_api_idempotency'`),
			q(`SELECT count(*) FROM information_schema.columns WHERE table_schema='compliance' AND table_name='plugin_audit_logs'
			   AND column_name IN ('acting_app','on_behalf_of','actor_kind')`)
	}
	if g, i, a := exists(); g != 1 || i != 1 || a != 3 {
		t.Fatalf("after up: %d %d %d", g, i, a)
	}
	testdb.MigrateTo(t, dsn, 226)
	if g, i, a := exists(); g != 0 || i != 0 || a != 0 {
		t.Fatalf("after down: %d %d %d", g, i, a)
	}
	testdb.MigrateTo(t, dsn, 229)
	if g, i, a := exists(); g != 1 || i != 1 || a != 3 {
		t.Fatalf("after re-up: %d %d %d", g, i, a)
	}
}

// 新表必须强制行级安全：无租户上下文 / 其他租户看不到也写不进。
func TestNewTablesDenyAcrossTenants(t *testing.T) {
	f := newFixture(t, pluginapiLimitsZero)
	ctx := f.ctx
	otherBrand := f.id("INSERT INTO brands(slug,name) VALUES('other','Other') RETURNING id")
	other := f.id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES(2,$1,'Other','other','active') RETURNING id", otherBrand)
	f.exec(`INSERT INTO integration.app_service_grants(tenant_id,plugin_id,range_kind,allowed_scopes) VALUES($1,$2,'all','{app:workspace.tasks.read}')`, f.tenant, testApp)
	f.exec(`INSERT INTO workspace.plugin_api_idempotency(tenant_id,plugin_id,request_id,op,principal_mailbox_id,request_hash,state)
		VALUES($1,$2,'r','tasks.create',$3,repeat('a',64),'done')`, f.tenant, testApp, f.m1)

	for _, table := range []string{"integration.app_service_grants", "workspace.plugin_api_idempotency"} {
		count := func(tenant int64) int {
			t.Helper()
			var n int
			if tenant == 0 {
				// 不设置租户上下文的 urmail_app 连接。
				if err := f.app.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			tx, err := f.app.TenantTx(ctx, tenant)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if n := count(0); n != 0 {
			t.Fatalf("%s: no tenant context saw %d rows", table, n)
		}
		if n := count(other); n != 0 {
			t.Fatalf("%s: other tenant saw %d rows", table, n)
		}
		if n := count(f.tenant); n != 1 {
			t.Fatalf("%s: owning tenant saw %d rows, want 1", table, n)
		}
	}

	// 其他租户上下文不能为本租户写入。
	tx, err := f.app.TenantTx(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO integration.app_service_grants(tenant_id,plugin_id,range_kind,allowed_scopes) VALUES($1,$2,'all','{}')`, f.tenant, testApp); err == nil {
		t.Fatal("cross-tenant grant insert succeeded")
	}
}

// 0238：幂等主键包含主体邮箱；下行恢复旧主键（跨邮箱重复的 request_id 只留最早一条），再上行可重复执行。
func TestIdempotencyScopeMigrationRoundTrip(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 238)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('idem','Idem')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE
		SELECT 1,id,'Idem','idem','active' FROM brands WHERE slug='idem'`); err != nil {
		t.Fatal(err)
	}
	pk := func() string {
		t.Helper()
		var cols string
		if err := pool.QueryRow(ctx, `SELECT string_agg(a.attname, ',' ORDER BY k.ord)
			FROM pg_constraint c
			CROSS JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord)
			JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
			WHERE c.conrelid = 'workspace.plugin_api_idempotency'::regclass AND c.contype = 'p'`).Scan(&cols); err != nil {
			t.Fatal(err)
		}
		return cols
	}
	if got := pk(); got != "tenant_id,plugin_id,principal_mailbox_id,request_id" {
		t.Fatalf("primary key after 0238 = %q", got)
	}
	// 两个邮箱可以用同一个 request_id（无需任何业务夹具：仅检查约束）。
	insert := func(mailbox int64) error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id','1',true)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace.plugin_api_idempotency(tenant_id,plugin_id,request_id,op,principal_mailbox_id,request_hash)
			VALUES(1,'app','same','tasks.create',$1,repeat('a',64))`, mailbox); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if err := insert(11); err != nil {
		t.Fatal(err)
	}
	if err := insert(12); err != nil {
		t.Fatalf("a different mailbox must be able to reuse the request_id: %v", err)
	}
	if err := insert(11); err == nil {
		t.Fatal("the same mailbox must not be able to insert the same request_id twice")
	}
	testdb.MigrateTo(t, dsn, 233)
	if got := pk(); got != "tenant_id,plugin_id,request_id" {
		t.Fatalf("primary key after down = %q", got)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace.plugin_api_idempotency WHERE request_id='same'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("down must keep one record per (tenant, app, request_id): n=%d err=%v", n, err)
	}
	testdb.MigrateTo(t, dsn, 238)
	if got := pk(); got != "tenant_id,plugin_id,principal_mailbox_id,request_id" {
		t.Fatalf("primary key after re-up = %q", got)
	}
}
