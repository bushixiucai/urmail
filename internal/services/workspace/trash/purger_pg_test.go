package trash_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
)

func TestPurgerDeletesOnlyExpiredAndBumpsFloors(t *testing.T) {
	e := newEnv(t)
	link := e.link("calendar", e.boxA, e.calA, "both")

	expired := e.engineEvent(link, e.boxA, e.calA, "old")
	e.mapping(link, e.boxA, expired, "/old.ics", "deleted")
	e.softDeleteEvent(expired)
	e.expire("mailbox_events", expired)
	e.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version) VALUES($1,$2,$3,'calendar',$4,'delete',2) ON CONFLICT (source_id,kind,local_id) DO NOTHING`, e.tenant, e.boxA, link, expired)

	fresh := e.event(e.boxA, e.calA, "fresh")
	e.softDeleteEvent(fresh)
	alive := e.event(e.boxA, e.calA, "alive")
	aliveChange := e.change("event", e.boxA, alive, false)

	otherExpired := e.event(e.boxB, e.calB, "b-old")
	e.softDeleteEvent(otherExpired)
	e.expire("mailbox_events", otherExpired)
	ct := e.contact(e.boxA, e.bookA, "gone")
	e.softDeleteContact(ct)
	e.expire("mailbox_contacts", ct)
	outboxBefore := e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE local_id <> $1`, expired)
	var maxExpiredChange int64
	e.scan(&maxExpiredChange, `SELECT max(id) FROM mailbox_changes WHERE resource_type='event' AND resource_id=$1`, expired)

	p := trash.NewPurger(e.platform)
	res, err := p.Tick(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Events != 2 || res.Contacts != 1 || res.Mailboxes != 2 {
		t.Fatalf("tick = %+v, want 2 events / 1 contact across 2 mailboxes", res)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id = ANY($1)`, []int64{expired, otherExpired}) != 0 {
		t.Fatal("expired tombstones must be gone")
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id = ANY($1)`, []int64{fresh, alive}) != 2 {
		t.Fatal("unexpired tombstones and live rows must be kept")
	}
	if e.count(`SELECT count(*) FROM mailbox_changes WHERE resource_type='event' AND resource_id = ANY($1)`, []int64{expired, otherExpired}) != 0 {
		t.Fatal("change rows of purged items must be removed")
	}
	if e.count(`SELECT count(*) FROM mailbox_changes WHERE id=$1`, aliveChange) != 1 {
		t.Fatal("changes of live items must stay")
	}
	if e.count(`SELECT count(*) FROM workspace.dav_source_items WHERE resource_id=$1`, expired) != 0 ||
		e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE local_id=$1 AND source_id=$2`, expired, link) != 0 {
		t.Fatal("mapping and outbox leftovers must be removed with the row")
	}
	if got := e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE local_id <> $1`, expired); got != outboxBefore {
		t.Fatalf("purge must not enqueue anything upstream: outbox %d -> %d", outboxBefore, got)
	}
	if got := e.floor(e.boxA, "event"); got < maxExpiredChange {
		t.Fatalf("A event floor = %d, want >= %d", got, maxExpiredChange)
	}
	if e.floor(e.boxB, "event") == 0 || e.floor(e.boxA, "contact") == 0 {
		t.Fatal("every purged mailbox / resource type must get its floor")
	}
	if e.floor(e.boxB, "contact") != 0 {
		t.Fatal("floors must only move for purged resource types")
	}
	if e.auditCount("sync.trash.purged") < 2 {
		t.Fatal("purge ticks must be audited")
	}
	// 第二次没有活可干，且不写审计。
	audits := e.auditCount("sync.trash.purged")
	if res, err = p.Tick(e.ctx); err != nil || res.Events+res.Contacts != 0 {
		t.Fatalf("idle tick = %+v err=%v", res, err)
	}
	if e.auditCount("sync.trash.purged") != audits {
		t.Fatal("an idle tick must not write audit rows")
	}
}

func TestPurgerBatchBudget(t *testing.T) {
	e := newEnv(t)
	for i := 0; i < 7; i++ {
		id := e.event(e.boxA, e.calA, "b"+string(rune('a'+i)))
		e.softDeleteEvent(id)
		e.expire("mailbox_events", id)
	}
	p := trash.NewPurger(e.platform)
	p.Batch = 3
	var got []int64
	for i := 0; i < 5; i++ {
		res, err := p.Tick(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, res.Events)
	}
	if got[0] != 3 || got[1] != 3 || got[2] != 1 || got[3] != 0 {
		t.Fatalf("batches = %v, want 3,3,1,0", got)
	}
}

