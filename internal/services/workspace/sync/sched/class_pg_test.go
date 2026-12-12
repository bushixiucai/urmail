package sched

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

func lockReason(err error) string {
	var se *Error
	if errors.As(err, &se) && se.Details != nil {
		if r, ok := se.Details["lock_reason"].(string); ok {
			return r
		}
	}
	return ""
}

func TestPersonalEventsNeedNoConfirmation(t *testing.T) {
	e := newEnv(t, "server")
	id := e.seed("p1@sync.test", "", `[]`, "")
	v := e.version(id)
	spec := e.upd(id, v, "我的私事")
	pr, res, err := e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Confirm != nil || pr.Plans[0].Required || res.Units[0].Notification != nil {
		t.Fatalf("个人事件不应需要确认: %+v", pr.Plans[0])
	}
	// 本人作为唯一参会人 / 组织者（别名等价）仍是个人事件。
	id2 := e.seed("p2@sync.test", e.addr, `["owner@sync.test"]`, "")
	if _, _, err = e.previewAndApply([]ItemSpec{e.upd(id2, e.version(id2), "x", e.addr)}); err != nil {
		t.Fatal(err)
	}
	// 删除个人事件同样无需确认。
	pr, _, err = e.previewAndApply([]ItemSpec{{Op: OpDelete, EventID: id, Version: e.version(id)}})
	if err != nil || pr.Confirm != nil {
		t.Fatalf("delete personal: %v %+v", err, pr)
	}
}

func TestCreateWithAttendeesIsOrganizerAndTokenDerivedUID(t *testing.T) {
	e := newEnv(t, "server")
	spec := ItemSpec{Op: OpCreate, CalendarID: e.cal, Event: ev("新会议", "bob@ext.test", "carol@sync.test")}
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	p := pr.Plans[0]
	if !p.Required || p.Class != ClassOrganizer || p.RecipientCount != 2 || p.Recipients[0].Method != "REQUEST" {
		t.Fatalf("plan %+v", p)
	}
	// 没有令牌的创建被服务端拒绝；DB 守卫也拒绝绕过（直接 INSERT 带参会人）。
	if _, err = e.svc.Apply(e.ctx, e.sess, "", Ack{}, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmRequired {
		t.Fatalf("create without token: %v", err)
	}
	_, err = e.platform.Exec(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,attendees)
		VALUES($1,$2,$3,'raw@sync.test','x',now(),now()+interval '1 hour','["bob@ext.test"]'::jsonb)`, e.tenant, e.box, e.cal)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.ConstraintName != synctypes.ConstraintSyncConfirmRequired {
		t.Fatalf("raw insert: %v", err)
	}
	e.skipDwell()
	res, err := e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Units[0].Row.Uid, DeriveUID(pr.Confirm.Token, 0); got != want {
		t.Fatalf("UID 应由令牌派生: %s vs %s", got, want)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_notify_ledger WHERE method='REQUEST'`); n != 2 {
		t.Fatalf("ledger=%d", n)
	}
}

func TestAttendeeClassIsReadOnlyExceptRSVP(t *testing.T) {
	e := newEnv(t, "server")
	id := e.seed("a1@sync.test", "boss@ext.test", `["owner@sync.test","carol@ext.test"]`, "")
	v := e.version(id)

	// 内容编辑：被拒，lock_reason=ATTENDEE。
	_, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{e.upd(id, v, "改", "owner@sync.test", "carol@ext.test")})
	if code(err) != synctypes.CodeSyncItemLocked || lockReason(err) != "ATTENDEE" {
		t.Fatalf("attendee edit: %v", err)
	}
	// 绕过服务层：DB 守卫拒绝。
	_, err = e.platform.Exec(e.ctx, `UPDATE mailbox_events SET summary = 'raw' WHERE id = $1`, id)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.ConstraintName != synctypes.ConstraintSyncItemLocked {
		t.Fatalf("raw: %v", err)
	}
	// 回复：收件人只有组织者，method=REPLY，落地后本人 PARTSTAT 改变。
	want := ev("S", "owner@sync.test", "carol@ext.test")
	want.AttendeeStatus = map[string]string{"owner@sync.test": collab.PartStatAccepted}
	spec := ItemSpec{Op: OpRSVP, EventID: id, Version: v, PartStat: collab.PartStatAccepted, Event: want}
	pr, res, err := e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatalf("rsvp: %v", err)
	}
	p := pr.Plans[0]
	if p.Class != ClassAttendee || p.RecipientCount != 1 || p.Recipients[0].Method != "REPLY" || p.Recipients[0].Address != "boss@ext.test" {
		t.Fatalf("rsvp plan %+v", p)
	}
	if res.Units[0].Notification == nil {
		t.Fatal("应登记通知")
	}
	if got := e.eventOfRow(id).AttendeeStatus["owner@sync.test"]; got != collab.PartStatAccepted {
		t.Fatalf("partstat=%q", got)
	}
}

