package db_test

// M5 T1：调度确认守卫触发器 workspace.sync_sched_guard（迁移 0268，设计 §4.10 / §15.2.4）。
// 夹具与断言辅助见 sync_schema_pg_test.go；分类与守卫结论使用 T0 的共享向量 synctypes/testdata/classify_vectors.json。

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

const (
	cConfirm = "sync_confirm_required"
	cLocked  = "sync_item_locked"
	cSched   = "sync_scheduling_locked"
)

type guardEnv struct {
	*syncEnv
	link int64
}

// newGuardEnv 建一条挂在邮箱 A 日历上的可写链路；extraSelf 写入 capabilities.scheduling.self_addresses。
func newGuardEnv(t *testing.T, extraSelf ...string) *guardEnv {
	t.Helper()
	g := &guardEnv{syncEnv: newSyncEnv(t)}
	g.link = g.link2(g.calA)
	g.setSelf(extraSelf...)
	return g
}

func (g *guardEnv) link2(cal int64) int64 {
	return g.syncEnv.link(linkOpt{collection: cal, direction: "both"})
}

func (g *guardEnv) setSelf(addrs ...string) {
	g.t.Helper()
	raw, _ := json.Marshal(addrs)
	g.exec(`UPDATE workspace.dav_sources SET capabilities=jsonb_build_object('scheduling', jsonb_build_object('self_addresses', $2::jsonb)) WHERE id=$1`, g.link, string(raw))
}

// tok 描述一枚确认令牌；零值字段取「合法」默认。
type tok struct {
	uid         string
	eventID     int64 // 0 = 不绑定事件 id
	baseVersion int64
	mailbox     int64 // 0 = 链路所在邮箱
	notConsumed bool
	wrongTxid   bool
	expired     bool
	source      int64 // 0 = 本链路
}

// guarded 在一个事务里先（可选）写入令牌并绑定 GUC，再执行写语句；返回写语句的错误。
func (g *guardEnv) guarded(tk *tok, stmt string, args ...any) error {
	g.t.Helper()
	return g.inTx(nil, func(tx pgx.Tx) error {
		if tk != nil {
			mailbox, source := tk.mailbox, tk.source
			if mailbox == 0 {
				mailbox = g.boxA
			}
			if source == 0 {
				source = g.link
			}
			var ev any
			if tk.eventID != 0 {
				ev = tk.eventID
			}
			var id int64
			err := tx.QueryRow(g.ctx, `INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_id,event_uid,base_version,
					payload_digest,recipients_digest,recipient_count,sender_mode,significant,consumed_at,consumed_txid,expires_at)
				VALUES($1,$2,$3,gen_random_uuid(),sha256(gen_random_uuid()::text::bytea),'\x01','update',$4,$5,$6,'\x01','\x01',1,'server',true,
					CASE WHEN $7 THEN NULL ELSE now() END,
					CASE WHEN $8 THEN txid_current()+1000 ELSE txid_current() END,
					CASE WHEN $9 THEN now()-interval '1 minute' ELSE now()+interval '10 minutes' END) RETURNING id`,
				g.tenant, mailbox, source, ev, tk.uid, tk.baseVersion, tk.notConsumed, tk.wrongTxid, tk.expired).Scan(&id)
			if err != nil {
				g.t.Fatalf("issue token: %v", err)
			}
			if _, err = tx.Exec(g.ctx, `SELECT set_config('urmail.sync_confirm_id',$1,true)`, fmt.Sprint(id)); err != nil {
				g.t.Fatal(err)
			}
		}
		_, err := tx.Exec(g.ctx, stmt, args...)
		return err
	})
}

func (g *guardEnv) version(id int64) int64 {
	return g.count(`SELECT version FROM mailbox_events WHERE id=$1`, id)
}

const (
	otherOrg = `boss@ext.test`
	selfAddr = `owner@sync.test`
)

func attendeesJSON(addrs ...string) string {
	raw, _ := json.Marshal(addrs)
	return string(raw)
}

