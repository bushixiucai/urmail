package db_test

// M5 T1：可写源同步的数据层（迁移 0260–0268）。本文件放共享夹具与 Schema / RLS / 捕获 / 放行规则测试；
// 调度守卫在 sync_sched_guard_pg_test.go，回收站与恢复隔离在 sync_trash_pg_test.go。

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// ---------------------------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------------------------

type syncEnv struct {
	t        *testing.T
	ctx      context.Context
	dsn      string
	platform *db.Pool
	app      *db.Pool
	tenant   int64
	boxA     int64
	boxB     int64
	addrA    string
	calA     int64 // 邮箱 A 的日历
	bookA    int64 // 邮箱 A 的通讯录
	calB     int64 // 邮箱 B 的日历
}

// newSyncEnv 在最新 Schema 上建好租户、两个邮箱，以及邮箱 A 的日历 / 通讯录、邮箱 B 的日历。
func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	e := &syncEnv{t: t, ctx: context.Background(), platform: platform, app: app,
		dsn: platform.Config().ConnConfig.ConnString(), addrA: "owner@sync.test"}
	e.seedTenant()
	return e
}

func (e *syncEnv) seedTenant() {
	e.t.Helper()
	var brand, domain int64
	e.scan(&brand, `INSERT INTO brands(slug,name) VALUES('sync','Sync') RETURNING id`)
	e.scan(&e.tenant, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Sync','sync','active') RETURNING id`, brand)
	e.scan(&domain, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'sync.test','active','proof',now()) RETURNING id`, e.tenant)
	e.scan(&e.boxA, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'owner',$3,'x','active') RETURNING id`, e.tenant, domain, e.addrA)
	e.scan(&e.boxB, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'other','other@sync.test','x','active') RETURNING id`, e.tenant, domain)
	e.scan(&e.calA, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'A cal') RETURNING id`, e.tenant, e.boxA)
	e.scan(&e.bookA, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'A book') RETURNING id`, e.tenant, e.boxA)
	e.scan(&e.calB, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'B cal') RETURNING id`, e.tenant, e.boxB)
}

func (e *syncEnv) scan(dest any, sql string, args ...any) {
	e.t.Helper()
	if err := e.platform.QueryRow(e.ctx, sql, args...).Scan(dest); err != nil {
		e.t.Fatalf("%s: %v", firstLine(sql), err)
	}
}

func (e *syncEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.platform.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%s: %v", firstLine(sql), err)
	}
}

// super 用夹具的超级用户连接取一个文本标量（策略函数只对触发器属主开放执行权限，平台角色不能直接调用）。
func (e *syncEnv) super(sql string, args ...any) string {
	e.t.Helper()
	conn, err := pgx.Connect(e.ctx, e.dsn)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = conn.Close(e.ctx) }()
	var out string
	if err = conn.QueryRow(e.ctx, sql, args...).Scan(&out); err != nil {
		e.t.Fatalf("%s: %v", firstLine(sql), err)
	}
	return out
}

func (e *syncEnv) count(sql string, args ...any) int64 {
	e.t.Helper()
	var n int64
	e.scan(&n, sql, args...)
	return n
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 90 {
		s = s[:90]
	}
	return s
}

// inTx 在 platform 池的一个事务里设置事务级 GUC（set_config(...,true)）后执行 f；f 或提交失败则回滚并返回错误。
func (e *syncEnv) inTx(gucs map[string]string, f func(tx pgx.Tx) error) error {
	e.t.Helper()
	tx, err := e.platform.Begin(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	for k, v := range gucs {
		if _, err = tx.Exec(e.ctx, `SELECT set_config($1,$2,true)`, k, v); err != nil {
			e.t.Fatal(err)
		}
	}
	if err = f(tx); err != nil {
		return err
	}
	return tx.Commit(e.ctx)
}

// run 用给定 GUC 执行一条语句（单语句事务）。
func (e *syncEnv) run(gucs map[string]string, sql string, args ...any) error {
	e.t.Helper()
	return e.inTx(gucs, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, sql, args...)
		return err
	})
}

func engine(link int64) map[string]string {
	return map[string]string{"urmail.dav_source_id": fmt.Sprint(link)}
}

type linkOpt struct {
	kind       string
	collection int64 // 0 = 无集合
	direction  string
	state      string
	endpoint   string
	mailbox    int64
}

// link 建一条 DAV 链路；集合必须已存在。返回链路 id。
func (e *syncEnv) link(o linkOpt) int64 {
	e.t.Helper()
	if o.kind == "" {
		o.kind = "calendar"
	}
	if o.direction == "" {
		o.direction = "both"
	}
	if o.state == "" {
		o.state = "active"
	}
	if o.mailbox == 0 {
		o.mailbox = e.boxA
	}
	if o.endpoint == "" {
		o.endpoint = fmt.Sprintf("https://dav.example/%s/%d/%s/%s", o.kind, o.collection, o.direction, o.state)
	}
	var coll any
	if o.collection != 0 {
		coll = o.collection
	}
	var id int64
	e.scan(&id, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,sync_state)
		VALUES($1,$2,$3,'link',$4,'enc',$5,$6,$7) RETURNING id`, e.tenant, o.mailbox, o.kind, o.endpoint, coll, o.direction, o.state)
	return id
}

// event 以引擎写者身份插入事件（绕过写保护），返回事件 id。
func (e *syncEnv) event(link, cal int64, uid, organizer string, attendees string) int64 {
	e.t.Helper()
	var id int64
	err := e.inTx(engine(link), func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees)
			SELECT tenant_id,mailbox_id,id,$2,'S',now(),now()+interval '1 hour',$3,$4::jsonb FROM mailbox_calendars WHERE id=$1 RETURNING id`,
			cal, uid, organizer, attendees).Scan(&id)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// plainEvent 以非引擎身份插入事件（走普通 SQL 路径，受触发器约束）。
