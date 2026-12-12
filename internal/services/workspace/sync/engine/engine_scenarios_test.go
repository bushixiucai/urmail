package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func rewriteOpts() envOpts {
	return envOpts{fixture: []davfixture.Option{davfixture.WithNormalizeRewrite(true)}}
}

// ---- 推送：新建 / 更新 / 删除 + 回显抑制 ----

func TestPushCreateUpdateDeleteWithEchoSuppression(t *testing.T) {
	v := newEnv(t, rewriteOpts())
	id := v.memberCreate("Local One")
	if v.outboxCount("") != 1 {
		t.Fatalf("capture trigger should enqueue exactly one outbox row, got %d", v.outboxCount(""))
	}
	v.runOK()
	if !v.remoteSummaries()["Local One"] {
		t.Fatalf("create must reach upstream: %v", v.remoteSummaries())
	}
	if v.outboxCount("") != 0 {
		t.Fatal("outbox should drain after a successful push")
	}
	row, _ := v.findLocal("Local One")
	if row.ID != id {
		t.Fatalf("pushing must not create a second local row: %+v", v.localRows())
	}
	ver := row.Version
	// 上游归一化重写了资源 → 回读对账必须被识别为回显，本地版本不得变化。
	v.settle(3)
	row, _ = v.findLocal("Local One")
	if row.Version != ver {
		t.Fatalf("echo must not bump the local version: %d -> %d", ver, row.Version)
	}
	if len(v.localRows()) != 1 {
		t.Fatalf("echo must not duplicate rows: %+v", v.localRows())
	}
	v.rec.mu.Lock()
	echo := v.rec.echo
	v.rec.mu.Unlock()
	if echo == 0 {
		t.Fatal("echo suppression metric never fired")
	}

	// 更新。
	v.memberEdit(id, "Local One v2")
	v.settle(2)
	if !v.remoteSummaries()["Local One v2"] || v.remoteSummaries()["Local One"] {
		t.Fatalf("update must reach upstream: %v", v.remoteSummaries())
	}
	if n := len(v.calls("upsert")); n != 2 {
		t.Fatalf("expected exactly 2 upserts (create+update), got %d", n)
	}

	// 删除（宽限 0）。
	v.memberDelete(id)
	v.settle(2)
	if len(v.remoteItems()) != 0 {
		t.Fatalf("delete must reach upstream: %v", v.remoteSummaries())
	}
	if v.outboxCount("") != 0 {
		t.Fatal("outbox should be empty after delete")
	}
	if len(v.calls("delete")) != 1 {
		t.Fatalf("exactly one upstream delete expected, got %d", len(v.calls("delete")))
	}
}

func TestContactsSmoke(t *testing.T) {
	o := rewriteOpts()
	o.kind = synctypes.KindContacts
	v := newEnv(t, o)
	v.seedRemote("c1.vcf", v.vcf("Alice"))
	v.runOK()
	if v.liveSummaries()["Alice"] != 1 {
		t.Fatalf("remote contact not mirrored: %v", v.liveSummaries())
	}
	id := v.memberCreate("Bob")
	v.settle(2)
	if !v.remoteSummaries()["Bob"] {
		t.Fatalf("local contact not pushed: %v", v.remoteSummaries())
	}
	v.memberEdit(id, "Bobby")
	v.settle(2)
	if !v.remoteSummaries()["Bobby"] || v.remoteSummaries()["Bob"] {
		t.Fatalf("contact update: %v", v.remoteSummaries())
	}
	v.remoteDelete("c1.vcf")
	v.settle(3)
	if v.liveSummaries()["Alice"] != 0 {
		t.Fatalf("remote contact delete: %v", v.liveSummaries())
	}
}

// ---- 冲突 ----

