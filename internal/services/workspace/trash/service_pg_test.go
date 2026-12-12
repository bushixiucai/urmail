package trash_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/services/workspace/trash"
	"github.com/bushixiucai/urmail/internal/store"
)

func (e *env) svc() *trash.Service { return trash.NewService(e.platform) }

func (e *env) ownerA() trash.Owner { return trash.Owner{TenantID: e.tenant, MailboxID: e.boxA} }
func (e *env) ownerB() trash.Owner { return trash.Owner{TenantID: e.tenant, MailboxID: e.boxB} }

// TestEveryDeletePathLandsInTrash：所有删除路径（Web / CalDAV / CardDAV / EAS / 插件 API 共用的 store 软删除、
// 整日历批量删除、同步引擎）产生的墓碑都带 purge_after 与 trashed_by，并出现在回收站里。
func TestEveryDeletePathLandsInTrash(t *testing.T) {
	e := newEnv(t)
	q := store.New(e.platform)

	// 路径 1：PlatformDeleteEvent（Web 日历 API / CalDAV DELETE / 插件 API 共用）。
	ev1 := e.event(e.boxA, e.calA, "path-event")
	if _, err := q.PlatformDeleteEvent(e.ctx, store.PlatformDeleteEventParams{TenantID: e.tenant, MailboxID: e.boxA, ID: ev1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	// 路径 2：PlatformDeleteContact（Web 通讯录 / CardDAV DELETE / EAS 联系人删除 / 插件 API 共用）。
	ct1 := e.contact(e.boxA, e.bookA, "path-contact")
	if _, err := q.PlatformDeleteContact(e.ctx, store.PlatformDeleteContactParams{TenantID: e.tenant, MailboxID: e.boxA, ID: ct1, Version: 1}); err != nil {
		t.Fatal(err)
	}
	// 路径 3：整日历删除时的批量事件软删除。
	calBulk := int64(0)
	e.scan(&calBulk, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Bulk') RETURNING id`, e.tenant, e.boxA)
	bulk1, bulk2 := e.event(e.boxA, calBulk, "bulk-1"), e.event(e.boxA, calBulk, "bulk-2")
	if err := q.PlatformSoftDeleteEventsByCalendar(e.ctx, store.PlatformSoftDeleteEventsByCalendarParams{TenantID: e.tenant, MailboxID: e.boxA, CalendarID: calBulk}); err != nil {
		t.Fatal(err)
	}
	// 路径 4：同步引擎（来源删除）以链路身份软删除。
	link := e.link("calendar", e.boxA, e.calA, "pull")
	engineEv := e.engineEvent(link, e.boxA, e.calA, "engine-event")
	if err := e.run(engineGUC(link), `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, engineEv); err != nil {
		t.Fatal(err)
	}

	for _, id := range []int64{ev1, bulk1, bulk2, engineEv} {
		if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND deleted_at IS NOT NULL AND purge_after IS NOT NULL AND trashed_by <> '' AND purge_after > deleted_at + interval '29 days'`, id) != 1 {
			t.Fatalf("event %d tombstone is not stamped for a 30 day trash", id)
		}
	}
	if e.count(`SELECT count(*) FROM mailbox_contacts WHERE id=$1 AND deleted_at IS NOT NULL AND purge_after IS NOT NULL AND trashed_by <> ''`, ct1) != 1 {
		t.Fatal("contact tombstone is not stamped")
	}
	events, err := e.svc().List(e.ctx, e.ownerA(), trash.KindEvent, "", 50)
	if err != nil || len(events.Items) != 4 {
		t.Fatalf("event trash = %+v err=%v, want 4 items", events, err)
	}
	contacts, err := e.svc().List(e.ctx, e.ownerA(), trash.KindContact, "", 50)
	if err != nil || len(contacts.Items) != 1 || contacts.Items[0].Title != "path-contact" {
		t.Fatalf("contact trash = %+v err=%v", contacts, err)
	}
	for _, it := range events.Items {
		if it.DaysLeft < 29 || it.DaysLeft > 30 {
			t.Fatalf("days_left = %d", it.DaysLeft)
		}
	}
}

func TestListScopesToOwnMailboxAndHidesInvisible(t *testing.T) {
	e := newEnv(t)
	mine := e.event(e.boxA, e.calA, "mine")
	theirs := e.event(e.boxB, e.calB, "theirs")
	alive := e.event(e.boxA, e.calA, "alive")
	e.softDeleteEvent(mine)
	e.softDeleteEvent(theirs)
	// 存量墓碑：升级前 60 天删除（不可见）与升级前 5 天删除但尚未打标（打标前不可见）。
	old := e.legacyEvent(e.boxA, e.calA, "old", time.Now().Add(-60*24*time.Hour))
	e.exec(`UPDATE mailbox_events SET trashed_by='legacy_expired', purge_after=now()+interval '3 days' WHERE id=$1`, old)
	e.legacyEvent(e.boxA, e.calA, "unstamped", time.Now().Add(-5*24*time.Hour))
	// 已过期尚未被清理的墓碑不再可见。
	gone := e.event(e.boxA, e.calA, "gone")
	e.softDeleteEvent(gone)
	e.expire("mailbox_events", gone)

	page, err := e.svc().List(e.ctx, e.ownerA(), trash.KindEvent, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != mine || page.Items[0].CollectionName != "Work" {
		t.Fatalf("A's trash = %+v", page.Items)
	}
	_ = alive
	pageB, err := e.svc().List(e.ctx, e.ownerB(), trash.KindEvent, "", 50)
	if err != nil || len(pageB.Items) != 1 || pageB.Items[0].ID != theirs {
		t.Fatalf("B's trash = %+v err=%v", pageB.Items, err)
	}
}

func TestListPaginationKeyset(t *testing.T) {
	e := newEnv(t)
	var ids []int64
	for i := 0; i < 5; i++ {
		id := e.contact(e.boxA, e.bookA, "c"+string(rune('a'+i)))
		e.softDeleteContact(id)
		ids = append(ids, id)
	}
	seen := map[int64]bool{}
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		page, err := e.svc().List(e.ctx, e.ownerA(), trash.KindContact, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range page.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate id %d across pages", it.ID)
			}
			seen[it.ID] = true
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(seen) != 5 {
		t.Fatalf("saw %d of %d items", len(seen), len(ids))
	}
	if _, err := e.svc().List(e.ctx, e.ownerA(), trash.KindContact, "!!not-a-cursor", 2); !errors.Is(err, trash.ErrInvalid) {
		t.Fatalf("bad cursor error = %v", err)
	}
}

func TestRestoreEventInPlace(t *testing.T) {
	e := newEnv(t)
	id := e.event(e.boxA, e.calA, "restore-me")
	e.softDeleteEvent(id)
	before := e.count(`SELECT count(*) FROM mailbox_changes WHERE tenant_id=$1 AND mailbox_id=$2 AND resource_type='event' AND resource_id=$3 AND deleted=false`, e.tenant, e.boxA, id)

	res, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, id, false)
	if err != nil || res.ID != id || !res.Restored || res.RecreatedUpstream || res.RelocatedToDefault {
		t.Fatalf("restore = %+v err=%v", res, err)
	}
	var status string
	var deleted bool
	var purge *time.Time
	if err = e.platform.QueryRow(e.ctx, `SELECT status, deleted_at IS NOT NULL, purge_after FROM mailbox_events WHERE id=$1`, id).Scan(&status, &deleted, &purge); err != nil {
		t.Fatal(err)
	}
	if deleted || purge != nil || status != "tentative" {
		t.Fatalf("after restore deleted=%v purge=%v status=%q (must come back with its previous status)", deleted, purge, status)
	}
	if e.count(`SELECT count(*) FROM mailbox_changes WHERE tenant_id=$1 AND mailbox_id=$2 AND resource_type='event' AND resource_id=$3 AND deleted=false`, e.tenant, e.boxA, id) != before+1 {
		t.Fatal("restore must publish a non-deleted change so devices see an add")
	}
	if e.auditCount("sync.trash.restored") != 1 {
		t.Fatal("restore must be audited")
	}
	if _, err = e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, id, false); !errors.Is(err, trash.ErrNotFound) {
		t.Fatalf("restoring a live item = %v, want not found", err)
	}
}

func TestRestoreUIDConflictAndCopy(t *testing.T) {
	e := newEnv(t)
	orig := e.event(e.boxA, e.calA, "same-uid")
	e.softDeleteEvent(orig)
	// 同 UID 的存活事件（例如设备在删除之后重新创建）。
	live := e.event(e.boxA, e.calA, "same-uid")

	if _, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, orig, false); !errors.Is(err, trash.ErrRestoreConflict) {
		t.Fatalf("conflicting restore = %v, want ErrRestoreConflict", err)
	}
	res, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, orig, true)
	if err != nil || res.ID == orig || res.ID == live || !res.CopiedToDefault {
		t.Fatalf("copy restore = %+v err=%v", res, err)
	}
	var uid, summary string
	if err = e.platform.QueryRow(e.ctx, `SELECT uid, summary FROM mailbox_events WHERE id=$1 AND deleted_at IS NULL`, res.ID).Scan(&uid, &summary); err != nil {
		t.Fatal(err)
	}
	if uid == "same-uid" || !strings.HasSuffix(uid, "@urmail") || summary != "S-same-uid" {
		t.Fatalf("copy uid=%q summary=%q", uid, summary)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND deleted_at IS NOT NULL`, orig) != 1 {
		t.Fatal("the original tombstone must stay in trash until it expires")
	}
}

func TestRestoreRelocatesWhenCollectionIsGone(t *testing.T) {
	e := newEnv(t)
	var cal int64
	e.scan(&cal, `INSERT INTO mailbox_calendars(tenant_id,mailbox_id,name) VALUES($1,$2,'Project') RETURNING id`, e.tenant, e.boxA)
	ev := e.event(e.boxA, cal, "orphan")
	e.softDeleteEvent(ev)
	e.exec(`UPDATE mailbox_calendars SET deleted_at=now() WHERE id=$1`, cal)

	res, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, ev, false)
	if err != nil || !res.RelocatedToDefault {
		t.Fatalf("restore = %+v err=%v", res, err)
	}
	var name string
	if err = e.platform.QueryRow(e.ctx, `SELECT c.name FROM mailbox_events e JOIN mailbox_calendars c ON c.id=e.calendar_id WHERE e.id=$1`, ev).Scan(&name); err != nil || name != "Calendar" {
		t.Fatalf("restored into %q err=%v, want the default calendar", name, err)
	}

	// 通讯录同理。
	var book int64
	e.scan(&book, `INSERT INTO mailbox_addressbooks(tenant_id,mailbox_id,name) VALUES($1,$2,'Team') RETURNING id`, e.tenant, e.boxA)
	ct := e.contact(e.boxA, book, "Zed")
	e.softDeleteContact(ct)
	e.exec(`UPDATE mailbox_addressbooks SET deleted_at=now() WHERE id=$1`, book)
	res, err = e.svc().Restore(e.ctx, e.ownerA(), trash.KindContact, ct, false)
	if err != nil || !res.RelocatedToDefault {
		t.Fatalf("contact restore = %+v err=%v", res, err)
	}
}

func TestRestoreRejectsExpiredForeignAndInvisible(t *testing.T) {
	e := newEnv(t)
	expired := e.event(e.boxA, e.calA, "expired")
	e.softDeleteEvent(expired)
	e.expire("mailbox_events", expired)
	if _, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, expired, false); !errors.Is(err, trash.ErrExpired) {
		t.Fatalf("expired restore = %v, want ErrExpired", err)
	}

	foreign := e.event(e.boxB, e.calB, "foreign")
	e.softDeleteEvent(foreign)
	if _, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, foreign, false); !errors.Is(err, trash.ErrNotFound) {
		t.Fatalf("cross-mailbox restore = %v, want not found", err)
	}
	if err := e.svc().Purge(e.ctx, e.ownerA(), trash.KindEvent, foreign); !errors.Is(err, trash.ErrNotFound) {
		t.Fatalf("cross-mailbox purge = %v, want not found", err)
	}

	hidden := e.legacyEvent(e.boxA, e.calA, "hidden", time.Now().Add(-90*24*time.Hour))
	e.exec(`UPDATE mailbox_events SET trashed_by='legacy_expired', purge_after=now()+interval '2 days' WHERE id=$1`, hidden)
	if _, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, hidden, false); !errors.Is(err, trash.ErrNotFound) {
		t.Fatalf("restoring an invisible legacy tombstone = %v, want not found", err)
	}
	unstamped := e.legacyEvent(e.boxA, e.calA, "unstamped", time.Now().Add(-2*24*time.Hour))
	if _, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, unstamped, false); !errors.Is(err, trash.ErrNotFound) {
		t.Fatalf("restoring an unstamped tombstone = %v, want not found", err)
	}
	if _, err := e.svc().Restore(e.ctx, e.ownerA(), trash.Kind("note"), 1, false); !errors.Is(err, trash.ErrInvalid) {
		t.Fatalf("bad kind = %v", err)
	}
	if _, err := (&trash.Service{}).List(e.ctx, e.ownerA(), trash.KindEvent, "", 1); !errors.Is(err, trash.ErrInvalid) {
		t.Fatalf("zero service = %v", err)
	}
}

// TestRestoreOnWritableLinkRecreatesUpstream：可写链路上的恢复把映射 deleted → pending_create，并让引擎出站队列重建上游对象。
func TestRestoreOnWritableLinkRecreatesUpstream(t *testing.T) {
	e := newEnv(t)
	link := e.link("calendar", e.boxA, e.calA, "both")
	ev := e.engineEvent(link, e.boxA, e.calA, "writable")
	e.mapping(link, e.boxA, ev, "/writable.ics", "synced")
	e.softDeleteEvent(ev) // 成员删除：捕获触发器把删除排入出站队列
	e.exec(`UPDATE workspace.dav_source_items SET item_state='deleted' WHERE source_id=$1 AND resource_id=$2`, link, ev)
	e.exec(`DELETE FROM workspace.sync_outbox WHERE source_id=$1`, link)

	res, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, ev, false)
	if err != nil || !res.RecreatedUpstream {
		t.Fatalf("restore = %+v err=%v", res, err)
	}
	var state string
	if err = e.platform.QueryRow(e.ctx, `SELECT item_state FROM workspace.dav_source_items WHERE source_id=$1 AND resource_id=$2`, link, ev).Scan(&state); err != nil || state != "pending_create" {
		t.Fatalf("mapping state = %q err=%v, want pending_create", state, err)
	}
	if e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1 AND local_id=$2 AND op_hint='upsert'`, link, ev) != 1 {
		t.Fatal("restore on a writable link must enqueue an upsert so the engine can recreate the object")
	}
}

