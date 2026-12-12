package sched

import (
	"context"
	"fmt"

	"github.com/bushixiucai/urmail/internal/db"
)

// 保留期（设计 §14.5）：确认令牌在消费 / 过期后保留 30 天，外发账本 90 天，冲突区行 30 天（由 expires_at 表达）。
// 另有一道兜底：notify_plan 里暂存的明文收件人与已加密的发信凭据，除了发送 / 取消 / 撤销后的即时擦除（wipePlan /
// CancelNotifications）之外，到期仍未擦除的（异常路径、进程中断、窗口内未被消费等）由本任务统一擦除。
const (
	// planGrace 是计划擦除的宽限：令牌消费 / 过期之后这么久，若已没有出站项引用它，就擦除明文收件人与凭据。
	// 宽限覆盖通知宽限窗口（≤ 15 分钟）与一次重试周期，避免擦掉仍在等待发送的计划。
	planGrace = "1 hour"
	// planHardCap 是无条件擦除的上限：即使出站项仍引用（例如长期 held / dead），超过它也不再保留明文收件人。
	planHardCap = "7 days"

	confirmationRetention = "30 days"
	ledgerRetention       = "90 days"

	retentionBatch = 1000
	// retentionMaxBatches 限制单次运行每类最多处理的批数，避免一次占用连接过久；剩余留给下一轮。
	retentionMaxBatches = 20
)

// RetentionResult 是一次清理运行的计数（不含任何地址或内容）。
type RetentionResult struct {
	PlansWiped    int64
	Confirmations int64
	Ledger        int64
	Conflicts     int64
}

// Retain 执行一轮调度相关表的保留期清理。pool 必须是平台池（跨租户、绕过 RLS）；多实例并发运行是安全的
// （全部是幂等的有界批量语句）。返回各类处理的行数；第一个错误即返回（已处理的批不回滚）。
func Retain(ctx context.Context, pool *db.Pool) (RetentionResult, error) {
	var res RetentionResult
	if pool == nil || pool.Pool == nil {
		return res, nil
	}
	steps := []struct {
		name string
		sql  string
		dst  *int64
	}{
		// ① notify_plan 兜底擦除：已消费 / 已过期的令牌，且（没有出站项引用 或 超过硬上限）。
		{"wipe notify plans", `
			WITH due AS (
				SELECT c.id FROM workspace.sync_confirmations c
				 WHERE c.notify_plan IS NOT NULL
				   AND (c.notify_plan ? 'recipients' OR c.notify_plan ? 'cred')
				   AND COALESCE(c.consumed_at, c.expires_at) < now() - interval '` + planGrace + `'
				   AND (COALESCE(c.consumed_at, c.expires_at) < now() - interval '` + planHardCap + `'
				        OR NOT EXISTS (SELECT 1 FROM workspace.sync_outbox o
				                        WHERE o.tenant_id = c.tenant_id AND o.source_id = c.source_id AND c.id = ANY(o.confirm_ids)))
				 ORDER BY c.id LIMIT $1)
			UPDATE workspace.sync_confirmations c SET notify_plan = c.notify_plan - 'recipients' - 'cred'
			  FROM due WHERE c.id = due.id`, &res.PlansWiped},
		// ② 确认令牌：消费 / 过期后 30 天。
		{"delete confirmations", `
			DELETE FROM workspace.sync_confirmations WHERE id IN (
				SELECT id FROM workspace.sync_confirmations
				 WHERE COALESCE(consumed_at, expires_at) < now() - interval '` + confirmationRetention + `'
				 ORDER BY id LIMIT $1)`, &res.Confirmations},
		// ③ 外发账本：90 天（冷收件人判定窗口；只含哈希）。
		{"delete notify ledger", `
			DELETE FROM workspace.sync_notify_ledger WHERE id IN (
				SELECT id FROM workspace.sync_notify_ledger
				 WHERE planned_at < now() - interval '` + ledgerRetention + `'
				 ORDER BY id LIMIT $1)`, &res.Ledger},
		// ④ 冲突区：到期（默认 detected_at + 30 天）或已处理满 30 天。
		{"delete conflicts", `
			DELETE FROM workspace.sync_conflicts WHERE id IN (
				SELECT id FROM workspace.sync_conflicts
				 WHERE expires_at < now() OR (resolved_at IS NOT NULL AND resolved_at < now() - interval '30 days')
				 ORDER BY id LIMIT $1)`, &res.Conflicts},
	}
	for _, st := range steps {
		for range retentionMaxBatches {
			tag, err := pool.Exec(ctx, st.sql, retentionBatch)
			if err != nil {
				return res, fmt.Errorf("sync retention: %s: %w", st.name, err)
			}
			n := tag.RowsAffected()
			*st.dst += n
			if n < retentionBatch {
				break
			}
		}
	}
	return res, nil
}
