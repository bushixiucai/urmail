package sched

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

var seriesStart = time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)

func (e *env) series(uid, organizer, attendeesJSON string) (id, version int64) {
	id = e.seed(uid, organizer, attendeesJSON, "FREQ=DAILY;COUNT=10")
	return id, e.version(id)
}

func TestRecurringScopeThisAndAll(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.series("r1@sync.test", e.addr, `["bob@sync.test"]`)
	rid := seriesStart.AddDate(0, 0, 2)

	// 仅此次：写一个覆盖元素；计划里 scope=this、影响 1 个实例。
	edited := e.eventOfRow(id)
	edited.Overrides = append(edited.Overrides, collab.OccurrenceOverride{RecurrenceID: rid, Summary: "仅此次", StartsAt: rid, EndsAt: rid.Add(time.Hour)})
	spec := ItemSpec{Op: OpUpdate, EventID: id, Version: v, Scope: ScopeThis, RecurrenceID: rid.Format(time.RFC3339), Event: &edited}
	pr, res, err := e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatalf("this: %v", err)
	}
	p := pr.Plans[0]
	if p.Scope != ScopeThis || p.RecipientCount != 1 || p.Recipients[0].Method != "UPDATE" {
		t.Fatalf("plan %+v", p)
	}
	if res.Units[0].Scope != ScopeThis || len(e.eventOfRow(id).Overrides) != 1 {
		t.Fatalf("override not stored")
	}
	// 整个系列：影响全部实例；既有覆盖数可见。
	v = e.version(id)
	all := e.eventOfRow(id)
	all.Summary = "整个系列"
	pr, _, err = e.previewAndApply([]ItemSpec{{Op: OpUpdate, EventID: id, Version: v, Scope: ScopeAll, Event: &all}})
	if err != nil {
		t.Fatalf("all: %v", err)
	}
	p = pr.Plans[0]
	if p.Scope != ScopeAll || p.AffectedInstances != 10 || p.ExistingOverrides != 1 {
		t.Fatalf("plan %+v", p)
	}
}

func TestRecurringThisAndFutureSplitsSeries(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.series("r2@sync.test", e.addr, `["bob@ext.test"]`)
	rid := seriesStart.AddDate(0, 0, 3)
	edited := e.eventOfRow(id)
	edited.Summary = "此次及以后"
	edited.StartsAt, edited.EndsAt = rid, rid.Add(time.Hour)
	spec := ItemSpec{Op: OpUpdate, EventID: id, Version: v, Scope: ScopeThisAndFuture, RecurrenceID: rid.Format(time.RFC3339), Event: &edited}

	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.Plans) != 2 || pr.Plans[0].MessagesPerRecip != 2 || !hasFlag(pr.Plans[0].RequiredAck, AckRetypedCount) {
		t.Fatalf("plans %+v", pr.Plans)
	}
	e.skipDwell()
	res, err := e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Units) != 2 || res.Units[0].Notification == nil || res.Units[1].Notification == nil {
		t.Fatalf("units %+v", res.Units)
	}
	old := e.eventOfRow(id)
	if !strings.Contains(old.RRule, "UNTIL=") || strings.Contains(old.RRule, "COUNT") {
		t.Fatalf("旧系列应以 UNTIL 截断: %q", old.RRule)
	}
	created := res.Units[1].Row
	if created.Uid != DeriveUID(pr.Confirm.Token, 0) {
		t.Fatalf("新系列 UID 应由令牌派生: %s", created.Uid)
	}
	if ne := e.eventOfRow(created.ID); !strings.Contains(ne.RRule, "COUNT=7") || ne.Summary != "此次及以后" {
		t.Fatalf("新系列: %+v", ne)
	}
	// 两条消息各一份账本（旧系列 UPDATE + 新系列 REQUEST）。
	if n := e.count(`SELECT count(DISTINCT method) FROM workspace.sync_notify_ledger`); n != 2 {
		t.Fatalf("methods=%d", n)
	}
	// 令牌一次性：同一令牌再次落地（版本已变）被拒。
	if _, err = e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{}); err == nil {
		t.Fatal("令牌不应可重放")
	}
}

