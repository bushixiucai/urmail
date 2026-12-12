package pluginapi

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/db"
)

// 幂等记录的状态与有效期。
const (
	idempotencyTTL = 24 * time.Hour
	// pendingLease 内的 pending 记录视为仍在执行；超过后允许同一调用方接管重试
	// （上一次执行很可能在写入前后崩溃，重试由业务层的版本与唯一约束兜底）。
	pendingLease = 2 * time.Minute
)

// ClaimState 是占用幂等键的结果。
type ClaimState int

// 幂等占用结果。
const (
	// ClaimNew 表示首次占用，调用方应执行写入。
	ClaimNew ClaimState = iota
	// ClaimDone 表示相同请求已成功执行，应重放（不再写入）。
	ClaimDone
	// ClaimInFlight 表示相同请求仍在执行。
	ClaimInFlight
	// ClaimReused 表示同一 request_id 被用于不同的操作 / 主体 / 载荷。
	ClaimReused
)

// IdempotencyRecord 标识一次写请求。不含请求或响应正文。
type IdempotencyRecord struct {
	TenantID    int64
	AppID       string
	RequestID   string
	Op          string
	MailboxID   int64
	RequestHash string
}

// Claim 是 Claim 的结果。
type Claim struct {
	State        ClaimState
	ResourceType string
	ResourceID   string
}

// IdempotencyStore 保存 request_id 幂等记录。
type IdempotencyStore interface {
	Claim(ctx context.Context, rec IdempotencyRecord, now time.Time) (Claim, error)
	// Complete 记录写入已完成及其产生的资源。
	Complete(ctx context.Context, rec IdempotencyRecord, resourceType, resourceID string, now time.Time) error
	// Release 释放失败请求占用的键，使调用方可用同一 request_id 重试。
	Release(ctx context.Context, rec IdempotencyRecord) error
}

// PGIdempotencyStore 基于 workspace.plugin_api_idempotency。
type PGIdempotencyStore struct{ Pool *db.Pool }

// NewPGIdempotencyStore 构造幂等存储。
func NewPGIdempotencyStore(pool *pgxpool.Pool) *PGIdempotencyStore {
	return &PGIdempotencyStore{Pool: &db.Pool{Pool: pool}}
}

var _ IdempotencyStore = (*PGIdempotencyStore)(nil)

// Claim implements IdempotencyStore.
func (s *PGIdempotencyStore) Claim(ctx context.Context, rec IdempotencyRecord, now time.Time) (Claim, error) {
	tx, err := s.Pool.TenantTx(ctx, rec.TenantID)
	if err != nil {
		return Claim{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 清理本应用已过期的记录，避免表无界增长（按主键前缀 + 过期索引，量很小）。
	if _, err := tx.Exec(ctx, `DELETE FROM workspace.plugin_api_idempotency
        WHERE tenant_id=$1 AND plugin_id=$2 AND expires_at < $3`, rec.TenantID, rec.AppID, now); err != nil {
		return Claim{}, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO workspace.plugin_api_idempotency
        (tenant_id, plugin_id, request_id, op, principal_mailbox_id, request_hash, state, created_at, expires_at)
        VALUES ($1,$2,$3,$4,$5,$6,'pending',$7,$8)
        ON CONFLICT (tenant_id, plugin_id, principal_mailbox_id, request_id) DO NOTHING`,
		rec.TenantID, rec.AppID, rec.RequestID, rec.Op, rec.MailboxID, rec.RequestHash, now, now.Add(idempotencyTTL))
	if err != nil {
		return Claim{}, err
	}
	if tag.RowsAffected() == 1 {
		if err := tx.Commit(ctx); err != nil {
			return Claim{}, err
		}
		return Claim{State: ClaimNew}, nil
	}
	var (
		op, hash, state, rtype, rid string
		created                     time.Time
	)
	err = tx.QueryRow(ctx, `SELECT op, request_hash, state, resource_type, resource_id, created_at
        FROM workspace.plugin_api_idempotency
        WHERE tenant_id=$1 AND plugin_id=$2 AND principal_mailbox_id=$4 AND request_id=$3 FOR UPDATE`,
		rec.TenantID, rec.AppID, rec.RequestID, rec.MailboxID).Scan(&op, &hash, &state, &rtype, &rid, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return Claim{State: ClaimInFlight}, nil
	}
	if err != nil {
		return Claim{}, err
	}
	// 主体邮箱已是主键的一部分：同一邮箱内才可能撞键；操作或载荷不同即「复用」。
	if op != rec.Op || hash != rec.RequestHash {
		return Claim{State: ClaimReused}, nil
	}
	if state == "done" {
		return Claim{State: ClaimDone, ResourceType: rtype, ResourceID: rid}, nil
	}
	if now.Sub(created) < pendingLease {
		return Claim{State: ClaimInFlight}, nil
	}
	// 租约已过：同一请求接管重试。
	if _, err := tx.Exec(ctx, `UPDATE workspace.plugin_api_idempotency SET created_at=$4
        WHERE tenant_id=$1 AND plugin_id=$2 AND principal_mailbox_id=$5 AND request_id=$3`,
		rec.TenantID, rec.AppID, rec.RequestID, now, rec.MailboxID); err != nil {
		return Claim{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Claim{}, err
	}
	return Claim{State: ClaimNew}, nil
}

// Complete implements IdempotencyStore.
func (s *PGIdempotencyStore) Complete(ctx context.Context, rec IdempotencyRecord, resourceType, resourceID string, now time.Time) error {
	tx, err := s.Pool.TenantTx(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE workspace.plugin_api_idempotency
        SET state='done', resource_type=$4, resource_id=$5, completed_at=$6
        WHERE tenant_id=$1 AND plugin_id=$2 AND principal_mailbox_id=$7 AND request_id=$3`,
		rec.TenantID, rec.AppID, rec.RequestID, resourceType, resourceID, now, rec.MailboxID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Release implements IdempotencyStore.
func (s *PGIdempotencyStore) Release(ctx context.Context, rec IdempotencyRecord) error {
	tx, err := s.Pool.TenantTx(ctx, rec.TenantID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM workspace.plugin_api_idempotency
        WHERE tenant_id=$1 AND plugin_id=$2 AND principal_mailbox_id=$4 AND request_id=$3 AND state='pending'`,
		rec.TenantID, rec.AppID, rec.RequestID, rec.MailboxID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
