package db_test

// M5 0270：BEFORE DELETE 调度守卫 workspace.sync_sched_guard_delete()。
// 规则与软删除（UPDATE deleted_at）一致；合法物理删除路径（引擎写者通道、T4 清理器、墓碑清理）不被挡。
// 夹具见 sync_sched_guard_pg_test.go（guardEnv / guarded / tok）。

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestSyncSchedGuardDeletePG(t *testing.T) {
	g := newGuardEnv(t)
	del := `DELETE FROM mailbox_events WHERE id=$1`
	newOrg := func(uid string) int64 {
		return g.event(g.link, g.calA, uid, selfAddr, attendeesJSON("guest@ext.test"))
	}
	gone := func(id int64) bool { return g.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, id) == 0 }

	t.Run("a live organizer event with attendees needs a consumed token", func(t *testing.T) {
		id := newOrg("d1")
		wantReject(t, "no token", g.guarded(nil, del, id), "42501", cConfirm)
		for name, tk := range map[string]*tok{
			"not consumed":  {uid: "d1", eventID: id, baseVersion: 1, notConsumed: true},
			"other txid":    {uid: "d1", eventID: id, baseVersion: 1, wrongTxid: true},
			"expired":       {uid: "d1", eventID: id, baseVersion: 1, expired: true},
			"wrong version": {uid: "d1", eventID: id, baseVersion: 7},
			"other uid":     {uid: "nope", eventID: id, baseVersion: 1},
			"other event":   {uid: "d1", eventID: id + 1000, baseVersion: 1},
		} {
			wantReject(t, name, g.guarded(tk, del, id), "42501", cConfirm)
		}
		if gone(id) {
			t.Fatal("rejected deletes removed the row")
		}
		wantOK(t, "matching token", g.guarded(&tok{uid: "d1", eventID: id, baseVersion: 1}, del, id))
		if !gone(id) {
			t.Fatal("confirmed delete did not remove the row")
		}
	})
	t.Run("a token from an earlier transaction cannot be replayed", func(t *testing.T) {
		id := newOrg("d2")
		var cid int64
		wantOK(t, "issue in tx1", g.inTx(nil, func(tx pgx.Tx) error {
			return tx.QueryRow(g.ctx, `INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_id,event_uid,base_version,
				payload_digest,recipients_digest,recipient_count,sender_mode,significant,consumed_at,consumed_txid)
				VALUES($1,$2,$3,gen_random_uuid(),sha256(gen_random_uuid()::text::bytea),'\x01','delete',$4,'d2',1,'\x01','\x01',1,'server',true,now(),txid_current()) RETURNING id`,
				g.tenant, g.boxA, g.link, id).Scan(&cid)
		}))
		wantReject(t, "replay in tx2", g.run(map[string]string{"urmail.sync_confirm_id": strconv.FormatInt(cid, 10)}, del, id), "42501", cConfirm)
	})
	t.Run("attendee-class events are gated as well", func(t *testing.T) {
		id := g.event(g.link, g.calA, "d3", otherOrg, attendeesJSON(selfAddr))
		wantReject(t, "no token", g.guarded(nil, del, id), "42501", cConfirm)
		wantOK(t, "token", g.guarded(&tok{uid: "d3", eventID: id, baseVersion: 1}, del, id))
	})
	t.Run("foreign events are never physically deletable by the member", func(t *testing.T) {
		id := g.event(g.link, g.calA, "d4", otherOrg, attendeesJSON("someone@ext.test"))
		wantReject(t, "no token", g.guarded(nil, del, id), "42501", cLocked)
		wantReject(t, "token does not help", g.guarded(&tok{uid: "d4", eventID: id, baseVersion: 1}, del, id), "42501", cLocked)
	})
	t.Run("link scheduling locks beat a valid token", func(t *testing.T) {
		id := newOrg("d5")
		g.exec(`UPDATE workspace.dav_sources SET sched_lock='ADMIN' WHERE id=$1`, g.link)
		wantReject(t, "locked w/ token", g.guarded(&tok{uid: "d5", eventID: id, baseVersion: 1}, del, id), "42501", cSched)
		g.exec(`UPDATE workspace.dav_sources SET sched_lock='' WHERE id=$1`, g.link)
		wantOK(t, "unlocked", g.guarded(&tok{uid: "d5", eventID: id, baseVersion: 1}, del, id))
	})
	t.Run("personal events and plain calendars are not gated", func(t *testing.T) {
		p := g.event(g.link, g.calA, "d6", "", "[]")
		wantOK(t, "personal", g.guarded(nil, del, p))
		var plain int64
		g.scan(&plain, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'plain') RETURNING id`, g.tenant, g.boxA)
		var id int64
		g.scan(&id, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,'d7',now(),now()+interval '1 hour',$4,$5::jsonb) RETURNING id`, g.tenant, g.boxA, plain, selfAddr, attendeesJSON("a@ext.test"))
		wantOK(t, "organizer-class row on a plain calendar", g.guarded(nil, del, id))
	})
	t.Run("legitimate physical-delete paths still pass", func(t *testing.T) {
		// 引擎写者通道（应用远端删除）。
		a := newOrg("d8")
		wantOK(t, "engine writer", g.run(engine(g.link), del, a))
		// 墓碑：软删除时已经过确认，物理清除不再需要令牌（成员「永久删除」走写者通道；清理器走 trash_purge）。
		b := newOrg("d9")
		wantOK(t, "soft delete (engine)", g.run(engine(g.link), `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, b))
		wantOK(t, "tombstone, no GUC", g.guarded(nil, del, b))
		// T4 清理器：trash_purge + 已过期墓碑。
		c := newOrg("d10")
		wantOK(t, "soft delete (engine) c", g.run(engine(g.link), `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, c))
		g.exec(`UPDATE mailbox_events SET purge_after=now()-interval '1 hour' WHERE id=$1`, c)
		wantOK(t, "purger path", g.run(map[string]string{"urmail.trash_purge": "on"}, del, c))
		// trash_purge 不会放行存活事件。
		d := newOrg("d11")
		wantReject(t, "purge GUC on a live row", g.run(map[string]string{"urmail.trash_purge": "on"}, del, d), "42501", cConfirm)
		// 另一条链路的引擎通道不算。
		wantReject(t, "other link's engine", g.run(engine(g.link+99), del, d), "42501", "dav_sources_readonly")
	})
	t.Run("a pull mirror is governed by the read-only rules, not the scheduling guard", func(t *testing.T) {
		var cal int64
		g.scan(&cal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'mirror') RETURNING id`, g.tenant, g.boxA)
		pull := g.syncEnv.link(linkOpt{collection: cal, direction: "pull"})
		var id int64
		wantOK(t, "seed", g.inTx(engine(pull), func(tx pgx.Tx) error {
			return tx.QueryRow(g.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
				VALUES($1,$2,$3,'m1',now(),now()+interval '1 hour',$4,$5::jsonb) RETURNING id`, g.tenant, g.boxA, cal, selfAddr, attendeesJSON("a@ext.test")).Scan(&id)
		}))
		wantReject(t, "member delete on a mirror", g.guarded(nil, del, id), "42501", "dav_sources_readonly")
	})
}

