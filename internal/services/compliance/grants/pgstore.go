package grants

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var _ Store = (*PGStore)(nil)

// PGStore implements Store against PostgreSQL compliance.mailbox_read_grants
// and compliance.read_audit_log with tenant RLS enforced via SET LOCAL.
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed compliance grants Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID, userID int64, fn func(tx pgx.Tx) error) error {
	if s.pool == nil {
		return errors.New("grants: pgx pool must not be nil")
	}
	if tenantID <= 0 {
		return ErrInvalidInput
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if userID > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.user_id', $1, true)`, strconv.FormatInt(userID, 10)); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CreateGrant inserts a new compliance mailbox read grant into compliance.mailbox_read_grants.
func (s *PGStore) CreateGrant(ctx context.Context, g Grant) (Grant, error) {
	var out Grant
	err := s.withTenantTx(ctx, g.TenantID, g.ApprovedByUserID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO compliance.mailbox_read_grants
			 (tenant_id, target_mailbox_id, granted_to_user_id, approved_by_user_id,
			  reason, expires_at, revoked_at, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 RETURNING id, tenant_id, target_mailbox_id, granted_to_user_id, approved_by_user_id,
			           reason, expires_at, revoked_at, created_at`,
			g.TenantID,
			g.TargetMailboxID,
			g.GrantedToUserID,
			g.ApprovedByUserID,
			g.Reason,
			g.ExpiresAt,
			g.RevokedAt,
			g.CreatedAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.TargetMailboxID,
			&out.GrantedToUserID,
			&out.ApprovedByUserID,
			&out.Reason,
			&out.ExpiresAt,
			&out.RevokedAt,
			&out.CreatedAt,
		)
	})
	return out, err
}

// RevokeGrant marks a compliance mailbox read grant as revoked.
func (s *PGStore) RevokeGrant(ctx context.Context, tenantID, grantID int64, revokedAt time.Time) error {
	return s.withTenantTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE compliance.mailbox_read_grants
			 SET revoked_at = $3
			 WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL`,
			tenantID, grantID, revokedAt,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrGrantNotFound
		}
		return nil
	})
}

// FindActiveGrant returns the latest non-revoked, non-expired grant for
// (tenantID, targetMailboxID, grantedToUserID) at now, or nil if none exists.
func (s *PGStore) FindActiveGrant(ctx context.Context, tenantID, targetMailboxID, grantedToUserID int64, now time.Time) (*Grant, error) {
	var out Grant
	var found bool
	err := s.withTenantTx(ctx, tenantID, grantedToUserID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, target_mailbox_id, granted_to_user_id, approved_by_user_id,
			        reason, expires_at, revoked_at, created_at
			 FROM compliance.mailbox_read_grants
			 WHERE tenant_id = $1
			   AND target_mailbox_id = $2
			   AND granted_to_user_id = $3
			   AND revoked_at IS NULL
			   AND expires_at > $4
			 ORDER BY expires_at DESC, id DESC
			 LIMIT 1`,
			tenantID, targetMailboxID, grantedToUserID, now,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.TargetMailboxID,
			&out.GrantedToUserID,
			&out.ApprovedByUserID,
			&out.Reason,
			&out.ExpiresAt,
			&out.RevokedAt,
			&out.CreatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &out, nil
}

// CreateGrantAndAudit inserts a grant and appends its audit entry in a single transaction.
func (s *PGStore) CreateGrantAndAudit(ctx context.Context, g Grant, entry AuditEntry) (Grant, error) {
	var out Grant
	err := s.withTenantTx(ctx, g.TenantID, g.ApprovedByUserID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO compliance.mailbox_read_grants
			 (tenant_id, target_mailbox_id, granted_to_user_id, approved_by_user_id,
			  reason, expires_at, revoked_at, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 RETURNING id, tenant_id, target_mailbox_id, granted_to_user_id, approved_by_user_id,
			           reason, expires_at, revoked_at, created_at`,
			g.TenantID,
			g.TargetMailboxID,
			g.GrantedToUserID,
			g.ApprovedByUserID,
			g.Reason,
			g.ExpiresAt,
			g.RevokedAt,
			g.CreatedAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.TargetMailboxID,
			&out.GrantedToUserID,
			&out.ApprovedByUserID,
			&out.Reason,
			&out.ExpiresAt,
			&out.RevokedAt,
			&out.CreatedAt,
		); err != nil {
			return err
		}
		entry.GrantID = out.ID
		entry.TargetMailboxID = out.TargetMailboxID
		_, err := tx.Exec(ctx,
			`INSERT INTO compliance.read_audit_log
			 (tenant_id, grant_id, target_mailbox_id, actor_user_id, action,
			  resource, allowed, reason, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			entry.TenantID,
			entry.GrantID,
			entry.TargetMailboxID,
			entry.ActorUserID,
			entry.Action,
			entry.Resource,
			entry.Allowed,
			entry.Reason,
			entry.CreatedAt,
		)
		return err
	})
	return out, err
}

// RevokeGrantAndAudit revokes a grant and appends its audit entry (with TargetMailboxID) atomically.
func (s *PGStore) RevokeGrantAndAudit(ctx context.Context, tenantID, grantID int64, revokedAt time.Time, entry AuditEntry) error {
	return s.withTenantTx(ctx, tenantID, entry.ActorUserID, func(tx pgx.Tx) error {
		var targetMailboxID int64
		err := tx.QueryRow(ctx,
			`UPDATE compliance.mailbox_read_grants
			 SET revoked_at = $3
			 WHERE tenant_id = $1 AND id = $2 AND revoked_at IS NULL
			 RETURNING target_mailbox_id`,
			tenantID, grantID, revokedAt,
		).Scan(&targetMailboxID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGrantNotFound
		}
		if err != nil {
			return err
		}
		entry.GrantID = grantID
		entry.TargetMailboxID = targetMailboxID
		_, err = tx.Exec(ctx,
			`INSERT INTO compliance.read_audit_log
			 (tenant_id, grant_id, target_mailbox_id, actor_user_id, action,
			  resource, allowed, reason, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			entry.TenantID,
			entry.GrantID,
			entry.TargetMailboxID,
			entry.ActorUserID,
			entry.Action,
			entry.Resource,
			entry.Allowed,
			entry.Reason,
			entry.CreatedAt,
		)
		return err
	})
}

// AppendAudit appends an audit entry into compliance.read_audit_log.
func (s *PGStore) AppendAudit(ctx context.Context, entry AuditEntry) error {
	return s.withTenantTx(ctx, entry.TenantID, entry.ActorUserID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO compliance.read_audit_log
			 (tenant_id, grant_id, target_mailbox_id, actor_user_id, action,
			  resource, allowed, reason, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			entry.TenantID,
			entry.GrantID,
			entry.TargetMailboxID,
			entry.ActorUserID,
			entry.Action,
			entry.Resource,
			entry.Allowed,
			entry.Reason,
			entry.CreatedAt,
		)
		return err
	})
}
