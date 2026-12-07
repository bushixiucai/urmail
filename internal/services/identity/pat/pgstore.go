package pat

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Compile-time check that PGStore implements Store.
var _ Store = (*PGStore)(nil)

// PGStore implements Store against PostgreSQL identity.personal_access_tokens.
// Tenant-scoped writes set urmail.tenant_id (and urmail.mailbox_id when provided)
// via transaction-local set_config(..., true).
// Cross-tenant auth lookups (GetByPrefix, Revoke, TouchLastUsed) require a pool
// role with BYPASSRLS (e.g. urmail_platform).
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed PAT Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID, mailboxID int64, fn func(tx pgx.Tx) error) error {
	if s == nil || s.pool == nil {
		return errors.New("pat: nil pgx pool")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	if mailboxID > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.mailbox_id', $1, true)`, strconv.FormatInt(mailboxID, 10)); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Create inserts a new personal access token record into PostgreSQL.
func (s *PGStore) Create(ctx context.Context, rec *Record) (*Record, error) {
	if rec == nil || rec.TenantID <= 0 {
		return nil, ErrInvalidInput
	}
	scopes := rec.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	var out Record
	err := s.withTenantTx(ctx, rec.TenantID, rec.MailboxID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.personal_access_tokens (
				tenant_id, mailbox_id, user_id, name, prefix, token_hash,
				scopes, expires_at, revoked_at, last_used_at, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			RETURNING id, tenant_id, mailbox_id, user_id, name, prefix, token_hash,
			          scopes, expires_at, revoked_at, last_used_at, created_at`,
			rec.TenantID,
			rec.MailboxID,
			rec.UserID,
			rec.Name,
			rec.Prefix,
			rec.TokenHash,
			scopes,
			rec.ExpiresAt,
			rec.RevokedAt,
			rec.LastUsedAt,
			createdAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.MailboxID,
			&out.UserID,
			&out.Name,
			&out.Prefix,
			&out.TokenHash,
			&out.Scopes,
			&out.ExpiresAt,
			&out.RevokedAt,
			&out.LastUsedAt,
			&out.CreatedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetByPrefix fetches a personal access token record by its public prefix.
func (s *PGStore) GetByPrefix(ctx context.Context, prefix string) (*Record, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("pat: nil pgx pool")
	}
	var out Record
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, mailbox_id, user_id, name, prefix, token_hash,
		        scopes, expires_at, revoked_at, last_used_at, created_at
		 FROM identity.personal_access_tokens
		 WHERE prefix = $1`,
		prefix,
	).Scan(
		&out.ID,
		&out.TenantID,
		&out.MailboxID,
		&out.UserID,
		&out.Name,
		&out.Prefix,
		&out.TokenHash,
		&out.Scopes,
		&out.ExpiresAt,
		&out.RevokedAt,
		&out.LastUsedAt,
		&out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Revoke marks a personal access token as revoked at revokedAt.
func (s *PGStore) Revoke(ctx context.Context, id int64, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("pat: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.personal_access_tokens
		 SET revoked_at = $2
		 WHERE id = $1`,
		id, revokedAt,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeForTenant revokes a PAT only when it belongs to tenantID.
func (s *PGStore) RevokeForTenant(ctx context.Context, tenantID, id int64, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("pat: nil pgx pool")
	}
	var affected int64
	err := s.withTenantTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE identity.personal_access_tokens
			 SET revoked_at = $3
			 WHERE id = $1 AND tenant_id = $2`,
			id, tenantID, revokedAt,
		)
		if err != nil {
			return err
		}
		affected = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeForMailbox revokes a PAT only when it belongs to tenantID and mailboxID.
func (s *PGStore) RevokeForMailbox(ctx context.Context, tenantID, mailboxID, id int64, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("pat: nil pgx pool")
	}
	var affected int64
	err := s.withTenantTx(ctx, tenantID, mailboxID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE identity.personal_access_tokens
			 SET revoked_at = $4
			 WHERE id = $1 AND tenant_id = $2 AND mailbox_id = $3`,
			id, tenantID, mailboxID, revokedAt,
		)
		if err != nil {
			return err
		}
		affected = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchLastUsed updates the last_used_at timestamp for a personal access token.
func (s *PGStore) TouchLastUsed(ctx context.Context, id int64, usedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("pat: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.personal_access_tokens
		 SET last_used_at = $2
		 WHERE id = $1`,
		id, usedAt,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// List returns Personal Access Tokens for tenantID inside a tenant-scoped RLS transaction.
func (s *PGStore) List(ctx context.Context, tenantID int64) ([]*Record, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("pat: nil pgx pool")
	}
	var out []*Record
	err := s.withTenantTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		var (
			rows pgx.Rows
			err  error
		)
		if tenantID > 0 {
			rows, err = tx.Query(ctx,
				`SELECT id, tenant_id, mailbox_id, user_id, name, prefix, token_hash,
				        scopes, expires_at, revoked_at, last_used_at, created_at
				 FROM identity.personal_access_tokens
				 WHERE tenant_id = $1
				 ORDER BY id DESC`,
				tenantID,
			)
		} else {
			rows, err = tx.Query(ctx,
				`SELECT id, tenant_id, mailbox_id, user_id, name, prefix, token_hash,
				        scopes, expires_at, revoked_at, last_used_at, created_at
				 FROM identity.personal_access_tokens
				 ORDER BY id DESC`,
			)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var rec Record
			if err := rows.Scan(
				&rec.ID, &rec.TenantID, &rec.MailboxID, &rec.UserID, &rec.Name, &rec.Prefix, &rec.TokenHash,
				&rec.Scopes, &rec.ExpiresAt, &rec.RevokedAt, &rec.LastUsedAt, &rec.CreatedAt,
			); err != nil {
				return err
			}
			out = append(out, &rec)
		}
		return rows.Err()
	})
	return out, err
}
