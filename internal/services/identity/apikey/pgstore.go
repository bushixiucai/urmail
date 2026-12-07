package apikey

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Compile-time check that PGStore implements Store.
var _ Store = (*PGStore)(nil)

// PGStore implements Store against PostgreSQL identity.api_keys.
// Tenant-scoped writes set urmail.tenant_id via transaction-local set_config(..., true).
// Cross-tenant auth lookups (GetByPrefix, Revoke, TouchLastUsed) and platform-level
// key creation require a pool role with BYPASSRLS (e.g. urmail_platform).
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed API key Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTx(ctx context.Context, tenantID *int64, fn func(tx pgx.Tx) error) error {
	if s == nil || s.pool == nil {
		return errors.New("apikey: nil pgx pool")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if tenantID != nil && *tenantID > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(*tenantID, 10)); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Create inserts a new API key record into PostgreSQL.
func (s *PGStore) Create(ctx context.Context, rec *Record) (*Record, error) {
	if rec == nil {
		return nil, ErrInvalidInput
	}
	scopes := rec.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	allowlist := rec.IPAllowlist
	if allowlist == nil {
		allowlist = []netip.Prefix{}
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	var out Record
	err := s.withTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		var scopeLevel string
		err := tx.QueryRow(ctx,
			`INSERT INTO identity.api_keys (
				tenant_id, created_by_user_id, name, prefix, key_hash,
				scope_level, scopes, ip_allowlist, expires_at, revoked_at, last_used_at, created_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			RETURNING id, tenant_id, created_by_user_id, name, prefix, key_hash,
			          scope_level, scopes, ip_allowlist, expires_at, revoked_at, last_used_at, created_at`,
			rec.TenantID,
			rec.CreatedByUserID,
			rec.Name,
			rec.Prefix,
			rec.KeyHash,
			string(rec.ScopeLevel),
			scopes,
			allowlist,
			rec.ExpiresAt,
			rec.RevokedAt,
			rec.LastUsedAt,
			createdAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.CreatedByUserID,
			&out.Name,
			&out.Prefix,
			&out.KeyHash,
			&scopeLevel,
			&out.Scopes,
			&out.IPAllowlist,
			&out.ExpiresAt,
			&out.RevokedAt,
			&out.LastUsedAt,
			&out.CreatedAt,
		)
		if err != nil {
			return err
		}
		out.ScopeLevel = ScopeLevel(scopeLevel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetByPrefix fetches an API key record by its public prefix.
func (s *PGStore) GetByPrefix(ctx context.Context, prefix string) (*Record, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("apikey: nil pgx pool")
	}
	var out Record
	var scopeLevel string
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, created_by_user_id, name, prefix, key_hash,
		        scope_level, scopes, ip_allowlist, expires_at, revoked_at, last_used_at, created_at
		 FROM identity.api_keys
		 WHERE prefix = $1`,
		prefix,
	).Scan(
		&out.ID,
		&out.TenantID,
		&out.CreatedByUserID,
		&out.Name,
		&out.Prefix,
		&out.KeyHash,
		&scopeLevel,
		&out.Scopes,
		&out.IPAllowlist,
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
	out.ScopeLevel = ScopeLevel(scopeLevel)
	return &out, nil
}

// Revoke marks an API key as revoked at revokedAt.
func (s *PGStore) Revoke(ctx context.Context, id int64, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("apikey: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.api_keys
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

// RevokeForTenant revokes an API key only when it belongs to tenantID.
func (s *PGStore) RevokeForTenant(ctx context.Context, tenantID, id int64, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("apikey: nil pgx pool")
	}
	var affected int64
	err := s.withTx(ctx, &tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE identity.api_keys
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

// TouchLastUsed updates the last_used_at timestamp for an API key.
func (s *PGStore) TouchLastUsed(ctx context.Context, id int64, usedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("apikey: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.api_keys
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

// List returns API keys optionally filtered by tenantID (nil returns all platform + tenant keys).
func (s *PGStore) List(ctx context.Context, tenantID *int64) ([]*Record, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("apikey: nil pgx pool")
	}
	var out []*Record
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		var (
			rows pgx.Rows
			err  error
		)
		if tenantID != nil {
			rows, err = tx.Query(ctx,
				`SELECT id, tenant_id, created_by_user_id, name, prefix, key_hash,
				        scope_level, scopes, ip_allowlist, expires_at, revoked_at, last_used_at, created_at
				 FROM identity.api_keys
				 WHERE tenant_id = $1
				 ORDER BY id DESC`,
				*tenantID,
			)
		} else {
			rows, err = tx.Query(ctx,
				`SELECT id, tenant_id, created_by_user_id, name, prefix, key_hash,
				        scope_level, scopes, ip_allowlist, expires_at, revoked_at, last_used_at, created_at
				 FROM identity.api_keys
				 ORDER BY id DESC`,
			)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var rec Record
			var scopeLevel string
			if err := rows.Scan(
				&rec.ID, &rec.TenantID, &rec.CreatedByUserID, &rec.Name, &rec.Prefix, &rec.KeyHash,
				&scopeLevel, &rec.Scopes, &rec.IPAllowlist, &rec.ExpiresAt, &rec.RevokedAt, &rec.LastUsedAt, &rec.CreatedAt,
			); err != nil {
				return err
			}
			rec.ScopeLevel = ScopeLevel(scopeLevel)
			out = append(out, &rec)
		}
		return rows.Err()
	})
	return out, err
}
