package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	appcollab "github.com/bushixiucai/urmail/internal/collab"
	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

// ---- thisandfuture 两步写（M5 引擎遗留修复 #2）：引擎层场景 ----
//
// 这里的调度闸是记录型的假实现（对每枚确认令牌放行并带通知意图；AfterUpstream 记账）：它代表 T2b 的 Gate，
// 用来断言「每一步各走一次 Gate、重放不重复通知」。真实 Gate / 真实 ICS 补丁器的组合在 davadapter 的 e2e 里覆盖。

type afterRec struct {
	confirm int64
	ok      bool
}

type splitGate struct {
	mu       sync.Mutex
	prepared []int64
	after    []afterRec
	// quiet：个人类配对标记路径——真实 Gate 因无 notify_plan / Class=personal 不带 Scheduling；测试闸用此开关对齐。
	quiet bool
}

func (g *splitGate) PreparePush(_ context.Context, req synctypes.PushRequest) (synctypes.PushPlan, error) {
	if len(req.ConfirmIDs) == 0 || g.quiet {
		return synctypes.PushPlan{Mode: "none"}, nil
	}
	c := req.ConfirmIDs[len(req.ConfirmIDs)-1]
	g.mu.Lock()
	g.prepared = append(g.prepared, c)
	g.mu.Unlock()
	return synctypes.PushPlan{Mode: "server", Scheduling: &synctypes.SchedulingIntent{Notify: "default", Scope: "all", ConfirmID: c}}, nil
}

func (g *splitGate) AfterUpstream(_ context.Context, req synctypes.AfterRequest) (synctypes.NotifyOutcome, error) {
	// quiet（个人配对标记）不对账；组织者路径即便对账重放 Plan 为空也按 ConfirmIDs 记一笔（与原先测试语义一致）。
	if !g.quiet && len(req.Push.ConfirmIDs) > 0 {
		g.mu.Lock()
		g.after = append(g.after, afterRec{confirm: req.Push.ConfirmIDs[len(req.Push.ConfirmIDs)-1], ok: req.UpstreamOK})
		g.mu.Unlock()
	}
	return synctypes.NotifyOutcome{Status: "sent_server"}, nil
}

// okAfter 返回某枚令牌的 AfterUpstream(ok) 次数（账本幂等：每枚令牌的通知只应「落账」一次）。
func (g *splitGate) okAfter(confirm int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, a := range g.after {
		if a.confirm == confirm && a.ok {
			n++
		}
	}
	return n
}

func (g *splitGate) anyAfter() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.after)
}

const (
	splitRIDText = "2026-12-18T10:00:00Z"
	splitBUID    = "split-new-series@t"
)

var splitRID = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

type splitFx struct {
	t            *testing.T
	v            *testEnv
	gate         *splitGate
	aID, bID     int64
	aKey, bKey   string
	confA, confB int64
}

func seriesICS(uid, summary string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261201T000000Z\r\n" +
		"DTSTART:20261215T100000Z\r\nDTEND:20261215T110000Z\r\nRRULE:FREQ=DAILY;COUNT=10\r\nSUMMARY:" + summary + "\r\n" +
		"ORGANIZER:mailto:a@fixture.example\r\nATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:bob@ext.test\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
}

func personalSeriesICS(uid, summary string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//t//EN\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20261201T000000Z\r\n" +
		"DTSTART:20261215T100000Z\r\nDTEND:20261215T110000Z\r\nRRULE:FREQ=DAILY;COUNT=10\r\nSUMMARY:" + summary + "\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n")
}

// newSplitFx 建链路并拉下一个带出席者的重复系列 A，然后模拟 T2b 的本地拆分：A 被截断（UNTIL）、新系列 B 新建，
// 两者各带一枚 scope=thisandfuture 的确认令牌（同批次），出站项带 confirm_ids。
func newSplitFx(t *testing.T) *splitFx { return newSplitFxKind(t, false) }

// newPersonalSplitFx 同 newSplitFx，但是个人类（无参会人）系列 + 空收件人配对标记（无通知）。
func newPersonalSplitFx(t *testing.T) *splitFx { return newSplitFxKind(t, true) }