func TestConflictPolicies(t *testing.T) {
	for _, tc := range []struct {
		policy      string
		wantLocal   string
		wantRemote  string
		wantReasons []string
	}{
		{"remote_wins", "Remote Side", "Remote Side", []string{"lww_lost_local"}},
		{"local_wins", "Local Side", "Local Side", []string{"lww_lost_remote"}},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			v := newEnv(t, envOpts{})
			v.seedRemote("a.ics", v.ics("uid-a", "Base"))
			v.runOK()
			v.setLink("conflict_policy=$2", tc.policy)
			id, _ := v.findLocal("Base")
			v.memberEdit(id.ID, "Local Side")
			v.remoteEdit("a.ics", "Remote Side")
			v.settle(3)
			live := v.liveSummaries()
			if live[tc.wantLocal] != 1 || len(live) != 1 {
				t.Fatalf("local = %v want %q", live, tc.wantLocal)
			}
			rs := v.remoteSummaries()
			if !rs[tc.wantRemote] || len(rs) != 1 {
				t.Fatalf("remote = %v want %q", rs, tc.wantRemote)
			}
			if got := v.conflictReasons(); !slices.Equal(got, tc.wantReasons) {
				t.Fatalf("conflicts = %v want %v", got, tc.wantReasons)
			}
			if v.outboxCount("") != 0 {
				t.Fatalf("outbox should be drained")
			}
		})
	}
}

func TestLWWTieGoesLocalAndNewerWins(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	// 本地先改，远端后改（更新）→ 远端胜。
	v.memberEdit(row.ID, "Mine")
	v.clk.advance(time.Minute) // 超出 ε=5s 的容差，远端更新明确更晚
	v.fx.AdvanceClock(time.Minute)
	v.remoteEdit("a.ics", "Theirs")
	v.settle(3)
	if v.liveSummaries()["Theirs"] != 1 {
		t.Fatalf("newer remote edit should win: %v", v.liveSummaries())
	}
	if len(v.conflictReasons()) != 1 {
		t.Fatalf("loser must be preserved in the conflict zone: %v", v.conflictReasons())
	}
}

func TestRemoteDeleteBeatsLocalEdit(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Edited")
	v.remoteDelete("a.ics")
	v.settle(3)
	if len(v.liveSummaries()) != 0 {
		t.Fatalf("remote delete must win: %v", v.liveSummaries())
	}
	got := v.conflictReasons()
	if len(got) != 1 || got[0] != "remote_deleted_local_edit" {
		t.Fatalf("edit must be kept in the conflict zone: %v", got)
	}
	if len(v.calls("upsert")) != 0 {
		t.Fatal("must not resurrect the remote entry")
	}
}

func TestLocalDeleteVsRemoteEditKeepsEdit(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberDelete(row.ID)
	v.remoteEdit("a.ics", "Edited Elsewhere")
	// 在推送前先拉取：本地删除遇到远端编辑 → 保留编辑。
	v.settle(3)
	if v.liveSummaries()["Edited Elsewhere"] != 1 {
		t.Fatalf("remote edit must survive a concurrent local delete: %v rows=%+v", v.liveSummaries(), v.localRows())
	}
	if len(v.calls("delete")) != 0 {
		t.Fatal("must not delete the edited remote item")
	}
	if !slices.Contains(v.conflictReasons(), "local_deleted_remote_edit") {
		t.Fatalf("conflicts = %v", v.conflictReasons())
	}
}

// 调度类（有出席者）两端都改：远端胜 + 本地改动进冲突区 + 出站项保持 held（SY-48）。
func TestSchedulingClassBothSidesRemoteWinsAndHeld(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-s", "Meeting"))
	v.runOK()
	row, _ := v.findLocal("Meeting")
	v.patch.mu.Lock()
	v.patch.classByID["uid-s"] = synctypes.Classification{Class: "organizer", OthersCount: 1}
	v.patch.mu.Unlock()
	_ = row
	v.memberEdit(row.ID, "Meeting local")
	v.remoteEdit("a.ics", "Meeting remote")
	v.settle(3)
	if v.liveSummaries()["Meeting remote"] != 1 || len(v.liveSummaries()) != 1 {
		t.Fatalf("remote must win for scheduling class: %v", v.liveSummaries())
	}
	if len(v.conflictReasons()) == 0 {
		t.Fatal("local edit must land in conflict zone")
	}
	if !v.remoteSummaries()["Meeting remote"] || len(v.remoteSummaries()) != 1 {
		t.Fatalf("upstream must be untouched: %v", v.remoteSummaries())
	}
	if len(v.calls("upsert")) != 0 {
		t.Fatalf("no scheduling write may leave while held: %d upserts", len(v.calls("upsert")))
	}
}

