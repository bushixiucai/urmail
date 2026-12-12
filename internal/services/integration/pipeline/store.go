package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Task 是 integration.pipeline_tasks 的一行。
type Task struct {
	ID             int64
	TenantID       int64
	MailboxID      int64
	PluginID       string
	Kind           string
	Ref            string
	IdempotencyKey string
	Payload        json.RawMessage
	Status         string
	Attempt        int
	MaxAttempts    int
	NextRunAt      time.Time
}

// IdempotencyKey 由「任务种类 + 租户 + 邮箱 + 应用 + 声明 id + 邮件键」确定性生成：
// 同一封邮件对同一个钩子恒定，因此重复入队（水位线重放、重试、多实例竞争）只会产生一个任务。
func IdempotencyKey(kind string, tenantID, mailboxID int64, pluginID, ref, messageKey string) string {
	h := sha256.New()
	for _, part := range []string{kind, itoa(tenantID), itoa(mailboxID), pluginID, ref, messageKey} {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// MessageKey 是邮件在管线内的可读标识（给应用展示）：优先保留原 RFC Message-ID，缺失时用 uid 兜底。
func MessageKey(messageID string, uidValidity, uid uint32) string {
	if id := strings.TrimSpace(messageID); id != "" {
		return id
	}
	return "uid:" + itoa(int64(uidValidity)) + ":" + itoa(int64(uid))
}

// DeliveryKey identifies a concrete mailbox delivery instance by (mailbox, folder,
// UIDVALIDITY, UID) for pipeline idempotency. Two different deliveries that share
// the same RFC Message-ID (for example spoofed headers or copies across folders /
// UIDs) receive distinct DeliveryKeys, while retrying the same delivery deduplicates.
func DeliveryKey(mailboxID int64, folder string, uidValidity, uid uint32, fallbackMessageID string) string {
	if uid > 0 {
		return "delivery:" + itoa(mailboxID) + ":" + folder + ":" + itoa(int64(uidValidity)) + ":" + itoa(int64(uid))
	}
	return MessageKey(fallbackMessageID, uidValidity, uid)
}

// TaskStore 是任务队列的 PostgreSQL 实现。
type TaskStore struct{ Pool *pgxpool.Pool }

// InsertTx 在调用方事务里入队；(kind, idempotency_key) 冲突时忽略并返回 created=false。
func (s *TaskStore) InsertTx(ctx context.Context, tx pgx.Tx, t Task) (bool, error) {
	var plugin any
	if t.PluginID != "" {
		plugin = t.PluginID
	}
	if t.MaxAttempts <= 0 {
		t.MaxAttempts = 6
	}
	if t.NextRunAt.IsZero() {
		t.NextRunAt = time.Now().UTC()
	}
	if len(t.Payload) == 0 {
		t.Payload = json.RawMessage(`{}`)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO integration.pipeline_tasks
		(tenant_id, mailbox_id, plugin_id, kind, ref, idempotency_key, payload, max_attempts, next_run_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (kind, idempotency_key) DO NOTHING`,
		t.TenantID, t.MailboxID, plugin, t.Kind, t.Ref, t.IdempotencyKey, t.Payload, t.MaxAttempts, t.NextRunAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Insert 在独立事务里入队。
func (s *TaskStore) Insert(ctx context.Context, t Task) (bool, error) {
	var created bool
	err := tenantTx(ctx, s.Pool, t.TenantID, func(tx pgx.Tx) error {
		var err error
		created, err = s.InsertTx(ctx, tx, t)
		return err
	})
	return created, err
}

// Claim 认领到期任务（含租约已过期的 running 任务，即 worker 崩溃后的恢复）。认领即占用一次 attempt。
func (s *TaskStore) Claim(ctx context.Context, now time.Time, lease time.Duration, batch int) ([]Task, error) {
	rows, err := s.Pool.Query(ctx, `
		WITH due AS (
			SELECT id FROM integration.pipeline_tasks
			WHERE (status = 'pending' AND next_run_at <= $1) OR (status = 'running' AND lease_until < $1)
			ORDER BY next_run_at, id LIMIT $3 FOR UPDATE SKIP LOCKED)
		UPDATE integration.pipeline_tasks t
		SET status = 'running', attempt = t.attempt + 1, lease_until = $1::timestamptz + make_interval(secs => $2), updated_at = $1
		FROM due WHERE t.id = due.id
		RETURNING t.id, t.tenant_id, t.mailbox_id, COALESCE(t.plugin_id,''), t.kind, t.ref, t.idempotency_key, t.payload,
			t.status, t.attempt, t.max_attempts, t.next_run_at`, now, lease.Seconds(), batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.TenantID, &t.MailboxID, &t.PluginID, &t.Kind, &t.Ref, &t.IdempotencyKey, &t.Payload,
			&t.Status, &t.Attempt, &t.MaxAttempts, &t.NextRunAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *TaskStore) finish(ctx context.Context, id int64, status, code string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE integration.pipeline_tasks
		SET status=$2, last_error_code=NULLIF($3,''), lease_until=NULL, finished_at=now(), updated_at=now()
		WHERE id=$1 AND status='running'`, id, status, code)
	return err
}

// Succeed 标记成功。
func (s *TaskStore) Succeed(ctx context.Context, id int64) error {
	return s.finish(ctx, id, TaskSucceeded, "")
}

// Dead 把任务送入死信（保留供管理员查看 / 重新入队）。
func (s *TaskStore) Dead(ctx context.Context, id int64, code string) error {
	return s.finish(ctx, id, TaskDead, code)
}

// Cancel 取消任务（授权已撤销等不应再重试的情形）。
func (s *TaskStore) Cancel(ctx context.Context, id int64, code string) error {
	return s.finish(ctx, id, TaskCanceled, code)
}

// Retry 以退避时间重新排队。
func (s *TaskStore) Retry(ctx context.Context, id int64, next time.Time, code string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE integration.pipeline_tasks
		SET status='pending', next_run_at=$2, last_error_code=NULLIF($3,''), lease_until=NULL, updated_at=now()
		WHERE id=$1 AND status='running'`, id, next, code)
	return err
}

// Defer 顺延执行但不消耗重试次数（预算 / 并发限制）。
func (s *TaskStore) Defer(ctx context.Context, id int64, next time.Time, code string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE integration.pipeline_tasks
		SET status='pending', attempt=GREATEST(attempt-1,0), next_run_at=$2, last_error_code=NULLIF($3,''), lease_until=NULL, updated_at=now()
		WHERE id=$1 AND status='running'`, id, next, code)
	return err
}

// RequeueDead 把某应用的死信任务重新排队（管理员操作）；返回重新排队的数量。
func (s *TaskStore) RequeueDead(ctx context.Context, pluginID string, limit int) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `UPDATE integration.pipeline_tasks
		SET status='pending', attempt=0, next_run_at=now(), last_error_code=NULL, finished_at=NULL, updated_at=now()
		WHERE id IN (SELECT id FROM integration.pipeline_tasks WHERE plugin_id=$1 AND status='dead' ORDER BY id LIMIT $2)`, pluginID, limit)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// StartedSince 统计应用某类任务自 since 起已开始执行的数量（预算判定）。
func (s *TaskStore) StartedSince(ctx context.Context, pluginID, kind string, since time.Time) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM integration.pipeline_tasks
		WHERE plugin_id=$1 AND kind=$2 AND status IN ('running','succeeded') AND updated_at > $3`, pluginID, kind, since).Scan(&n)
	return n, err
}

// Purge 清除已结束且早于 before 的任务（死信保留更久：由调用方传入不同时间）。
func (s *TaskStore) Purge(ctx context.Context, finishedBefore, deadBefore time.Time) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM integration.pipeline_tasks
		WHERE (status IN ('succeeded','canceled') AND finished_at < $1) OR (status='dead' AND finished_at < $2)`, finishedBefore, deadBefore)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `DELETE FROM integration.pipeline_scan_cache WHERE expires_at < now()`)
	return err
}

