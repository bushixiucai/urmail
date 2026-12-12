package sched

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// seedLedger 往账本里塞 n 行（收件人哈希互不相同），planned_at = now - age。
func (e *env) seedLedger(n int, cold bool, age time.Duration, mailbox int64) {
	e.t.Helper()
	link := e.link
	if mailbox == e.other {
		link = e.otherLink()
	}
	for i := 0; i < n; i++ {
		h := sha256.Sum256([]byte(fmt.Sprintf("seed-%d-%d-%v-%d", i, time.Now().UnixNano(), cold, mailbox)))
		e.exec(`INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,local_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode,status,planned_at)
			VALUES($1,$2,$3,1,$4,$4,true,$5,'UPDATE','server','sent_server', now() - make_interval(secs => $6))`,
			e.tenant, mailbox, link, h[:], cold, age.Seconds())
	}
}

func (e *env) otherLink() int64 {
	var id int64
	if err := e.platform.QueryRow(e.ctx, `SELECT id FROM workspace.dav_sources WHERE mailbox_id = $1 LIMIT 1`, e.other).Scan(&id); err == nil {
		return id
	}
	return e.newLinkFor(e.other, e.otherCal, "server", nil)
}

func (e *env) policySet(col string, v int) {
	e.t.Helper()
	e.exec(`INSERT INTO workspace.sync_policy(tenant_id) VALUES($1) ON CONFLICT DO NOTHING`, e.tenant)
	e.exec(`UPDATE workspace.sync_policy SET `+col+` = $2 WHERE tenant_id = $1`, e.tenant, v)
}

func TestLimitsBurstDailyColdTenant(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("m1@sync.test", "bob@sync.test") // 内部地址：非冷
	spec := e.upd(id, v, "x", "bob@sync.test")

	// 10 分钟突发：已有 30 行 → 再加 1 位即超限。
	e.seedLedger(30, false, time.Minute, e.box)
	_, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if code(err) != synctypes.CodeSyncNotifyRateLimited {
		t.Fatalf("burst: %v", err)
	}
	if se := func() *Error {
		target := &Error{}
		_ = errors.As(err, &target)
		return target
	}(); se.RetryAfter < time.Second || se.Details["reason"] != "burst" {
		t.Fatalf("burst detail: %+v", se)
	}
	// 清空后改测每邮箱日限额（把阈值调小）。
	e.exec(`DELETE FROM workspace.sync_notify_ledger`)
	e.policySet("notify_daily_recipients_mailbox", 5)
	e.seedLedger(5, false, 2*time.Hour, e.box)
	_, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	var se *Error
	if !errors.As(err, &se) || se.Code != synctypes.CodeSyncNotifyRateLimited || se.Details["reason"] != "daily_mailbox" {
		t.Fatalf("daily: %v", err)
	}
	// 租户日限额。
	e.exec(`DELETE FROM workspace.sync_notify_ledger`)
	e.policySet("notify_daily_recipients_mailbox", 100)
	e.policySet("notify_daily_recipients_tenant", 3)
	e.seedLedger(3, false, 2*time.Hour, e.other)
	_, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	se = nil
	if !errors.As(err, &se) || se.Code != synctypes.CodeSyncNotifyRateLimited || se.Details["reason"] != "daily_tenant" {
		t.Fatalf("tenant: %v", err)
	}
	// 冷收件人日限额：外部且从未联系过。
	e.exec(`DELETE FROM workspace.sync_notify_ledger`)
	e.policySet("notify_daily_recipients_tenant", 2000)
	e.policySet("notify_cold_recipients_daily", 2)
	e.seedLedger(2, true, 2*time.Hour, e.box)
	cold := e.upd(id, v, "x", "cold@ext.test")
	_, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{cold})
	se = nil
	if !errors.As(err, &se) || se.Code != synctypes.CodeSyncNotifyRateLimited || se.Details["reason"] != "cold" {
		t.Fatalf("cold: %v", err)
	}
	// 已被联系过的外部地址不算冷（90 天内账本里出现过）。
	e.exec(`DELETE FROM workspace.sync_notify_ledger`)
	e.exec(`INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,local_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode,status,planned_at)
		VALUES($1,$2,$3,1,$4,$4,true,true,'UPDATE','server','sent_server', now() - interval '30 days')`,
		e.tenant, e.box, e.link, hashBytes(e.svc, "cold@ext.test"))
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{cold})
	if err != nil {
		t.Fatalf("warm external: %v", err)
	}
	if pr.Plans[0].Recipients[0].Cold {
		t.Fatal("90 天内联系过的外部地址不应是冷收件人")
	}
}