// TestRestoreOnReadOnlyMirrorNeverPushes：只读镜像里的恢复只改本地、不入出站队列。
func TestRestoreOnReadOnlyMirrorNeverPushes(t *testing.T) {
	e := newEnv(t)
	link := e.link("calendar", e.boxA, e.calA, "pull")
	ev := e.engineEvent(link, e.boxA, e.calA, "mirror")
	e.mapping(link, e.boxA, ev, "/mirror.ics", "synced")
	if err := e.run(engineGUC(link), `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, ev); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindEvent, ev, false)
	if err != nil || res.RecreatedUpstream {
		t.Fatalf("restore = %+v err=%v", res, err)
	}
	if e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE source_id=$1`, link) != 0 {
		t.Fatal("a read-only mirror must never enqueue upstream writes")
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1 AND deleted_at IS NULL`, ev) != 1 {
		t.Fatal("event must be alive after restore")
	}
}

func TestRestoreContact(t *testing.T) {
	e := newEnv(t)
	id := e.contact(e.boxA, e.bookA, "Ada")
	e.softDeleteContact(id)
	res, err := e.svc().Restore(e.ctx, e.ownerA(), trash.KindContact, id, false)
	if err != nil || res.ID != id {
		t.Fatalf("restore = %+v err=%v", res, err)
	}
	if e.count(`SELECT count(*) FROM mailbox_contacts WHERE id=$1 AND deleted_at IS NULL AND purge_after IS NULL`, id) != 1 {
		t.Fatal("contact must be alive and unstamped")
	}
	// 作为副本恢复：新联系人，原墓碑保留。
	id2 := e.contact(e.boxA, e.bookA, "Bob")
	e.softDeleteContact(id2)
	res, err = e.svc().Restore(e.ctx, e.ownerA(), trash.KindContact, id2, true)
	if err != nil || res.ID == id2 || !res.CopiedToDefault {
		t.Fatalf("copy = %+v err=%v", res, err)
	}
	if e.count(`SELECT count(*) FROM mailbox_contacts WHERE id=$1 AND deleted_at IS NOT NULL`, id2) != 1 {
		t.Fatal("original tombstone must remain")
	}
}

func TestPurgeAndEmptyCleanUpEverythingAndBumpFloor(t *testing.T) {
	e := newEnv(t)
	link := e.link("calendar", e.boxA, e.calA, "both")
	ev := e.engineEvent(link, e.boxA, e.calA, "purge-1")
	e.mapping(link, e.boxA, ev, "/p1.ics", "deleted")
	e.softDeleteEvent(ev)
	e.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version) VALUES($1,$2,$3,'calendar',$4,'delete',2) ON CONFLICT (source_id,kind,local_id) DO NOTHING`, e.tenant, e.boxA, link, ev)
	var maxChange int64
	e.scan(&maxChange, `SELECT max(id) FROM mailbox_changes WHERE tenant_id=$1 AND mailbox_id=$2 AND resource_type='event' AND resource_id=$3`, e.tenant, e.boxA, ev)

	if err := e.svc().Purge(e.ctx, e.ownerA(), trash.KindEvent, ev); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, ev) != 0 ||
		e.count(`SELECT count(*) FROM workspace.dav_source_items WHERE resource_id=$1 AND source_id=$2`, ev, link) != 0 ||
		e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE local_id=$1 AND source_id=$2`, ev, link) != 0 ||
		e.count(`SELECT count(*) FROM mailbox_changes WHERE resource_type='event' AND resource_id=$1`, ev) != 0 {
		t.Fatal("purge must remove the row, its mapping, its outbox entries and its change rows")
	}
	if got := e.floor(e.boxA, "event"); got < maxChange {
		t.Fatalf("event floor = %d, want >= %d", got, maxChange)
	}
	if e.auditCount("sync.trash.purged") != 1 {
		t.Fatal("purge must be audited")
	}

	// 清空：联系人（含分组成员）一并清理；只清自己的邮箱。
	c1, c2 := e.contact(e.boxA, e.bookA, "x"), e.contact(e.boxA, e.bookA, "y")
	otherBox := e.contact(e.boxB, e.bookB, "keep")
	var group int64
	e.scan(&group, `INSERT INTO mailbox_contact_groups(tenant_id,mailbox_id,addressbook_id,name) VALUES($1,$2,$3,'g') RETURNING id`, e.tenant, e.boxA, e.bookA)
	e.exec(`INSERT INTO mailbox_contact_group_members(tenant_id,mailbox_id,group_id,contact_id) VALUES($1,$2,$3,$4)`, e.tenant, e.boxA, group, c1)
	e.softDeleteContact(c1)
	e.softDeleteContact(c2)
	e.softDeleteContact(otherBox)
	n, err := e.svc().Empty(e.ctx, e.ownerA(), trash.KindContact)
	if err != nil || n != 2 {
		t.Fatalf("empty = %d err=%v", n, err)
	}
	if e.count(`SELECT count(*) FROM mailbox_contacts WHERE id=$1`, otherBox) != 1 {
		t.Fatal("emptying A's trash must not touch B's tombstones")
	}
	if e.count(`SELECT count(*) FROM mailbox_contact_group_members WHERE contact_id=$1`, c1) != 0 {
		t.Fatal("group membership must go with the contact")
	}
	if e.floor(e.boxA, "contact") == 0 {
		t.Fatal("contact floor was not raised")
	}
	if e.floor(e.boxB, "contact") != 0 {
		t.Fatal("B's floor must not move")
	}
}

func TestPurgeAllowedOnPullMirrorTombstone(t *testing.T) {
	e := newEnv(t)
	link := e.link("calendar", e.boxA, e.calA, "pull")
	ev := e.engineEvent(link, e.boxA, e.calA, "mirror-purge")
	e.mapping(link, e.boxA, ev, "/m.ics", "deleted")
	if err := e.run(engineGUC(link), `UPDATE mailbox_events SET deleted_at=now(), status='cancelled', version=version+1 WHERE id=$1`, ev); err != nil {
		t.Fatal(err)
	}
	if err := e.svc().Purge(e.ctx, e.ownerA(), trash.KindEvent, ev); err != nil {
		t.Fatalf("purging a tombstone in a read-only mirror must be allowed: %v", err)
	}
	if e.count(`SELECT count(*) FROM mailbox_events WHERE id=$1`, ev) != 0 {
		t.Fatal("not purged")
	}
}

// TestFloorsAreMailboxScoped：mailbox_sync_floors 受 RLS 约束——应用角色只能在自己邮箱的作用域内读写 floor，
// 写别人的 floor 被拒绝（42501），读不到别人的行。
func TestFloorsAreMailboxScoped(t *testing.T) {
	e := newEnv(t)
	e.exec(`INSERT INTO mailbox_sync_floors(tenant_id,mailbox_id,resource_type,floor_change_id) VALUES($1,$2,'event',77)`, e.tenant, e.boxB)
	tx, err := e.app.MailboxTx(e.ctx, e.tenant, e.boxA)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	var n int
	if err = tx.QueryRow(e.ctx, `SELECT count(*) FROM mailbox_sync_floors`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("RLS leak on floors: n=%d err=%v", n, err)
	}
	if _, err = tx.Exec(e.ctx, `SAVEPOINT s`); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(e.ctx, `INSERT INTO mailbox_sync_floors(tenant_id,mailbox_id,resource_type,floor_change_id) VALUES($1,$2,'contact',99)`, e.tenant, e.boxB)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "42501" {
		t.Fatalf("cross-mailbox floor write = %v, want 42501", err)
	}
	if _, err = tx.Exec(e.ctx, `ROLLBACK TO SAVEPOINT s`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(e.ctx, `INSERT INTO mailbox_sync_floors(tenant_id,mailbox_id,resource_type,floor_change_id) VALUES($1,$2,'contact',5)`, e.tenant, e.boxA); err != nil {
		t.Fatalf("own-mailbox floor write must work for the app role: %v", err)
	}
}

// TestMailboxScopeBlocksForeignRows：以邮箱 A 的作用域读取邮箱 B 的墓碑，RLS 一行也看不到（应用角色）。
func TestMailboxScopeBlocksForeignRows(t *testing.T) {
	e := newEnv(t)
	theirs := e.event(e.boxB, e.calB, "theirs")
	e.softDeleteEvent(theirs)
	tx, err := e.app.MailboxTx(e.ctx, e.tenant, e.boxA)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(e.ctx) }()
	var n int
	if err = tx.QueryRow(e.ctx, `SELECT count(*) FROM mailbox_events WHERE id=$1`, theirs).Scan(&n); err != nil || n != 0 {
		t.Fatalf("RLS leak: n=%d err=%v", n, err)
	}
}
