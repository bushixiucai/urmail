package sso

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

// PGStore implements Store against PostgreSQL identity.sso_providers,
// identity.sso_identities, and identity.ldap_sync_runs with tenant RLS via
// transaction-local set_config('urmail.tenant_id', ..., true).
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed SSO Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s == nil || s.pool == nil {
		return errors.New("sso: nil pgx pool")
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
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CreateProvider inserts a new SSO/LDAP provider for tenantID.
func (s *PGStore) CreateProvider(ctx context.Context, tenantID int64, p Provider) (*Provider, error) {
	now := time.Now().UTC()
	createdAt := p.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	updatedAt := p.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = createdAt
	}

	var out Provider
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var proto string
		err := tx.QueryRow(ctx,
			`INSERT INTO identity.sso_providers (
				tenant_id, name, protocol, enabled, config_encrypted, created_at, updated_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id, tenant_id, name, protocol, enabled, config_encrypted, created_at, updated_at`,
			tenantID,
			p.Name,
			string(p.Protocol),
			p.Enabled,
			p.ConfigEncrypted,
			createdAt,
			updatedAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.Name,
			&proto,
			&out.Enabled,
			&out.ConfigEncrypted,
			&out.CreatedAt,
			&out.UpdatedAt,
		)
		if err != nil {
			return err
		}
		out.Protocol = Protocol(proto)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetProvider fetches an SSO/LDAP provider by tenantID and providerID.
func (s *PGStore) GetProvider(ctx context.Context, tenantID, providerID int64) (*Provider, error) {
	var out Provider
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var proto string
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, name, protocol, enabled, config_encrypted, created_at, updated_at
			 FROM identity.sso_providers
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, providerID,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.Name,
			&proto,
			&out.Enabled,
			&out.ConfigEncrypted,
			&out.CreatedAt,
			&out.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out.Protocol = Protocol(proto)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListProviders returns all SSO/LDAP providers for tenantID.
func (s *PGStore) ListProviders(ctx context.Context, tenantID int64) ([]Provider, error) {
	var out []Provider
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, name, protocol, enabled, config_encrypted, created_at, updated_at
			 FROM identity.sso_providers
			 WHERE tenant_id = $1
			 ORDER BY id ASC`,
			tenantID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var p Provider
			var proto string
			if err := rows.Scan(
				&p.ID,
				&p.TenantID,
				&p.Name,
				&proto,
				&p.Enabled,
				&p.ConfigEncrypted,
				&p.CreatedAt,
				&p.UpdatedAt,
			); err != nil {
				return err
			}
			p.Protocol = Protocol(proto)
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// UpdateProvider updates an existing SSO/LDAP provider for tenantID.
func (s *PGStore) UpdateProvider(ctx context.Context, tenantID int64, p Provider) (*Provider, error) {
	updatedAt := p.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	var out Provider
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var proto string
		err := tx.QueryRow(ctx,
			`UPDATE identity.sso_providers
			 SET name = $3,
			     protocol = $4,
			     enabled = $5,
			     config_encrypted = $6,
			     updated_at = $7
			 WHERE tenant_id = $1 AND id = $2
			 RETURNING id, tenant_id, name, protocol, enabled, config_encrypted, created_at, updated_at`,
			tenantID,
			p.ID,
			p.Name,
			string(p.Protocol),
			p.Enabled,
			p.ConfigEncrypted,
			updatedAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.Name,
			&proto,
			&out.Enabled,
			&out.ConfigEncrypted,
			&out.CreatedAt,
			&out.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out.Protocol = Protocol(proto)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteProvider removes an SSO/LDAP provider by tenantID and providerID.
func (s *PGStore) DeleteProvider(ctx context.Context, tenantID, providerID int64) error {
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM identity.sso_providers WHERE tenant_id = $1 AND id = $2`,
			tenantID, providerID,
		)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// BindIdentity links an external SSO subject to a local user and optional mailbox.
func (s *PGStore) BindIdentity(ctx context.Context, tenantID, providerID int64, externalSubject string, userID int64, mailboxID *int64) (*Identity, error) {
	var out Identity
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.sso_identities (
				tenant_id, provider_id, external_subject, user_id, mailbox_id
			)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_id, provider_id, external_subject)
			DO UPDATE SET user_id = EXCLUDED.user_id,
			              mailbox_id = EXCLUDED.mailbox_id
			RETURNING id, tenant_id, provider_id, external_subject, user_id, mailbox_id, created_at`,
			tenantID,
			providerID,
			externalSubject,
			userID,
			mailboxID,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.ProviderID,
			&out.ExternalSubject,
			&out.UserID,
			&out.MailboxID,
			&out.CreatedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetIdentity looks up a bound external SSO identity by provider and subject.
func (s *PGStore) GetIdentity(ctx context.Context, tenantID, providerID int64, externalSubject string) (*Identity, error) {
	var out Identity
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT id, tenant_id, provider_id, external_subject, user_id, mailbox_id, created_at
			 FROM identity.sso_identities
			 WHERE tenant_id = $1 AND provider_id = $2 AND external_subject = $3`,
			tenantID, providerID, externalSubject,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.ProviderID,
			&out.ExternalSubject,
			&out.UserID,
			&out.MailboxID,
			&out.CreatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RecordLDAPSyncRun persists an LDAP directory sync run record.
func (s *PGStore) RecordLDAPSyncRun(ctx context.Context, tenantID int64, run LDAPSyncRun) (*LDAPSyncRun, error) {
	startedAt := run.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}

	var out LDAPSyncRun
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.ldap_sync_runs (
				tenant_id, provider_id, status, users_created, users_updated, users_disabled,
				error, started_at, finished_at
			)
			VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8, $9)
			RETURNING id, tenant_id, provider_id, status, users_created, users_updated, users_disabled,
			          COALESCE(error, ''), started_at, finished_at`,
			tenantID,
			run.ProviderID,
			run.Status,
			run.UsersCreated,
			run.UsersUpdated,
			run.UsersDisabled,
			run.Error,
			startedAt,
			run.FinishedAt,
		).Scan(
			&out.ID,
			&out.TenantID,
			&out.ProviderID,
			&out.Status,
			&out.UsersCreated,
			&out.UsersUpdated,
			&out.UsersDisabled,
			&out.Error,
			&out.StartedAt,
			&out.FinishedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListLDAPSyncRuns returns recent LDAP sync runs for a provider.
func (s *PGStore) ListLDAPSyncRuns(ctx context.Context, tenantID, providerID int64, limit int) ([]LDAPSyncRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var out []LDAPSyncRun
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, provider_id, status, users_created, users_updated, users_disabled,
			        COALESCE(error, ''), started_at, finished_at
			 FROM identity.ldap_sync_runs
			 WHERE tenant_id = $1 AND provider_id = $2
			 ORDER BY started_at DESC, id DESC
			 LIMIT $3`,
			tenantID, providerID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r LDAPSyncRun
			if err := rows.Scan(
				&r.ID, &r.TenantID, &r.ProviderID, &r.Status, &r.UsersCreated,
				&r.UsersUpdated, &r.UsersDisabled, &r.Error, &r.StartedAt, &r.FinishedAt,
			); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
