package sched

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

var propPool = []string{"bob@remote.example", "carol@remote.example", "dave@remote.example", "erin@remote.example"}

// propState 是属性测试的模型：每个本地事件当前的参会人与是否已删。
type propState struct {
	ids       []int64
	attendees map[int64][]string
	deleted   map[int64]bool
}

func (p *propState) live() []int64 {
	var out []int64
	for _, id := range p.ids {
		if !p.deleted[id] {
			out = append(out, id)
		}
	}
	return out
}

func pick(r *rand.Rand, n int) []string {
	perm := r.Perm(len(propPool))
	if n > len(propPool) {
		n = len(propPool)
	}
	out := make([]string, 0, n)
	for _, i := range perm[:n] {
		out = append(out, propPool[i])
	}
	return out
}

// TestSingleSenderProperty 在四种上游调度模式下，用确定性种子随机生成「创建 / 修改（含增减参会人）/ 删除 /
// 推送 / 崩溃重入 / 注入发送失败与不确定 / 重发 / 撤销」序列，每一步之后断言单一发送方不变量：
// 夹具 iTIP 与 urMail iMIP 对任一（UID、SEQUENCE、方法、收件人）总数 ≤ 1；server 可发时 urMail 一封不发；
// client 模式夹具一封不发（liar 例外：它会在第一次读回暴露，urMail 此后不发并锁链路）。
func TestSingleSenderProperty(t *testing.T) {
	// The parent test owns the step-count assertion, so it must follow the same
	// database guard as its subtests: skip only when no cluster is configured,
	// and fail (never silently pass) when the run requires the database.
	testdb.RequireDatabaseURL(t)
	steps := 130
	if testing.Short() {
		steps = 25
	}
	total := 0
	for _, mode := range []davfixture.SchedMode{davfixture.SchedAuto, davfixture.SchedSilent, davfixture.SchedNone, davfixture.SchedLiar} {
		for _, seed := range []int64{1, 2} {
			t.Run(fmt.Sprintf("%s/seed%d", mode, seed), func(t *testing.T) {
				total += runProperty(t, mode, seed, steps)
			})
		}
	}
	t.Logf("属性测试共执行 %d 步", total)
	if !testing.Short() && total < 1000 {
		t.Fatalf("步数 %d < 1000", total)
	}
}