// 本地新建带出席者的事件：NoopGate 必须 held（SCHED_DISABLED），上游不得出现。
func TestSchedulingCreateHeldByNoopGate(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.memberCreateWith("Team Sync", []string{"guest@other.example"})
	v.settle(2)
	if len(v.remoteItems()) != 0 {
		t.Fatalf("scheduling write escaped the gate: %v", v.remoteSummaries())
	}
	if v.outboxCount(OutboxHeld) != 1 {
		t.Fatalf("outbox row must be held, got held=%d total=%d", v.outboxCount(OutboxHeld), v.outboxCount(""))
	}
}

// ---- 乒乓 ----

func TestPingPongBlocksItem(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "v0"))
	v.runOK()
	row, _ := v.findLocal("v0")
	cur := "v0"
	for i := 1; i <= 12; i++ {
		next := fmt.Sprintf("local-%d", i)
		if i%2 == 0 {
			next = fmt.Sprintf("remote-%d", i)
		}
		if i%2 == 1 {
			v.memberEdit(row.ID, next)
			v.settle(2)
		} else {
			v.remoteEdit("a.ics", next)
			v.settle(1)
		}
		cur = next
		if st := v.itemState("a.ics"); st == ItemBlocked {
			break
		}
	}
	_ = cur
	if st := v.itemState("a.ics"); st != ItemBlocked {
		t.Fatalf("item should be blocked by the ping-pong guard, state=%s", st)
	}
	if !slices.Contains(v.conflictReasons(), "ping_pong") {
		t.Fatalf("conflicts = %v", v.conflictReasons())
	}
	v.rec.mu.Lock()
	pp := v.rec.pingpong
	v.rec.mu.Unlock()
	if pp == 0 {
		t.Fatal("ping-pong metric did not fire")
	}
}

// ---- 删除安全：不由「列表缺项」推出删除 ----

func TestNoDeleteOnIncompleteListing(t *testing.T) {
	o := envOpts{fixture: []davfixture.Option{davfixture.WithCursor(davfixture.None)}}
	v := newEnv(t, o)
	for i := range 6 {
		v.seedRemote(fmt.Sprintf("e%d.ics", i), v.ics(fmt.Sprintf("uid-%d", i), fmt.Sprintf("Item %d", i)))
	}
	v.runOK()
	if len(v.liveSummaries()) != 6 {
		t.Fatalf("baseline: %v", v.liveSummaries())
	}
	// 列表被截断（合法 XML，条目少了）：多次运行都不得删除。
	rule := v.fx.Fault().Truncate(2, davfixture.On("changes"))
	for range 4 {
		_, _ = v.run()
	}
	rule.Remove()
	if len(v.liveSummaries()) != 6 {
		t.Fatalf("incomplete listing must never imply deletion: %v", v.liveSummaries())
	}
	// 丢条目（列表合法但漏了几项）：第一次观测只记标记。
	drop := v.fx.Fault().DropItems(2, davfixture.On("changes"), davfixture.Times(1))
	_, _ = v.run()
	drop.Remove()
	if len(v.liveSummaries()) != 6 {
		t.Fatalf("a single missing observation must not delete: %v", v.liveSummaries())
	}
	// 之后列表恢复完整 → 标记被清除，仍然不删除。
	v.settle(3)
	if len(v.liveSummaries()) != 6 {
		t.Fatalf("recovering items must stay: %v", v.liveSummaries())
	}
}

