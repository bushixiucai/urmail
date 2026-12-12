package sched

import (
	"errors"
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

func (m *mini) cancelPending() int {
	m.t.Helper()
	total := 0
	for _, r := range m.outbox() {
		tx, err := m.e.platform.Begin(m.e.ctx)
		if err != nil {
			m.t.Fatal(err)
		}
		n, err := m.e.svc.CancelNotifications(m.e.ctx, tx, synctypes.Owner{TenantID: m.e.tenant, MailboxID: m.e.box}, r.confirm)
		if err != nil {
			m.t.Fatal(err)
		}
		if err = tx.Commit(m.e.ctx); err != nil {
			m.t.Fatal(err)
		}
		total += n
	}
	return total
}

// 撤销窗口内撤销：账本转 cancelled、明文收件人被擦除、之后推送内容但不再发送；窗口过后（已发送）撤销不再有效。
func TestUndoWindowCancelsNotification(t *testing.T) {
	m := newMini(t, davfixture.SchedNone)
	id := m.createMeeting(bobRemote)
	if n := m.cancelPending(); n != 1 {
		t.Fatalf("取消数 %d", n)
	}
	if n := m.e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE notify_plan ? 'recipients'`); n != 0 {
		t.Fatalf("撤销后明文收件人应被擦除: %d", n)
	}
	m.drain()
	if got := len(m.sink.Sent()); got != 0 {
		t.Fatalf("撤销后不应发送: %d", got)
	}
	if st := m.ledgerStatuses(); st["cancelled"] != 1 || st["planned"] != 0 {
		t.Fatalf("ledger %v", st)
	}
	// 另一次变更正常发送；发送之后再撤销无效。
	if err := m.edit(id, "再改", bobRemote); err != nil {
		t.Fatal(err)
	}
	m.drain()
	if len(m.sink.Sent()) != 1 {
		t.Fatalf("sent=%d", len(m.sink.Sent()))
	}
	if n := m.cancelPending(); n != 0 {
		t.Fatalf("窗口过后撤销应为 0: %d", n)
	}
}

func (m *mini) failedLedger() (id, local int64) {
	m.e.scan(&id, `SELECT id FROM workspace.sync_notify_ledger WHERE status IN ('failed','uncertain') ORDER BY id LIMIT 1`)
	m.e.scan(&local, `SELECT local_id FROM workspace.sync_notify_ledger WHERE id = $1`, id)
	return
}

func TestClientSendFailureThenResendOnce(t *testing.T) {
	m := newMini(t, davfixture.SchedNone)
	m.sink.FailNext(1, errors.New("smtp down"))
	m.createMeeting(bobRemote)
	m.drain()
	if st := m.ledgerStatuses(); st["failed"] != 1 {
		t.Fatalf("应记 failed: %v", st)
	}
	if n := m.e.count(`SELECT count(*) FROM integration.outbox_events WHERE event_type='workspace.notification.sync.notify_failed'`); n != 1 {
		t.Fatalf("应通知成员发送失败: %d", n)
	}
	ledgerID, local := m.failedLedger()
	spec := ItemSpec{Op: OpResend, EventID: local, LedgerID: ledgerID}
	pr, _, err := m.e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatalf("resend: %v", err)
	}
	p := pr.Plans[0]
	if p.Sender.Kind != "mailbox" || p.RecipientCount != 1 || p.Class != ClassOrganizer {
		t.Fatalf("plan %+v", p)
	}
	if got := len(m.sink.Sent()); got != 1 {
		t.Fatalf("重发应恰好发出 1 封: %d", got)
	}
	if st := m.ledgerStatuses(); st["sent_client"] != 1 || st["failed"] != 0 {
		t.Fatalf("ledger %v", st)
	}
	m.check(nil)
	// 已成功的行不能再次重发。
	if _, err = m.e.svc.Preview(m.e.ctx, m.e.sess, []ItemSpec{spec}); code(err) != synctypes.CodeSyncScopeUnsupported {
		t.Fatalf("第二次重发: %v", err)
	}
}

func TestResendOnlyInClientMode(t *testing.T) {
	m := newMini(t, davfixture.SchedAuto)
	id := m.createMeeting(bobRemote)
	m.drain()
	m.e.exec(`UPDATE workspace.sync_notify_ledger SET status = 'failed' WHERE local_id = $1`, id)
	var ledgerID int64
	m.e.scan(&ledgerID, `SELECT id FROM workspace.sync_notify_ledger WHERE local_id = $1`, id)
	_, err := m.e.svc.Preview(m.e.ctx, m.e.sess, []ItemSpec{{Op: OpResend, EventID: id, LedgerID: ledgerID}})
	if code(err) != synctypes.CodeSyncSchedulingManaged {
		t.Fatalf("server 模式不允许由 urMail 重发: %v", err)
	}
}

// 不确定（DATA 可能已被接受）不会自动重发：推送重入也不会再发一封。
func TestUncertainIsNeverAutoResent(t *testing.T) {
	m := newMini(t, davfixture.SchedNone)
	m.sink.UncertainNext(1, nil)
	m.createMeeting(bobRemote)
	m.repeatAfter = true
	m.drain()
	if st := m.ledgerStatuses(); st["uncertain"] != 1 {
		t.Fatalf("ledger %v", st)
	}
	if got := len(m.sink.Sent()); got != 1 {
		t.Fatalf("不确定时邮件其实已发出，且不得再发: %d", got)
	}
	if n := m.e.count(`SELECT count(*) FROM integration.outbox_events WHERE event_type='workspace.notification.sync.notify_uncertain'`); n < 1 {
		t.Fatal("应提示成员核对已发送")
	}
}
