package appext

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGJobStore 是 JobStore 的 PostgreSQL 实现。
//
// 连接池应使用后台 worker 角色（跨租户，BYPASSRLS）：调度器必须跨租户认领到期任务。
// 面向应用的写入（Insert / Cancel / Get / List）仍在事务内 SET LOCAL urmail.tenant_id，
// 因此即使换成受 RLS 约束的角色，行为也保持正确（严禁 session 级 SET）。
type PGJobStore struct {
	pool *pgxpool.Pool
}

// NewPGJobStore 创建 PostgreSQL 任务存储。
func NewPGJobStore(pool *pgxpool.Pool) *PGJobStore { return &PGJobStore{pool: pool} }

const jobColumns = `id, tenant_id, plugin_id, COALESCE(mailbox_id, 0), export_name, payload, COALESCE(idempotency_key, ''),
	schedule_kind, COALESCE(cron_expr, ''), cron_tz, required_scopes, status, run_at, attempt, max_attempts, run_count,
	origin_depth, deferred_since, COALESCE(last_error_code, ''), COALESCE(last_error, ''), last_run_at, finished_at, created_at`

func scanJob(row pgx.Row) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.TenantID, &j.PluginID, &j.MailboxID, &j.Export, &j.Payload, &j.IdempotencyKey,
		&j.ScheduleKind, &j.CronExpr, &j.CronTZ, &j.RequiredScopes, &j.Status, &j.RunAt, &j.Attempt, &j.MaxAttempts, &j.RunCount,
		&j.OriginDepth, &j.DeferredSince, &j.LastErrorCode, &j.LastError, &j.LastRunAt, &j.FinishedAt, &j.CreatedAt)
	return j, err
}

func (s *PGJobStore) tenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(max(tenantID, 1), 10)); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// activeJobStatuses 是占用配额的状态。
const activeJobsPredicate = `status IN ('queued', 'running')`

// Insert 实现 JobStore。
func (s *PGJobStore) Insert(ctx context.Context, j Job, limits JobLimits) (Job, bool, error) {
	limits = limits.WithDefaults()
	var (
		out     Job
		created bool
	)
	err := s.tenantTx(ctx, j.TenantID, func(tx pgx.Tx) error {
		// 同一应用的入队串行化，保证总量限额与幂等键检查不被并发击穿。
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('plugin_jobs:' || $1::text, 0))`, j.PluginID); err != nil {
			return err
		}
		if j.IdempotencyKey != "" {
			// 幂等键按（应用, 邮箱）隔离：绝不返回别的邮箱的任务（M1-E 渗透测试修复，迁移 0233）。
			existing, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+` FROM integration.plugin_jobs
				WHERE plugin_id = $1 AND idempotency_key = $2 AND COALESCE(mailbox_id, 0) = $3`,
				j.PluginID, j.IdempotencyKey, max(j.MailboxID, 0)))
			if err == nil {
				out, created = existing, false
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		var total, perMailbox int
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE $2::bigint > 0 AND mailbox_id = $2)
			FROM integration.plugin_jobs WHERE plugin_id = $1 AND `+activeJobsPredicate, j.PluginID, j.MailboxID).Scan(&total, &perMailbox); err != nil {
			return err
		}
		if total >= limits.MaxJobsPerApp {
			return quotaError("pending jobs per application", limits.MaxJobsPerApp)
		}
		if j.MailboxID > 0 && perMailbox >= limits.MaxJobsPerMailbox {
			return quotaError("pending jobs per mailbox", limits.MaxJobsPerMailbox)
		}
		var mailbox any
		if j.MailboxID > 0 {
			mailbox = j.MailboxID
		}
		var cron, key any
		if j.CronExpr != "" {
			cron = j.CronExpr
		}
		if j.IdempotencyKey != "" {
			key = j.IdempotencyKey
		}
		scopes := j.RequiredScopes
		if scopes == nil {
			scopes = []string{}
		}
		row, err := scanJob(tx.QueryRow(ctx, `INSERT INTO integration.plugin_jobs
			(tenant_id, plugin_id, mailbox_id, export_name, payload, idempotency_key, schedule_kind, cron_expr, cron_tz,
			 required_scopes, status, run_at, max_attempts, origin_depth)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'queued',$11,$12,$13)
			RETURNING `+jobColumns,
			j.TenantID, j.PluginID, mailbox, j.Export, []byte(j.Payload), key, j.ScheduleKind, cron, j.CronTZ,
			scopes, j.RunAt, j.MaxAttempts, j.OriginDepth))
		if err != nil {
			return err
		}
		out, created = row, true
		return nil
	})
	return out, created, err
}

// Get 实现 JobStore。
func (s *PGJobStore) Get(ctx context.Context, pluginID string, id int64) (Job, error) {
	var out Job
	err := s.tenantTx(ctx, 1, func(tx pgx.Tx) error {
		j, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+` FROM integration.plugin_jobs WHERE plugin_id = $1 AND id = $2`, pluginID, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrJobNotFound
		}
		out = j
		return err
	})
	return out, err
}

