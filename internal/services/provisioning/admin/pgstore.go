package admin

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGStore implements Store against PostgreSQL tables public.tenants,
// public.domains, public.mailboxes, and public.mailbox_aliases.
type PGStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PGStore)(nil)

// NewPGStore returns a PostgreSQL-backed provisioning admin Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if s.pool == nil {
		return errors.New("provisioning/admin: pgx pool must not be nil")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if tenantID > 0 {
		if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mapPGError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrConflict
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// CreateTenant inserts a new tenant record.
func (s *PGStore) CreateTenant(ctx context.Context, t Tenant) (Tenant, error) {
	var out Tenant
	err := s.withTx(ctx, 0, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO public.tenants (brand_id, name, slug, status, quota_bytes, version, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 RETURNING id, brand_id, name, slug, status, quota_bytes, version, created_at, updated_at`,
			t.BrandID, t.Name, t.Slug, string(t.Status), t.QuotaBytes, t.Version, t.CreatedAt, t.UpdatedAt,
		).Scan(&out.ID, &out.BrandID, &out.Name, &out.Slug, &out.Status, &out.QuotaBytes, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Tenant{}, mapPGError(err)
	}
	out.ETag = FormatETag("tenant", out.ID, out.Version)
	return out, nil
}

// GetTenant fetches a tenant by ID.
func (s *PGStore) GetTenant(ctx context.Context, tenantID int64) (Tenant, error) {
	var out Tenant
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id, brand_id, name, slug, status, quota_bytes, version, created_at, updated_at
			 FROM public.tenants
			 WHERE id = $1`,
			tenantID,
		).Scan(&out.ID, &out.BrandID, &out.Name, &out.Slug, &out.Status, &out.QuotaBytes, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Tenant{}, mapPGError(err)
	}
	out.ETag = FormatETag("tenant", out.ID, out.Version)
	return out, nil
}

// ListTenants lists tenants with cursor pagination after afterID.
func (s *PGStore) ListTenants(ctx context.Context, afterID int64, limit int) ([]Tenant, error) {
	var out []Tenant
	err := s.withTx(ctx, 0, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, brand_id, name, slug, status, quota_bytes, version, created_at, updated_at
			 FROM public.tenants
			 WHERE id > $1
			 ORDER BY id ASC
			 LIMIT $2`,
			afterID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t Tenant
			if err := rows.Scan(&t.ID, &t.BrandID, &t.Name, &t.Slug, &t.Status, &t.QuotaBytes, &t.Version, &t.CreatedAt, &t.UpdatedAt); err != nil {
				return err
			}
			t.ETag = FormatETag("tenant", t.ID, t.Version)
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateTenant updates a tenant using optimistic concurrency with expectedETag.
func (s *PGStore) UpdateTenant(ctx context.Context, t Tenant, expectedETag string) (Tenant, error) {
	var out Tenant
	err := s.withTx(ctx, t.ID, func(tx pgx.Tx) error {
		var curVersion int64
		if err := tx.QueryRow(ctx, `SELECT version FROM public.tenants WHERE id = $1`, t.ID).Scan(&curVersion); err != nil {
			return mapPGError(err)
		}
		if FormatETag("tenant", t.ID, curVersion) != expectedETag {
			return ErrETagMismatch
		}
		return tx.QueryRow(ctx,
			`UPDATE public.tenants
			 SET name = $2, status = $3, quota_bytes = $4, version = $5, updated_at = $6
			 WHERE id = $1 AND version = $7
			 RETURNING id, brand_id, name, slug, status, quota_bytes, version, created_at, updated_at`,
			t.ID, t.Name, string(t.Status), t.QuotaBytes, t.Version, t.UpdatedAt, curVersion,
		).Scan(&out.ID, &out.BrandID, &out.Name, &out.Slug, &out.Status, &out.QuotaBytes, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Tenant{}, ErrETagMismatch
		}
		return Tenant{}, err
	}
	out.ETag = FormatETag("tenant", out.ID, out.Version)
	return out, nil
}

// CreateDomain inserts a new domain for a tenant.
func (s *PGStore) CreateDomain(ctx context.Context, d Domain) (Domain, error) {
	var out Domain
	var dnsProv sql.NullString
	var verifiedAt sql.NullTime
	err := s.withTx(ctx, d.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO public.domains (tenant_id, fqdn, mode, status, dns_provider, verification_token, verified_at, version, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10)
			 RETURNING id, tenant_id, fqdn, mode, status, dns_provider, verification_token, verified_at, version, created_at, updated_at`,
			d.TenantID, d.FQDN, d.Mode, string(d.Status), d.DNSProvider, d.VerificationToken, d.VerifiedAt, d.Version, d.CreatedAt, d.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.FQDN, &out.Mode, &out.Status, &dnsProv, &out.VerificationToken, &verifiedAt, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Domain{}, mapPGError(err)
	}
	out.DNSProvider = dnsProv.String
	if verifiedAt.Valid {
		t := verifiedAt.Time
		out.VerifiedAt = &t
	}
	out.ETag = FormatETag("domain", out.ID, out.Version)
	return out, nil
}

// GetDomain fetches a domain by tenantID and domainID.
func (s *PGStore) GetDomain(ctx context.Context, tenantID, domainID int64) (Domain, error) {
	var out Domain
	var dnsProv sql.NullString
	var verifiedAt sql.NullTime
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id, tenant_id, fqdn, mode, status, dns_provider, verification_token, verified_at, version, created_at, updated_at
			 FROM public.domains
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, domainID,
		).Scan(&out.ID, &out.TenantID, &out.FQDN, &out.Mode, &out.Status, &dnsProv, &out.VerificationToken, &verifiedAt, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Domain{}, mapPGError(err)
	}
	out.DNSProvider = dnsProv.String
	if verifiedAt.Valid {
		t := verifiedAt.Time
		out.VerifiedAt = &t
	}
	out.ETag = FormatETag("domain", out.ID, out.Version)
	return out, nil
}

// ListDomains lists domains for tenantID with cursor pagination after afterID.
func (s *PGStore) ListDomains(ctx context.Context, tenantID, afterID int64, limit int) ([]Domain, error) {
	var out []Domain
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, fqdn, mode, status, dns_provider, verification_token, verified_at, version, created_at, updated_at
			 FROM public.domains
			 WHERE tenant_id = $1 AND id > $2
			 ORDER BY id ASC
			 LIMIT $3`,
			tenantID, afterID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d Domain
			var dnsProv sql.NullString
			var verifiedAt sql.NullTime
			if err := rows.Scan(&d.ID, &d.TenantID, &d.FQDN, &d.Mode, &d.Status, &dnsProv, &d.VerificationToken, &verifiedAt, &d.Version, &d.CreatedAt, &d.UpdatedAt); err != nil {
				return err
			}
			d.DNSProvider = dnsProv.String
			if verifiedAt.Valid {
				t := verifiedAt.Time
				d.VerifiedAt = &t
			}
			d.ETag = FormatETag("domain", d.ID, d.Version)
			out = append(out, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateDomain updates a domain using optimistic concurrency with expectedETag.
func (s *PGStore) UpdateDomain(ctx context.Context, d Domain, expectedETag string) (Domain, error) {
	var out Domain
	var dnsProv sql.NullString
	var verifiedAt sql.NullTime
	err := s.withTx(ctx, d.TenantID, func(tx pgx.Tx) error {
		var curVersion int64
		if err := tx.QueryRow(ctx, `SELECT version FROM public.domains WHERE tenant_id = $1 AND id = $2`, d.TenantID, d.ID).Scan(&curVersion); err != nil {
			return mapPGError(err)
		}
		if FormatETag("domain", d.ID, curVersion) != expectedETag {
			return ErrETagMismatch
		}
		return tx.QueryRow(ctx,
			`UPDATE public.domains
			 SET mode = $3, status = $4, dns_provider = NULLIF($5, ''), verified_at = $6, version = $7, updated_at = $8
			 WHERE tenant_id = $1 AND id = $2 AND version = $9
			 RETURNING id, tenant_id, fqdn, mode, status, dns_provider, verification_token, verified_at, version, created_at, updated_at`,
			d.TenantID, d.ID, d.Mode, string(d.Status), d.DNSProvider, d.VerifiedAt, d.Version, d.UpdatedAt, curVersion,
		).Scan(&out.ID, &out.TenantID, &out.FQDN, &out.Mode, &out.Status, &dnsProv, &out.VerificationToken, &verifiedAt, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Domain{}, ErrETagMismatch
		}
		return Domain{}, err
	}
	out.DNSProvider = dnsProv.String
	if verifiedAt.Valid {
		t := verifiedAt.Time
		out.VerifiedAt = &t
	}
	out.ETag = FormatETag("domain", out.ID, out.Version)
	return out, nil
}

// CreateMailbox inserts a new mailbox for a tenant.
func (s *PGStore) CreateMailbox(ctx context.Context, m Mailbox) (Mailbox, error) {
	var out Mailbox
	var displayName sql.NullString
	err := s.withTx(ctx, m.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO public.mailboxes
			 (tenant_id, domain_id, local_part, address, display_name, password_hash, quota_bytes, status, send_enabled, version, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, NULLIF($5, ''), '!locked', $6, $7, $8, $9, $10, $11)
			 RETURNING id, tenant_id, domain_id, local_part, address, display_name, quota_bytes, status, send_enabled, version, created_at, updated_at`,
			m.TenantID, m.DomainID, m.LocalPart, strings.ToLower(m.Address), m.DisplayName, m.QuotaBytes, string(m.Status), m.SendEnabled, m.Version, m.CreatedAt, m.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.DomainID, &out.LocalPart, &out.Address, &displayName, &out.QuotaBytes, &out.Status, &out.SendEnabled, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Mailbox{}, mapPGError(err)
	}
	out.DisplayName = displayName.String
	out.ETag = FormatETag("mailbox", out.ID, out.Version)
	return out, nil
}