func (e *syncEnv) plainEvent(cal int64, uid string) (int64, error) {
	var id int64
	err := e.inTx(nil, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at)
			SELECT tenant_id,mailbox_id,id,$2,'P',now(),now()+interval '1 hour' FROM mailbox_calendars WHERE id=$1 RETURNING id`, cal, uid).Scan(&id)
	})
	return id, err
}

// pgErr 取出 PostgreSQL 错误；不是 PG 错误时返回 nil。
func pgErr(err error) *pgconn.PgError {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe
	}
	return nil
}

// wantReject 断言 err 是 ERRCODE=code、CONSTRAINT=constraint 的拒绝（constraint 为空时不比较）。
func wantReject(t *testing.T, what string, err error, code, constraint string) {
	t.Helper()
	pe := pgErr(err)
	if pe == nil {
		t.Fatalf("%s: expected %s/%s, got %v", what, code, constraint, err)
	}
	if pe.Code != code || (constraint != "" && pe.ConstraintName != constraint) {
		t.Fatalf("%s: expected %s/%s, got %s/%s (%s)", what, code, constraint, pe.Code, pe.ConstraintName, pe.Message)
	}
}

func wantOK(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: unexpected error: %v", what, err)
	}
}

// ---------------------------------------------------------------------------------------------
// 迁移往返
// ---------------------------------------------------------------------------------------------

func scalarBool(t *testing.T, ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, sql string, args ...any) bool {
	t.Helper()
	var ok bool
	if err := q.QueryRow(ctx, sql, args...).Scan(&ok); err != nil {
		t.Fatalf("%s: %v", firstLine(sql), err)
	}
	return ok
}

func scalarString(t *testing.T, ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, sql string, args ...any) string {
	t.Helper()
	var s string
	if err := q.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", firstLine(sql), err)
	}
	return s
}

// TestSyncMigrationsRoundTripPG 逐个迁移验证 up→down→up，0262 down 还原 0216 触发器函数、0267 down 还原 0216 唯一索引，
// 且存量行在升级后拿到 direction='pull' / item_state='synced' 等默认值。
func TestSyncMigrationsRoundTripPG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 251)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	const fnSig = `'workspace.require_dav_source_writer()'::regprocedure`
	const idxQ = `SELECT indexdef FROM pg_indexes WHERE schemaname='workspace' AND indexname='dav_sources_collection'`
	baseDef := scalarString(t, ctx, pool, `SELECT pg_get_functiondef(`+fnSig+`)`)
	baseIdx := scalarString(t, ctx, pool, idxQ)
	// 基线（0216）：函数体与迁移文件逐字一致。
	if got := functionBodyFromMigration(t, "0216_workspace_dav_sources.up.sql", "workspace.require_dav_source_writer"); got != scalarString(t, ctx, pool, `SELECT prosrc FROM pg_proc WHERE oid=`+fnSig) {
		t.Fatal("baseline trigger body differs from migration 0216")
	}

	if _, err = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('rt','RT');
		INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'RT','rt','active');
		INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES(1,'rt.test','active','p',now());
		INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES(1,1,'a','a@rt.test','x','active');
		INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES(1,1,'cal');
		INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id) VALUES(1,1,'calendar','legacy','https://x/y','enc',1);
		INSERT INTO workspace.dav_source_items(tenant_id,mailbox_id,source_id,upstream_path,content_digest,resource_id) VALUES(1,1,1,'/a.ics','d',9)`); err != nil {
		t.Fatal(err)
	}

	checkUp := func(stage string) {
		t.Helper()
		var direction, conflict, del, state, topology, itemState, origin string
		var hold bool
		if err := pool.QueryRow(ctx, `SELECT direction,conflict_policy,delete_policy,sync_state,topology,hold_deletes FROM workspace.dav_sources WHERE id=1`).
			Scan(&direction, &conflict, &del, &state, &topology, &hold); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if direction != "pull" || state != "active" || topology != "dedicated" {
			t.Fatalf("%s: legacy link defaults direction=%s state=%s topology=%s", stage, direction, state, topology)
		}
		var itemID int64
		if err := pool.QueryRow(ctx, `SELECT id,item_state,origin FROM workspace.dav_source_items WHERE source_id=1`).Scan(&itemID, &itemState, &origin); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if itemID == 0 || itemState != "synced" {
			t.Fatalf("%s: legacy item defaults id=%d state=%s", stage, itemID, itemState)
		}
		for _, name := range []string{"sync_outbox", "sync_conflicts", "sync_runs", "sync_policy", "sync_confirmations", "sync_notify_ledger", "event_local_notes"} {
			if !scalarBool(t, ctx, pool, `SELECT to_regclass('workspace.'||$1) IS NOT NULL`, name) {
				t.Fatalf("%s: workspace.%s missing", stage, name)
			}
		}
		if !scalarBool(t, ctx, pool, `SELECT to_regclass('public.mailbox_sync_floors') IS NOT NULL`) {
			t.Fatalf("%s: mailbox_sync_floors missing", stage)
		}
	}

	testdb.MigrateTo(t, dsn, 270)
	checkUp("first up")
	if scalarString(t, ctx, pool, `SELECT pg_get_functiondef(`+fnSig+`)`) == baseDef {
		t.Fatal("0262 did not replace the writer trigger function")
	}
	if scalarString(t, ctx, pool, idxQ) == baseIdx {
		t.Fatal("0267 did not replace the collection unique index")
	}
	for _, c := range []string{"dav_sources_writable_needs_collection", "dav_source_items_raw_cap", "dav_sources_topology_ga"} {
		if !scalarBool(t, ctx, pool, `SELECT EXISTS(SELECT 1 FROM pg_constraint WHERE conname=$1)`, c) {
			t.Fatalf("constraint %s missing", c)
		}
	}

	type step struct {
		version uint
		absent  string // 回退到 version-1 后应不存在的对象（SQL 布尔表达式：true=已消失）
	}
	steps := []step{
		{270, `to_regprocedure('workspace.sync_sched_guard_delete()') IS NULL AND NOT EXISTS(SELECT 1 FROM pg_trigger WHERE tgname='sync_sched_guard_delete')`},
		{269, `to_regprocedure('workspace.sync_overrides_rsvp_diff(jsonb,jsonb,text,text,text,text,boolean,timestamptz,timestamptz)') IS NULL AND NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='workspace.sync_confirmations'::regclass AND attname='notify_plan' AND NOT attisdropped)`},
		{268, `to_regprocedure('workspace.sync_sched_guard()') IS NULL AND to_regclass('workspace.sync_confirmations') IS NULL AND NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='workspace.dav_sources'::regclass AND attname='sched_lock' AND NOT attisdropped)`},
		{267, `NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='workspace.dav_sources'::regclass AND attname='topology' AND NOT attisdropped)`},
		{266, `NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='workspace.dav_sources'::regclass AND attname='vcard_version' AND NOT attisdropped)`},
		{265, `to_regclass('workspace.sync_policy') IS NULL AND to_regprocedure('workspace.sync_scheduling_enabled(bigint)') IS NULL AND to_regprocedure('public.urmail_workspace_sync_policy(bigint)') IS NULL`},
		{264, `to_regclass('public.mailbox_sync_floors') IS NULL AND NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='public.mailbox_events'::regclass AND attname='purge_after' AND NOT attisdropped)`},
		{263, `to_regclass('workspace.sync_conflicts') IS NULL AND to_regclass('workspace.sync_runs') IS NULL`},
		{262, `true`},
		{261, `to_regclass('workspace.sync_outbox') IS NULL AND to_regprocedure('workspace.sync_capture()') IS NULL`},
		{260, `NOT EXISTS(SELECT 1 FROM pg_attribute WHERE attrelid='workspace.dav_sources'::regclass AND attname='direction' AND NOT attisdropped)`},
	}
	for _, s := range steps {
		prev := s.version - 1
		if prev < 260 {
			prev = 251 // 0260 之前的最新迁移
		}
		testdb.MigrateTo(t, dsn, prev)
		if !scalarBool(t, ctx, pool, `SELECT `+s.absent) {
			t.Fatalf("after rolling back %04d the objects are still present", s.version)
		}
		switch s.version {
		case 262:
			// 验收 1：0262 down 之后触发器函数定义与 0216 逐字节一致。
			if got := scalarString(t, ctx, pool, `SELECT pg_get_functiondef(`+fnSig+`)`); got != baseDef {
				t.Fatalf("0262 down did not restore the 0216 function definition:\n%s\n--- want ---\n%s", got, baseDef)
			}
		case 267:
			// 验收 1：0267 down 还原 0216 的唯一索引。
			if got := scalarString(t, ctx, pool, idxQ); got != baseIdx {
				t.Fatalf("0267 down did not restore the 0216 unique index: %s vs %s", got, baseIdx)
			}
		case 265:
			// 0265 down 回到占位函数：仍可调用并回落默认值。
			if got := superString(t, dsn, `SELECT workspace.sync_delete_grace(1)::text||'/'||workspace.sync_notify_grace(1)::text||'/'||workspace.sync_max_pending(1)::text`); got != "600/120/5000" {
				t.Fatalf("placeholder policy functions = %s", got)
			}
		}
	}
	// 回到基线后存量数据仍在。
	if n := scalarString(t, ctx, pool, `SELECT count(*)::text FROM workspace.dav_source_items`); n != "1" {
		t.Fatalf("legacy items after full rollback = %s", n)
	}
	if scalarString(t, ctx, pool, `SELECT pg_get_functiondef(`+fnSig+`)`) != baseDef || scalarString(t, ctx, pool, idxQ) != baseIdx {
		t.Fatal("full rollback is not identical to the 0216 baseline")
	}

	testdb.MigrateTo(t, dsn, 270)
	checkUp("second up")
}

