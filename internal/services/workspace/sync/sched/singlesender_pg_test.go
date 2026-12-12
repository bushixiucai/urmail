package sched

import (
	"testing"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
	"github.com/bushixiucai/urmail/internal/testsupport/davfixture"
)

const bobRemote = "bob@remote.example"

// createMeeting 经完整确认流程创建一个带外部参会人的会议，返回本地事件 ID。
func (m *mini) createMeeting(attendees ...string) int64 {
	m.t.Helper()
	spec := ItemSpec{Op: OpCreate, CalendarID: m.e.cal, Event: ev("会议", attendees...)}
	_, res, err := m.e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		m.t.Fatalf("create: %v", err)
	}
	return res.Units[0].Row.ID
}

func (m *mini) edit(id int64, summary string, attendees ...string) error {
	m.t.Helper()
	_, _, err := m.e.previewAndApply([]ItemSpec{m.e.upd(id, m.e.version(id), summary, attendees...)})
	return err
}

func (m *mini) remove(id int64) error {
	m.t.Helper()
	_, _, err := m.e.previewAndApply([]ItemSpec{{Op: OpDelete, EventID: id, Version: m.e.version(id)}})
	return err
}

// TestSingleSenderMatrix 是 TF 四模式矩阵：auto / silent / none / liar × 创建 / 修改 / 删除。
// 不变量：同一变更每位收件人 iTIP + iMIP 总数 ∈ {0,1}；server 能发时 urMail 不发。
func TestSingleSenderMatrix(t *testing.T) {
	cases := []struct {
		mode       davfixture.SchedMode
		wantServer int // 夹具 iTIP 条数（创建 + 修改 + 删除）
		wantClient int // urMail iMIP 条数
		ledger     string
		locked     string
	}{
		{davfixture.SchedAuto, 3, 0, "sent_server", ""},
		{davfixture.SchedSilent, 3, 0, "unknown", ""}, // 声明调度但不写 SCHEDULE-STATUS：无证据
		{davfixture.SchedNone, 0, 3, "sent_client", ""},
		{davfixture.SchedLiar, 1, 0, "sent_server", "DOUBLE_SEND_SUSPECTED"}, // 第一条读回就暴露：server 已发，urMail 不发并锁链路
	}
	for _, tc := range cases {
		t.Run(tc.mode.String(), func(t *testing.T) {
			m := newMini(t, tc.mode)
			id := m.createMeeting(bobRemote)
			m.drain()
			if tc.locked == "" {
				if err := m.edit(id, "会议改", bobRemote); err != nil {
					t.Fatal(err)
				}
				m.drain()
				if err := m.remove(id); err != nil {
					t.Fatal(err)
				}
				m.drain()
			} else if got := m.e.count(`SELECT count(*) FROM workspace.dav_sources WHERE id=$1 AND sched_lock=$2`, m.e.link, tc.locked); got != 1 {
				t.Fatalf("链路应被锁为 %s", tc.locked)
			}
			if len(m.holds) != 0 {
				t.Fatalf("意外保留: %v", m.holds)
			}
			if got := len(m.fx.ITIPLog()); got != tc.wantServer {
				t.Fatalf("server iTIP=%d want %d: %+v", got, tc.wantServer, m.fx.ITIPLog())
			}
			if got := len(m.sink.Sent()); got != tc.wantClient {
				t.Fatalf("urMail iMIP=%d want %d", got, tc.wantClient)
			}
			m.check([]davfixture.ExpectedChange{{UID: m.uidOf(id), Method: "REQUEST", Recipients: []string{bobRemote}, Want: davfixture.ExpectOnce, Sequence: 0}})
			st := m.ledgerStatuses()
			if tc.ledger != "" && st[tc.ledger] == 0 {
				t.Fatalf("账本应含 %s: %v", tc.ledger, st)
			}
			if st["planned"] != 0 {
				t.Fatalf("不应遗留 planned: %v", st)
			}
			// 明文收件人与凭据在发送完成后必须擦除。
			if n := m.e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE notify_plan ? 'recipients' OR notify_plan ? 'cred'`); n != 0 {
				t.Fatalf("明文收件人未擦除: %d", n)
			}
		})
	}
}

func (m *mini) uidOf(id int64) string {
	var uid string
	m.e.scan(&uid, `SELECT uid FROM mailbox_events WHERE id = $1`, id)
	return uid
}

// 连续三次 server 没有证据 ⇒ sched_unverified，之后的编辑需要 unverified 显式确认。
func TestSilentServerBecomesUnverified(t *testing.T) {
	m := newMini(t, davfixture.SchedSilent)
	id := m.createMeeting(bobRemote)
	m.drain()
	for i := 0; i < 2; i++ {
		if err := m.edit(id, "改"+itoa(int64(i)), bobRemote); err != nil {
			t.Fatal(err)
		}
		m.drain()
	}
	if got := m.e.count(`SELECT count(*) FROM workspace.dav_sources WHERE id=$1 AND sched_unverified`, m.e.link); got != 1 {
		t.Fatal("三次无证据后应标记 unverified")
	}
	spec := m.e.upd(id, m.e.version(id), "再改", bobRemote)
	pr, err := m.e.svc.Preview(m.e.ctx, m.e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range pr.Plans[0].RequiredAck {
		found = found || a == AckUnverified
	}
	if !found {
		t.Fatalf("应要求 unverified 确认: %v", pr.Plans[0].RequiredAck)
	}
	m.e.skipDwell()
	ack := fullAck(pr)
	ack.Flags = withoutFlag(ack.Flags, AckUnverified)
	if _, err = m.e.svc.Apply(m.e.ctx, m.e.sess, pr.Confirm.Token, ack, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmAckNeeded {
		t.Fatalf("缺 unverified: %v", err)
	}
}

func withoutFlag(in []string, f string) []string {
	var out []string
	for _, x := range in {
		if x != f {
			out = append(out, x)
		}
	}
	return out
}

// none 模式（上游不调度、urMail 也没有发送能力）：没有人通知，必须显式确认 no_notification，账本记 unknown。
func TestNobodyNotifiesNeedsExplicitAck(t *testing.T) {
	m := newMini(t, davfixture.SchedNone)
	m.e.svc.Sender = nil
	spec := ItemSpec{Op: OpCreate, CalendarID: m.e.cal, Event: ev("会议", bobRemote)}
	pr, err := m.e.svc.Preview(m.e.ctx, m.e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	p := pr.Plans[0]
	if p.Sender.Kind != "nobody" || !hasFlag(p.RequiredAck, AckNoNotification) {
		t.Fatalf("plan %+v", p)
	}
	m.e.skipDwell()
	ack := fullAck(pr)
	ack.Flags = withoutFlag(ack.Flags, AckNoNotification)
	if _, err = m.e.svc.Apply(m.e.ctx, m.e.sess, pr.Confirm.Token, ack, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmAckNeeded {
		t.Fatalf("no_notification: %v", err)
	}
	if _, err = m.e.svc.Apply(m.e.ctx, m.e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{}); err != nil {
		t.Fatal(err)
	}
	m.drain()
	m.check([]davfixture.ExpectedChange{{UID: m.uidOf(m.outboxLocal()), Method: "REQUEST", Recipients: []string{bobRemote}, Want: davfixture.ExpectNone}})
	if st := m.ledgerStatuses(); st["unknown"] != 1 {
		t.Fatalf("ledger %v", st)
	}
}

func (m *mini) outboxLocal() int64 {
	var id int64
	m.e.scan(&id, `SELECT id FROM mailbox_events ORDER BY id DESC LIMIT 1`)
	return id
}

func hasFlag(l []string, f string) bool {
	for _, x := range l {
		if x == f {
			return true
		}
	}
	return false
}