func TestEmptySnapshotNeverWipesLocal(t *testing.T) {
	o := envOpts{fixture: []davfixture.Option{davfixture.WithCursor(davfixture.None)}}
	v := newEnv(t, o)
	for i := range 30 {
		v.seedRemote(fmt.Sprintf("e%d.ics", i), v.ics(fmt.Sprintf("uid-%d", i), fmt.Sprintf("Item %d", i)))
	}
	v.runOK()
	for i := range 30 {
		v.remoteDelete(fmt.Sprintf("e%d.ics", i))
	}
	v.settle(4)
	if n := len(v.liveSummaries()); n != 30 {
		t.Fatalf("inbound mass-delete breaker must keep local data, live=%d", n)
	}
	st, reason := v.linkState()
	if st != StateNeedsAttention || reason != ReasonRemoteMassDelete {
		t.Fatalf("state=%s/%s", st, reason)
	}
	// 管理员确认后放行。
	if err := v.e.ConfirmMassDelete(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatal(err)
	}
	v.settle(4)
	if n := len(v.liveSummaries()); n != 0 {
		t.Fatalf("confirmed mass delete should apply, live=%d", n)
	}
}

func TestCursorResetFullReconcileWithoutDeletes(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.seedRemote("b.ics", v.ics("uid-b", "B"))
	v.runOK()
	v.remoteDelete("b.ics")
	v.fx.Fault().ResetCursor() // 令牌失效：必须全量对账，且全量对账不产生删除（只记标记）。
	_, _ = v.run()
	if v.liveSummaries()["B"] != 1 {
		t.Fatalf("cursor reset must not derive a delete in the same run: %v", v.liveSummaries())
	}
	v.settle(3)
	if v.liveSummaries()["B"] != 0 || v.liveSummaries()["A"] != 1 {
		t.Fatalf("eventually consistent: %v", v.liveSummaries())
	}
}

// ---- 出站删除：撤销窗口与大批量删除熔断 ----

func TestOutboundDeleteUndoWindow(t *testing.T) {
	v := newEnv(t, envOpts{policy: "delete_grace_seconds=600"})
	v.seedRemote("a.ics", v.ics("uid-a", "Keep Me"))
	v.runOK()
	row, _ := v.findLocal("Keep Me")
	v.memberDelete(row.ID)
	var outboxID int64
	var notBefore time.Time
	if err := v.pool.QueryRow(v.ctx, `SELECT id, not_before FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID).Scan(&outboxID, &notBefore); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(notBefore); d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("delete must be held for the 10 minute undo window, not_before in %v", d)
	}
	v.settle(2)
	if len(v.calls("delete")) != 0 || len(v.remoteItems()) != 1 {
		t.Fatal("upstream delete must wait for the grace window")
	}
	if err := v.e.Undo(v.ctx, v.owner, outboxID); err != nil {
		t.Fatalf("undo inside window: %v", err)
	}
	if v.liveSummaries()["Keep Me"] != 1 || v.outboxCount("") != 0 {
		t.Fatalf("undo must restore row and drop the outbox row: %v", v.liveSummaries())
	}
	v.settle(2)
	if len(v.calls("delete")) != 0 || len(v.remoteItems()) != 1 {
		t.Fatal("undone delete must never reach upstream")
	}

	// 再删一次，窗口过期 → 真正删除，之后撤销返回过期。
	v.memberDelete(row.ID)
	if err := v.pool.QueryRow(v.ctx, `SELECT id FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID).Scan(&outboxID); err != nil {
		t.Fatal(err)
	}
	if _, err := v.pool.Exec(v.ctx, `UPDATE workspace.sync_outbox SET not_before=now()-interval '1 second' WHERE id=$1`, outboxID); err != nil {
		t.Fatal(err)
	}
	v.settle(2)
	if len(v.remoteItems()) != 0 {
		t.Fatal("expired window must delete upstream")
	}
	if err := v.e.Undo(v.ctx, v.owner, outboxID); !errors.Is(err, synctypes.ErrUndoExpired) {
		t.Fatalf("undo after window: %v", err)
	}
}

