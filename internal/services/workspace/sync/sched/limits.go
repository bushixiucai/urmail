package sched

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

// usage 是滚动窗口内已计入的收件人数（账本 planned_at 窗口；cancelled 与「无人发送」的 unknown 不计）。
type usage struct {
	Mailbox24h, Tenant24h, Cold24h, Burst10m, Hour int
}

const countedStatuses = `status NOT IN ('cancelled', 'unknown')`

func (s *Service) usage(ctx context.Context, tx pgx.Tx, sess Session) (usage, error) {
	var u usage
	err := tx.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE mailbox_id = $2 AND planned_at > now() - interval '24 hours'),
		count(*) FILTER (WHERE planned_at > now() - interval '24 hours'),
		count(*) FILTER (WHERE mailbox_id = $2 AND is_cold AND planned_at > now() - interval '24 hours'),
		count(*) FILTER (WHERE mailbox_id = $2 AND planned_at > now() - interval '10 minutes'),
		count(*) FILTER (WHERE mailbox_id = $2 AND planned_at > now() - interval '1 hour')
		FROM workspace.sync_notify_ledger
		WHERE tenant_id = $1 AND planned_at > now() - interval '24 hours' AND `+countedStatuses, sess.TenantID, sess.MailboxID).
		Scan(&u.Mailbox24h, &u.Tenant24h, &u.Cold24h, &u.Burst10m, &u.Hour)
	return u, err
}

// retryAfter 返回某个窗口最早一行过期所需的等待时间（至少 1 秒）。
func (s *Service) retryAfter(ctx context.Context, tx pgx.Tx, sess Session, window string, tenantWide, coldOnly bool) time.Duration {
	q := `SELECT coalesce(extract(epoch FROM (min(planned_at) + $3::interval - now())), 1)
		FROM workspace.sync_notify_ledger WHERE tenant_id = $1 AND ` + countedStatuses + ` AND planned_at > now() - $3::interval`
	if !tenantWide {
		q += ` AND mailbox_id = $2`
	} else {
		q += ` AND $2::bigint IS NOT NULL`
	}
	if coldOnly {
		q += ` AND is_cold`
	}
	var secs float64
	if err := tx.QueryRow(ctx, q, sess.TenantID, sess.MailboxID, window).Scan(&secs); err != nil || secs < 1 {
		secs = 1
	}
	return time.Duration(secs * float64(time.Second))
}

func rateLimited(reason string, retry time.Duration) *Error {
	e := errWith(synctypes.CodeSyncNotifyRateLimited, "reason", reason)
	e.RetryAfter = retry
	if e.RetryAfter < time.Second {
		e.RetryAfter = time.Second
	}
	return e
}

// effectiveLoad 统计一批评估里会真正发出消息（server / client）的收件人行数与冷收件人数。
func effectiveLoad(evs []*evaluation) (rows, cold int) {
	for _, e := range evs {
		if !e.required || e.mode == ModeNone {
			continue
		}
		rows += len(e.recipients)
		cold += e.coldCount
	}
	return rows, cold
}

// limitsCheck 复核限额（预览与消费各一次；final=true 时命中熔断会把链路锁定）。
// 返回限额剩余与「命中熔断预警线」标志。
func (s *Service) limitsCheck(ctx context.Context, tx pgx.Tx, sess Session, link *Link, evs []*evaluation, final bool) (LimitsView, bool, error) {
	if len(evs) == 0 {
		return LimitsView{}, false, nil
	}
	pol := evs[0].policy
	u, err := s.usage(ctx, tx, sess)
	if err != nil {
		return LimitsView{}, false, wrapInternal(err)
	}
	rows, cold := effectiveLoad(evs)
	view := LimitsView{
		DailyRemaining: max0(min2(pol.NotifyDailyRecipientsMailbox-u.Mailbox24h, pol.NotifyDailyRecipientsTenant-u.Tenant24h)),
		ColdRemaining:  max0(pol.NotifyColdRecipientsDaily - u.Cold24h),
	}
	if rows == 0 {
		return view, false, nil
	}
	if pol.NotifyBreakerRecipients1h > 0 && u.Hour+rows >= pol.NotifyBreakerRecipients1h {
		if final && link != nil {
			s.tripBreaker(ctx, sess, link.ID)
			e := errWith(synctypes.CodeSyncSchedulingLocked, "reason", SchedLockBreaker)
			return view, false, e
		}
		s.obs().Limited("breaker")
		return view, false, rateLimited("breaker", s.retryAfter(ctx, tx, sess, "1 hour", false, false))
	}
	switch {
	case u.Burst10m+rows > pol.NotifyBurstRecipients10m:
		s.obs().Limited("burst")
		return view, false, rateLimited("burst", s.retryAfter(ctx, tx, sess, "10 minutes", false, false))
	case u.Mailbox24h+rows > pol.NotifyDailyRecipientsMailbox:
		s.obs().Limited("daily_mailbox")
		return view, false, rateLimited("daily_mailbox", s.retryAfter(ctx, tx, sess, "24 hours", false, false))
	case u.Tenant24h+rows > pol.NotifyDailyRecipientsTenant:
		s.obs().Limited("daily_tenant")
		return view, false, rateLimited("daily_tenant", s.retryAfter(ctx, tx, sess, "24 hours", true, false))
	case cold > 0 && u.Cold24h+cold > pol.NotifyColdRecipientsDaily:
		s.obs().Limited("cold")
		return view, false, rateLimited("cold", s.retryAfter(ctx, tx, sess, "24 hours", false, true))
	}
	warn := pol.NotifyBreakerRecipients1h > 0 && u.Hour+rows >= pol.NotifyBreakerRecipients1h/2
	return view, warn, nil
}

func max0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func min2(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// previewRate 是每邮箱每小时预览签发上限（§15.2.8）；cooldown 是确认疲劳对策：2 分钟内 ≥5 次确认 → 30 秒冷却。
func (s *Service) previewRate(ctx context.Context, tx pgx.Tx, sess Session) error {
	var n int
	var oldest *time.Time
	if err := tx.QueryRow(ctx, `SELECT count(DISTINCT batch_id), min(issued_at) FROM workspace.sync_confirmations
		WHERE tenant_id = $1 AND mailbox_id = $2 AND issued_at > now() - interval '1 hour'`, sess.TenantID, sess.MailboxID).Scan(&n, &oldest); err != nil {
		return wrapInternal(err)
	}
	if n >= PreviewPerHour {
		wait := time.Hour
		if oldest != nil {
			wait = time.Until(oldest.Add(time.Hour))
		}
		s.obs().Limited("preview_rate")
		return rateLimited("preview_rate", wait)
	}
	return s.cooldown(ctx, tx, sess)
}

func (s *Service) cooldown(ctx context.Context, tx pgx.Tx, sess Session) error {
	var n int
	var latest *time.Time
	if err := tx.QueryRow(ctx, `SELECT count(DISTINCT batch_id), max(consumed_at) FROM workspace.sync_confirmations
		WHERE tenant_id = $1 AND mailbox_id = $2 AND consumed_at > now() - interval '2 minutes'`, sess.TenantID, sess.MailboxID).Scan(&n, &latest); err != nil {
		return wrapInternal(err)
	}
	if n >= cooldownThreshold && latest != nil {
		if wait := time.Until(latest.Add(30 * time.Second)); wait > 0 {
			s.obs().Limited("cooldown")
			return rateLimited("cooldown", wait)
		}
	}
	return nil
}

// tripBreaker 把链路锁为 NOTIFY_BREAKER。独立事务：调用方的事务会因 423 回滚，锁定不能随之丢失。
func (s *Service) tripBreaker(ctx context.Context, sess Session, linkID int64) {
	_ = s.lockLink(ctx, sess.TenantID, sess.MailboxID, linkID, SchedLockBreaker)
}

// lockLink 把链路的调度锁置为 reason（已有锁不覆盖），并写审计与成员通知。不含任何地址 / 内容。
func (s *Service) lockLink(ctx context.Context, tenantID, mailboxID, linkID int64, reason string) error {
	tx, err := s.Pool.MailboxTx(ctx, tenantID, mailboxID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `UPDATE workspace.dav_sources SET sched_lock = $4
		WHERE id = $1 AND tenant_id = $2 AND mailbox_id = $3 AND sched_lock = ''`, linkID, tenantID, mailboxID, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		s.audit(ctx, tx, tenantID, "sync.scheduling.locked", "dav_source", linkID, map[string]any{"reason": reason})
		s.notifyMember(ctx, tx, tenantID, mailboxID, "workspace.notification.sync.scheduling_locked", map[string]any{"source_id": linkID, "reason": reason})
		s.obs().LinkLocked(reason)
	}
	return tx.Commit(ctx)
}

// audit 写一条审计（detail 只含计数 / 枚举 / ID）。
func (s *Service) audit(ctx context.Context, tx pgx.Tx, tenantID int64, action, targetType string, targetID int64, detail map[string]any) {
	raw, _ := json.Marshal(detail)
	_, _ = tx.Exec(ctx, `INSERT INTO audit_logs(tenant_id, action, target_type, target_id, detail) VALUES ($1, $2, $3, $4, $5::jsonb)`,
		tenantID, action, targetType, itoa(targetID), string(raw))
}

// notifyMember 通过现有集成出站队列发一条成员通知事件（载荷不含地址 / 内容）。
func (s *Service) notifyMember(ctx context.Context, tx pgx.Tx, tenantID, mailboxID int64, event string, payload map[string]any) {
	payload["tenant_id"] = tenantID
	payload["mailbox_id"] = mailboxID
	raw, _ := json.Marshal(payload)
	_, _ = tx.Exec(ctx, `INSERT INTO integration.outbox_events(tenant_id, event_type, payload) VALUES ($1, $2, $3::jsonb)`,
		tenantID, event, string(raw))
}

// UnlockScheduling 是管理员解锁链路调度锁（审计）；返回是否真的解了锁。
func (s *Service) UnlockScheduling(ctx context.Context, tenantID, linkID, actorUserID int64) (bool, error) {
	tx, err := s.Pool.TenantTx(ctx, tenantID)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var prev string
	var mailboxID int64
	err = tx.QueryRow(ctx, `SELECT sched_lock, mailbox_id FROM workspace.dav_sources WHERE id = $1 AND tenant_id = $2 AND revoked_at IS NULL FOR UPDATE`,
		linkID, tenantID).Scan(&prev, &mailboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if prev == "" {
		return false, tx.Commit(ctx)
	}
	if _, err = tx.Exec(ctx, `UPDATE workspace.dav_sources SET sched_lock = '', sched_evidence_misses = 0 WHERE id = $1`, linkID); err != nil {
		return false, err
	}
	raw, _ := json.Marshal(map[string]any{"previous": prev})
	if _, err = tx.Exec(ctx, `INSERT INTO audit_logs(tenant_id, actor_user_id, action, target_type, target_id, detail)
		VALUES ($1, NULLIF($2, 0), 'sync.scheduling.unlocked', 'dav_source', $3, $4::jsonb)`, tenantID, actorUserID, itoa(linkID), string(raw)); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
