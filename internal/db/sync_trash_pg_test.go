package db_test

// M5 T1：回收站语义（0264 trash_stamp）、sync floor 表，以及备份恢复隔离对写入型同步队列的登记（RV-06）。

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
)

type trashRow struct {
	deleted   bool
	trashedBy string
	prev      string
	purgeDays float64 // purge_after - deleted_at，单位天
	status    string
}

func (e *syncEnv) eventTrash(id int64) trashRow {
	e.t.Helper()
	var r trashRow
	var days *float64
	err := e.platform.QueryRow(e.ctx, `SELECT deleted_at IS NOT NULL, trashed_by, trash_prev_status, status,
			extract(epoch FROM purge_after - deleted_at)/86400.0 FROM mailbox_events WHERE id=$1`, id).Scan(&r.deleted, &r.trashedBy, &r.prev, &r.status, &days)
	if err != nil {
		e.t.Fatal(err)
	}
	if days != nil {
		r.purgeDays = *days
	}
	return r
}

// TestSyncTrashStampPG 验收 7：任何软删除路径都会自动赋 purge_after / trashed_by（含 urmail.trash_actor），恢复清空。
func TestSyncTrashStampPG(t *testing.T) {
	e := newSyncEnv(t)
	newEvent := func(uid, status string) int64 {
		var id int64
		wantOK(t, "seed", e.inTx(nil, func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,status)
				VALUES($1,$2,$3,$4,now(),now()+interval '1 hour',$5) RETURNING id`, e.tenant, e.boxA, e.calA, uid, status).Scan(&id)
		}))
		return id
	}
	softDelete := func(id int64, actor string) {
		t.Helper()
		g := map[string]string{}
		if actor != "" {
			g["urmail.trash_actor"] = actor
		}
		wantOK(t, "soft delete", e.run(g, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, id))
	}

	t.Run("default actor is member and purge_after is 30 days out", func(t *testing.T) {
		id := newEvent("t1", "tentative")
		softDelete(id, "")
		r := e.eventTrash(id)
		if !r.deleted || r.trashedBy != "member" || r.purgeDays < 29.99 || r.purgeDays > 30.01 {
			t.Fatalf("stamp = %+v", r)
		}
		if r.prev != "tentative" || r.status != "cancelled" {
			t.Fatalf("status bookkeeping = %+v (soft delete must remember the previous status)", r)
		}
	})
	t.Run("each valid actor is honored and invalid ones fall back to member", func(t *testing.T) {
		for _, actor := range []string{"member", "source", "device", "plugin", "bulk", "system"} {
			id := newEvent("actor-"+actor, "confirmed")
			softDelete(id, actor)
			if got := e.eventTrash(id).trashedBy; got != actor {
				t.Fatalf("actor %s stamped as %s", actor, got)
			}
		}
		for _, bad := range []string{"admin", "legacy", "MEMBER", "'; drop", "  "} {
			id := newEvent("bad-"+bad, "confirmed")
			softDelete(id, bad)
			if got := e.eventTrash(id).trashedBy; got != "member" {
				t.Fatalf("actor %q must fall back to member, got %s", bad, got)
			}
		}
	})
	t.Run("restore clears the stamp", func(t *testing.T) {
		id := newEvent("restore", "confirmed")
		softDelete(id, "bulk")
		wantOK(t, "restore", e.run(nil, `UPDATE mailbox_events SET deleted_at=NULL, status=trash_prev_status, version=version+1 WHERE id=$1`, id))
		r := e.eventTrash(id)
		if r.deleted || r.trashedBy != "" || r.purgeDays != 0 || r.status != "confirmed" {
			t.Fatalf("after restore = %+v", r)
		}
		if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND purge_after IS NULL`, id) != 1 {
			t.Fatal("purge_after must be NULL after restore")
		}
	})
	t.Run("inserting an already-deleted row is stamped too", func(t *testing.T) {
		var id int64
		wantOK(t, "insert tombstone", e.inTx(map[string]string{"urmail.trash_actor": "plugin"}, func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,status,deleted_at)
				VALUES($1,$2,$3,'born-deleted',now(),now()+interval '1 hour','tentative',now()) RETURNING id`, e.tenant, e.boxA, e.calA).Scan(&id)
		}))
		if r := e.eventTrash(id); r.trashedBy != "plugin" || r.purgeDays < 29.99 || r.prev != "tentative" {
			t.Fatalf("insert stamp = %+v", r)
		}
	})
	t.Run("legacy tombstones are not re-stamped by unrelated updates", func(t *testing.T) {
		id := newEvent("legacy", "confirmed")
		softDelete(id, "")
		// 存量墓碑：升级前删除，没有 purge_after；由 TrashBackfill 以维护豁免打标。
		e.exec(`UPDATE mailbox_events SET trashed_by='', purge_after=NULL WHERE id=$1`, id)
		wantOK(t, "mark legacy", e.run(nil, `UPDATE mailbox_events SET trashed_by='legacy', purge_after=deleted_at+interval '30 days' WHERE id=$1`, id))
		wantOK(t, "touch", e.run(nil, `UPDATE mailbox_events SET updated_at=now() WHERE id=$1`, id))
		if r := e.eventTrash(id); r.trashedBy != "legacy" {
			t.Fatalf("legacy stamp was rewritten: %+v", r)
		}
		wantReject(t, "invalid trashed_by value", e.run(nil, `UPDATE mailbox_events SET trashed_by='nobody' WHERE id=$1`, id), "23514", "mailbox_events_trashed_by_check")
	})
	t.Run("contacts share the same semantics", func(t *testing.T) {
		var id int64
		wantOK(t, "seed contact", e.inTx(nil, func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `INSERT INTO mailbox_contacts(tenant_id,mailbox_id,addressbook_id,display_name) VALUES($1,$2,$3,'C') RETURNING id`, e.tenant, e.boxA, e.bookA).Scan(&id)
		}))
		wantOK(t, "delete", e.run(map[string]string{"urmail.trash_actor": "device"}, `UPDATE mailbox_contacts SET deleted_at=now(), version=version+1 WHERE id=$1`, id))
		var by string
		var days float64
		if err := e.platform.QueryRow(e.ctx, `SELECT trashed_by, extract(epoch FROM purge_after-deleted_at)/86400 FROM mailbox_contacts WHERE id=$1`, id).Scan(&by, &days); err != nil || by != "device" || days < 29.99 || days > 30.01 {
			t.Fatalf("contact stamp = %s/%.2f %v", by, days, err)
		}
		wantOK(t, "restore", e.run(nil, `UPDATE mailbox_contacts SET deleted_at=NULL, version=version+1 WHERE id=$1`, id))
		if err := e.platform.QueryRow(e.ctx, `SELECT trashed_by, coalesce(extract(epoch FROM purge_after),0) FROM mailbox_contacts WHERE id=$1`, id).Scan(&by, &days); err != nil || by != "" || days != 0 {
			t.Fatalf("contact restore = %s/%.2f %v", by, days, err)
		}
	})
	t.Run("the actor GUC is transaction-scoped", func(t *testing.T) {
		id := newEvent("scope-1", "confirmed")
		softDelete(id, "bulk")
		next := newEvent("scope-2", "confirmed")
		softDelete(next, "")
		if got := e.eventTrash(next).trashedBy; got != "member" {
			t.Fatalf("actor leaked across transactions: %s", got)
		}
	})
}

// TestSyncFloorsPG 验收 7：mailbox_sync_floors 的约束与权限。
func TestSyncFloorsPG(t *testing.T) {
	e := newSyncEnv(t)
	wantReject(t, "unknown resource type", e.run(nil, `INSERT INTO public.mailbox_sync_floors(tenant_id,mailbox_id,resource_type) VALUES($1,$2,'folder')`, e.tenant, e.boxA), "23514", "")
	wantOK(t, "insert", e.run(nil, `INSERT INTO public.mailbox_sync_floors(tenant_id,mailbox_id,resource_type) VALUES($1,$2,'event')`, e.tenant, e.boxA))
	if e.count(`SELECT floor_change_id FROM public.mailbox_sync_floors WHERE mailbox_id=$1`, e.boxA) != 0 {
		t.Fatal("floor must default to 0")
	}
	wantReject(t, "duplicate (mailbox, type)", e.run(nil, `INSERT INTO public.mailbox_sync_floors(tenant_id,mailbox_id,resource_type) VALUES($1,$2,'event')`, e.tenant, e.boxA), "23505", "")
	wantReject(t, "unknown mailbox", e.run(nil, `INSERT INTO public.mailbox_sync_floors(tenant_id,mailbox_id,resource_type) VALUES($1,999999,'event')`, e.tenant), "23503", "")
	for _, rt := range []string{"addressbook", "contact", "calendar"} {
		wantOK(t, rt, e.run(nil, `INSERT INTO public.mailbox_sync_floors(tenant_id,mailbox_id,resource_type,floor_change_id) VALUES($1,$2,$3,7)`, e.tenant, e.boxA, rt))
	}
	// 受 RLS 约束的应用角色可以按邮箱读写自己的 floor。
	tx, err := e.app.MailboxTx(e.ctx, e.tenant, e.boxA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(e.ctx, `UPDATE public.mailbox_sync_floors SET floor_change_id=floor_change_id+5, updated_at=now() WHERE resource_type='event'`); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err = tx.QueryRow(e.ctx, `SELECT count(*) FROM public.mailbox_sync_floors`).Scan(&n); err != nil || n != 4 {
		t.Fatalf("app visibility = %d, %v", n, err)
	}
	_ = tx.Commit(e.ctx)
	if e.count(`SELECT floor_change_id FROM public.mailbox_sync_floors WHERE mailbox_id=$1 AND resource_type='event'`, e.boxA) != 5 {
		t.Fatal("app update was not applied")
	}
	// 邮箱删除时级联清理 floor（外键 ON DELETE CASCADE）；dovecot 角色没有任何权限。
	if scalarBool(t, e.ctx, e.platform, `SELECT has_table_privilege('urmail_dovecot','public.mailbox_sync_floors','SELECT')`) {
		t.Fatal("urmail_dovecot must not read sync floors")
	}
	if !scalarBool(t, e.ctx, e.platform, `SELECT bool_and(confdeltype='c') FROM pg_constraint WHERE conrelid='public.mailbox_sync_floors'::regclass AND contype='f'`) {
		t.Fatal("floors must cascade with their mailbox")
	}
}

// TestSyncRestoreHoldPG 验收 8：HoldRestoredSideEffects 对写入型同步队列的登记。
func TestSyncRestoreHoldPG(t *testing.T) {
	e := newSyncEnv(t)
	var pullCal int64
	e.scan(&pullCal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'pull') RETURNING id`, e.tenant, e.boxA)
	writable := e.link(linkOpt{collection: e.calA, direction: "both"})
	pull := e.link(linkOpt{collection: pullCal, direction: "pull"})
	var books int64
	e.scan(&books, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'suspended book') RETURNING id`, e.tenant, e.boxA)
	suspended := e.link(linkOpt{kind: "contacts", collection: books, direction: "push", state: "suspended"})
	e.exec(`UPDATE workspace.dav_sources SET remote_cursor='tok-1', cursor_epoch=3, hold_deletes=false, lease_owner='worker-1', lease_until=now()+interval '5 minutes' WHERE id IN ($1,$2,$3)`, writable, pull, suspended)

	for i, status := range []string{"pending", "inflight", "retry", "held", "dead"} {
		e.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,status,hold_reason)
			VALUES($1,$2,$3,'calendar',$4,'upsert',1,$5,CASE WHEN $5='held' THEN 'USER_REVIEW' ELSE '' END)`, e.tenant, e.boxA, writable, 100+i, status)
	}
	mkToken := func(uid string, consumed bool) {
		e.exec(`INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_uid,base_version,payload_digest,recipients_digest,recipient_count,sender_mode,significant,consumed_at,consumed_txid)
			VALUES($1,$2,$3,gen_random_uuid(),sha256(gen_random_uuid()::text::bytea),'\x01','update',$4,1,'\x01','\x01',1,'server',true,CASE WHEN $5 THEN now() END,CASE WHEN $5 THEN 1 END)`,
			e.tenant, e.boxA, writable, uid, consumed)
	}
	mkToken("open", false)
	mkToken("used", true)
	for _, status := range []string{"planned", "sent_server", "uncertain"} {
		e.exec(`INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode,status)
			VALUES($1,$2,$3,sha256($4::bytea),sha256($5::bytea),true,false,'REQUEST','server',$6)`, e.tenant, e.boxA, writable, "uid-"+status, "rcpt-"+status, status)
	}

	if err := db.HoldRestoredSideEffects(e.ctx, e.dsn, "sync-restore-1"); err != nil {
		t.Fatal(err)
	}
	statuses := func() string {
		return e.super(`SELECT string_agg(status||':'||hold_reason, ',' ORDER BY local_id) FROM workspace.sync_outbox`)
	}
	if got, want := statuses(), "held:RESTORE,held:RESTORE,held:RESTORE,held:USER_REVIEW,dead:"; got != want {
		t.Fatalf("outbox after restore = %s, want %s", got, want)
	}
	type linkState struct {
		state, reason, cursor string
		epoch                 int64
		hold                  bool
		leased                bool
	}
	read := func(id int64) linkState {
		var s linkState
		if err := e.platform.QueryRow(e.ctx, `SELECT sync_state,state_reason,remote_cursor,cursor_epoch,hold_deletes,lease_owner IS NOT NULL OR lease_until IS NOT NULL
			FROM workspace.dav_sources WHERE id=$1`, id).Scan(&s.state, &s.reason, &s.cursor, &s.epoch, &s.hold, &s.leased); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := read(writable); s != (linkState{"needs_attention", "RESTORE_RECONCILE", "", 4, true, false}) {
		t.Fatalf("writable link after restore = %+v", s)
	}
	// 只读镜像没有外部副作用：保持原状态，但游标必须失效（本地映射已回退）。
	if s := read(pull); s != (linkState{"active", "", "", 4, false, false}) {
		t.Fatalf("pull link after restore = %+v", s)
	}
	// suspended 比 needs_attention 更严格，不得被放宽。
	if s := read(suspended); s.state != "suspended" || s.cursor != "" || s.epoch != 4 {
		t.Fatalf("suspended link after restore = %+v", s)
	}
	if e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE consumed_at IS NULL AND expires_at > now()`) != 0 {
		t.Fatal("unconsumed confirmation tokens must expire")
	}
	if e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE consumed_at IS NOT NULL AND expires_at > now()`) != 1 {
		t.Fatal("consumed tokens keep their original expiry (audit identity)")
	}
	if got := e.super(`SELECT string_agg(status, ',' ORDER BY status) FROM workspace.sync_notify_ledger`); got != "cancelled,sent_server,uncertain" {
		t.Fatalf("ledger after restore = %s", got)
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE action='restore.external_work_held' AND detail->>'source_table'='workspace.sync_outbox'`) != 3 {
		t.Fatal("each held outbox row needs a provenance audit fact")
	}

	// 同一次恢复被重复执行（断点续跑）：幂等，不再推进游标纪元。
	if err := db.HoldRestoredSideEffects(e.ctx, e.dsn, "sync-restore-1"); err != nil {
		t.Fatal(err)
	}
	if s := read(writable); s.epoch != 4 || s.state != "needs_attention" {
		t.Fatalf("resumed restore changed the writable link: %+v", s)
	}
	if got := statuses(); got != "held:RESTORE,held:RESTORE,held:RESTORE,held:USER_REVIEW,dead:" {
		t.Fatalf("outbox after resumed restore = %s", got)
	}
}