// GetMailbox fetches a mailbox by tenantID and mailboxID.
func (s *PGStore) GetMailbox(ctx context.Context, tenantID, mailboxID int64) (Mailbox, error) {
	var out Mailbox
	var displayName sql.NullString
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT id, tenant_id, domain_id, local_part, address, display_name, quota_bytes, status, send_enabled, version, created_at, updated_at
			 FROM public.mailboxes
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, mailboxID,
		).Scan(&out.ID, &out.TenantID, &out.DomainID, &out.LocalPart, &out.Address, &displayName, &out.QuotaBytes, &out.Status, &out.SendEnabled, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Mailbox{}, mapPGError(err)
	}
	out.DisplayName = displayName.String
	out.ETag = FormatETag("mailbox", out.ID, out.Version)
	return out, nil
}

// ListMailboxes lists mailboxes for tenantID with cursor pagination after afterID.
func (s *PGStore) ListMailboxes(ctx context.Context, tenantID, afterID int64, limit int) ([]Mailbox, error) {
	var out []Mailbox
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, domain_id, local_part, address, display_name, quota_bytes, status, send_enabled, version, created_at, updated_at
			 FROM public.mailboxes
			 WHERE tenant_id = $1 AND id > $2
			 ORDER BY id ASC
			 LIMIT $3`,
			tenantID, afterID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m Mailbox
			var displayName sql.NullString
			if err := rows.Scan(&m.ID, &m.TenantID, &m.DomainID, &m.LocalPart, &m.Address, &displayName, &m.QuotaBytes, &m.Status, &m.SendEnabled, &m.Version, &m.CreatedAt, &m.UpdatedAt); err != nil {
				return err
			}
			m.DisplayName = displayName.String
			m.ETag = FormatETag("mailbox", m.ID, m.Version)
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateMailbox updates a mailbox using optimistic concurrency with expectedETag.
func (s *PGStore) UpdateMailbox(ctx context.Context, m Mailbox, expectedETag string) (Mailbox, error) {
	var out Mailbox
	var displayName sql.NullString
	err := s.withTx(ctx, m.TenantID, func(tx pgx.Tx) error {
		var curVersion int64
		if err := tx.QueryRow(ctx, `SELECT version FROM public.mailboxes WHERE tenant_id = $1 AND id = $2`, m.TenantID, m.ID).Scan(&curVersion); err != nil {
			return mapPGError(err)
		}
		if FormatETag("mailbox", m.ID, curVersion) != expectedETag {
			return ErrETagMismatch
		}
		return tx.QueryRow(ctx,
			`UPDATE public.mailboxes
			 SET display_name = NULLIF($3, ''), quota_bytes = $4, status = $5, send_enabled = $6, version = $7, updated_at = $8
			 WHERE tenant_id = $1 AND id = $2 AND version = $9
			 RETURNING id, tenant_id, domain_id, local_part, address, display_name, quota_bytes, status, send_enabled, version, created_at, updated_at`,
			m.TenantID, m.ID, m.DisplayName, m.QuotaBytes, string(m.Status), m.SendEnabled, m.Version, m.UpdatedAt, curVersion,
		).Scan(&out.ID, &out.TenantID, &out.DomainID, &out.LocalPart, &out.Address, &displayName, &out.QuotaBytes, &out.Status, &out.SendEnabled, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Mailbox{}, ErrETagMismatch
		}
		return Mailbox{}, err
	}
	out.DisplayName = displayName.String
	out.ETag = FormatETag("mailbox", out.ID, out.Version)
	return out, nil
}

// DeleteMailbox deletes a mailbox by tenantID and mailboxID.
func (s *PGStore) DeleteMailbox(ctx context.Context, tenantID, mailboxID int64) error {
	return s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM public.mailboxes WHERE tenant_id = $1 AND id = $2`, tenantID, mailboxID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// CreateAlias inserts a new mail alias for a tenant.
func (s *PGStore) CreateAlias(ctx context.Context, a Alias) (Alias, error) {
	var out Alias
	senderLogins := a.SenderLogins
	if senderLogins == nil {
		senderLogins = []string{}
	}
	err := s.withTx(ctx, a.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO public.mailbox_aliases
			 (tenant_id, domain_id, local_part, target, kind, active, sender_logins, version, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			 RETURNING id, tenant_id, domain_id, local_part, target, kind, active, sender_logins, version, created_at, updated_at`,
			a.TenantID, a.DomainID, a.LocalPart, a.Target, string(a.Kind), a.Active, senderLogins, a.Version, a.CreatedAt, a.UpdatedAt,
		).Scan(&out.ID, &out.TenantID, &out.DomainID, &out.LocalPart, &out.Target, &out.Kind, &out.Active, &out.SenderLogins, &out.Version, &out.CreatedAt, &out.UpdatedAt)
	})
	if err != nil {
		return Alias{}, mapPGError(err)
	}
	out.ETag = FormatETag("alias", out.ID, out.Version)
	return out, nil
}

// ListAliases lists aliases for tenantID with cursor pagination after afterID.
func (s *PGStore) ListAliases(ctx context.Context, tenantID, afterID int64, limit int) ([]Alias, error) {
	var out []Alias
	err := s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, tenant_id, domain_id, local_part, target, kind, active, sender_logins, version, created_at, updated_at
			 FROM public.mailbox_aliases
			 WHERE tenant_id = $1 AND id > $2
			 ORDER BY id ASC
			 LIMIT $3`,
			tenantID, afterID, limit,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a Alias
			if err := rows.Scan(&a.ID, &a.TenantID, &a.DomainID, &a.LocalPart, &a.Target, &a.Kind, &a.Active, &a.SenderLogins, &a.Version, &a.CreatedAt, &a.UpdatedAt); err != nil {
				return err
			}
			a.ETag = FormatETag("alias", a.ID, a.Version)
			out = append(out, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteAlias deletes an alias by tenantID and aliasID.
func (s *PGStore) DeleteAlias(ctx context.Context, tenantID, aliasID int64) error {
	return s.withTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM public.mailbox_aliases WHERE tenant_id = $1 AND id = $2`, tenantID, aliasID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}