func TestRecurringFirstInstanceThisAndFutureIsWholeSeries(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.series("r3@sync.test", e.addr, `["bob@sync.test"]`)
	edited := e.eventOfRow(id)
	edited.Summary = "全部"
	spec := ItemSpec{Op: OpUpdate, EventID: id, Version: v, Scope: ScopeThisAndFuture, RecurrenceID: seriesStart.Format(time.RFC3339), Event: &edited}
	pr, res, err := e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if len(pr.Plans) != 1 || pr.Plans[0].Scope != ScopeAll || len(res.Units) != 1 {
		t.Fatalf("plans %+v", pr.Plans)
	}
}

// 个人类（无参会人）thisandfuture：无需二次确认 / 无通知，但仍落配对标记，出站项带 confirm_ids 供引擎排序。
func TestPersonalThisAndFutureIssuesPairingMarkers(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.series("rp@sync.test", "", `[]`)
	rid := seriesStart.AddDate(0, 0, 3)
	edited := e.eventOfRow(id)
	edited.Summary = "个人拆分"
	edited.StartsAt, edited.EndsAt = rid, rid.Add(time.Hour)
	spec := ItemSpec{Op: OpUpdate, EventID: id, Version: v, Scope: ScopeThisAndFuture, RecurrenceID: rid.Format(time.RFC3339), Event: &edited}

	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Confirm != nil || len(pr.Plans) != 2 || pr.Plans[0].Required || pr.Plans[1].Required {
		t.Fatalf("个人拆分不应弹确认: confirm=%v plans=%+v", pr.Confirm, pr.Plans)
	}
	res, err := e.svc.Apply(e.ctx, e.sess, "", Ack{}, []ItemSpec{spec}, RecordExtra{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Units) != 2 || res.Units[0].Notification != nil || res.Units[1].Notification != nil {
		t.Fatalf("个人拆分不得登记通知: %+v", res.Units)
	}
	old := e.eventOfRow(id)
	if !strings.Contains(old.RRule, "UNTIL=") {
		t.Fatalf("旧系列应以 UNTIL 截断: %q", old.RRule)
	}
	created := res.Units[1].Row
	if ne := e.eventOfRow(created.ID); ne.Summary != "个人拆分" || !strings.Contains(ne.RRule, "COUNT=") {
		t.Fatalf("新系列: %+v", ne)
	}
	// 两条配对标记：同 batch、scope=thisandfuture、空收件人、已消费；出站项各带一枚。
	if n := e.count(`SELECT count(*) FROM workspace.sync_confirmations
		WHERE source_id=$1 AND scope='thisandfuture' AND recipient_count=0 AND sender_mode='none'
		  AND consumed_at IS NOT NULL AND notify_plan IS NULL`, e.link); n != 2 {
		t.Fatalf("配对标记数 = %d", n)
	}
	if n := e.count(`SELECT count(DISTINCT batch_id) FROM workspace.sync_confirmations WHERE source_id=$1 AND scope='thisandfuture'`, e.link); n != 1 {
		t.Fatalf("应同属一批: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_outbox
		WHERE source_id=$1 AND kind='calendar' AND local_id = ANY($2::bigint[]) AND cardinality(confirm_ids)=1`,
		e.link, []int64{id, created.ID}); n != 2 {
		t.Fatalf("出站项 confirm_ids 未写入配对标记")
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_notify_ledger`); n != 0 {
		t.Fatalf("个人拆分不得有账本: %d", n)
	}
}

// 非本人组织 / 仅参会：thisandfuture 仍被拒（与组织者路径一致）。
func TestThisAndFutureRejectedForAttendeeAndForeign(t *testing.T) {
	e := newEnv(t, "server")
	rid := seriesStart.AddDate(0, 0, 2)
	cases := []struct {
		name, org, attendees string
	}{
		{"attendee", "boss@ext.test", `["owner@sync.test","carol@ext.test"]`},
		{"foreign", "boss@ext.test", `["x@ext.test","y@ext.test"]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id, v := e.series("r-"+c.name+"@sync.test", c.org, c.attendees)
			edited := e.eventOfRow(id)
			edited.Summary = "不应拆分"
			edited.StartsAt, edited.EndsAt = rid, rid.Add(time.Hour)
			spec := ItemSpec{Op: OpUpdate, EventID: id, Version: v, Scope: ScopeThisAndFuture, RecurrenceID: rid.Format(time.RFC3339), Event: &edited}
			if _, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec}); code(err) != synctypes.CodeSyncScopeUnsupported {
				t.Fatalf("preview: %v", err)
			}
			if _, err := e.svc.Apply(e.ctx, e.sess, "", Ack{}, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncScopeUnsupported {
				t.Fatalf("apply: %v", err)
			}
			if n := e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE event_id=$1`, id); n != 0 {
				t.Fatalf("不得落配对标记: %d", n)
			}
		})
	}
}