// 0270 up→down→up：down 只移除物理 DELETE 守卫（INSERT / UPDATE 守卫与 0262 放行触发器不动），再次 up 恢复。
// 整个过程在一个事务里，结束即回滚，不改动夹具。
func TestMigration0270RoundTripPG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 270)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err = conn.Exec(ctx, `SET ROLE urmail_migrate`); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	run := func(file string) {
		t.Helper()
		raw, rerr := os.ReadFile("../../migrations/" + file)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if _, rerr = tx.Exec(ctx, string(raw)); rerr != nil {
			t.Fatalf("%s: %v", file, rerr)
		}
	}
	state := func() (deleteGuard, insertUpdateGuard, writerGuard bool) {
		t.Helper()
		q := `SELECT EXISTS(SELECT 1 FROM pg_trigger WHERE tgrelid='public.mailbox_events'::regclass AND tgname=$1 AND NOT tgisinternal)`
		for name, dst := range map[string]*bool{"sync_sched_guard_delete": &deleteGuard, "sync_sched_guard": &insertUpdateGuard, "dav_sources_readonly": &writerGuard} {
			if err := tx.QueryRow(ctx, q, name).Scan(dst); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	if d, iu, w := state(); !d || !iu || !w {
		t.Fatalf("after up: delete=%v insert/update=%v writer=%v", d, iu, w)
	}
	run("0270_workspace_sync_delete_guard.down.sql")
	if d, iu, w := state(); d || !iu || !w {
		t.Fatalf("after down: delete=%v insert/update=%v writer=%v", d, iu, w)
	}
	var fn bool
	if err := tx.QueryRow(ctx, `SELECT to_regprocedure('workspace.sync_sched_guard_delete()') IS NOT NULL`).Scan(&fn); err != nil || fn {
		t.Fatalf("down left the function behind: %v %v", fn, err)
	}
	run("0270_workspace_sync_delete_guard.up.sql")
	if d, iu, w := state(); !d || !iu || !w {
		t.Fatalf("after re-up: delete=%v insert/update=%v writer=%v", d, iu, w)
	}
}