func TestOutboundMassDeleteBreaker(t *testing.T) {
	v := newEnv(t, envOpts{})
	for i := range 30 {
		v.seedRemote(fmt.Sprintf("e%d.ics", i), v.ics(fmt.Sprintf("uid-%d", i), fmt.Sprintf("Item %d", i)))
	}
	v.runOK()
	rows := v.localRows()
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	for _, id := range ids[:25] {
		v.memberDelete(id)
	}
	v.settle(2)
	if len(v.remoteItems()) != 30 || len(v.calls("delete")) != 0 {
		t.Fatalf("mass delete must be held, upstream=%d deletes=%d", len(v.remoteItems()), len(v.calls("delete")))
	}
	if st, reason := v.linkState(); st != StateNeedsAttention || reason != ReasonMassDeleteHold {
		t.Fatalf("state=%s/%s", st, reason)
	}
	if v.outboxCount(OutboxHeld) != 25 {
		t.Fatalf("held=%d", v.outboxCount(OutboxHeld))
	}
	if err := v.e.ConfirmMassDelete(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatal(err)
	}
	v.settle(4)
	if len(v.remoteItems()) != 5 {
		t.Fatalf("confirmed deletes must flow, upstream=%d", len(v.remoteItems()))
	}
}

// ---- 认证 / 错误处理 ----

func TestAuthFailureNeedsAttentionNotRevoked(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.runOK()
	rule := v.fx.Fault().Status(401, davfixture.On("changes"))
	res, _ := v.run()
	if res.Result == ResultOK {
		t.Fatalf("auth failure must not report ok: %+v", res)
	}
	st, reason := v.linkState()
	if st != StateNeedsAttention || reason != ReasonAuthFailed {
		t.Fatalf("state=%s/%s", st, reason)
	}
	var revoked bool
	if err := v.pool.QueryRow(v.ctx, `SELECT revoked_at IS NOT NULL FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&revoked); err != nil || revoked {
		t.Fatalf("auth failure must never revoke the link (revoked=%v err=%v)", revoked, err)
	}
	if v.liveSummaries()["A"] != 1 {
		t.Fatal("local data must be untouched")
	}
	// 排程运行跳过 needs_attention。
	before := len(v.calls("changes"))
	if res, _ := v.run(); res.Result != ResultSkipped {
		t.Fatalf("scheduled run on needs_attention should skip: %+v", res)
	}
	if len(v.calls("changes")) != before {
		t.Fatal("skipped run must not call upstream")
	}
	// 修复凭据后手动运行恢复。
	rule.Remove()
	if _, err := v.e.RunNow(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatal(err)
	}
	if st, _ := v.linkState(); st != StateActive {
		t.Fatalf("manual run should recover, state=%s", st)
	}
	// 手动运行冷却。
	if _, err := v.e.RunNow(v.ctx, v.owner, v.linkID); !errors.Is(err, ErrCooldown) {
		t.Fatalf("expected cooldown, got %v", err)
	}
}

func TestTransientFailureBackoffAndBreaker(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.runOK()
	rule := v.fx.Fault().Status(503, davfixture.On("changes"))
	for range 5 {
		res, _ := v.run()
		if res.Result != ResultFailed {
			t.Fatalf("transient failure should be a failed run: %+v", res)
		}
	}
	if st, _ := v.linkState(); st != StateDegraded {
		t.Fatalf("state=%s", st)
	}
	var fc int
	var backoff *time.Time
	if err := v.pool.QueryRow(v.ctx, `SELECT failure_count, backoff_until FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&fc, &backoff); err != nil {
		t.Fatal(err)
	}
	if fc < 5 || backoff == nil || !backoff.After(time.Now()) {
		t.Fatalf("failure_count=%d backoff=%v", fc, backoff)
	}
	// 熔断打开后不再触达上游。
	before := len(v.calls("changes"))
	res, _ := v.run()
	if len(v.calls("changes")) != before {
		t.Fatalf("open breaker must short-circuit (res=%+v)", res)
	}
	v.rec.mu.Lock()
	trips := len(v.rec.trips)
	v.rec.mu.Unlock()
	if trips == 0 {
		t.Fatal("breaker trip metric missing")
	}
	rule.Remove()
}