func hashBytes(s *Service, addr string) []byte {
	h := s.hash(addr)
	return h[:]
}

func TestBreakerLocksLinkAndAdminUnlock(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("b1@sync.test", "bob@sync.test")
	spec := e.upd(id, v, "x", "bob@sync.test")
	pr, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	if err != nil {
		t.Fatal(err)
	}
	e.skipDwell()
	// 预览之后一小时内账本涌入 199 行：落地时 199+1 ≥ 200 → 熔断，链路被锁，整笔回滚。
	e.seedLedger(199, false, 30*time.Minute, e.box)
	if _, err = e.svc.Apply(e.ctx, e.sess, pr.Confirm.Token, fullAck(pr), []ItemSpec{spec}, RecordExtra{}); code(err) != synctypes.CodeSyncSchedulingLocked {
		t.Fatalf("breaker: %v", err)
	}
	if got := e.count(`SELECT count(*) FROM workspace.dav_sources WHERE id=$1 AND sched_lock='NOTIFY_BREAKER'`, e.link); got != 1 {
		t.Fatal("链路未被熔断锁定")
	}
	if e.version(id) != v {
		t.Fatal("熔断时写入必须回滚")
	}
	if e.count(`SELECT count(*) FROM audit_logs WHERE action='sync.scheduling.locked'`) != 1 {
		t.Fatal("缺少锁定审计")
	}
	if e.count(`SELECT count(*) FROM integration.outbox_events WHERE event_type='workspace.notification.sync.scheduling_locked'`) != 1 {
		t.Fatal("缺少成员通知")
	}
	// 锁定后任何编辑（含新预览）都被拒；DB 守卫同样拒绝。
	if _, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec}); code(err) != synctypes.CodeSyncSchedulingLocked {
		t.Fatalf("locked preview: %v", err)
	}
	// 管理员解锁后恢复。
	ok, err := e.svc.UnlockScheduling(e.ctx, e.tenant, e.link, 0)
	if err != nil || !ok {
		t.Fatalf("unlock: %v %v", ok, err)
	}
	e.exec(`DELETE FROM workspace.sync_notify_ledger`)
	if _, err = e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec}); err != nil {
		t.Fatalf("after unlock: %v", err)
	}
}

func TestPreviewRateAndConfirmCooldown(t *testing.T) {
	e := newEnv(t, "server")
	id, v := e.organizerEvent("r1@sync.test", "bob@sync.test")
	spec := e.upd(id, v, "x", "bob@sync.test")
	for i := 0; i < PreviewPerHour; i++ {
		if _, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec}); err != nil {
			t.Fatalf("preview %d: %v", i, err)
		}
	}
	_, err := e.svc.Preview(e.ctx, e.sess, []ItemSpec{spec})
	var se *Error
	if !errors.As(err, &se) || se.Code != synctypes.CodeSyncNotifyRateLimited || se.Details["reason"] != "preview_rate" {
		t.Fatalf("preview rate: %v", err)
	}

	// 确认疲劳：2 分钟内已有 5 次确认 → 进入 30 秒冷却。
	e2 := newEnv(t, "server")
	id2, v2 := e2.organizerEvent("r2@sync.test", "bob@sync.test")
	spec2 := e2.upd(id2, v2, "x", "bob@sync.test")
	for i := 0; i < cooldownThreshold; i++ {
		e2.exec(`INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,scope,event_uid,base_version,
			payload_digest,recipients_digest,recipient_count,sender_mode,significant,earliest_consume_at,expires_at,consumed_at,consumed_txid)
			VALUES($1,$2,$3,gen_random_uuid(),$4,$5,'update','all','x',1,'\x00','\x00',1,'server',false,now(),now()+interval '1 minute',now(),1)`,
			e2.tenant, e2.box, e2.link, []byte(fmt.Sprintf("tok%d", i)), []byte("s"))
	}
	_, err = e2.svc.Preview(e2.ctx, e2.sess, []ItemSpec{spec2})
	se = nil
	if !errors.As(err, &se) || se.Code != synctypes.CodeSyncNotifyRateLimited || se.Details["reason"] != "cooldown" {
		t.Fatalf("cooldown: %v", err)
	}
}
