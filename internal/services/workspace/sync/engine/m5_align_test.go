package engine

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// ---- A2：冲突问题带败方快照（白名单字段）、外发通知失败 / 不确定出现在问题列表 ----

func TestIssuesCarryLoserSnapshotAndNotifyFailures(t *testing.T) {
	v := newEnv(t, envOpts{})
	v.seedRemote("a.ics", v.ics("uid-a", "Base"))
	v.runOK()
	row, _ := v.findLocal("Base")
	v.memberEdit(row.ID, "Edit One")
	v.remoteEdit("a.ics", "Remote One")
	v.setLink(`conflict_policy='remote_wins'`)
	v.settle(3)

	conflicts, _, err := v.e.Issues(v.ctx, v.owner, "conflict", 0, "", 10)
	if err != nil || len(conflicts) != 1 {
		t.Fatalf("conflicts: %+v err=%v", conflicts, err)
	}
	c := conflicts[0]
	if c.Loser != "local" {
		t.Fatalf("loser = %q, want local", c.Loser)
	}
	if got := c.Snapshot["summary"]; got != "Edit One" {
		t.Fatalf("loser snapshot summary = %v (%v)", got, c.Snapshot)
	}
	for k := range c.Snapshot {
		switch k {
		case "summary", "starts_at", "ends_at", "location", "display_name":
		default:
			t.Fatalf("snapshot leaks field %q", k)
		}
	}
	if _, leaked := c.Snapshot["description"]; leaked {
		t.Fatal("snapshot must not expose descriptions")
	}

	// 外发通知账本：failed / uncertain 出现在「失败」问题里；planned / sent 不出现；他人不可见。
	insert := func(status, mode string) int64 {
		t.Helper()
		var id int64
		if err := v.pool.QueryRow(v.ctx, `INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,local_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode,status)
			VALUES(1,1,$1,$2,'\x01',sha256(gen_random_uuid()::text::bytea),true,false,'REQUEST',$3,$4) RETURNING id`, v.linkID, row.ID, mode, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	failedID, uncertainID := insert("failed", "client"), insert("uncertain", "server")
	insert("sent_server", "server")
	insert("planned", "client")
	issues, _, err := v.e.Issues(v.ctx, v.owner, "failed", v.linkID, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	byLedger := map[int64]Issue{}
	for _, is := range issues {
		if is.LedgerID != nil {
			byLedger[*is.LedgerID] = is
		}
	}
	if len(byLedger) != 2 {
		t.Fatalf("ledger issues = %+v", issues)
	}
	if f := byLedger[failedID]; f.Reason != "NOTIFY_FAILED" || f.NotifyMode != "client" || f.Kind != "failed" {
		t.Fatalf("failed ledger issue = %+v", f)
	}
	if u := byLedger[uncertainID]; u.Reason != "NOTIFY_UNCERTAIN" || u.NotifyMode != "server" {
		t.Fatalf("uncertain ledger issue = %+v", u)
	}
	counts, err := v.e.syncCounts(v.ctx, v.owner, []int64{v.linkID})
	if err != nil || counts[v.linkID].Failed < 2 {
		t.Fatalf("counts = %+v err=%v", counts[v.linkID], err)
	}
	// 他人（其他邮箱）既看不到也不能处理。
	other := synctypes.Owner{TenantID: 1, MailboxID: 2}
	if rest, _, _ := v.e.Issues(v.ctx, other, "failed", 0, "", 20); len(rest) != 0 {
		t.Fatalf("cross-mailbox ledger issues: %+v", rest)
	}
	if err := v.e.IssueAction(v.ctx, other, byLedger[failedID].ID, "dismiss"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-mailbox dismiss: %v", err)
	}
	// 只支持 dismiss / discard；转为 unknown 后不再出现。
	if err := v.e.IssueAction(v.ctx, v.owner, byLedger[failedID].ID, "retry"); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("retry on a ledger issue: %v", err)
	}
	if err := v.e.IssueAction(v.ctx, v.owner, byLedger[failedID].ID, "dismiss"); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := v.pool.QueryRow(v.ctx, `SELECT status FROM workspace.sync_notify_ledger WHERE id=$1`, failedID).Scan(&status); err != nil || status != "unknown" {
		t.Fatalf("dismissed ledger row status = %q err=%v", status, err)
	}
	if err := v.e.IssueAction(v.ctx, v.owner, byLedger[failedID].ID, "dismiss"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second dismiss: %v", err)
	}
}

// ---- A3：确认批量删除超过 200 项需要重新验证密码 ----

func TestConfirmNeedsReauthThreshold(t *testing.T) {
	v := newEnv(t, envOpts{})
	seed := func(n, from int) {
		t.Helper()
		if _, err := v.pool.Exec(v.ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,status,hold_reason)
			SELECT 1,1,$1,'calendar',$2+g,'delete',1,'held','MASS_DELETE' FROM generate_series(1,$3) g`, v.linkID, 900000+from, n); err != nil {
			t.Fatal(err)
		}
	}
	firstHeld := func() string {
		t.Helper()
		var id int64
		if err := v.pool.QueryRow(v.ctx, `SELECT min(id) FROM workspace.sync_outbox WHERE source_id=$1 AND status='held'`, v.linkID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("o%d", id)
	}
	seed(MassDeleteReauthThreshold, 0)
	need, err := v.e.ConfirmNeedsReauth(v.ctx, v.owner, firstHeld())
	if err != nil || need {
		t.Fatalf("exactly %d held deletes: need=%v err=%v", MassDeleteReauthThreshold, need, err)
	}
	seed(1, 5000)
	if need, err = v.e.ConfirmNeedsReauth(v.ctx, v.owner, firstHeld()); err != nil || !need {
		t.Fatalf("%d held deletes: need=%v err=%v", MassDeleteReauthThreshold+1, need, err)
	}
	// 他人、不存在、非 outbox 问题都不要求（动作本身会返回对应错误）。
	if need, _ = v.e.ConfirmNeedsReauth(v.ctx, synctypes.Owner{TenantID: 1, MailboxID: 2}, firstHeld()); need {
		t.Fatal("cross-mailbox issue must not report a reauth requirement")
	}
	for _, id := range []string{"", "o", "o0", "oabc", "c1", "l1", "o999999999"} {
		if need, err = v.e.ConfirmNeedsReauth(v.ctx, v.owner, id); err != nil || need {
			t.Fatalf("issue %q: need=%v err=%v", id, need, err)
		}
	}
}

// ---- A5 / A6：管理员链路带 sched_lock；熔断 / 死信诊断与重放 ----

func TestAdminLinksSchedLockAndDiagnostics(t *testing.T) {
	v := newEnv(t, envOpts{})
	links, err := v.e.AdminLinks(v.ctx, 1)
	if err != nil || len(links) != 1 || links[0].SchedLock != "" {
		t.Fatalf("links = %+v err=%v", links, err)
	}
	v.setLink(`sched_lock='DOUBLE_SEND_SUSPECTED'`)
	if links, err = v.e.AdminLinks(v.ctx, 1); err != nil || links[0].SchedLock != "DOUBLE_SEND_SUSPECTED" {
		t.Fatalf("sched_lock not reported: %+v err=%v", links, err)
	}

	// 熔断器：连续失败开路 → diagnostics 报告 open，且只含本租户链路对应的键。
	l, err := v.e.getLink(v.ctx, v.owner, v.linkID)
	if err != nil {
		t.Fatal(err)
	}
	key := l.breakerKey()
	for range 5 {
		v.e.breakers.Failure(key)
	}
	v.e.breakers.Failure("host:unrelated.example") // 其他租户 / 链路的键不得出现
	d, err := v.e.AdminDiagnostics(v.ctx, 1, "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Breakers) != 1 || d.Breakers[0].State != breaker.StateOpen.String() || d.Breakers[0].Links != 1 {
		t.Fatalf("breakers = %+v", d.Breakers)
	}
	if len(d.TrippedLinks) != 1 || d.TrippedLinks[0].SchedLock != "DOUBLE_SEND_SUSPECTED" {
		t.Fatalf("tripped links = %+v", d.TrippedLinks)
	}

	// 死信：一条可重放，一条涉及调度通知（confirm_ids 非空）不可重放。
	insertDead := func(local int64, confirm string) int64 {
		t.Helper()
		var id int64
		if err := v.pool.QueryRow(v.ctx, `INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,status,attempts,last_error_code,confirm_ids)
			VALUES(1,1,$1,'calendar',$2,'upsert',1,'dead',9,'UPSTREAM_5XX',`+confirm+`) RETURNING id`, v.linkID, local).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	plain, sched := insertDead(910001, `'{}'::bigint[]`), insertDead(910002, `ARRAY[42]::bigint[]`)
	if d, err = v.e.AdminDiagnostics(v.ctx, 1, "", 0, 50); err != nil || d.DeadLetterTotal != 2 || len(d.DeadLetters) != 2 {
		t.Fatalf("dead letters = %+v err=%v", d, err)
	}
	byID := map[int64]DeadLetter{}
	for _, x := range d.DeadLetters {
		byID[x.ID] = x
	}
	if p := byID[plain]; !p.Replayable || p.ErrorCode != "UPSTREAM_5XX" || p.Attempts != 9 || p.LinkID != v.linkID || p.Op != "upsert" {
		t.Fatalf("plain dead letter = %+v", p)
	}
	if byID[sched].Replayable {
		t.Fatal("a dead letter that carries a consumed confirmation must not be replayable")
	}
	// 分页：limit=1 → next_cursor。
	if page, _ := v.e.AdminDiagnostics(v.ctx, 1, "", 0, 1); len(page.DeadLetters) != 1 || page.NextCursor == 0 || page.DeadLetterTotal != 2 {
		t.Fatalf("page = %+v", page)
	}
	// 过滤与参数校验；其他租户什么也看不到。
	if _, err := v.e.AdminDiagnostics(v.ctx, 1, "a/b", 0, 10); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("bad plugin id: %v", err)
	}
	if other, _ := v.e.AdminDiagnostics(v.ctx, 2, "", 0, 50); len(other.DeadLetters) != 0 || len(other.Breakers) != 0 || other.DeadLetterTotal != 0 {
		t.Fatalf("tenant 2 sees %+v", other)
	}
	if _, err := v.e.AdminDiagnostics(v.ctx, 1, "no-such-plugin", 0, 10); err != nil {
		t.Fatal(err)
	}

	// 重放：仅限本租户、仅限 dead、且不含调度确认；写审计。
	if err := v.e.AdminReplayDeadLetter(v.ctx, 2, plain, 7); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant replay: %v", err)
	}
	if err := v.e.AdminReplayDeadLetter(v.ctx, 1, sched, 7); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("scheduling dead letter replay: %v", err)
	}
	if err := v.e.AdminReplayDeadLetter(v.ctx, 1, plain, 7); err != nil {
		t.Fatal(err)
	}
	var status string
	var attempts int
	if err := v.pool.QueryRow(v.ctx, `SELECT status, attempts FROM workspace.sync_outbox WHERE id=$1`, plain).Scan(&status, &attempts); err != nil || status != "pending" || attempts != 0 {
		t.Fatalf("replayed row = %s/%d err=%v", status, attempts, err)
	}
	if err := v.e.AdminReplayDeadLetter(v.ctx, 1, plain, 7); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("replaying a non-dead row: %v", err)
	}
	if !v.rec.hasAudit("sync.dead_letter.replayed") {
		t.Fatalf("missing replay audit: %v", v.rec.auditActions())
	}
}

// ---- B：撤销删除在同一事务里取消外发通知 ----

type cancelRecorder struct {
	NoopGate
	calls   [][]int64
	owner   synctypes.Owner
	failErr error
	inTx    bool
}

func (g *cancelRecorder) CancelNotifications(_ context.Context, tx pgx.Tx, owner synctypes.Owner, confirmIDs []int64) (int, error) {
	g.calls = append(g.calls, append([]int64(nil), confirmIDs...))
	g.owner = owner
	g.inTx = tx != nil
	if g.failErr != nil {
		return 0, g.failErr
	}
	return len(confirmIDs), nil
}

func TestUndoCancelsNotificationsInSameTransaction(t *testing.T) {
	gate := &cancelRecorder{}
	v := newEnv(t, envOpts{policy: "delete_grace_seconds=600", gate: gate})
	v.seedRemote("a.ics", v.ics("uid-a", "Keep Me"))
	v.runOK()
	row, _ := v.findLocal("Keep Me")
	v.memberDelete(row.ID)
	var outboxID int64
	if err := v.pool.QueryRow(v.ctx, `SELECT id FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID).Scan(&outboxID); err != nil {
		t.Fatal(err)
	}
	// 该删除带有一枚确认令牌（取消通知的计划挂在它上面）。
	if _, err := v.pool.Exec(v.ctx, `UPDATE workspace.sync_outbox SET confirm_ids=ARRAY[41,42]::bigint[] WHERE id=$1`, outboxID); err != nil {
		t.Fatal(err)
	}

	// 取消失败 → 整个撤销回滚：条目仍是已删除，出站项还在。
	gate.failErr = errors.New("ledger unavailable")
	if err := v.e.Undo(v.ctx, v.owner, outboxID); err == nil {
		t.Fatal("undo must fail when the notification cancel fails")
	}
	if v.outboxCount("") != 1 || v.liveSummaries()["Keep Me"] != 0 {
		t.Fatalf("failed cancel must roll the undo back (outbox=%d live=%v)", v.outboxCount(""), v.liveSummaries())
	}

	gate.failErr, gate.calls = nil, nil
	if err := v.e.Undo(v.ctx, v.owner, outboxID); err != nil {
		t.Fatal(err)
	}
	if len(gate.calls) != 1 || len(gate.calls[0]) != 2 || gate.calls[0][0] != 41 || gate.calls[0][1] != 42 {
		t.Fatalf("CancelNotifications calls = %v", gate.calls)
	}
	if gate.owner != v.owner || !gate.inTx {
		t.Fatalf("cancel must run inside the undo transaction for the owner: owner=%+v inTx=%v", gate.owner, gate.inTx)
	}
	if v.liveSummaries()["Keep Me"] != 1 || v.outboxCount("") != 0 {
		t.Fatal("undo must restore the row and drop the outbox row")
	}

	// 没有确认令牌的删除（无通知）不调用取消。
	gate.calls = nil
	v.memberDelete(row.ID)
	if err := v.pool.QueryRow(v.ctx, `SELECT id FROM workspace.sync_outbox WHERE source_id=$1`, v.linkID).Scan(&outboxID); err != nil {
		t.Fatal(err)
	}
	if err := v.e.Undo(v.ctx, v.owner, outboxID); err != nil {
		t.Fatal(err)
	}
	if len(gate.calls) != 0 {
		t.Fatalf("no confirmation ⇒ nothing to cancel, got %v", gate.calls)
	}
}