func TestUncertainWriteReconcilesWithoutBlindReplay(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
			v := newEnv(t, envOpts{})
			id := v.memberCreate("Uncertain")
			rule := v.fx.Fault().Timeout(applied, davfixture.On("upsert"), davfixture.Times(1))
			_, _ = v.run()
			rule.Remove()
			v.settle(3)
			if !v.remoteSummaries()["Uncertain"] || len(v.remoteItems()) != 1 {
				t.Fatalf("exactly one upstream copy expected: %v (%d)", v.remoteSummaries(), len(v.remoteItems()))
			}
			wantUpserts := 2
			if applied {
				wantUpserts = 1 // 已落地：读回即可确认，禁止盲目重放
			}
			if got := len(v.calls("upsert")); got != wantUpserts {
				t.Fatalf("upserts=%d want %d", got, wantUpserts)
			}
			if v.outboxCount("") != 0 {
				t.Fatal("outbox must drain")
			}
			if rows := v.localRows(); len(rows) != 1 || rows[0].ID != id {
				t.Fatalf("local rows: %+v", rows)
			}
		})
	}
}

func TestPrecondition412RetriesAfterReconcile(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Local Edit")
	rule := v.fx.Fault().Status(412, davfixture.On("upsert"), davfixture.Times(1))
	v.settle(4)
	rule.Remove()
	if !v.remoteSummaries()["Local Edit"] || len(v.remoteItems()) != 1 {
		t.Fatalf("local edit must land after the 412 retry: %v", v.remoteSummaries())
	}
}

func TestWriteForbiddenMarksItemReadonly(t *testing.T) {
	o := envOpts{fixture: []davfixture.Option{davfixture.WithReadOnly(false, "a.ics")}}
	v := newEnv(t, o)
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Attempt")
	v.settle(3)
	if st := v.itemState("a.ics"); st != ItemReadonly {
		t.Fatalf("item state=%s", st)
	}
	if !slices.Contains(v.conflictReasons(), "push_rejected") {
		t.Fatalf("conflicts=%v", v.conflictReasons())
	}
	if st, _ := v.linkState(); st != StateActive {
		t.Fatalf("an item-level ACL must not take the link down: %s", st)
	}
}

func TestClockAnomalyCounted(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Mine")
	v.fx.Fault().ClockSkew(48 * time.Hour)
	v.remoteEdit("a.ics", "Theirs")
	v.fx.Fault().ClockSkew(0)
	v.settle(3)
	if got := len(v.liveSummaries()); got != 1 {
		t.Fatalf("exactly one live row expected: %v", v.liveSummaries())
	}
	v.rec.mu.Lock()
	n := v.rec.anomalies
	v.rec.mu.Unlock()
	if n == 0 {
		t.Fatal("a remote timestamp 48h in the future must be counted as a clock anomaly")
	}
}

// ---- 租约 / 围栏 / 并发 ----

func TestConcurrentRunsOnlyOneProceeds(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.fx.Fault().Delay(400*time.Millisecond, davfixture.On("changes"), davfixture.Times(1))
	var wg sync.WaitGroup
	errs := make([]error, 2)
	results := make([]RunResult, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = v.run()
		}()
	}
	wg.Wait()
	busy, ok := 0, 0
	for i := range 2 {
		switch {
		case errors.Is(errs[i], ErrBusy) || results[i].Result == ResultSkipped:
			busy++
		case errs[i] == nil:
			ok++
		default:
			t.Fatalf("unexpected error: %v", errs[i])
		}
	}
	if ok != 1 || busy != 1 {
		t.Fatalf("exactly one run must proceed: ok=%d busy=%d (%v / %v)", ok, busy, results, errs)
	}
	if len(v.liveSummaries()) != 1 {
		t.Fatalf("one local row expected: %v", v.liveSummaries())
	}
}

func TestExternalPauseFencesRunningRun(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.fx.Fault().Delay(500*time.Millisecond, davfixture.On("changes"), davfixture.Times(1))
	done := make(chan struct{})
	var res RunResult
	var runErr error
	go func() {
		res, runErr = v.run()
		close(done)
	}()
	n0 := len(v.calls("changes"))
	deadline := time.Now().Add(5 * time.Second)
	for len(v.calls("changes")) == n0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := v.e.Pause(v.ctx, v.owner, v.linkID, false); err != nil {
		t.Fatal(err)
	}
	<-done
	if !errors.Is(runErr, ErrSuperseded) && res.Result != ResultSuperseded {
		t.Fatalf("running run must be fenced out: res=%+v err=%v", res, runErr)
	}
	if len(v.liveSummaries()) != 0 {
		t.Fatalf("a fenced run must not write: %v", v.liveSummaries())
	}
	if st, _ := v.linkState(); st != StatePaused {
		t.Fatalf("state=%s", st)
	}
	if err := v.e.Resume(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatal(err)
	}
	v.settle(2)
	if v.liveSummaries()["A"] != 1 {
		t.Fatalf("after resume the item must sync: %v", v.liveSummaries())
	}
}