func TestSyncSchedGuardPersonalAndBypassesPG(t *testing.T) {
	g := newGuardEnv(t)
	t.Run("personal events are never gated", func(t *testing.T) {
		id := g.event(g.link, g.calA, "p1", "", "[]")
		wantOK(t, "edit", g.guarded(nil, `UPDATE mailbox_events SET summary='x', version=version+1 WHERE id=$1`, id))
		wantOK(t, "delete", g.guarded(nil, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, id))
		_, err := g.plainEvent(g.calA, "p2")
		wantOK(t, "insert", err)
		// 本人组织且只有自己 = personal。
		own := g.event(g.link, g.calA, "p3", selfAddr, attendeesJSON(selfAddr))
		wantOK(t, "self-only edit", g.guarded(nil, `UPDATE mailbox_events SET summary='x', version=version+1 WHERE id=$1`, own))
	})
	t.Run("the link's own engine bypasses the guard", func(t *testing.T) {
		id := g.event(g.link, g.calA, "eng", otherOrg, attendeesJSON(selfAddr)) // attendee 类；引擎写入放行
		wantOK(t, "engine edit", g.run(engine(g.link), `UPDATE mailbox_events SET summary='remote', version=version+1 WHERE id=$1`, id))
		// 另一个引擎 id 不算。
		wantReject(t, "foreign engine id", g.run(engine(g.link+99), `UPDATE mailbox_events SET summary='x' WHERE id=$1`, id), "42501", "dav_sources_readonly")
	})
	t.Run("collections without a writable link are not gated", func(t *testing.T) {
		var plain int64
		g.scan(&plain, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'plain') RETURNING id`, g.tenant, g.boxA)
		_, err := g.plainEvent(plain, "ok")
		wantOK(t, "plain insert", err)
		wantOK(t, "organizer-class insert on a plain calendar", g.run(nil, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,'org-plain',now(),now()+interval '1 hour',$4,$5::jsonb)`, g.tenant, g.boxA, plain, selfAddr, attendeesJSON("a@ext.test")))
		// 只读镜像（pull）的守卫由 0216 / 0262 的写保护承担，调度守卫不重复拒绝。
		var cal int64
		g.scan(&cal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'pullmirror') RETURNING id`, g.tenant, g.boxA)
		pull := g.syncEnv.link(linkOpt{collection: cal, direction: "pull"})
		wantOK(t, "engine writes the mirror", g.run(engine(pull), `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,'mirror',now(),now()+interval '1 hour',$4,$5::jsonb)`, g.tenant, g.boxA, cal, otherOrg, attendeesJSON(selfAddr)))
	})
}

func TestSyncSchedGuardOrganizerTokensPG(t *testing.T) {
	g := newGuardEnv(t, "alias@sync.test")
	newOrg := func(uid string) int64 {
		return g.event(g.link, g.calA, uid, selfAddr, attendeesJSON(selfAddr, "guest@ext.test"))
	}
	edit := `UPDATE mailbox_events SET summary='moved', version=version+1 WHERE id=$1`

	t.Run("no token", func(t *testing.T) {
		id := newOrg("o1")
		wantReject(t, "edit", g.guarded(nil, edit, id), "42501", cConfirm)
		wantReject(t, "delete", g.guarded(nil, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, id), "42501", cConfirm)
		wantReject(t, "insert", g.run(nil, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,'o1-new',now(),now()+interval '1 hour',$4,$5::jsonb)`, g.tenant, g.boxA, g.calA, selfAddr, attendeesJSON("guest@ext.test")), "42501", cConfirm)
		if g.version(id) != 1 {
			t.Fatal("a rejected write must not change the row")
		}
	})
	t.Run("a valid token authorizes the matching version only", func(t *testing.T) {
		id := newOrg("o2")
		wantOK(t, "edit with token", g.guarded(&tok{uid: "o2", eventID: id, baseVersion: 1}, edit, id))
		// 同一事务外再次写：旧令牌不能复用（令牌绑定事务，且版本已前进）。
		wantReject(t, "second edit without a fresh token", g.guarded(nil, `UPDATE mailbox_events SET summary='moved again', version=version+1 WHERE id=$1`, id), "42501", cConfirm)
		wantOK(t, "token without event id binds by uid", g.guarded(&tok{uid: "o2", baseVersion: 2}, edit, id))
		wantOK(t, "delete with token", g.guarded(&tok{uid: "o2", eventID: id, baseVersion: 3},
			`UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, id))
		wantOK(t, "restore with token", g.guarded(&tok{uid: "o2", eventID: id, baseVersion: 4},
			`UPDATE mailbox_events SET deleted_at=NULL, status='confirmed', version=version+1 WHERE id=$1`, id))
	})
	t.Run("create requires a token bound to the new uid", func(t *testing.T) {
		stmt := `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,'o-create',now(),now()+interval '1 hour',$4,$5::jsonb)`
		args := []any{g.tenant, g.boxA, g.calA, selfAddr, attendeesJSON("guest@ext.test")}
		wantReject(t, "token for a different uid", g.guarded(&tok{uid: "other", baseVersion: 0}, stmt, args...), "42501", cConfirm)
		wantOK(t, "token for the new uid", g.guarded(&tok{uid: "o-create", baseVersion: 0}, stmt, args...))
	})
	t.Run("token defects are rejected", func(t *testing.T) {
		id := newOrg("o3")
		cases := map[string]*tok{
			"wrong version":       {uid: "o3", eventID: id, baseVersion: 7},
			"wrong uid":           {uid: "o3-other", eventID: id, baseVersion: 1},
			"wrong event id":      {uid: "o3", eventID: id + 1000, baseVersion: 1},
			"not consumed":        {uid: "o3", eventID: id, baseVersion: 1, notConsumed: true},
			"consumed in another": {uid: "o3", eventID: id, baseVersion: 1, wrongTxid: true},
			"expired":             {uid: "o3", eventID: id, baseVersion: 1, expired: true},
			"other mailbox":       {uid: "o3", eventID: id, baseVersion: 1, mailbox: g.boxB},
		}
		for name, tk := range cases {
			if name == "other mailbox" {
				// 外键要求令牌的邮箱与链路邮箱一致，伪造它本身就无法落库；用另一条邮箱 B 的链路承载。
				var calB2 int64
				g.scan(&calB2, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'B2') RETURNING id`, g.tenant, g.boxB)
				linkB := g.syncEnv.link(linkOpt{collection: calB2, direction: "both", mailbox: g.boxB})
				tk.source = linkB
			}
			wantReject(t, name, g.guarded(tk, edit, id), "42501", cConfirm)
		}
		if g.version(id) != 1 {
			t.Fatal("rejected writes changed the row")
		}
	})
	t.Run("a token from an earlier transaction cannot be replayed", func(t *testing.T) {
		id := newOrg("o4")
		var cid int64
		wantOK(t, "issue and consume in tx1", g.inTx(nil, func(tx pgx.Tx) error {
			return tx.QueryRow(g.ctx, `INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_id,event_uid,base_version,
				payload_digest,recipients_digest,recipient_count,sender_mode,significant,consumed_at,consumed_txid)
				VALUES($1,$2,$3,gen_random_uuid(),sha256(gen_random_uuid()::text::bytea),'\x01','update',$4,'o4',1,'\x01','\x01',1,'server',true,now(),txid_current()) RETURNING id`,
				g.tenant, g.boxA, g.link, id).Scan(&cid)
		}))
		err := g.run(map[string]string{"urmail.sync_confirm_id": fmt.Sprint(cid)}, edit, id)
		wantReject(t, "replay in tx2", err, "42501", cConfirm)
	})
	t.Run("changes that notify nobody need no token", func(t *testing.T) {
		id := newOrg("o5")
		wantOK(t, "reminders", g.guarded(nil, `UPDATE mailbox_events SET reminders='[{"minutes":10}]'::jsonb, version=version+1 WHERE id=$1`, id))
		wantOK(t, "scan marker", g.guarded(nil, `UPDATE mailbox_events SET reminder_scanned_at=now() WHERE id=$1`, id))
		wantOK(t, "sequence / invitation bookkeeping", g.guarded(nil, `UPDATE mailbox_events SET sequence=sequence+1, invitation_sequence=invitation_sequence+1 WHERE id=$1`, id))
	})
	t.Run("self aliases from the link capabilities count as self", func(t *testing.T) {
		// 组织者是别名 → organizer 类（本人组织、有他人参会）：需要令牌；若别名不被识别则会落入 foreign（恒只读）。
		id := g.event(g.link, g.calA, "alias", "Alias@Sync.Test", attendeesJSON("guest@ext.test"))
		wantReject(t, "alias organizer edit w/o token", g.guarded(nil, edit, id), "42501", cConfirm)
		wantOK(t, "alias organizer edit with token", g.guarded(&tok{uid: "alias", eventID: id, baseVersion: 1}, edit, id))
	})
	t.Run("moving an event between calendars is guarded on the source side", func(t *testing.T) {
		id := newOrg("o-move")
		var other int64
		g.scan(&other, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'elsewhere') RETURNING id`, g.tenant, g.boxA)
		wantOK(t, "move to a plain calendar is a calendar_id change only", g.guarded(nil, `UPDATE mailbox_events SET calendar_id=$2, version=version+1 WHERE id=$1`, id, other))
	})
}

func TestSyncSchedGuardLocksPG(t *testing.T) {
	g := newGuardEnv(t)
	edit := `UPDATE mailbox_events SET summary='moved', version=version+1 WHERE id=$1`
	newOrg := func(uid string) int64 {
		return g.event(g.link, g.calA, uid, selfAddr, attendeesJSON("guest@ext.test"))
	}
	valid := func(id int64, uid string, v int64) *tok { return &tok{uid: uid, eventID: id, baseVersion: v} }

	t.Run("link scheduling locks beat a valid token", func(t *testing.T) {
		id := newOrg("l1")
		for _, lock := range []string{"NOTIFY_BREAKER", "DOUBLE_SEND_SUSPECTED", "ADMIN"} {
			g.exec(`UPDATE workspace.dav_sources SET sched_lock=$2 WHERE id=$1`, g.link, lock)
			wantReject(t, lock+" w/ token", g.guarded(valid(id, "l1", 1), edit, id), "42501", cSched)
			wantReject(t, lock+" w/o token", g.guarded(nil, edit, id), "42501", cSched)
			// 非 affecting 的写入不受影响。
			wantOK(t, lock+" non-affecting", g.guarded(nil, `UPDATE mailbox_events SET reminders='[{"m":1}]'::jsonb WHERE id=$1`, id))
			// 个人事件不受影响。
			p := g.event(g.link, g.calA, "personal-"+lock, "", "[]")
			wantOK(t, lock+" personal", g.guarded(nil, `UPDATE mailbox_events SET summary='x', version=version+1 WHERE id=$1`, p))
		}
		g.exec(`UPDATE workspace.dav_sources SET sched_lock='' WHERE id=$1`, g.link)
		wantOK(t, "unlocked again", g.guarded(valid(id, "l1", 1), edit, id))
	})
	t.Run("tenant switch is per tenant", func(t *testing.T) {
		id := newOrg("l2")
		g.exec(`INSERT INTO workspace.sync_policy(tenant_id,scheduling_edit_enabled) VALUES($1,false)`, g.tenant)
		wantReject(t, "switch off", g.guarded(valid(id, "l2", 1), edit, id), "42501", cSched)
		// 另一租户不受影响。
		var brand, tenant2, domain2, box2, cal2 int64
		g.scan(&brand, `SELECT brand_id FROM tenants WHERE id=$1`, g.tenant)
		g.scan(&tenant2, `INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'T2','t2','active') RETURNING id`, brand)
		g.scan(&domain2, `INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'t2.test','active','p',now()) RETURNING id`, tenant2)
		g.scan(&box2, `INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'u','u@t2.test','x','active') RETURNING id`, tenant2, domain2)
		g.scan(&cal2, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'c2') RETURNING id`, tenant2, box2)
		var link2, ev2 int64
		g.scan(&link2, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction) VALUES($1,$2,'calendar','l2','https://t2/x','enc',$3,'both') RETURNING id`, tenant2, box2, cal2)
		wantOK(t, "tenant 2 seed", g.inTx(engine(link2), func(tx pgx.Tx) error {
			return tx.QueryRow(g.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
				VALUES($1,$2,$3,'t2e',now(),now()+interval '1 hour','u@t2.test','["g@ext.test"]'::jsonb) RETURNING id`, tenant2, box2, cal2).Scan(&ev2)
		}))
		wantOK(t, "tenant 2 with token", g.inTx(nil, func(tx pgx.Tx) error {
			var cid int64
			if err := tx.QueryRow(g.ctx, `INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_id,event_uid,base_version,
				payload_digest,recipients_digest,recipient_count,sender_mode,significant,consumed_at,consumed_txid)
				VALUES($1,$2,$3,gen_random_uuid(),sha256(gen_random_uuid()::text::bytea),'\x01','update',$4,'t2e',1,'\x01','\x01',1,'server',true,now(),txid_current()) RETURNING id`,
				tenant2, box2, link2, ev2).Scan(&cid); err != nil {
				return err
			}
			if _, err := tx.Exec(g.ctx, `SELECT set_config('urmail.sync_confirm_id',$1,true)`, fmt.Sprint(cid)); err != nil {
				return err
			}
			_, err := tx.Exec(g.ctx, `UPDATE mailbox_events SET summary='ok', version=version+1 WHERE id=$1`, ev2)
			return err
		}))
		g.exec(`DELETE FROM workspace.sync_policy WHERE tenant_id=$1`, g.tenant)
		wantOK(t, "switch back on", g.guarded(valid(id, "l2", 1), edit, id))
	})
	t.Run("foreign events are read-only except reminders and trash metadata", func(t *testing.T) {
		id := g.event(g.link, g.calA, "f1", otherOrg, attendeesJSON("someone@ext.test"))
		wantReject(t, "summary", g.guarded(nil, edit, id), "42501", cLocked)
		wantReject(t, "delete", g.guarded(nil, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, id), "42501", cLocked)
		wantReject(t, "token does not help", g.guarded(valid(id, "f1", 1), edit, id), "42501", cLocked)
		wantReject(t, "insert", g.run(nil, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,'f2',now(),now()+interval '1 hour',$4,$5::jsonb)`, g.tenant, g.boxA, g.calA, otherOrg, attendeesJSON("someone@ext.test")), "42501", cLocked)
		wantOK(t, "reminders", g.guarded(nil, `UPDATE mailbox_events SET reminders='[{"m":5}]'::jsonb, version=version+1 WHERE id=$1`, id))
		wantOK(t, "scan marker", g.guarded(nil, `UPDATE mailbox_events SET reminder_scanned_at=now() WHERE id=$1`, id))
		// 引擎（拉取远端变更）不受影响。
		wantOK(t, "engine", g.run(engine(g.link), `UPDATE mailbox_events SET summary='remote edit', version=version+1 WHERE id=$1`, id))
	})
	t.Run("attendee events allow own RSVP, reminders and (confirmed) removal only", func(t *testing.T) {
		att := `[{"email":"owner@sync.test","partstat":"needs-action"},{"email":"peer@ext.test","partstat":"accepted"}]`
		id := g.event(g.link, g.calA, "a1", otherOrg, att)
		wantReject(t, "summary", g.guarded(nil, edit, id), "42501", cLocked)
		wantReject(t, "times", g.guarded(nil, `UPDATE mailbox_events SET starts_at=starts_at+interval '1 hour' WHERE id=$1`, id), "42501", cLocked)
		wantReject(t, "status", g.guarded(nil, `UPDATE mailbox_events SET status='tentative' WHERE id=$1`, id), "42501", cLocked)
		wantReject(t, "organizer", g.guarded(nil, `UPDATE mailbox_events SET organizer='x@ext.test' WHERE id=$1`, id), "42501", cLocked)
		wantReject(t, "invite someone", g.guarded(nil, `UPDATE mailbox_events SET attendees=attendees||'[{"email":"new@ext.test"}]'::jsonb WHERE id=$1`, id), "42501", cLocked)
		wantReject(t, "recurrence overrides", g.guarded(nil, `UPDATE mailbox_events SET recurrence_overrides='[{"recurrence_id":"20261220"}]'::jsonb WHERE id=$1`, id), "42501", cLocked)
		wantOK(t, "reminders", g.guarded(nil, `UPDATE mailbox_events SET reminders='[{"m":5}]'::jsonb WHERE id=$1`, id))
		// 本人 PARTSTAT 变化会发出回复，需要令牌。
		rsvp := `UPDATE mailbox_events SET attendees='[{"email":"owner@sync.test","partstat":"accepted"},{"email":"peer@ext.test","partstat":"accepted"}]'::jsonb, version=version+1 WHERE id=$1`
		wantReject(t, "rsvp w/o token", g.guarded(nil, rsvp, id), "42501", cConfirm)
		wantOK(t, "rsvp with token", g.guarded(valid(id, "a1", 1), rsvp, id))
		del := `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`
		wantReject(t, "remove w/o token", g.guarded(nil, del, id), "42501", cConfirm)
		wantOK(t, "remove with token", g.guarded(valid(id, "a1", 2), del, id))
	})
	t.Run("trash maintenance metadata passes on any class", func(t *testing.T) {
		id := g.event(g.link, g.calA, "m1", otherOrg, attendeesJSON("someone@ext.test")) // foreign
		wantOK(t, "engine tombstone", g.run(engine(g.link), `UPDATE mailbox_events SET deleted_at=now() WHERE id=$1`, id))
		wantOK(t, "maintenance stamp", g.run(map[string]string{"urmail.trash_maintenance": "on"},
			`UPDATE mailbox_events SET trashed_by='legacy', purge_after=now()+interval '3 days' WHERE id=$1`, id))
	})
}

// ---------------------------------------------------------------------------------------------
// 共享向量
// ---------------------------------------------------------------------------------------------

type classifyVectors struct {
	Vectors []struct {
		Name string   `json:"name"`
		Self []string `json:"self"`
		Row  struct {
			Organizer string   `json:"organizer"`
			Attendees []string `json:"attendees"`
			Overrides int      `json:"overrides"`
		} `json:"row"`
		ExpectRow struct {
			Class        string `json:"class"`
			OthersCount  int    `json:"others_count"`
			Affecting    bool   `json:"affecting"`
			GuardSummary string `json:"guard_summary_edit"`
			GuardDelete  string `json:"guard_delete"`
		} `json:"expect_row"`
	} `json:"vectors"`
}

// TestSyncSchedGuardSharedVectorsPG 用 T0 的共享向量同时校验分类函数与守卫触发器的结论（C.0.3：T1 / T2b / T3a 必须共用同一份向量）。
func TestSyncSchedGuardSharedVectorsPG(t *testing.T) {
	raw, err := os.ReadFile("../services/workspace/sync/synctypes/testdata/classify_vectors.json")
	if err != nil {
		t.Skipf("shared classify vectors are not available: %v", err)
	}
	var vectors classifyVectors
	if err = json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Vectors) < 30 {
		t.Fatalf("expected the shared vector set, got %d vectors", len(vectors.Vectors))
	}
	g := newGuardEnv(t)
	outcome := func(err error) string {
		if err == nil {
			return "allow"
		}
		pe := pgErr(err)
		if pe == nil || pe.Code != "42501" {
			return "error: " + err.Error()
		}
		switch pe.ConstraintName {
		case cConfirm:
			return "confirm_required"
		case cLocked:
			return "item_locked"
		case cSched:
			return "sched_locked"
		}
		return "error: " + pe.Message
	}
	for i, v := range vectors.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			g.setSelf(v.Self...)
			attendees := attendeesJSON(v.Row.Attendees...)
			var gotClass string
			if err := g.platform.QueryRow(g.ctx, `SELECT workspace.sync_event_class($1,$2::jsonb,$3::text[])`, v.Row.Organizer, attendees, v.Self).Scan(&gotClass); err != nil {
				t.Fatal(err)
			}
			if gotClass != v.ExpectRow.Class {
				t.Fatalf("class = %s, want %s", gotClass, v.ExpectRow.Class)
			}
			if len(v.Row.Attendees) > 20 {
				t.Skip("the events table caps attendees at 20 (0111); only the classification is checked for this vector")
			}
			overrides := make([]map[string]string, v.Row.Overrides)
			for j := range overrides {
				overrides[j] = map[string]string{"recurrence_id": fmt.Sprintf("2026%04d", j+1)}
			}
			ov, _ := json.Marshal(overrides)
			seed := func(suffix string) int64 {
				var id int64
				uid := fmt.Sprintf("vec-%d-%s", i, suffix)
				if err := g.inTx(engine(g.link), func(tx pgx.Tx) error {
					return tx.QueryRow(g.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees,recurrence_overrides)
						VALUES($1,$2,$3,$4,'S',now(),now()+interval '1 hour',$5,$6::jsonb,$7::jsonb) RETURNING id`,
						g.tenant, g.boxA, g.calA, uid, v.Row.Organizer, attendees, string(ov)).Scan(&id)
				}); err != nil {
					t.Fatal(err)
				}
				return id
			}
			edit := outcome(g.guarded(nil, `UPDATE mailbox_events SET summary='edited', version=version+1 WHERE id=$1`, seed("e")))
			if edit != v.ExpectRow.GuardSummary {
				t.Errorf("summary edit = %s, want %s", edit, v.ExpectRow.GuardSummary)
			}
			del := outcome(g.guarded(nil, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, seed("d")))
			if del != v.ExpectRow.GuardDelete {
				t.Errorf("delete = %s, want %s", del, v.ExpectRow.GuardDelete)
			}
		})
	}
}