func TestForeignAndLockedItems(t *testing.T) {
	e := newEnv(t, "server")
	id := e.seed("f1@sync.test", "boss@ext.test", `["x@ext.test","y@ext.test"]`, "")
	_, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{e.upd(id, e.version(id), "改", "x@ext.test", "y@ext.test")})
	if code(err) != synctypes.CodeSyncItemLocked || lockReason(err) != "FOREIGN" {
		t.Fatalf("foreign: %v", err)
	}
	// 超过 19 位他人 → TOO_MANY_ATTENDEES。
	att := `["`
	var list []string
	for i := 0; i < 20; i++ {
		a := "u" + itoa(int64(i)) + "@ext.test"
		list = append(list, a)
		if i > 0 {
			att += `","`
		}
		att += a
	}
	att += `"]`
	big := e.seed("f2@sync.test", e.addr, att, "")
	_, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{e.upd(big, e.version(big), "改", list...)})
	if code(err) != synctypes.CodeSyncItemLocked || lockReason(err) != "TOO_MANY_ATTENDEES" {
		t.Fatalf("too many: %v", err)
	}
}

func TestDeleteOrganizerEventSendsCancel(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("d1@sync.test", "bob@ext.test", "carol@sync.test")
	pr, res, err := e.previewAndApply([]ItemSpec{{Op: OpDelete, EventID: id, Version: v}})
	if err != nil {
		t.Fatal(err)
	}
	p := pr.Plans[0]
	if !p.Required || p.RecipientCount != 2 || p.Recipients[0].Method != "CANCEL" || p.UndoWindowSeconds != 600 {
		t.Fatalf("plan %+v", p)
	}
	if res.Units[0].Notification == nil || e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND deleted_at IS NULL`, id) != 0 {
		t.Fatalf("delete not applied")
	}
	// 无令牌直接删除：服务端 428；DB 守卫同样拒绝。
	id2, v2 := e.organizerEvent("d2@sync.test", "bob@ext.test")
	if _, err = e.svc.Apply(e.ctx, e.sess, "", Ack{}, []ItemSpec{{Op: OpDelete, EventID: id2, Version: v2}}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmRequired {
		t.Fatalf("delete no token: %v", err)
	}
	if _, err = e.platform.Exec(e.ctx, `UPDATE mailbox_events SET deleted_at = now(), status = 'cancelled', version = version + 1 WHERE id = $1`, id2); err == nil {
		t.Fatal("raw 软删除应被守卫拒绝")
	}
}

func TestPolicyDisabledAndLinkLock(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("l1@sync.test", "bob@ext.test")
	spec := e.upd(id, v, "x", "bob@ext.test")
	e.exec(`INSERT INTO workspace.sync_policy(tenant_id, scheduling_edit_enabled) VALUES($1, false)`, e.tenant)
	if _, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec}); code(err) != synctypes.CodeSyncSchedulingLocked {
		t.Fatalf("policy off preview: %v", err)
	}
	if _, err := e.svc.Apply(e.ctx, e.sess, "whatever-token-whatever-token-whatever-token", Ack{}, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncSchedulingLocked {
		t.Fatalf("policy off apply: %v", err)
	}
	e.exec(`DELETE FROM workspace.sync_policy WHERE tenant_id = $1`, e.tenant)
	e.exec(`UPDATE workspace.dav_sources SET sched_lock = 'ADMIN' WHERE id = $1`, e.link)
	if _, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec}); code(err) != synctypes.CodeSyncSchedulingLocked {
		t.Fatalf("link lock: %v", err)
	}
	// 即便令牌已有，锁定后落地也被拒（服务端 + DB 守卫双重）。
	e.exec(`UPDATE workspace.dav_sources SET sched_lock = '' WHERE id = $1`, e.link)
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	e.skipDwell()
	e.exec(`UPDATE workspace.dav_sources SET sched_lock = 'DOUBLE_SEND_SUSPECTED' WHERE id = $1`, e.link)
	if _, err = e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncSchedulingLocked {
		t.Fatalf("lock after preview: %v", err)
	}
}