func TestLeaseTakeoverFencesZombieWriter(t *testing.T) {
	v := newEnv(t, envOpts{})
	old, err := v.e.claim(v.ctx, v.owner, v.linkID, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.e.claim(v.ctx, v.owner, v.linkID, false); !errors.Is(err, ErrBusy) {
		t.Fatalf("live lease must refuse a second claim: %v", err)
	}
	// 持有者失联（租约过期）→ 另一实例接管，generation 前进。
	v.setLink(`lease_until=now()-interval '1 second'`)
	cur, err := v.e.claim(v.ctx, v.owner, v.linkID, false)
	if err != nil {
		t.Fatalf("takeover: %v", err)
	}
	if cur.Generation <= old.Generation {
		t.Fatalf("generation must advance: %d -> %d", old.Generation, cur.Generation)
	}
	// 僵尸写者（持旧 generation）的写入全部被围栏拒绝。
	wrote := false
	err = v.e.plainTx(v.ctx, old, func(pgxTx pgx.Tx) error { wrote = true; return nil })
	if !errors.Is(err, ErrSuperseded) || wrote {
		t.Fatalf("zombie write must be fenced: err=%v wrote=%v", err, wrote)
	}
	if err := v.e.plainTx(v.ctx, cur, func(pgx.Tx) error { return nil }); err != nil {
		t.Fatalf("current owner must still write: %v", err)
	}
}

// ---- 四层授权：任一层失效 → suspended，保存未同步编辑；恢复后自动续跑 ----

func TestAuthorizationLayersSuspendAndAutoResume(t *testing.T) {
	type breaker struct {
		name   string
		reason string
		off    func(v *testEnv)
		on     func(v *testEnv)
	}
	for _, b := range []breaker{
		{"L0_instance", ReasonInstanceDisabled,
			func(v *testEnv) { v.setSwitches(Switches{}) },
			func(v *testEnv) { v.setSwitches(Switches{Writable: true, ContactsWritable: true}) }},
		{"L1_policy", ReasonPolicyDisabled,
			func(v *testEnv) { mustExec(v, `UPDATE workspace.sync_policy SET writable_enabled=false`) },
			func(v *testEnv) { mustExec(v, `UPDATE workspace.sync_policy SET writable_enabled=true`) }},
		{"L1_host", ReasonHostNotAllowed,
			func(v *testEnv) { mustExec(v, `UPDATE workspace.sync_policy SET direct_dav_hosts='{other.example}'`) },
			func(v *testEnv) {
				mustExec(v, `UPDATE workspace.sync_policy SET direct_dav_hosts='{cal.fixture.example}'`)
			}},
		{"L3_consent", ReasonConsentMissing,
			func(v *testEnv) { v.setLink(`writable_consent=''`) },
			func(v *testEnv) { v.setLink(`writable_consent='v1:sha256:test'`) }},
	} {
		t.Run(b.name, func(t *testing.T) {
			v := newEnv(t, envOpts{})
			v.seedRemote("a.ics", v.ics("uid-a", "Base"))
			v.runOK()
			row, _ := v.findLocal("Base")
			v.memberEdit(row.ID, "Unsynced Edit")
			b.off(v)
			res, _ := v.run()
			if res.Result == ResultOK {
				t.Fatalf("run must not proceed: %+v", res)
			}
			st, reason := v.linkState()
			if st != StateSuspended || reason != b.reason {
				t.Fatalf("state=%s/%s want suspended/%s", st, reason, b.reason)
			}
			if v.outboxCount("") != 0 {
				t.Fatal("outbox must be cleared when suspended")
			}
			if !slices.Contains(v.conflictReasons(), "orphaned_local_edit") {
				t.Fatalf("unsynced edit must be preserved: %v", v.conflictReasons())
			}
			if len(v.calls("upsert")) != 0 {
				t.Fatal("nothing may be written upstream while suspended")
			}
			// 挂起期间排程运行直接跳过。
			if r, _ := v.run(); r.Result != ResultSkipped {
				t.Fatalf("suspended run should skip: %+v", r)
			}
			// 授权恢复 → 自动续跑，且首次对账不产生删除。
			b.on(v)
			v.e.resumeSuspended(v.ctx)
			if st, _ := v.linkState(); st == StateSuspended {
				t.Fatalf("link must auto-resume once authorization is back (state=%s)", st)
			}
			v.settle(3)
			if st, _ := v.linkState(); st != StateActive {
				t.Fatalf("state after resume=%s", st)
			}
			if v.liveSummaries()["Unsynced Edit"] != 1 {
				t.Fatalf("local data intact: %v", v.liveSummaries())
			}
		})
	}
}

func TestProviderLinkWithoutPluginIsSuspended(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.runOK()
	v.setLink(`endpoint='provider://ghost-plugin/main'`)
	res, _ := v.run()
	if res.Result == ResultOK {
		t.Fatalf("a provider link with no installed plugin must not run: %+v", res)
	}
	if st, _ := v.linkState(); st != StateSuspended {
		t.Fatalf("state=%s", st)
	}
}

func TestPauseResumeDisableWritable(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "A"))
	v.runOK()
	if err := v.e.Pause(v.ctx, v.owner, v.linkID, true); err != nil {
		t.Fatal(err)
	}
	if st, reason := v.linkState(); st != StatePaused || reason != ReasonAdminPause {
		t.Fatalf("%s/%s", st, reason)
	}
	if err := v.e.Resume(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatal(err)
	}
	if st, _ := v.linkState(); st == StatePaused {
		t.Fatal("resume must leave paused")
	}
	id, _ := v.findLocal("A")
	v.memberEdit(id.ID, "Pending")
	if err := v.e.DisableWritable(v.ctx, v.owner, v.linkID); err != nil {
		t.Fatal(err)
	}
	var dir string
	if err := v.pool.QueryRow(v.ctx, `SELECT direction FROM workspace.dav_sources WHERE id=$1`, v.linkID).Scan(&dir); err != nil || dir != "pull" {
		t.Fatalf("direction=%s err=%v", dir, err)
	}
	if v.outboxCount("") != 0 {
		t.Fatal("disabling writable must drop pending outbox rows")
	}
	if len(v.calls("upsert")) != 0 {
		t.Fatal("disable must not push anything")
	}
}