// Stats 汇总应用最近 24 小时的管线计数。
func (s *TaskStore) Stats(ctx context.Context, pluginID string, now time.Time) (Stats, error) {
	var st Stats
	since := now.Add(-24 * time.Hour)
	err := s.Pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE kind='after_store' AND status='succeeded' AND finished_at > $2),
		count(*) FILTER (WHERE kind='after_store' AND status IN ('pending','running')),
		count(*) FILTER (WHERE kind='after_store' AND status='dead'),
		count(*) FILTER (WHERE kind='rule_action' AND status='succeeded' AND finished_at > $2),
		count(*) FILTER (WHERE kind='rule_action' AND status='dead' AND finished_at > $2)
		FROM integration.pipeline_tasks WHERE plugin_id=$1`, pluginID, since).
		Scan(&st.AfterStoreDelivered, &st.AfterStorePending, &st.AfterStoreDead, &st.RuleActionsApplied, &st.RuleActionsFailed)
	if err != nil {
		return st, err
	}
	err = s.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE action='quarantined')
		FROM integration.pipeline_scan_findings WHERE plugin_id=$1 AND created_at > $2`, pluginID, since).
		Scan(&st.ScanFindings, &st.ScanQuarantined)
	if err != nil {
		return st, err
	}
	return st, s.Pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE status='succeeded'), count(*) FILTER (WHERE status='failed')
		FROM integration.archive_exports WHERE plugin_id=$1 AND created_at > $2`, pluginID, since).
		Scan(&st.ExportsSucceeded, &st.ExportsFailed)
}