// 参会人类系列的单实例 RSVP（迁移 0269）：只有 op=rsvp、scope=this、绑定该实例的已消费令牌才能改覆盖里的 partstat。
func TestAttendeeInstanceRSVPGuard(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.series("r4@sync.test", "boss@ext.test", `["owner@sync.test","carol@ext.test"]`)
	rid := seriesStart.AddDate(0, 0, 1)
	other := seriesStart.AddDate(0, 0, 2)
	ovr := func(r time.Time) collab.OccurrenceOverride {
		return collab.OccurrenceOverride{RecurrenceID: r, Summary: "S", StartsAt: r, EndsAt: r.Add(time.Hour), PartStat: collab.PartStatDeclined}
	}

	// 绕过服务层直接写覆盖 partstat：被守卫拒绝。
	raw := `[{"recurrence_id":"` + rid.Format(time.RFC3339) + `","summary":"S","starts_at":"` + rid.Format(time.RFC3339) + `","ends_at":"` + rid.Add(time.Hour).Format(time.RFC3339) + `","partstat":"declined"}]`
	_, err := e.platform.Exec(e.ctx, `UPDATE mailbox_events SET recurrence_overrides = $2::jsonb, version = version + 1 WHERE id = $1`, id, raw)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.ConstraintName != synctypes.ConstraintSyncItemLocked {
		t.Fatalf("raw override partstat: %v", err)
	}
	// 正常路径：rsvp + scope this。
	edited := e.eventOfRow(id)
	edited.Overrides = []collab.OccurrenceOverride{ovr(rid)}
	spec := ItemSpec{Op: OpRSVP, EventID: id, Version: v, Scope: ScopeThis, RecurrenceID: rid.Format(time.RFC3339), PartStat: collab.PartStatDeclined, Event: &edited}
	pr, res, err := e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatalf("instance rsvp: %v", err)
	}
	if pr.Plans[0].Scope != ScopeThis || pr.Plans[0].Recipients[0].Address != "boss@ext.test" || res.Units[0].Notification == nil {
		t.Fatalf("plan %+v", pr.Plans[0])
	}
	if got := e.eventOfRow(id).Overrides; len(got) != 1 || got[0].PartStat != collab.PartStatDeclined {
		t.Fatalf("overrides %+v", got)
	}
	// 令牌绑定实例：为 rid 签发的令牌不能用来改另一个实例（服务端按载荷摘要拒绝）。
	v = e.version(id)
	again := e.eventOfRow(id)
	again.Overrides = []collab.OccurrenceOverride{ovr(rid), ovr(other)}
	spec2 := ItemSpec{Op: OpRSVP, EventID: id, Version: v, Scope: ScopeThis, RecurrenceID: other.Format(time.RFC3339), PartStat: collab.PartStatDeclined, Event: &again}
	pr2, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec2})
	if err != nil {
		t.Fatal(err)
	}
	e.skipDwell()
	swap := spec2
	swap.RecurrenceID = rid.Format(time.RFC3339)
	if _, err = e.svc.Apply(e.ctx, e.sess, pr2.Confirm.Token, fullAck(pr2), []ItemSpec{swap}, RecordExtra{}); err == nil {
		t.Fatal("换实例使用令牌应失败")
	}
	// 内容编辑（不是 PARTSTAT）仍被拒。
	body := e.eventOfRow(id)
	body.Summary = "篡改"
	if _, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{{Op: OpUpdate, EventID: id, Version: v, Event: &body}}); code(err) != synctypes.CodeSyncItemLocked {
		t.Fatalf("attendee body edit: %v", err)
	}
}