// List 实现 JobStore。
func (s *PGJobStore) List(ctx context.Context, pluginID string, f JobFilter) ([]Job, error) {
	var out []Job
	err := s.tenantTx(ctx, 1, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+jobColumns+` FROM integration.plugin_jobs
			WHERE plugin_id = $1 AND id > $2 AND ($3 = '' OR status = $3) AND ($4::bigint <= 0 OR mailbox_id = $4)
			ORDER BY id LIMIT $5`, pluginID, f.AfterID, f.Status, f.MailboxID, f.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	return out, err
}

// Cancel 实现 JobStore：queued / running 的任务被取消；已结束的任务原样返回（幂等）。
func (s *PGJobStore) Cancel(ctx context.Context, pluginID string, id int64, now time.Time) (Job, error) {
	var out Job
	err := s.tenantTx(ctx, 1, func(tx pgx.Tx) error {
		j, err := scanJob(tx.QueryRow(ctx, `UPDATE integration.plugin_jobs
			SET status = 'canceled', finished_at = $3, lease_until = NULL, updated_at = $3
			WHERE plugin_id = $1 AND id = $2 AND status IN ('queued', 'running')
			RETURNING `+jobColumns, pluginID, id, now))
		if errors.Is(err, pgx.ErrNoRows) {
			j, err = scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+` FROM integration.plugin_jobs WHERE plugin_id = $1 AND id = $2`, pluginID, id))
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrJobNotFound
			}
		}
		out = j
		return err
	})
	return out, err
}

// Claim 认领到期任务（调度器用，跨租户）。每个应用同时执行的任务数不超过 limits.MaxRunningPerApp。
// 使用 FOR UPDATE SKIP LOCKED，多个网关实例并行调度互不重复。
func (s *PGJobStore) Claim(ctx context.Context, now time.Time, limits JobLimits, batch int) ([]Job, error) {
	limits = limits.WithDefaults()
	if batch <= 0 {
		batch = 16
	}
	var claimed []Job
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `SELECT id, plugin_id FROM integration.plugin_jobs
		WHERE status = 'queued' AND run_at <= $1 AND NOT public.urmail_restore_quarantine_active()
		ORDER BY run_at, id LIMIT $2 FOR UPDATE SKIP LOCKED`, now, batch*4)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id     int64
		plugin string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.plugin); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, nil
	}

	budget := make(map[string]int) // 应用 → 本轮还可认领的任务数（缺省表示尚未评估）
	var chosen []int64
	for _, c := range cands {
		if len(chosen) >= batch {
			break
		}
		left, evaluated := budget[c.plugin]
		if !evaluated {
			left = 0
			var locked bool
			if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('plugin_jobs:' || $1::text, 0))`, c.plugin).Scan(&locked); err != nil {
				return nil, err
			}
			if locked {
				var running int
				if err := tx.QueryRow(ctx, `SELECT count(*) FROM integration.plugin_jobs
					WHERE plugin_id = $1 AND status = 'running' AND lease_until > $2`, c.plugin, now).Scan(&running); err != nil {
					return nil, err
				}
				left = max(limits.MaxRunningPerApp-running, 0)
			}
		}
		if left <= 0 {
			budget[c.plugin] = 0
			continue
		}
		budget[c.plugin] = left - 1
		chosen = append(chosen, c.id)
	}
	if len(chosen) == 0 {
		return nil, nil
	}
	rows, err = tx.Query(ctx, `UPDATE integration.plugin_jobs
		SET status = 'running', lease_until = $2, run_count = run_count + 1, last_run_at = $3, updated_at = $3
		WHERE id = ANY($1) AND status = 'queued'
		RETURNING `+jobColumns, chosen, now.Add(limits.Lease), now)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		claimed = append(claimed, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return claimed, nil
}

// Expired 返回租约已过期的 running 任务（worker 崩溃 / 失联），交由调用方按「可重试失败」结算。
func (s *PGJobStore) Expired(ctx context.Context, now time.Time, limit int) ([]Job, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM integration.plugin_jobs
		WHERE status = 'running' AND lease_until < $1 ORDER BY lease_until LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Complete 以 run_count 为栅栏写入一次执行的结果；任务已被取消 / 已被他人结算时返回 false。
func (s *PGJobStore) Complete(ctx context.Context, j Job, t Transition, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE integration.plugin_jobs
		SET status = $3, run_at = $4, attempt = $5, deferred_since = $6, last_error_code = NULLIF($7, ''),
		    last_error = NULLIF(left($8, 512), ''), lease_until = NULL,
		    finished_at = CASE WHEN $9 THEN $10::timestamptz END, updated_at = $10
		WHERE id = $1 AND status = 'running' AND run_count = $2`,
		j.ID, j.RunCount, t.Status, t.RunAt, t.Attempt, t.DeferredSince, t.LastErrorCode, t.LastError, t.Finished, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// Purge 清理已结束且超过保留期的任务与过期的运行记录。
func (s *PGJobStore) Purge(ctx context.Context, finishedBefore, activityBefore time.Time) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM integration.plugin_jobs
		WHERE status IN ('succeeded', 'failed', 'canceled') AND finished_at < $1`, finishedBefore); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM integration.plugin_broker_activity WHERE occurred_at < $1`, activityBefore)
	return err
}

var _ JobStore = (*PGJobStore)(nil)