func superString(t *testing.T, dsn, sql string) string {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var out string
	if err = conn.QueryRow(context.Background(), sql).Scan(&out); err != nil {
		t.Fatalf("%s: %v", firstLine(sql), err)
	}
	return out
}

// functionBodyFromMigration 取迁移文件里某函数 $$ 之间的函数体，用于与 pg_proc.prosrc 逐字比较。
func functionBodyFromMigration(t *testing.T, file, fn string) string {
	t.Helper()
	raw, err := os.ReadFile("../../migrations/" + file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "CREATE FUNCTION "+fn)
	if start < 0 {
		t.Fatalf("%s: function %s not found", file, fn)
	}
	rest := text[start:]
	open := strings.Index(rest, "$$")
	closing := strings.Index(rest[open+2:], "$$")
	if open < 0 || closing < 0 {
		t.Fatalf("%s: function body delimiters not found", file)
	}
	return rest[open+2 : open+2+closing]
}

// TestSyncDownProtectionPG 验收 9：存在可写链路 / 队列非空 / 令牌账本非空时，down 拒绝执行。
func TestSyncDownProtectionPG(t *testing.T) {
	e := newSyncEnv(t)
	runDown := func(file string) error {
		raw, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := pgx.Connect(e.ctx, e.dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close(e.ctx) }()
		if _, err = conn.Exec(e.ctx, `SET ROLE urmail_migrate`); err != nil {
			t.Fatal(err)
		}
		tx, err := conn.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(e.ctx) }()
		_, err = tx.Exec(e.ctx, string(raw)) // 失败即回滚，不改动夹具
		return err
	}
	// 没有可写链路、队列为空：保护不拦截（0260 / 0261 / 0268 的保护段可通过，整段 down 在事务内回滚）。
	for _, f := range []string{"0268_workspace_sync_scheduling.down.sql", "0267_workspace_sync_topology_reserve.down.sql"} {
		wantOK(t, f, runDown(f))
	}
	link := e.link(linkOpt{collection: e.calA, direction: "both"})
	wantReject(t, "0260 with writable link", runDown("0260_workspace_sync_link_columns.down.sql"), "55000", "")

	// 0261：队列非空。
	e.event(link, e.calA, "u1", "", "[]")
	e.exec(`UPDATE mailbox_events SET summary='x2', version=version+1 WHERE uid='u1'`)
	if e.count(`SELECT count(*) FROM workspace.sync_outbox`) == 0 {
		t.Fatal("expected the outbox to hold a queued change")
	}
	wantReject(t, "0261 with queued rows", runDown("0261_workspace_sync_outbox_capture.down.sql"), "55000", "")

	// 0268：可写链路上存在外发账本。
	e.exec(`INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode)
		VALUES($1,$2,$3,'\x01','\x02',true,true,'REQUEST','server')`, e.tenant, e.boxA, link)
	wantReject(t, "0268 with ledger rows", runDown("0268_workspace_sync_scheduling.down.sql"), "55000", "")
}