// ---- 隐私红线：日志 / 审计 / 通知 / 指标不得含内容、地址、端点 ----

func TestPrivacyNothingSensitiveInObservability(t *testing.T) {
	v := newEnv(t, rewriteOpts())
	secrets := []string{"TopSecretTitle", "hush-attendee@private.example", "cal.fixture.example", "v1:sha256:test"}
	v.seedRemote("a.ics", v.ics("uid-a", secrets[0]))
	v.runOK()
	row, _ := v.findLocal(secrets[0])
	v.memberEdit(row.ID, secrets[0]+" local")
	v.memberCreate(secrets[0] + " new")
	v.settle(3)
	v.remoteDelete("a.ics")
	v.fx.Fault().Status(503, davfixture.On("changes"), davfixture.Times(1))
	v.settle(4)
	_ = v.e.Pause(v.ctx, v.owner, v.linkID, false)
	out := v.logBuf.String() + "\n" + v.rec.dump()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Fatalf("observability output leaked %q:\n%s", s, out)
		}
	}
	if !v.rec.hasAudit("workspace.sync.paused") && len(v.rec.auditActions()) == 0 {
		t.Fatalf("expected audit events, got none")
	}
}

func mustExec(v *testEnv, sql string, args ...any) {
	v.t.Helper()
	if _, err := v.pool.Exec(v.ctx, sql, args...); err != nil {
		v.t.Fatal(err)
	}
}
