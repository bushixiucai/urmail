package sched

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// organizerEvent 种一个「我是组织者、邀请 bob（外部）」的事件。
func (e *env) organizerEvent(uid string, attendees ...string) (id, version int64) {
	e.t.Helper()
	raw := `["` + strings.Join(attendees, `","`) + `"]`
	id = e.seed(uid, e.addr, raw, "")
	return id, e.version(id)
}

func (e *env) upd(id, version int64, summary string, attendees ...string) ItemSpec {
	return ItemSpec{Op: OpUpdate, EventID: id, Version: version, Event: ev(summary, attendees...)}
}

func TestOrganizerEditNeedsTokenServerAndDB(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("u1@sync.test", "bob@ext.test")
	spec := e.upd(id, v, "改标题", "bob@ext.test")

	// 服务端：无令牌 → 428。
	if _, err := e.svc.Apply(e.ctx, e.sess, "", Ack{}, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmRequired {
		t.Fatalf("无令牌: %v", err)
	}
	// DB 守卫：绕过服务层直接 SQL 也被拒（sync_confirm_required）。
	_, err := e.platform.Exec(e.ctx, `UPDATE mailbox_events SET summary = 'raw' WHERE id = $1`, id)
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.ConstraintName != synctypes.ConstraintSyncConfirmRequired {
		t.Fatalf("raw SQL 应被守卫拒绝: %v", err)
	}
	// 完整流程成功；账本 / 出站计划写入。
	pr, res, err := e.previewAndApply([]ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Confirm == nil || !pr.Plans[0].Required || pr.Plans[0].Class != ClassOrganizer || pr.Plans[0].Sender.Kind != "source" {
		t.Fatalf("plan: %+v", pr.Plans[0])
	}
	if len(res.Units) != 1 || res.Units[0].Notification == nil || res.Units[0].Notification.Status != "scheduled" {
		t.Fatalf("res: %+v", res.Units)
	}
	if e.version(id) != v+1 {
		t.Fatal("版本未递增")
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_notify_ledger WHERE tenant_id=$1 AND status='planned'`, e.tenant); n != 1 {
		t.Fatalf("账本 planned=%d", n)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_outbox WHERE local_id=$1 AND cardinality(confirm_ids) = 1`, id); n != 1 {
		t.Fatalf("outbox confirm_ids 未写入")
	}
}

func TestTokenOneTimeAndBinding(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("u2@sync.test", "bob@ext.test")
	spec := e.upd(id, v, "A", "bob@ext.test")
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	tok := pr.Confirm.Token
	ack := fullAck(pr)

	// 最短停留：立刻消费 → 425。
	if _, err = e.svc.Apply(e.ctx, e.sess, tok, ack, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmTooEarly {
		t.Fatalf("too early: %v", err)
	}
	e.skipDwell()
	// 载荷被篡改（标题不同）→ stale，令牌不被烧掉。
	tampered := e.upd(id, v, "B", "bob@ext.test")
	if _, err = e.svc.Apply(e.ctx, e.sess, tok, ack, []ItemSpec{tampered}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmStale {
		t.Fatalf("tamper: %v", err)
	}
	// 收件人名单被篡改（多加一位）→ stale。
	more := e.upd(id, v, "A", "bob@ext.test", "eve@ext.test")
	if _, err = e.svc.Apply(e.ctx, e.sess, tok, ack, []ItemSpec{more}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmStale {
		t.Fatalf("recipients: %v", err)
	}
	// 跨会话 → stale。
	other := e.sess
	other.TokenHash = "session-two"
	if _, err = e.svc.Apply(e.ctx, other, tok, ack, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmStale {
		t.Fatalf("session: %v", err)
	}
	// 缺少显式确认项 → 422 且不烧令牌。
	if _, err = e.svc.Apply(e.ctx, e.sess, tok, Ack{}, []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmAckNeeded {
		t.Fatalf("ack: %v", err)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE consumed_at IS NOT NULL`); n != 0 {
		t.Fatalf("失败路径烧掉了令牌: %d", n)
	}
	// 正常落地；重放 → used（事件版本已变，但令牌行优先给出 used 之前先 stale——用同版本比较）。
	if _, err = e.svc.Apply(e.ctx, e.sess, tok, ack, []ItemSpec{spec}, RecordExtra{}); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Apply(e.ctx, e.sess, tok, ack, []ItemSpec{spec}, RecordExtra{})
	if c := code(err); c != "EVENT_CONFLICT" && c != synctypes.CodeSyncConfirmUsed {
		t.Fatalf("replay: %v", err)
	}
}

func TestTokenExpiryAndStaleVersion(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("u3@sync.test", "bob@ext.test")
	spec := e.upd(id, v, "A", "bob@ext.test")
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	e.skipDwell()
	e.exec(`UPDATE workspace.sync_confirmations SET expires_at = now() - interval '1 second'`)
	if _, err = e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncConfirmExpired {
		t.Fatalf("expired: %v", err)
	}
	// 事件版本变化（并发编辑）→ 冲突。
	pr, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	e.skipDwell()
	e.exec(`UPDATE mailbox_events SET reminders = '[10]'::jsonb, version = version + 1 WHERE id = $1`, id)
	if _, err = e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{}); code(err) != "EVENT_CONFLICT" {
		t.Fatalf("stale version: %v", err)
	}
}

func TestConcurrentConsumeOnlyOneWins(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("u4@sync.test", "bob@ext.test")
	spec := e.upd(id, v, "A", "bob@ext.test")
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	e.skipDwell()
	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{})
		}()
	}
	wg.Wait()
	ok := 0
	for _, r := range results {
		if r == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("并发消费成功数=%d，应为 1: %v", ok, results)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_notify_ledger`); n != 1 {
		t.Fatalf("账本行数=%d", n)
	}
}

func TestReminderOnlyEditNeedsNoToken(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("u5@sync.test", "bob@ext.test")
	s := e.upd(id, v, "S", "bob@ext.test")
	s.Event.ReminderMinutes = []int{15}
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{s})
	if err != nil {
		t.Fatal(err)
	}
	if pr.Confirm != nil || pr.Plans[0].Required {
		t.Fatalf("仅提醒变化不应需要确认: %+v", pr.Plans[0])
	}
	if _, err = e.svc.Apply(e.ctx, e.sess, "", Ack{}, []ItemSpec{s}, RecordExtra{}); err != nil {
		t.Fatal(err)
	}
}