func newSplitFxKind(t *testing.T, personal bool) *splitFx {
	t.Helper()
	gate := &splitGate{quiet: personal}
	v := newEnv(t, envOpts{gate: gate})
	summary := "Weekly sync"
	raw := seriesICS("ser-1@t", summary)
	if personal {
		raw = personalSeriesICS("ser-1@t", summary)
	}
	v.seedRemote("ser.ics", raw)
	v.runOK()
	a, ok := v.findLocal(summary)
	if !ok {
		t.Fatalf("series not pulled: %+v", v.localRows())
	}
	f := &splitFx{t: t, v: v, gate: gate, aID: a.ID}
	if err := v.pool.QueryRow(v.ctx, `SELECT upstream_path FROM workspace.dav_source_items WHERE source_id=$1 AND resource_id=$2`, v.linkID, a.ID).Scan(&f.aKey); err != nil {
		t.Fatal(err)
	}
	f.bKey, _ = newKey(synctypes.KindCalendar, splitBUID)
	var batch string
	if err := v.pool.QueryRow(v.ctx, `SELECT gen_random_uuid()::text`).Scan(&batch); err != nil {
		t.Fatal(err)
	}
	// 本地拆分：链路写者身份落库（绕过调度守卫），随后手工登记令牌与出站项（真实路径由 T2b Apply 完成）。
	err := v.withTx(func(svc appcollab.Service, tx pgx.Tx) error {
		if _, err := tx.Exec(v.ctx, `SELECT set_config('urmail.dav_source_id', $1, true)`, fmt.Sprint(v.linkID)); err != nil {
			return err
		}
		p := appcollab.Principal{TenantID: 1, MailboxID: 1}
		cur, err := loadLocal(v.ctx, tx, v.kind, 1, 1, a.ID, true)
		if err != nil {
			return err
		}
		trunc := *cur.Event
		trunc.RRule = "FREQ=DAILY;UNTIL=20261218T095959Z"
		trow, err := svc.UpdateEvent(v.ctx, p, a.ID, cur.Version, trunc)
		if err != nil {
			return fmt.Errorf("truncate: %w", err)
		}
		nb := *cur.Event
		nb.UID, nb.Summary, nb.RRule, nb.Sequence = splitBUID, "Weekly sync (new)", "FREQ=DAILY;COUNT=7", 0
		nb.StartsAt, nb.EndsAt = splitRID, splitRID.Add(time.Hour)
		nb.Overrides, nb.AttendeeStatus, nb.Attendees, nb.Organizer = nil, nil, nil, ""
		brow, err := svc.CreateEvent(v.ctx, p, v.calID, splitBUID, nb)
		if err != nil {
			return fmt.Errorf("create: %w", err)
		}
		f.bID = brow.ID
		recipCount, mode, significant := 1, "server", true
		if personal {
			recipCount, mode, significant = 0, "none", false
			if _, err := tx.Exec(v.ctx, `UPDATE workspace.dav_source_items SET sched_class='personal' WHERE source_id=$1 AND resource_id=$2`, v.linkID, a.ID); err != nil {
				return err
			}
		}
		confirm := func(op string, eventID *int64, uid string) (id int64, err error) {
			err = tx.QueryRow(v.ctx, `INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,scope,recurrence_id,
				event_id,event_uid,base_version,payload_digest,recipients_digest,recipient_count,sender_mode,significant)
				VALUES(1,1,$1,$2::uuid,sha256(gen_random_uuid()::text::bytea),'\x01',$3,'thisandfuture',$4,$5,$6,1,'\x01','\x01',$7,$8,$9) RETURNING id`,
				v.linkID, batch, op, splitRIDText, eventID, uid, recipCount, mode, significant).Scan(&id)
			return
		}
		aid := a.ID
		if f.confA, err = confirm("update", &aid, cur.UID); err != nil {
			return err
		}
		if f.confB, err = confirm("create", nil, splitBUID); err != nil {
			return err
		}
		for _, o := range []struct {
			local, version, confirm int64
		}{{a.ID, trow.Version, f.confA}, {brow.ID, brow.Version, f.confB}} {
			if _, err := tx.Exec(v.ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,confirm_ids)
				VALUES(1,1,$1,'calendar',$2,'upsert',$3,ARRAY[$4::bigint])`, v.linkID, o.local, o.version, o.confirm); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("local split: %v", err)
	}
	return f
}

// requirePersonalFinal 与 requireFinal 相同，但不要求通知落账（个人类无 Scheduling）。
func (f *splitFx) requirePersonalFinal() {
	f.t.Helper()
	rem := f.remote()
	if len(rem) != 2 {
		f.t.Fatalf("上游应恰有 2 个资源（旧系列 + 新系列，无重复）: %v", keysOf(rem))
	}
	a, b := rem[f.aKey], rem[f.bKey]
	if !strings.Contains(a.RRule, "UNTIL=20261218T095959Z") || strings.Contains(a.RRule, "COUNT") {
		f.t.Fatalf("旧系列未被截断: %q", a.RRule)
	}
	if b.UID != splitBUID || b.RRule != "FREQ=DAILY;COUNT=7" || !b.StartsAt.Equal(splitRID) {
		f.t.Fatalf("新系列不符: uid=%s rrule=%q start=%v", b.UID, b.RRule, b.StartsAt)
	}
	if n := f.v.outboxCount(""); n != 0 {
		f.t.Fatalf("出站项应清空: %d", n)
	}
	if f.gate.anyAfter() != 0 {
		f.t.Fatalf("个人拆分不得有通知落账: %+v", f.gate.after)
	}
}

// due 让所有出站项立即到期（跳过等待 / 退避）。
func (f *splitFx) due() {
	f.t.Helper()
	if _, err := f.v.pool.Exec(f.v.ctx, `UPDATE workspace.sync_outbox SET next_attempt_at=now(), not_before=now() WHERE source_id=$1 AND status IN ('pending','retry')`, f.v.linkID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *splitFx) remote() map[string]collab.Event {
	f.t.Helper()
	out := map[string]collab.Event{}
	for _, it := range f.v.fx.Items("calendar") {
		ev, err := collab.ParseICalendar(string(it.Raw))
		if err != nil {
			f.t.Fatal(err)
		}
		out[it.Key] = ev
	}
	return out
}

func (f *splitFx) upserts(key string) []davfixture.ProviderCall {
	var out []davfixture.ProviderCall
	for _, c := range f.v.calls("upsert") {
		if c.Key == key {
			out = append(out, c)
		}
	}
	return out
}

func (f *splitFx) outboxRow(local int64) (status, code string, ok bool) {
	err := f.v.pool.QueryRow(f.v.ctx, `SELECT status,last_error_code FROM workspace.sync_outbox WHERE source_id=$1 AND local_id=$2`, f.v.linkID, local).Scan(&status, &code)
	return status, code, err == nil
}

func (f *splitFx) requireFinal() {
	f.t.Helper()
	rem := f.remote()
	if len(rem) != 2 {
		f.t.Fatalf("上游应恰有 2 个资源（旧系列 + 新系列，无重复）: %v", keysOf(rem))
	}
	a, b := rem[f.aKey], rem[f.bKey]
	if !strings.Contains(a.RRule, "UNTIL=20261218T095959Z") || strings.Contains(a.RRule, "COUNT") {
		f.t.Fatalf("旧系列未被截断: %q", a.RRule)
	}
	if b.UID != splitBUID || b.RRule != "FREQ=DAILY;COUNT=7" || !b.StartsAt.Equal(splitRID) {
		f.t.Fatalf("新系列不符: uid=%s rrule=%q start=%v", b.UID, b.RRule, b.StartsAt)
	}
	if n := f.v.outboxCount(""); n != 0 {
		f.t.Fatalf("出站项应清空: %d", n)
	}
	// 通知：每枚令牌恰好落账一次（重放 / 对账不得重复）。
	if n := f.gate.okAfter(f.confA); n != 1 {
		f.t.Fatalf("旧系列通知落账 %d 次", n)
	}
	if n := f.gate.okAfter(f.confB); n != 1 {
		f.t.Fatalf("新系列通知落账 %d 次", n)
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// 正常路径：同一次运行里先截断旧系列（If-Match），再创建新系列（If-None-Match），各带自己的令牌。
func TestSplitThisAndFutureWritesTwoSteps(t *testing.T) {
	f := newSplitFx(t)
	res := f.v.runOK()
	f.requireFinal()
	ups := f.v.calls("upsert")
	if len(ups) != 2 || ups[0].Key != f.aKey || ups[0].IfMatch == "" || ups[0].IfNoneMatch {
		t.Fatalf("步骤 1 应为带 If-Match 的旧系列写入: %+v", ups)
	}
	if ups[1].Key != f.bKey || !ups[1].IfNoneMatch || ups[1].IfMatch != "" {
		t.Fatalf("步骤 2 应为带 If-None-Match 的新系列创建: %+v", ups)
	}
	if ups[0].ConfirmID != f.confA || ups[1].ConfirmID != f.confB || !ups[0].HadSchedule || !ups[1].HadSchedule {
		t.Fatalf("每一步应带各自的确认令牌: %+v", ups)
	}
	if res.Counts["split_step2"] != 1 {
		t.Fatalf("步骤 2 应在步骤 1 之后内联执行: %v", res.Counts)
	}
	if st, _ := f.v.linkState(); st != StateActive {
		t.Fatalf("link state %s", st)
	}
	// 新系列已映射为已同步，再跑一轮不产生任何写入、也不重复通知。
	f.v.settle(2)
	if got := len(f.v.calls("upsert")); got != 2 {
		t.Fatalf("收敛后不应再有写入: %d", got)
	}
	f.requireFinal()
}

// 步骤 2 的响应丢失（写入已生效 / 未生效两种）：下一轮读回对账或同 key 重放，上游恰有一个新系列，通知只落账一次。
func TestSplitStep2ResponseLostReplaysIdempotently(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
			f := newSplitFx(t)
			rule := f.v.fx.Fault().Timeout(applied, davfixture.On("upsert"), davfixture.OnKey(f.bKey), davfixture.Times(1))
			f.v.runOK()
			if rule.Hits() != 1 {
				t.Fatalf("故障应触发一次: %d", rule.Hits())
			}
			if got := len(f.remote()); (got == 2) != applied {
				t.Fatalf("applied=%v 时上游资源数 = %d", applied, got)
			}
			if f.gate.okAfter(f.confB) != 0 {
				t.Fatalf("响应丢失时不得落账新系列通知")
			}
			if st, _, ok := f.outboxRow(f.bID); !ok || st != OutboxInflight {
				t.Fatalf("新系列应保持 inflight 待对账: %s ok=%v", st, ok)
			}
			f.v.runOK()
			f.requireFinal()
			wantB := 1
			if !applied {
				wantB = 2
			}
			if got := len(f.upserts(f.bKey)); got != wantB {
				t.Fatalf("新系列写入次数 = %d, want %d", got, wantB)
			}
			if got := len(f.upserts(f.aKey)); got != 1 {
				t.Fatalf("旧系列不得被重复写入: %d", got)
			}
		})
	}
}

// 步骤 1 因 412 失败：无任何副作用 —— 新系列不被创建、无通知；重试成功后才创建。
func TestSplitStep1PreconditionFailedHasNoSideEffects(t *testing.T) {
	f := newSplitFx(t)
	f.v.fx.Fault().Status(412, davfixture.On("upsert"), davfixture.OnKey(f.aKey), davfixture.Times(1))
	f.v.runOK()
	if got := f.upserts(f.bKey); len(got) != 0 {
		t.Fatalf("步骤 1 失败时不得发出新系列写入: %+v", got)
	}
	if rem := f.remote(); len(rem) != 1 || strings.Contains(rem[f.aKey].RRule, "UNTIL") {
		t.Fatalf("上游应保持原状: %v", rem)
	}
	if f.gate.anyAfter() != 0 {
		t.Fatalf("无任何上游写入成功，不得有通知落账: %+v", f.gate.after)
	}
	if st, _, ok := f.outboxRow(f.bID); !ok || st == OutboxDead {
		t.Fatalf("新系列应继续等待: %s ok=%v", st, ok)
	}
	f.due()
	f.v.runOK()
	f.requireFinal()
}

// 步骤 1 的响应丢失（写入已生效）：旧系列对账收尾后，新系列才被创建；旧系列不重复写入。
func TestSplitStep1ResponseLostReconcilesThenCreates(t *testing.T) {
	f := newSplitFx(t)
	f.v.fx.Fault().Timeout(true, davfixture.On("upsert"), davfixture.OnKey(f.aKey), davfixture.Times(1))
	f.v.runOK()
	if got := f.upserts(f.bKey); len(got) != 0 {
		t.Fatalf("旧系列结果未知时新系列必须等待: %+v", got)
	}
	f.v.runOK() // 对账旧系列（读回已是截断后的内容）→ 收尾
	f.due()
	f.v.runOK()
	f.requireFinal()
	if got := len(f.upserts(f.aKey)); got != 1 {
		t.Fatalf("旧系列不得被重复写入: %d", got)
	}
}

// 非组织者（出席者 / 外部）类：不得拆分，也不得退化成普通补丁；新系列随之终止，本地版本进冲突区，上游无变化。
func TestSplitRejectedForNonOrganizer(t *testing.T) {
	f := newSplitFx(t)
	if _, err := f.v.pool.Exec(f.v.ctx, `UPDATE workspace.dav_source_items SET sched_class='attendee' WHERE source_id=$1 AND resource_id=$2`, f.v.linkID, f.aID); err != nil {
		t.Fatal(err)
	}
	f.v.patch.mu.Lock()
	f.v.patch.classByID["ser-1@t"] = synctypes.Classification{Class: "attendee"}
	f.v.patch.mu.Unlock()
	f.v.runOK()
	if got := f.v.calls("upsert"); len(got) != 0 {
		t.Fatalf("非组织者拆分不得写上游: %+v", got)
	}
	if st, code, _ := f.outboxRow(f.aID); st != OutboxDead || code != itemCodeSplitScope {
		t.Fatalf("旧系列 = %s/%s", st, code)
	}
	if st, code, _ := f.outboxRow(f.bID); st != OutboxDead || code != itemCodeSplitPrereq {
		t.Fatalf("新系列 = %s/%s", st, code)
	}
	if got := f.v.conflictReasons(); len(got) != 2 || got[0] != "push_rejected" {
		t.Fatalf("两个本地版本都应进冲突区: %v", got)
	}
	if f.gate.anyAfter() != 0 {
		t.Fatal("不得有通知")
	}
}

// 旧系列的截断从未排队 / 已被放弃：新系列不得单独创建（否则上游出现重叠系列），本地版本进冲突区可恢复。
func TestSplitCreateWithoutTruncationIsRefused(t *testing.T) {
	t.Run("orphan", func(t *testing.T) {
		f := newSplitFx(t)
		if _, err := f.v.pool.Exec(f.v.ctx, `DELETE FROM workspace.sync_outbox WHERE source_id=$1 AND local_id=$2`, f.v.linkID, f.aID); err != nil {
			t.Fatal(err)
		}
		f.v.runOK()
		if st, code, _ := f.outboxRow(f.bID); st != OutboxDead || code != itemCodeSplitOrphan {
			t.Fatalf("新系列 = %s/%s", st, code)
		}
		if len(f.remote()) != 1 || len(f.v.calls("upsert")) != 0 {
			t.Fatalf("上游不得出现新系列: %v", keysOf(f.remote()))
		}
		if got := f.v.conflictReasons(); len(got) != 1 || got[0] != "push_rejected" {
			t.Fatalf("conflicts %v", got)
		}
	})
	t.Run("prerequisite dead", func(t *testing.T) {
		f := newSplitFx(t)
		if _, err := f.v.pool.Exec(f.v.ctx, `UPDATE workspace.sync_outbox SET status='dead', last_error_code='UPSTREAM_DOWN' WHERE source_id=$1 AND local_id=$2`, f.v.linkID, f.aID); err != nil {
			t.Fatal(err)
		}
		f.v.runOK()
		if st, code, _ := f.outboxRow(f.bID); st != OutboxDead || code != itemCodeSplitPrereq {
			t.Fatalf("新系列 = %s/%s", st, code)
		}
		if len(f.v.calls("upsert")) != 0 {
			t.Fatal("上游不得有写入")
		}
	})
}

// 无法无损拆分（补丁器拒绝）：旧系列退回普通补丁，新系列仍严格排在其后创建。
func TestSplitFallsBackToPlainPatchWhenSplitUnavailable(t *testing.T) {
	f := newSplitFx(t)
	f.v.patch.mu.Lock()
	f.v.patch.splitErr = synctypes.ErrUnpatchable
	f.v.patch.mu.Unlock()
	res := f.v.runOK()
	f.requireFinal()
	ups := f.v.calls("upsert")
	if len(ups) != 2 || ups[0].Key != f.aKey || ups[1].Key != f.bKey {
		t.Fatalf("顺序应为旧系列 → 新系列: %+v", ups)
	}
	if res.Counts["split_step2"] != 0 {
		t.Fatalf("退化路径不走内联步骤 2（新系列由出站循环按序处理）: %v", res.Counts)
	}
}

func TestSeriesEndedBefore(t *testing.T) {
	mk := func(rrule string) []byte {
		raw := string(seriesICS("x@t", "S"))
		return []byte(strings.Replace(raw, "RRULE:FREQ=DAILY;COUNT=10", "RRULE:"+rrule, 1))
	}
	cases := []struct {
		name string
		raw  []byte
		want bool
	}{
		{"truncated by UNTIL", mk("FREQ=DAILY;UNTIL=20261218T095959Z"), true},
		{"count reaches past rid", mk("FREQ=DAILY;COUNT=10"), false},
		{"count ends before rid", mk("FREQ=DAILY;COUNT=3"), true},
		{"unbounded", mk("FREQ=DAILY"), false},
		{"garbage", []byte("nope"), false},
	}
	for _, c := range cases {
		if got := seriesEndedBefore(c.raw, splitRID); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// ---- 个人类 thisandfuture（配对标记，无通知）----

func TestPersonalSplitThisAndFutureWritesTwoSteps(t *testing.T) {
	f := newPersonalSplitFx(t)
	res := f.v.runOK()
	f.requirePersonalFinal()
	ups := f.v.calls("upsert")
	if len(ups) != 2 || ups[0].Key != f.aKey || ups[0].IfMatch == "" || ups[1].Key != f.bKey || !ups[1].IfNoneMatch {
		t.Fatalf("个人拆分两步写顺序/条件: %+v", ups)
	}
	if ups[0].HadSchedule || ups[1].HadSchedule {
		t.Fatalf("个人拆分不得带 Scheduling: %+v", ups)
	}
	if res.Counts["split_step2"] != 1 {
		t.Fatalf("步骤 2 应内联: %v", res.Counts)
	}
}

func TestPersonalSplitStep2ResponseLostReplaysIdempotently(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
			f := newPersonalSplitFx(t)
			rule := f.v.fx.Fault().Timeout(applied, davfixture.On("upsert"), davfixture.OnKey(f.bKey), davfixture.Times(1))
			f.v.runOK()
			if rule.Hits() != 1 {
				t.Fatalf("故障应触发一次: %d", rule.Hits())
			}
			if st, _, ok := f.outboxRow(f.bID); !ok || st != OutboxInflight {
				t.Fatalf("新系列应保持 inflight: %s ok=%v", st, ok)
			}
			f.v.runOK()
			f.requirePersonalFinal()
			wantB := 1
			if !applied {
				wantB = 2
			}
			if got := len(f.upserts(f.bKey)); got != wantB {
				t.Fatalf("新系列写入次数 = %d, want %d", got, wantB)
			}
		})
	}
}

func TestPersonalSplitStep1FailureHasNoSideEffects(t *testing.T) {
	f := newPersonalSplitFx(t)
	f.v.fx.Fault().Status(412, davfixture.On("upsert"), davfixture.OnKey(f.aKey), davfixture.Times(1))
	f.v.runOK()
	if got := f.upserts(f.bKey); len(got) != 0 {
		t.Fatalf("步骤 1 失败时不得发出新系列: %+v", got)
	}
	if rem := f.remote(); len(rem) != 1 || strings.Contains(rem[f.aKey].RRule, "UNTIL") {
		t.Fatalf("上游应保持原状: %v", rem)
	}
	if f.gate.anyAfter() != 0 {
		t.Fatalf("不得有通知: %+v", f.gate.after)
	}
	f.due()
	f.v.runOK()
	f.requirePersonalFinal()
}

func TestPersonalSplitRejectedForNonPersonalClass(t *testing.T) {
	f := newPersonalSplitFx(t)
	if _, err := f.v.pool.Exec(f.v.ctx, `UPDATE workspace.dav_source_items SET sched_class='attendee' WHERE source_id=$1 AND resource_id=$2`, f.v.linkID, f.aID); err != nil {
		t.Fatal(err)
	}
	f.v.patch.mu.Lock()
	f.v.patch.classByID["ser-1@t"] = synctypes.Classification{Class: "attendee"}
	f.v.patch.mu.Unlock()
	f.v.runOK()
	if got := f.v.calls("upsert"); len(got) != 0 {
		t.Fatalf("非个人/组织者不得写上游: %+v", got)
	}
	if st, code, _ := f.outboxRow(f.aID); st != OutboxDead || code != itemCodeSplitScope {
		t.Fatalf("旧系列 = %s/%s", st, code)
	}
	if st, code, _ := f.outboxRow(f.bID); st != OutboxDead || code != itemCodeSplitPrereq {
		t.Fatalf("新系列 = %s/%s", st, code)
	}
}
