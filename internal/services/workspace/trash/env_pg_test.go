package trash_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// env 是一次性 PG 夹具：一个租户、两个邮箱（A / B），各有一个日历与通讯录。
type env struct {
	t        *testing.T
	ctx      context.Context
	platform *db.Pool
	app      *db.Pool
	tenant   int64
	boxA     int64
	boxB     int64
	calA     int64
	bookA    int64
	calB     int64
	bookB    int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	e := &env{t: t, ctx: context.Background(), platform: platform, app: app}
	var brand, domain int64
	e.scan(&brand, `INSERT INTO brands(slug,name) VALUES('trash','Trash') RETURNING id`)
	e.scan(&e.tenant, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Trash','trash','active') RETURNING id`, brand)
	e.scan(&domain, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'trash.test','active','proof',now()) RETURNING id`, e.tenant)
	e.scan(&e.boxA, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'owner','owner@trash.test','x','active') RETURNING id`, e.tenant, domain)
	e.scan(&e.boxB, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'other','other@trash.test','x','active') RETURNING id`, e.tenant, domain)
	e.scan(&e.calA, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Work') RETURNING id`, e.tenant, e.boxA)
	e.scan(&e.bookA, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'Friends') RETURNING id`, e.tenant, e.boxA)
	e.scan(&e.calB, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Work') RETURNING id`, e.tenant, e.boxB)
	e.scan(&e.bookB, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'Friends') RETURNING id`, e.tenant, e.boxB)
	return e
}

func (e *env) scan(dest any, sql string, args ...any) {
	e.t.Helper()
	if err := e.platform.QueryRow(e.ctx, sql, args...).Scan(dest); err != nil {
		e.t.Fatalf("%.80s: %v", sql, err)
	}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.platform.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatalf("%.80s: %v", sql, err)
	}
}

func (e *env) count(sql string, args ...any) int64 {
	e.t.Helper()
	var n int64
	e.scan(&n, sql, args...)
	return n
}

// inTx 在平台池的事务里设置事务级 GUC 后执行 f。
func (e *env) inTx(gucs map[string]string, f func(tx pgx.Tx) error) error {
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

func (e *env) run(gucs map[string]string, sql string, args ...any) error {
	e.t.Helper()
	return e.inTx(gucs, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, sql, args...)
		return err
	})
}

func engineGUC(link int64) map[string]string {
	return map[string]string{"urmail.dav_source_id": fmt.Sprint(link)}
}

// event 插入一个存活事件（普通写者）。
func (e *env) event(box, cal int64, uid string) int64 {
	e.t.Helper()
	var id int64
	e.scan(&id, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,status)
		VALUES($1,$2,$3,$4,$5,now(),now()+interval '1 hour','tentative') RETURNING id`, e.tenant, box, cal, uid, "S-"+uid)
	return id
}

// engineEvent 以链路写者身份插入事件。
func (e *env) engineEvent(link, box, cal int64, uid string) int64 {
	e.t.Helper()
	var id int64
	err := e.inTx(engineGUC(link), func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,status)
			VALUES($1,$2,$3,$4,$5,now(),now()+interval '1 hour','tentative') RETURNING id`, e.tenant, box, cal, uid, "S-"+uid).Scan(&id)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) contact(box, book int64, name string) int64 {
	e.t.Helper()
	var id int64
	e.scan(&id, `INSERT INTO mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name) VALUES($1,$2,$3,$4) RETURNING id`, e.tenant, box, book, name)
	return id
}

// change 模拟应用层写入的 mailbox_changes 行（设备同步游标就是这张表的 id）。
func (e *env) change(resource string, box, id int64, deleted bool) int64 {
	e.t.Helper()
	var cid int64
	e.scan(&cid, `INSERT INTO mailbox_changes(tenant_id,mailbox_id,resource_type,resource_id,version,deleted) VALUES($1,$2,$3,$4,1,$5) RETURNING id`,
		e.tenant, box, resource, id, deleted)
	return cid
}

// softDeleteEvent 以成员身份软删除（版本 +1，走 trash_stamp），并像应用层一样写一条删除 change。
func (e *env) softDeleteEvent(id int64) {
	e.t.Helper()
	var box int64
	e.scan(&box, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1 RETURNING mailbox_id`, id)
	e.change("event", box, id, true)
}

func (e *env) softDeleteContact(id int64) {
	e.t.Helper()
	var box int64
	e.scan(&box, `UPDATE mailbox_contacts SET deleted_at=now(), version=version+1 WHERE id=$1 RETURNING mailbox_id`, id)
	e.change("contact", box, id, true)
}

// legacyEvent 造一条存量墓碑：升级前删除（没有 purge_after / trashed_by）。deletedAt 为删除时刻。
func (e *env) legacyEvent(box, cal int64, uid string, deletedAt time.Time) int64 {
	e.t.Helper()
	id := e.event(box, cal, uid)
	e.exec(`UPDATE mailbox_events SET deleted_at=$2, status='cancelled', version=version+1 WHERE id=$1`, id, deletedAt)
	e.exec(`UPDATE mailbox_events SET trashed_by='', purge_after=NULL WHERE id=$1`, id)
	return id
}

func (e *env) legacyContact(box, book int64, name string, deletedAt time.Time) int64 {
	e.t.Helper()
	id := e.contact(box, book, name)
	e.exec(`UPDATE mailbox_contacts SET deleted_at=$2, version=version+1 WHERE id=$1`, id, deletedAt)
	e.exec(`UPDATE mailbox_contacts SET trashed_by='', purge_after=NULL WHERE id=$1`, id)
	return id
}

// expire 把一条墓碑的 purge_after 置为已过期（直接维护写）。
func (e *env) expire(table string, id int64) {
	e.t.Helper()
	e.exec(fmt.Sprintf(`UPDATE %s SET purge_after = now() - interval '1 hour' WHERE id=$1`, table), id)
}

func (e *env) link(kind string, box, collection int64, direction string) int64 {
	e.t.Helper()
	var id int64
	e.scan(&id, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,sync_state)
		VALUES($1,$2,$3,'link',$4,'enc',$5,$6,'active') RETURNING id`, e.tenant, box, kind, fmt.Sprintf("https://dav.example/%s/%d", kind, collection), collection, direction)
	return id
}

func (e *env) mapping(link, box, resource int64, path, state string) {
	e.t.Helper()
	e.exec(`INSERT INTO workspace.dav_source_items(tenant_id,mailbox_id,source_id,upstream_path,content_digest,resource_id,item_state)
		VALUES($1,$2,$3,$4,'d',$5,$6)`, e.tenant, box, link, path, resource, state)
}

func (e *env) floor(box int64, resource string) int64 {
	e.t.Helper()
	var n int64
	err := e.platform.QueryRow(e.ctx, `SELECT floor_change_id FROM mailbox_sync_floors WHERE tenant_id=$1 AND mailbox_id=$2 AND resource_type=$3`, e.tenant, box, resource).Scan(&n)
	if err != nil {
		return 0
	}
	return n
}

func (e *env) auditCount(action string) int64 {
	return e.count(`SELECT count(*) FROM audit_logs WHERE action=$1`, action)
}
