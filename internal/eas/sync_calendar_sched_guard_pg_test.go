package eas

import (
	"strconv"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// TestSyncCalendarSchedulingGuardRejectionPG：设备（EAS）没有确认令牌通道。可写链路覆盖的日历上，
// 触达他人的事件（organizer 类且有参会人）被设备改动 / 删除时，数据库守卫拒绝（sync_confirm_required），
// EAS 映射为 Status=7（冲突，设备以服务端版本为准重新同步）；事件保持原样、版本不变。
// 个人事件（无他人参与）不触发通知，设备照常可改可删。
func TestSyncCalendarSchedulingGuardRejectionPG(t *testing.T) {
	f := newPGFixture(t)
	ctx := t.Context()
	var link int64
	if err := f.platform.QueryRow(ctx, `INSERT INTO workspace.dav_sources(tenant_id,mailbox_id,kind,name,endpoint,credentials,collection_id,direction,sync_state)
		VALUES($1,$2,'calendar','guarded','https://dav.example/eas-guard','enc',$3,'both','active') RETURNING id`, f.tenant, f.mailboxA, f.cal).Scan(&link); err != nil {
		t.Fatal(err)
	}
	seed := func(uid, attendees string) int64 {
		t.Helper()
		tx, err := f.platform.PlatformTx(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		// 以链路写者身份落库（与引擎应用远端变更同一通道），绕过成员写入守卫来布置夹具。
		if _, err = tx.Exec(ctx, `SELECT set_config('urmail.dav_source_id', $1, true)`, strconv.FormatInt(link, 10)); err != nil {
			t.Fatal(err)
		}
		var id int64
		if err = tx.QueryRow(ctx, `INSERT INTO mailbox_events(tenant_id,mailbox_id,calendar_id,uid,summary,starts_at,ends_at,organizer,attendees)
			VALUES($1,$2,$3,$4,$5,now()+interval '1 day',now()+interval '1 day 1 hour','a@eas.test',$6::jsonb) RETURNING id`,
			f.tenant, f.mailboxA, f.cal, uid, "seed "+uid, attendees).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return id
	}
	locked := seed("locked-1", `["guest@ext.test"]`)
	personal := seed("personal-1", `[]`)
	state := func(id int64) (version int64, summary string, deleted bool) {
		t.Helper()
		if err := f.platform.QueryRow(ctx, `SELECT version, summary, deleted_at IS NOT NULL FROM mailbox_events WHERE id=$1`, id).Scan(&version, &summary, &deleted); err != nil {
			t.Fatal(err)
		}
		return
	}
	lockedVersion, lockedSummary, _ := state(locked)

	r, _ := newEASRouter(t, f, webmail.Session{TenantID: f.tenant, MailboxID: f.mailboxA})
	collection := "cal:" + strconv.FormatInt(f.cal, 10)
	key := "0"
	round := func(commands ...*Node) *Node {
		t.Helper()
		col := Element(pageAirSync, tokCollection, Text(pageAirSync, tokSyncKey, key), Text(pageAirSync, tokCollectionID, collection))
		if len(commands) > 0 {
			col.Add(Element(pageAirSync, tokCommands, commands...))
		}
		result := firstCollection(t, syncCollection(t, r, col))
		if result.ChildText(tokStatus) != syncStatusSuccess {
			t.Fatalf("collection status=%s", result.ChildText(tokStatus))
		}
		key = result.ChildText(tokSyncKey)
		return result
	}
	round()
	round() // 把两条已有事件投递到设备快照，之后才能对它们发 Change / Delete。

	change := func(id int64, subject string) string {
		cmd := Element(pageAirSync, tokChange, Text(pageAirSync, tokServerID, strconv.FormatInt(id, 10)),
			Element(pageAirSync, tokApplicationData, Text(pageCalendar, tokCalSubject, subject)))
		return round(cmd).Child(tokResponses).Child(tokChange).ChildText(tokStatus)
	}
	if got := change(locked, "device edit"); got != syncStatusConflict {
		t.Fatalf("device Change on a scheduling event: status=%s, want conflict", got)
	}
	del := Element(pageAirSync, tokDelete, Text(pageAirSync, tokServerID, strconv.FormatInt(locked, 10)))
	if got := round(del).Child(tokResponses).Child(tokDelete).ChildText(tokStatus); got != syncStatusConflict {
		t.Fatalf("device Delete on a scheduling event: status=%s, want conflict", got)
	}
	if v, s, d := state(locked); v != lockedVersion || s != lockedSummary || d {
		t.Fatalf("guard let the device modify the event: version=%d summary=%q deleted=%v", v, s, d)
	}

	// 个人事件（无他人参与）仍可由设备新增。
	start := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	add := Element(pageAirSync, tokAdd, Text(pageAirSync, tokClientID, "guard-personal-add"),
		calendarAppData(collab.Event{Summary: "device personal", StartsAt: start, EndsAt: start.Add(time.Hour), Status: "confirmed"}, time.Time{}, nil, "device-personal@example.test"))
	if got := round(add).Child(tokResponses).Child(tokAdd).ChildText(tokStatus); got != syncStatusSuccess {
		t.Fatalf("device Add of a personal event: status=%s, want success", got)
	}

	// 个人事件（无他人参与）不触发通知，设备可改可删。
	if got := change(personal, "personal edit"); got != syncStatusSuccess {
		t.Fatalf("device Change on a personal event: status=%s, want success", got)
	}
	if _, s, _ := state(personal); s != "personal edit" {
		t.Fatalf("personal edit not applied: %q", s)
	}
	pdel := Element(pageAirSync, tokDelete, Text(pageAirSync, tokServerID, strconv.FormatInt(personal, 10)))
	if got := round(pdel).Child(tokResponses).Child(tokDelete).ChildText(tokStatus); got != syncStatusSuccess {
		t.Fatalf("device Delete on a personal event: status=%s, want success", got)
	}
	if _, _, d := state(personal); !d {
		t.Fatal("personal event not deleted")
	}
}