// ---------------------------------------------------------------------------------------------
// RLS
// ---------------------------------------------------------------------------------------------

// TestSyncRLSDenialPathsPG 验收 3：新表在 urmail_app 下跨邮箱不可见、缺 GUC 不可见；platform 可操作；sync_policy 租户策略 + FORCE。
func TestSyncRLSDenialPathsPG(t *testing.T) {
	e := newSyncEnv(t)
	linkA := e.link(linkOpt{collection: e.calA, direction: "both"})
	var calB2 int64
	e.scan(&calB2, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'B cal 2') RETURNING id`, e.tenant, e.boxB)
	linkB := e.link(linkOpt{collection: calB2, direction: "both", mailbox: e.boxB})
	_ = e.event(linkA, e.calA, "ua", "", "[]")
	evB := e.event(linkB, calB2, "ub", "", "[]")

	insert := map[string]string{
		"workspace.sync_outbox": `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version) VALUES($1,$2,$3,'calendar',777,'upsert',1)`,
		"workspace.sync_conflicts": `INSERT INTO workspace.sync_conflicts(tenant_id,mailbox_id,source_id,kind,local_id,reason,loser,loser_snapshot)
			VALUES($1,$2,$3,'calendar',1,'lww_lost_local','local','{}'::jsonb)`,
		"workspace.sync_runs": `INSERT INTO workspace.sync_runs(tenant_id,mailbox_id,source_id,started_at,trigger,result) VALUES($1,$2,$3,now(),'manual','ok')`,
		"workspace.sync_confirmations": `INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_uid,base_version,payload_digest,recipients_digest,recipient_count,sender_mode,significant)
			VALUES($1,$2,$3,gen_random_uuid(),sha256(gen_random_uuid()::text::bytea),'\x01','update','e',1,'\x01','\x01',0,'none',false)`,
		"workspace.sync_notify_ledger": `INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode)
			VALUES($1,$2,$3,'\x01','\x02',true,true,'REQUEST','server')`,
		"workspace.event_local_notes": ``, // 需要事件 id，单独处理
		"public.mailbox_sync_floors":  `INSERT INTO public.mailbox_sync_floors(tenant_id,mailbox_id,resource_type,floor_change_id) VALUES($1,$2,'event',5)`,
	}
	for table, stmt := range insert {
		switch table {
		case "workspace.event_local_notes":
			e.exec(`INSERT INTO workspace.event_local_notes(tenant_id,mailbox_id,event_id,note) VALUES($1,$2,$3,'n')`, e.tenant, e.boxB, evB)
		case "public.mailbox_sync_floors":
			e.exec(stmt, e.tenant, e.boxB)
		default:
			e.exec(stmt, e.tenant, e.boxB, linkB)
		}
	}
	// platform 看见 B 的全部行（BYPASSRLS）。
	for table := range insert {
		if e.count(`SELECT count(*) FROM `+table+` WHERE mailbox_id=$1`, e.boxB) == 0 {
			t.Fatalf("platform cannot see %s rows", table)
		}
	}
	for table := range insert {
		// 邮箱 A 的会话看不到邮箱 B 的行。
		txA, err := e.app.MailboxTx(e.ctx, e.tenant, e.boxA)
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		if err = txA.QueryRow(e.ctx, `SELECT count(*) FROM `+table+` WHERE mailbox_id=$1`, e.boxB).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: mailbox A sees mailbox B rows (n=%d, err=%v)", table, n, err)
		}
		_ = txA.Rollback(e.ctx)
		// 租户级会话（无邮箱 GUC）什么也看不到。
		txT, err := e.app.TenantTx(e.ctx, e.tenant)
		if err != nil {
			t.Fatal(err)
		}
		if err = txT.QueryRow(e.ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: tenant-only session sees rows (n=%d, err=%v)", table, n, err)
		}
		_ = txT.Rollback(e.ctx)
		// 裸连接（无任何 GUC）什么也看不到。
		tx, err := e.app.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = tx.QueryRow(e.ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: GUC-less session sees rows (n=%d, err=%v)", table, n, err)
		}
		_ = tx.Rollback(e.ctx)
	}
	// 邮箱 B 的会话看得见自己的行；WITH CHECK 拒绝伪造别人的邮箱 id。
	txB, err := e.app.MailboxTx(e.ctx, e.tenant, e.boxB)
	if err != nil {
		t.Fatal(err)
	}
	var seen int64
	if err = txB.QueryRow(e.ctx, `SELECT count(*) FROM workspace.sync_outbox`).Scan(&seen); err != nil || seen != 1 {
		t.Fatalf("mailbox B outbox visibility = %d, %v", seen, err)
	}
	_ = txB.Rollback(e.ctx)
	txB, err = e.app.MailboxTx(e.ctx, e.tenant, e.boxB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = txB.Exec(e.ctx, `INSERT INTO workspace.sync_runs(tenant_id,mailbox_id,source_id,started_at,trigger,result) VALUES($1,$2,$3,now(),'manual','ok')`, e.tenant, e.boxA, linkA)
	_ = txB.Rollback(e.ctx)
	wantReject(t, "forged mailbox_id insert", err, "42501", "")

	// sync_policy：租户策略 + FORCE。
	var forced, enabled bool
	if err = e.platform.QueryRow(e.ctx, `SELECT relforcerowsecurity, relrowsecurity FROM pg_class WHERE oid='workspace.sync_policy'::regclass`).Scan(&forced, &enabled); err != nil || !forced || !enabled {
		t.Fatalf("sync_policy RLS enabled=%v forced=%v err=%v", enabled, forced, err)
	}
	var otherTenant int64
	e.scan(&otherTenant, `INSERT INTO tenants(brand_id,name,slug,status) VALUES((SELECT brand_id FROM tenants WHERE id=$1),'Other','other','active') RETURNING id`, e.tenant)
	e.exec(`INSERT INTO workspace.sync_policy(tenant_id, delete_grace_seconds) VALUES($1,61),($2,62)`, e.tenant, otherTenant)
	txT, err := e.app.TenantTx(e.ctx, e.tenant)
	if err != nil {
		t.Fatal(err)
	}
	var visible, grace int64
	if err = txT.QueryRow(e.ctx, `SELECT count(*), coalesce(min(delete_grace_seconds),0) FROM workspace.sync_policy`).Scan(&visible, &grace); err != nil || visible != 1 || grace != 61 {
		t.Fatalf("tenant policy visibility = %d/%d, %v", visible, grace, err)
	}
	_, err = txT.Exec(e.ctx, `INSERT INTO workspace.sync_policy(tenant_id) VALUES($1)`, otherTenant)
	_ = txT.Rollback(e.ctx)
	if err == nil {
		t.Fatal("tenant session must not write another tenant's policy")
	}
	tx, err := e.app.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRow(e.ctx, `SELECT count(*) FROM workspace.sync_policy`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("GUC-less policy visibility = %d, %v", visible, err)
	}
	_ = tx.Rollback(e.ctx)
	// 平台角色可操作；策略读取器在缺 GUC 时仍返回真实策略（调度开关 / 撤销窗口不会因缺 GUC 而失效）。
	e.exec(`UPDATE workspace.sync_policy SET scheduling_edit_enabled=false WHERE tenant_id=$1`, e.tenant)
	if e.super(`SELECT workspace.sync_delete_grace($1)::text`, e.tenant) != "61" {
		t.Fatal("sync_delete_grace must read the tenant policy regardless of GUCs")
	}
	if e.super(`SELECT workspace.sync_scheduling_enabled($1)::text`, e.tenant) != "false" {
		t.Fatal("scheduling switch must read false")
	}
	if e.super(`SELECT workspace.sync_max_pending(999999)::text`) != "5000" {
		t.Fatal("missing policy row must fall back to the default backlog cap")
	}
	// 其他角色不能直接调用策略读取器（不暴露任意租户的策略）。
	for _, call := range []string{`SELECT public.urmail_workspace_sync_policy(1)`, `SELECT workspace.sync_delete_grace(1)`} {
		tx, err = e.app.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(e.ctx, call)
		_ = tx.Rollback(e.ctx)
		wantReject(t, call, err, "42501", "")
	}
	// CHECK 范围。
	wantReject(t, "grace out of range", e.run(nil, `UPDATE workspace.sync_policy SET delete_grace_seconds=99999 WHERE tenant_id=$1`, e.tenant), "23514", "")
}

// ---------------------------------------------------------------------------------------------
// 捕获触发器（验收 4）
// ---------------------------------------------------------------------------------------------

type outboxRow struct {
	op      string
	gen     int64
	status  string
	version int64
	seconds float64 // not_before - now()
	confirm int
}

func (e *syncEnv) outbox(source int64, kind string, local int64) (outboxRow, bool) {
	e.t.Helper()
	var r outboxRow
	err := e.platform.QueryRow(e.ctx, `SELECT op_hint, dirty_gen, status, coalesce(local_version,0), extract(epoch FROM not_before - now())::float8, coalesce(cardinality(confirm_ids),0)
		FROM workspace.sync_outbox WHERE source_id=$1 AND kind=$2 AND local_id=$3`, source, kind, local).
		Scan(&r.op, &r.gen, &r.status, &r.version, &r.seconds, &r.confirm)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return r, true
}

func TestSyncCaptureTriggerPG(t *testing.T) {
	e := newSyncEnv(t)
	both := e.link(linkOpt{collection: e.calA, direction: "both"})
	var calPull int64
	e.scan(&calPull, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'pull cal') RETURNING id`, e.tenant, e.boxA)
	pull := e.link(linkOpt{collection: calPull, direction: "pull"})

	t.Run("engine writes are not echoed", func(t *testing.T) {
		id := e.event(both, e.calA, "engine-1", "", "[]")
		if _, ok := e.outbox(both, "calendar", id); ok {
			t.Fatal("a write made by the link's own engine must not enqueue")
		}
	})
	t.Run("pull links never enqueue", func(t *testing.T) {
		id := e.event(pull, calPull, "pull-1", "", "[]")
		wantOK(t, "pull update by engine", e.run(engine(pull), `UPDATE mailbox_events SET summary='n', version=version+1 WHERE id=$1`, id))
		if e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1`, pull) != 0 {
			t.Fatal("pull link enqueued a change")
		}
	})

	id, err := e.plainEvent(e.calA, "user-1")
	wantOK(t, "local insert", err)
	row, ok := e.outbox(both, "calendar", id)
	if !ok || row.op != "upsert" || row.gen != 1 || row.status != "pending" {
		t.Fatalf("insert enqueue = %+v ok=%v", row, ok)
	}
	if row.seconds < 6 || row.seconds > 9 {
		t.Fatalf("default coalescing window = %.1fs, want about 8s", row.seconds)
	}

	t.Run("version change coalesces and only extends not_before", func(t *testing.T) {
		wantOK(t, "update", e.run(nil, `UPDATE mailbox_events SET summary='v2', version=version+1 WHERE id=$1`, id))
		r2, _ := e.outbox(both, "calendar", id)
		if r2.gen != 2 || r2.version != row.version+1 || r2.op != "upsert" {
			t.Fatalf("after update = %+v", r2)
		}
		if e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE local_id=$1`, id) != 1 {
			t.Fatal("outbox must hold a single coalesced row")
		}
		// 把 not_before 推到未来，再触发一次：不得缩短。
		e.exec(`UPDATE workspace.sync_outbox SET not_before=now()+interval '1 hour' WHERE local_id=$1`, id)
		wantOK(t, "update 2", e.run(nil, `UPDATE mailbox_events SET summary='v3', version=version+1 WHERE id=$1`, id))
		r3, _ := e.outbox(both, "calendar", id)
		if r3.gen != 3 || r3.seconds < 3500 {
			t.Fatalf("not_before must not move earlier: %+v", r3)
		}
	})
	t.Run("only version or deleted_at changes enqueue", func(t *testing.T) {
		before, _ := e.outbox(both, "calendar", id)
		wantOK(t, "scan marker", e.run(nil, `UPDATE mailbox_events SET reminder_scanned_at=now() WHERE id=$1`, id))
		wantOK(t, "touch", e.run(nil, `UPDATE mailbox_events SET updated_at=now() WHERE id=$1`, id))
		after, _ := e.outbox(both, "calendar", id)
		if after.gen != before.gen {
			t.Fatalf("marker-only update enqueued: %+v -> %+v", before, after)
		}
	})
	t.Run("soft delete becomes a delete with the longer window", func(t *testing.T) {
		wantOK(t, "delete", e.run(nil, `UPDATE mailbox_events SET deleted_at=now(), version=version+1 WHERE id=$1`, id))
		r, _ := e.outbox(both, "calendar", id)
		if r.op != "delete" {
			t.Fatalf("op_hint = %s", r.op)
		}
		fresh, err := e.plainEvent(e.calA, "user-del")
		wantOK(t, "insert", err)
		wantOK(t, "delete fresh", e.run(nil, `UPDATE mailbox_events SET deleted_at=now(), version=version+1 WHERE id=$1`, fresh))
		rf, _ := e.outbox(both, "calendar", fresh)
		if rf.op != "delete" || rf.seconds < 590 || rf.seconds > 601 {
			t.Fatalf("delete window = %+v, want about 600s", rf)
		}
	})
	t.Run("restore from trash is an upsert again", func(t *testing.T) {
		wantOK(t, "restore", e.run(nil, `UPDATE mailbox_events SET deleted_at=NULL, version=version+1 WHERE id=$1`, id))
		r, _ := e.outbox(both, "calendar", id)
		if r.op != "upsert" {
			t.Fatalf("op_hint after restore = %s", r.op)
		}
	})
	t.Run("policy overrides the windows", func(t *testing.T) {
		e.exec(`INSERT INTO workspace.sync_policy(tenant_id,delete_grace_seconds,notify_grace_seconds) VALUES($1,60,300)`, e.tenant)
		fresh, err := e.plainEvent(e.calA, "user-policy")
		wantOK(t, "insert", err)
		wantOK(t, "delete", e.run(nil, `UPDATE mailbox_events SET deleted_at=now(), version=version+1 WHERE id=$1`, fresh))
		r, _ := e.outbox(both, "calendar", fresh)
		if r.seconds < 55 || r.seconds > 61 {
			t.Fatalf("policy delete window = %.1fs, want about 60s", r.seconds)
		}
		// 带确认令牌的写入使用通知宽限期，并记录令牌 id（去重，最多 20 个）。
		confirmed, err := e.plainEvent(e.calA, "user-confirm")
		wantOK(t, "insert", err)
		for i := 0; i < 2; i++ {
			wantOK(t, "confirmed update", e.run(map[string]string{"urmail.sync_confirm_id": "42"},
				`UPDATE mailbox_events SET summary=$2, version=version+1 WHERE id=$1`, confirmed, fmt.Sprint("c", i)))
		}
		rc, _ := e.outbox(both, "calendar", confirmed)
		if rc.seconds < 290 || rc.seconds > 301 || rc.confirm != 1 {
			t.Fatalf("confirmed enqueue = %+v, want about 300s and one distinct token", rc)
		}
	})
	t.Run("in-flight rows keep their status", func(t *testing.T) {
		fresh, err := e.plainEvent(e.calA, "user-inflight")
		wantOK(t, "insert", err)
		e.exec(`UPDATE workspace.sync_outbox SET status='inflight' WHERE local_id=$1`, fresh)
		wantOK(t, "update", e.run(nil, `UPDATE mailbox_events SET summary='again', version=version+1 WHERE id=$1`, fresh))
		r, _ := e.outbox(both, "calendar", fresh)
		if r.status != "inflight" || r.gen != 2 {
			t.Fatalf("inflight row = %+v", r)
		}
	})
	t.Run("contacts are captured too", func(t *testing.T) {
		books := e.link(linkOpt{kind: "contacts", collection: e.bookA, direction: "push"})
		var cid int64
		wantOK(t, "insert", e.inTx(nil, func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `INSERT INTO mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name) VALUES($1,$2,$3,'Ann') RETURNING id`, e.tenant, e.boxA, e.bookA).Scan(&cid)
		}))
		r, ok := e.outbox(books, "contacts", cid)
		if !ok || r.op != "upsert" {
			t.Fatalf("contact insert = %+v ok=%v", r, ok)
		}
		wantOK(t, "delete", e.run(nil, `UPDATE mailbox_contacts SET deleted_at=now(), version=version+1 WHERE id=$1`, cid))
		if r, _ = e.outbox(books, "contacts", cid); r.op != "delete" || r.gen != 2 {
			t.Fatalf("contact delete = %+v", r)
		}
	})
	t.Run("moving an item out of the collection enqueues a delete for the old link", func(t *testing.T) {
		moved, err := e.plainEvent(e.calA, "user-move")
		wantOK(t, "insert", err)
		var calOther int64
		e.scan(&calOther, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'plain cal') RETURNING id`, e.tenant, e.boxA)
		wantOK(t, "move", e.run(nil, `UPDATE mailbox_events SET calendar_id=$2, version=version+1 WHERE id=$1`, moved, calOther))
		r, _ := e.outbox(both, "calendar", moved)
		if r.op != "delete" {
			t.Fatalf("move-out op_hint = %s, want delete", r.op)
		}
	})
}

// ---------------------------------------------------------------------------------------------
// 放行规则表（§4.3，验收 5）
// ---------------------------------------------------------------------------------------------

func TestSyncWriterReleaseRulesPG(t *testing.T) {
	e := newSyncEnv(t)
	const readonly = "dav_sources_readonly"

	newCal := func(name string) int64 {
		var id int64
		e.scan(&id, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,$3) RETURNING id`, e.tenant, e.boxA, name)
		return id
	}
	renameCal := func(id int64) error {
		return e.run(nil, `UPDATE mailbox_calendars SET name=name||'!' WHERE id=$1`, id)
	}
	editEvent := func(id int64) error {
		return e.run(nil, `UPDATE mailbox_events SET summary='edited', version=version+1 WHERE id=$1`, id)
	}

	t.Run("unlinked collections are unaffected", func(t *testing.T) {
		c := newCal("plain")
		_, err := e.plainEvent(c, "p1")
		wantOK(t, "insert into plain calendar", err)
		wantOK(t, "rename plain calendar", renameCal(c))
	})
	t.Run("pull links keep the 0216 read-only mirror semantics", func(t *testing.T) {
		c := newCal("pull")
		link := e.link(linkOpt{collection: c, direction: "pull"})
		id := e.event(link, c, "pull-ev", "", "[]")
		_, err := e.plainEvent(c, "intruder")
		wantReject(t, "insert into pull mirror", err, "42501", readonly)
		wantReject(t, "edit pull mirror item", editEvent(id), "42501", readonly)
		wantReject(t, "rename pull collection", renameCal(c), "42501", readonly)
		wantOK(t, "engine edit", e.run(engine(link), `UPDATE mailbox_events SET summary='by engine', version=version+1 WHERE id=$1`, id))
		wantReject(t, "a different engine id", e.run(engine(link+1000), `UPDATE mailbox_events SET summary='x' WHERE id=$1`, id), "42501", readonly)
	})
	t.Run("collection rows of writable links stay engine-only", func(t *testing.T) {
		c := newCal("both")
		link := e.link(linkOpt{collection: c, direction: "both"})
		wantReject(t, "rename writable collection", renameCal(c), "42501", readonly)
		wantReject(t, "delete writable collection", e.run(nil, `DELETE FROM mailbox_calendars WHERE id=$1`, c), "42501", readonly)
		wantOK(t, "engine renames", e.run(engine(link), `UPDATE mailbox_calendars SET name='engine rename' WHERE id=$1`, c))
	})
	t.Run("writable states accept user edits", func(t *testing.T) {
		for _, state := range []string{"active", "degraded", "needs_attention", "paused"} {
			c := newCal("w-" + state)
			link := e.link(linkOpt{collection: c, direction: "both", state: state})
			id := e.event(link, c, "ev-"+state, "", "[]")
			wantOK(t, state+" edit", editEvent(id))
			_, err := e.plainEvent(c, "new-"+state)
			wantOK(t, state+" insert", err)
		}
	})
	t.Run("suspended and revoked links reject user edits", func(t *testing.T) {
		c := newCal("suspended")
		link := e.link(linkOpt{collection: c, direction: "both", state: "suspended"})
		id := e.event(link, c, "ev-susp", "", "[]")
		wantReject(t, "suspended edit", editEvent(id), "42501", readonly)
		_, err := e.plainEvent(c, "susp-new")
		wantReject(t, "suspended insert", err, "42501", readonly)
		wantOK(t, "engine still writes", e.run(engine(link), `UPDATE mailbox_events SET summary='ok' WHERE id=$1`, id))

		c2 := newCal("revoked")
		link2 := e.link(linkOpt{collection: c2, direction: "both"})
		id2 := e.event(link2, c2, "ev-rev", "", "[]")
		e.exec(`UPDATE workspace.dav_sources SET revoked_at=now() WHERE id=$1`, link2)
		// 已撤销的链路仍保持镜像只读（与 0216 一致：撤销由服务清理集合，而不是放开写入）。
		wantReject(t, "revoked edit", editEvent(id2), "42501", readonly)
	})
	t.Run("initial_sync accepts inserts but rejects edits of existing items", func(t *testing.T) {
		c := newCal("initial")
		link := e.link(linkOpt{collection: c, direction: "both", state: "initial_sync"})
		id := e.event(link, c, "ev-init", "", "[]")
		_, err := e.plainEvent(c, "init-new")
		wantOK(t, "insert during initial sync", err)
		wantReject(t, "edit during initial sync", editEvent(id), "42501", readonly)
		wantReject(t, "delete during initial sync", e.run(nil, `UPDATE mailbox_events SET deleted_at=now() WHERE id=$1`, id), "42501", readonly)
	})
	t.Run("readonly_item mappings reject edits but not their neighbors", func(t *testing.T) {
		c := newCal("itemlock")
		link := e.link(linkOpt{collection: c, direction: "both"})
		locked := e.event(link, c, "locked", "", "[]")
		free := e.event(link, c, "free", "", "[]")
		e.exec(`INSERT INTO workspace.dav_source_items(tenant_id,mailbox_id,source_id,upstream_path,content_digest,resource_id,item_state)
			VALUES($1,$2,$3,'/locked.ics','d',$4,'readonly_item')`, e.tenant, e.boxA, link, locked)
		wantReject(t, "edit readonly item", editEvent(locked), "42501", readonly)
		wantReject(t, "delete readonly item", e.run(nil, `UPDATE mailbox_events SET deleted_at=now() WHERE id=$1`, locked), "42501", readonly)
		wantOK(t, "marker only on readonly item", e.run(nil, `UPDATE mailbox_events SET reminder_scanned_at=now() WHERE id=$1`, locked))
		wantOK(t, "edit neighbor", editEvent(free))
	})
	t.Run("trash purge and maintenance are narrow, transaction-scoped exemptions", func(t *testing.T) {
		c := newCal("purge")
		link := e.link(linkOpt{collection: c, direction: "pull"})
		expired := e.event(link, c, "tomb-old", "", "[]")
		fresh := e.event(link, c, "tomb-new", "", "[]")
		live := e.event(link, c, "live", "", "[]")
		wantOK(t, "tombstone old", e.run(engine(link), `UPDATE mailbox_events SET deleted_at=now()-interval '40 days' WHERE id=$1`, expired))
		wantOK(t, "tombstone new", e.run(engine(link), `UPDATE mailbox_events SET deleted_at=now() WHERE id=$1`, fresh))
		purge := map[string]string{"urmail.trash_purge": "on"}
		del := `DELETE FROM mailbox_events WHERE id=$1`
		wantReject(t, "purge without the GUC", e.run(nil, del, expired), "42501", readonly)
		wantReject(t, "purge of an unexpired tombstone", e.run(purge, del, fresh), "42501", readonly)
		wantReject(t, "purge of a live row", e.run(purge, del, live), "42501", readonly)
		wantReject(t, "wrong GUC value", e.run(map[string]string{"urmail.trash_purge": "yes"}, del, expired), "42501", readonly)
		wantOK(t, "purge of an expired tombstone", e.run(purge, del, expired))

		maint := map[string]string{"urmail.trash_maintenance": "on"}
		stamp := `UPDATE mailbox_events SET trashed_by='legacy', purge_after=now()+interval '5 days' WHERE id=$1`
		wantReject(t, "stamping without the GUC", e.run(nil, stamp, fresh), "42501", readonly)
		wantOK(t, "stamping tombstone metadata", e.run(maint, stamp, fresh))
		wantReject(t, "maintenance cannot change content", e.run(maint, `UPDATE mailbox_events SET summary='nope', trashed_by='legacy' WHERE id=$1`, fresh), "42501", readonly)
		wantReject(t, "maintenance cannot touch live rows", e.run(maint, `UPDATE mailbox_events SET purge_after=now() WHERE id=$1`, live), "42501", readonly)
		wantReject(t, "maintenance cannot restore", e.run(maint, `UPDATE mailbox_events SET deleted_at=NULL WHERE id=$1`, fresh), "42501", readonly)
		// 事务级：同一连接上的下一个事务不继承豁免。
		wantReject(t, "exemption must not leak across transactions", e.run(nil, stamp, fresh), "42501", readonly)
	})
	t.Run("backlog cap rejects new local changes with 54000", func(t *testing.T) {
		c := newCal("backlog")
		link := e.link(linkOpt{collection: c, direction: "both"})
		e.exec(`INSERT INTO workspace.sync_policy(tenant_id,max_pending_per_link) VALUES($1,100) ON CONFLICT (tenant_id) DO UPDATE SET max_pending_per_link=100`, e.tenant)
		e.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version)
			SELECT $1,$2,$3,'calendar',900000+g,'upsert',1 FROM generate_series(1,100) g`, e.tenant, e.boxA, link)
		_, err := e.plainEvent(c, "over-cap")
		wantReject(t, "insert past the cap", err, "54000", "sync_backlog_full")
		// 引擎自身的写入不受积压上限影响。
		id := e.event(link, c, "engine-over-cap", "", "[]")
		wantOK(t, "engine write", e.run(engine(link), `UPDATE mailbox_events SET summary='ok' WHERE id=$1`, id))
		// 低于上限后恢复。
		e.exec(`DELETE FROM workspace.sync_outbox WHERE source_id=$1 AND local_id>900050`, link)
		_, err = e.plainEvent(c, "under-cap")
		wantOK(t, "insert under the cap", err)
	})
	t.Run("a collection shared by two links is refused", func(t *testing.T) {
		// 0267 之后唯一索引仅限 dedicated：两条 dedicated 链路指向同一集合会被索引拒绝。
		c := newCal("dup")
		e.link(linkOpt{collection: c, direction: "both", endpoint: "https://dav.example/dup/1"})
		var coll any = c
		_, err := e.platform.Exec(e.ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id)
			VALUES($1,$2,'calendar','dup2','https://dav.example/dup/2','enc',$3)`, e.tenant, e.boxA, coll)
		wantReject(t, "second dedicated link on one collection", err, "23505", "dav_sources_collection")
	})
}