// TestPurgerLeavesInvisibleLegacyTombstonesAlone：不可见的存量墓碑只有在清理器门控打开后才会被清理。
func TestPurgerLeavesInvisibleLegacyTombstonesAlone(t *testing.T) {
	e := newEnv(t)
	id := e.legacyEvent(e.boxA, e.calA, "legacy", time.Now().Add(-90*24*time.Hour))
	e.exec(`UPDATE mailbox_events SET trashed_by='legacy_expired', purge_after=now()-interval '1 hour' WHERE id=$1`, id)
	p := trash.NewPurger(e.platform)
	if res, err := p.Tick(e.ctx); err != nil || res.Events != 0 {
		t.Fatalf("no state row: tick = %+v err=%v", res, err)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, id) != 1 {
		t.Fatal("legacy_expired must survive without an armed TrashBackfill")
	}
}

func TestFloorSourceSemantics(t *testing.T) {
	e := newEnv(t)
	owner := e.ownerA()
	restore := trash.UseFloorSource(trash.NewPoolFloors(e.platform))
	defer restore()

	for _, c := range []int64{0, 1, 99} {
		if below, err := trash.CursorBelowFloor(e.ctx, owner, "event", c); err != nil || below {
			t.Fatalf("no floor yet: cursor %d below=%v err=%v", c, below, err)
		}
	}
	// 清理之后：mailbox_changes 里被清理资源的行消失、floor 前进。
	e.exec(`INSERT INTO mailbox_sync_floors(tenant_id,mailbox_id,resource_type,floor_change_id) VALUES($1,$2,'event',50)`, e.tenant, e.boxA)
	cases := []struct {
		cursor int64
		below  bool
	}{{0, false}, {1, true}, {49, true}, {50, false}, {51, false}}
	for _, c := range cases {
		below, err := trash.CursorBelowFloor(e.ctx, owner, "event", c.cursor)
		if err != nil || below != c.below {
			t.Fatalf("cursor %d: below=%v err=%v, want %v", c.cursor, below, err, c.below)
		}
	}
	if below, _ := trash.CursorBelowFloor(e.ctx, owner, "contact", 1); below {
		t.Fatal("floors are per resource type")
	}
	if below, _ := trash.CursorBelowFloor(e.ctx, e.ownerB(), "event", 1); below {
		t.Fatal("floors are per mailbox")
	}
	if got, err := trash.FloorOf(e.ctx, owner, "event"); err != nil || got != 50 {
		t.Fatalf("FloorOf = %d err=%v", got, err)
	}

	// MintToken：游标与 floor 之间只剩空洞时跳到 floor，否则原样返回。
	if got, err := trash.MintToken(e.ctx, owner, 10, "event"); err != nil || got != 50 {
		t.Fatalf("mint over a hole = %d err=%v, want 50", got, err)
	}
	ev := e.event(e.boxA, e.calA, "kept")
	var chg int64
	e.scan(&chg, `INSERT INTO mailbox_changes(id,tenant_id,mailbox_id,resource_type,resource_id,version,deleted) OVERRIDING SYSTEM VALUE VALUES(30,$1,$2,'event',$3,1,false) RETURNING id`, e.tenant, e.boxA, ev)
	if got, err := trash.MintToken(e.ctx, owner, 10, "event"); err != nil || got != 10 {
		t.Fatalf("mint with live changes in the gap = %d err=%v, want unchanged", got, err)
	}
	if got, _ := trash.MintToken(e.ctx, owner, 70, "event"); got != 70 {
		t.Fatalf("mint above the floor = %d", got)
	}

	// 关闭判定：恢复为无实现。
	restore()
	if below, err := trash.CursorBelowFloor(e.ctx, owner, "event", 1); err != nil || below {
		t.Fatalf("disabled source: below=%v err=%v", below, err)
	}
}

// 0270 的物理 DELETE 守卫不得挡住清理器：可写链路里「有参会人」的组织者类事件，软删除（引擎通道）并过期之后，
// 清理器（urmail.trash_purge）照常硬删除；而同一张表里仍存活的同类事件不会被清理器误删。
func TestPurgerPassesSchedulingDeleteGuardPG(t *testing.T) {
	e := newEnv(t)
	link := e.link("calendar", e.boxA, e.calA, "both")
	insert := func(uid string) int64 {
		t.Helper()
		var id int64
		err := e.inTx(engineGUC(link), func(tx pgx.Tx) error {
			return tx.QueryRow(e.ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees)
				VALUES($1,$2,$3,$4,'meeting',now(),now()+interval '1 hour','owner@trash.test','["guest@ext.test"]'::jsonb) RETURNING id`,
				e.tenant, e.boxA, e.calA, uid).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	gone, alive := insert("guard-gone"), insert("guard-alive")
	if err := e.inTx(engineGUC(link), func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, gone)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.expire("mailbox_events", gone)

	res, err := trash.NewPurger(e.platform).Tick(e.ctx)
	if err != nil {
		t.Fatalf("purger blocked by the delete guard: %v", err)
	}
	if res.Events != 1 {
		t.Fatalf("tick = %+v, want exactly the expired tombstone", res)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, gone) != 0 || e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, alive) != 1 {
		t.Fatal("purger must remove only the expired tombstone")
	}
}