func runProperty(t *testing.T, mode davfixture.SchedMode, seed int64, steps int) int {
	m := newMini(t, mode)
	r := rand.New(rand.NewSource(seed))
	st := &propState{attendees: map[int64][]string{}, deleted: map[int64]bool{}}
	locked := false
	step := 0
	fail := func(format string, a ...any) {
		t.Helper()
		t.Fatalf("seed=%d step=%d: %s", seed, step, fmt.Sprintf(format, a...))
	}
	applied, ignored := 0, map[string]int{}
	ok := func(err error, what string) {
		t.Helper()
		if err == nil {
			applied++
			return
		}
		ignored[code(err)]++
		switch code(err) {
		case synctypes.CodeSyncSchedulingLocked:
			if !locked && mode != davfixture.SchedLiar {
				fail("%s: 意外锁定: %v", what, err)
			}
		case "EVENT_NOT_FOUND", synctypes.CodeSyncConfirmStale, synctypes.CodeSyncScopeUnsupported, "EVENT_CONFLICT":
		default:
			fail("%s: %v", what, err)
		}
	}
	for step = 1; step <= steps; step++ {
		m.e.passTime()
		live := st.live()
		switch x := r.Intn(100); {
		case x < 16 || len(live) == 0: // 创建
			att := pick(r, 1+r.Intn(3))
			_, res, err := m.e.previewAndApply([]ItemSpec{{Op: OpCreate, CalendarID: m.e.cal, Event: ev(fmt.Sprintf("会议%d", step), att...)}})
			ok(err, "create")
			if err == nil {
				id := res.Units[0].Row.ID
				st.ids = append(st.ids, id)
				st.attendees[id] = att
			}
		case x < 56: // 修改：改标题 / 增减参会人
			id := live[r.Intn(len(live))]
			att := append([]string(nil), st.attendees[id]...)
			switch r.Intn(3) {
			case 0:
				att = pick(r, 1+r.Intn(3))
			case 1:
				att = append(att, propPool[r.Intn(len(propPool))])
				att = dedupe(att)
			}
			_, _, err := m.e.previewAndApply([]ItemSpec{m.e.upd(id, m.e.version(id), fmt.Sprintf("改%d", step), att...)})
			ok(err, "update")
			if err == nil {
				st.attendees[id] = att
			}
		case x < 64: // 删除
			id := live[r.Intn(len(live))]
			_, _, err := m.e.previewAndApply([]ItemSpec{{Op: OpDelete, EventID: id, Version: m.e.version(id)}})
			ok(err, "delete")
			if err == nil {
				st.deleted[id] = true
			}
		case x < 84: // 推送（可能夹带发送失败 / 不确定 / 崩溃 / 重入）
			switch r.Intn(10) {
			case 0:
				m.sink.FailNext(1, fmt.Errorf("smtp down"))
			case 1:
				m.sink.UncertainNext(1, nil)
			case 2:
				m.crashNext = true
			case 3:
				m.repeatAfter = true
			}
			m.drain()

		case x < 92: // 补上之前崩溃的推送
			m.drain()
		case x < 97: // 重发一条失败的通知
			m.resendOne(r)
		default: // 撤销窗口内撤销：取消尚未推送的通知（本地内容保持，只验证不会多发）
			m.undoOne(r)
		}
		if mode == davfixture.SchedLiar && m.e.count(`SELECT count(*) FROM workspace.dav_sources WHERE id=$1 AND sched_lock<>''`, m.e.link) == 1 {
			locked = true
		}
		if err := davfixture.CheckConsistency(m.fx, m.sink, nil); err != nil {
			fail("%v", err)
		}
		switch mode {
		case davfixture.SchedAuto, davfixture.SchedSilent:
			if n := len(m.sink.Sent()); n != 0 {
				fail("server 可调度时 urMail 不应发 iMIP，实际 %d", n)
			}
		case davfixture.SchedNone:
			if n := len(m.fx.ITIPLog()); n != 0 {
				fail("none 模式服务器不应发 iTIP，实际 %d", n)
			}
		case davfixture.SchedLiar:
			if n := len(m.sink.Sent()); n != 0 {
				fail("liar：urMail 不应发 iMIP，实际 %d", n)
			}
		}
	}
	// 收尾：推完所有待推项（先撤掉尚未触发的崩溃 / 重入开关），再次断言。
	m.crashNext, m.repeatAfter = false, false
	for i := 0; i < 3 && len(m.outbox()) > 0; i++ {
		m.drain()
	}
	t.Logf("applied=%d ignored=%v ledger=%v itip=%d imip=%d holds=%v", applied, ignored, m.ledgerStatuses(), len(m.fx.ITIPLog()), len(m.sink.Sent()), m.holds)
	if mode != davfixture.SchedLiar && applied < steps/4 {
		t.Fatalf("seed=%d：有效落地过少 (%d/%d)，序列没有覆盖到真实路径", seed, applied, steps)
	}
	if err := davfixture.CheckConsistency(m.fx, m.sink, nil); err != nil {
		t.Fatalf("seed=%d final: %v", seed, err)
	}
	if st := m.ledgerStatuses(); st["planned"] != 0 && len(m.outbox()) == 0 && len(m.holds) == 0 {
		t.Fatalf("seed=%d：出站已空但仍有 planned: %v", seed, st)
	}
	if mode == davfixture.SchedNone {
		if sent := len(m.sink.Sent()); sent == 0 {
			t.Fatalf("seed=%d：none 模式应至少发出一封", seed)
		}
	}
	return steps
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range in {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

// resendOne 对一条 failed 的账本行走完整的「重发预览 → 确认 → 发送」。
func (m *mini) resendOne(r *rand.Rand) {
	var ledgerID, local int64
	err := m.e.platform.QueryRow(m.e.ctx, `SELECT id, local_id FROM workspace.sync_notify_ledger WHERE status = 'failed' ORDER BY id LIMIT 1`).Scan(&ledgerID, &local)
	if err != nil {
		return
	}
	spec := ItemSpec{Op: OpResend, EventID: local, LedgerID: ledgerID}
	_, _, _ = m.e.previewAndApply([]ItemSpec{spec})
}

// undoOne 取消最新一个仍在出站队列里的变更的通知，并把出站项一并移除（引擎的 UndoService 会同时还原内容；
// 这里只关心通知不再外发）。
func (m *mini) undoOne(r *rand.Rand) {
	rows := m.outbox()
	if len(rows) == 0 {
		return
	}
	row := rows[r.Intn(len(rows))]
	tx, err := m.e.platform.Begin(m.e.ctx)
	if err != nil {
		m.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(m.e.ctx) }()
	if _, err = m.e.svc.CancelNotifications(m.e.ctx, tx, synctypes.Owner{TenantID: m.e.tenant, MailboxID: m.e.box}, row.confirm); err != nil {
		m.t.Fatal(err)
	}
	if _, err = tx.Exec(m.e.ctx, `DELETE FROM workspace.sync_outbox WHERE id = $1`, row.id); err != nil {
		m.t.Fatal(err)
	}
	if err = tx.Commit(m.e.ctx); err != nil {
		m.t.Fatal(err)
	}
}
