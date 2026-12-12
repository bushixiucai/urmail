package sched

import (
	"fmt"
	"testing"
)

func (e *env) seedConfirmation(tag string, consumedAgo, expiresAgo string, plan string) int64 {
	e.t.Helper()
	var id int64
	consumed := "NULL"
	if consumedAgo != "" {
		consumed = "now() - interval '" + consumedAgo + "'"
	}
	e.scan(&id, fmt.Sprintf(`INSERT INTO workspace.sync_confirmations(tenant_id,mailbox_id,source_id,batch_id,token_hash,session_hash,op,event_uid,base_version,
			payload_digest,recipients_digest,recipient_count,sender_mode,significant,expires_at,consumed_at,notify_plan)
		VALUES($1,$2,$3,gen_random_uuid(),$4,'\x00','create',$5,1,'\x00','\x00',1,'client',true,now() - interval '%s',%s,$6::jsonb) RETURNING id`, expiresAgo, consumed),
		e.tenant, e.box, e.link, []byte(tag), tag, plan)
	return id
}

func (e *env) hasPlanSecrets(id int64) bool {
	e.t.Helper()
	return e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE id=$1 AND (notify_plan ? 'recipients' OR notify_plan ? 'cred')`, id) == 1
}

// 保留期：notify_plan 兜底擦除（带出站引用的保护 + 7 天硬上限）、令牌 30 天、账本 90 天、冲突区到期。
func TestRetainWipesPlansAndDeletesExpired(t *testing.T) {
	e := newEnv(t, "none")
	const plan = `{"mode":"client","recipients":["bob@ext.test"],"cred":"sealed"}`

	fresh := e.seedConfirmation("fresh", "", "0 seconds", plan)                      // 刚过期，宽限内
	stale := e.seedConfirmation("stale", "2 hours", "3 hours", plan)                 // 已消费 2 小时，无出站引用
	referenced := e.seedConfirmation("referenced", "2 hours", "3 hours", plan)       // 已消费 2 小时，但仍被出站项引用
	capped := e.seedConfirmation("capped", "8 days", "8 days 1 hour", plan)          // 超过 7 天硬上限（即使被引用）
	old := e.seedConfirmation("old", "31 days", "31 days 1 hour", `{"mode":"none"}`) // 30 天后整行删除

	// 出站项引用 referenced 与 capped。
	e.exec(`INSERT INTO workspace.sync_outbox(tenant_id,mailbox_id,source_id,kind,local_id,op_hint,local_version,status,confirm_ids)
		VALUES($1,$2,$3,'calendar',501,'upsert',1,'held',ARRAY[$4::bigint, $5::bigint])`, e.tenant, e.box, e.link, referenced, capped)

	// 账本：90 天保留。
	for _, ago := range []string{"1 day", "91 days"} {
		e.exec(fmt.Sprintf(`INSERT INTO workspace.sync_notify_ledger(tenant_id,mailbox_id,source_id,event_uid_hash,recipient_hash,is_external,is_cold,method,sender_mode,planned_at)
			VALUES($1,$2,$3,'\x01','\x02',true,true,'REQUEST','client',now() - interval '%s')`, ago), e.tenant, e.box, e.link)
	}
	// 冲突区：到期的删除，未到期的保留。
	for _, exp := range []string{"now() + interval '1 day'", "now() - interval '1 day'"} {
		e.exec(fmt.Sprintf(`INSERT INTO workspace.sync_conflicts(tenant_id,mailbox_id,source_id,kind,reason,loser,loser_snapshot,expires_at) VALUES($1,$2,$3,'calendar','lww_lost_local','local','{}',%s)`, exp), e.tenant, e.box, e.link)
	}

	res, err := Retain(e.ctx, e.platform)
	if err != nil {
		t.Fatal(err)
	}
	if !e.hasPlanSecrets(fresh) {
		t.Error("a plan inside the grace window was wiped")
	}
	if e.hasPlanSecrets(stale) {
		t.Error("an unreferenced, consumed plan still holds plaintext recipients")
	}
	if !e.hasPlanSecrets(referenced) {
		t.Error("a plan still referenced by an outbox row was wiped early")
	}
	if e.hasPlanSecrets(capped) {
		t.Error("the 7-day hard cap did not wipe a long-referenced plan")
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE id=$1`, old); n != 0 {
		t.Error("a 31-day-old confirmation survived")
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_confirmations WHERE id IN ($1,$2,$3,$4)`, fresh, stale, referenced, capped); n != 4 {
		t.Errorf("young confirmations were deleted: %d left", n)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_notify_ledger`); n != 1 {
		t.Errorf("ledger rows after retention = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM workspace.sync_conflicts`); n != 1 {
		t.Errorf("conflict rows after retention = %d, want 1", n)
	}
	if res.PlansWiped < 2 || res.Confirmations != 1 || res.Ledger != 1 || res.Conflicts != 1 {
		t.Errorf("result = %+v", res)
	}
	// 幂等：再跑一轮不再有改动。
	if res, err = Retain(e.ctx, e.platform); err != nil || res.Confirmations != 0 || res.Ledger != 0 || res.Conflicts != 0 {
		t.Errorf("second run = %+v err=%v", res, err)
	}
}
