package profile

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/services/mailbox/provider"
)

// PGStore implements Store against mailbox.account_profiles and
// mailbox.linked_accounts with transaction-local RLS enforcement via
// SET LOCAL urmail.tenant_id and urmail.profile_id.
type PGStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PGStore)(nil)

// NewPGStore returns a PostgreSQL-backed profile Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withProfileTx(ctx context.Context, tenantID, profileID int64, fn func(tx pgx.Tx) error) error {
	if s.pool == nil {
		return errors.New("profile: pgx pool must not be nil")
	}
	if tenantID <= 0 {
		return ErrUnauthorized
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.tenant_id', $1, true)`, strconv.FormatInt(tenantID, 10)); err != nil {
		return err
	}
	profileVal := ""
	if profileID > 0 {
		profileVal = strconv.FormatInt(profileID, 10)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('urmail.profile_id', $1, true)`, profileVal); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mapPGError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ErrConflict
	}
	return err
}

func scanProfile(row pgx.Row) (*AccountProfile, error) {
	var p AccountProfile
	err := row.Scan(
		&p.ID,
		&p.TenantID,
		&p.PrimaryMailboxID,
		&p.EmailIdentifier,
		&p.DisplayName,
		&p.IsExternalOnly,
		&p.PasswordHash,
		&p.MFAEnabled,
		&p.MFASecretEncrypted,
		&p.Status,
		&p.CreatedAt,
		&p.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &p, nil
}

func scanLinkedAccount(row pgx.Row) (*LinkedAccount, error) {
	var a LinkedAccount
	err := row.Scan(
		&a.ID,
		&a.TenantID,
		&a.AccountProfileID,
		&a.Provider,
		&a.EmailAddress,
		&a.LocalMailboxID,
		&a.IMAPHost,
		&a.IMAPPort,
		&a.SMTPHost,
		&a.SMTPPort,
		&a.CredentialsEncrypted,
		&a.OAuthAppID,
		&a.SyncWindowDays,
		&a.SyncCursorJSON,
		&a.AIConsentGranted,
		&a.AdminDisabled,
		&a.Status,
		&a.LastSyncAt,
		&a.LastError,
		&a.CreatedAt,
		&a.UpdatedAt,
	)
	if err != nil {
		return nil, mapPGError(err)
	}
	return &a, nil
}

const profileColumns = `id, tenant_id, primary_mailbox_id, email_identifier, COALESCE(display_name, ''),
	is_external_only, COALESCE(password_hash, ''), mfa_enabled, mfa_secret_encrypted, status, created_at, updated_at`

const linkedAccountColumns = `id, tenant_id, account_profile_id, provider, email_address, local_mailbox_id,
	COALESCE(imap_host, ''), COALESCE(imap_port, 0), COALESCE(smtp_host, ''), COALESCE(smtp_port, 0),
	credentials_encrypted, oauth_app_id, sync_window_days, sync_cursor_json,
	ai_consent_granted, admin_disabled, status, last_sync_at, COALESCE(last_error, ''), created_at, updated_at`

// EnsureProfileForMailbox ensures an AccountProfile and local_dovecot LinkedAccount exist for a local mailbox.
func (s *PGStore) EnsureProfileForMailbox(ctx context.Context, tenantID int64, in EnsureMailboxProfileInput) (*AccountProfile, *LinkedAccount, error) {
	var prof *AccountProfile
	var linked *LinkedAccount

	err := s.withProfileTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		var err error
		prof, err = scanProfile(tx.QueryRow(ctx,
			`INSERT INTO mailbox.account_profiles (
				tenant_id, primary_mailbox_id, email_identifier, display_name,
				is_external_only, password_hash, status
			) VALUES ($1, $2, $3, NULLIF($4, ''), FALSE, NULLIF($5, ''), $6)
			ON CONFLICT (primary_mailbox_id) DO UPDATE SET
				updated_at = mailbox.account_profiles.updated_at
			RETURNING `+profileColumns,
			tenantID, in.MailboxID, in.EmailAddress, in.DisplayName, in.PasswordHash, in.Status,
		))
		if err != nil {
			return err
		}

		linkedStatus := StatusActive
		if prof.Status != StatusActive {
			linkedStatus = StatusDisabled
		}
		linked, err = scanLinkedAccount(tx.QueryRow(ctx,
			`INSERT INTO mailbox.linked_accounts (
				tenant_id, account_profile_id, provider, email_address, local_mailbox_id, status
			) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (local_mailbox_id) WHERE provider = 'local_dovecot' AND local_mailbox_id IS NOT NULL
			DO UPDATE SET updated_at = mailbox.linked_accounts.updated_at
			RETURNING `+linkedAccountColumns,
			tenantID, prof.ID, provider.ProviderKindLocalDovecot, prof.EmailIdentifier, in.MailboxID, linkedStatus,
		))
		return err
	})
	return prof, linked, err
}

// CreateExternalOnlyProfile creates an AccountProfile for an external-only user without a local mailbox.
func (s *PGStore) CreateExternalOnlyProfile(ctx context.Context, tenantID int64, in InviteExternalOnlyUserInput) (*AccountProfile, error) {
	var prof *AccountProfile
	err := s.withProfileTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		var err error
		prof, err = scanProfile(tx.QueryRow(ctx,
			`INSERT INTO mailbox.account_profiles (
				tenant_id, email_identifier, display_name, is_external_only,
				password_hash, mfa_enabled, mfa_secret_encrypted, status
			) VALUES ($1, $2, NULLIF($3, ''), TRUE, NULLIF($4, ''), $5, $6, 'active')
			RETURNING `+profileColumns,
			tenantID, in.EmailIdentifier, in.DisplayName, in.PasswordHash, in.MFAEnabled, in.MFASecretEncrypted,
		))
		if err == nil {
			prof.SSOBound = in.SSOBound
		}
		return err
	})
	return prof, err
}

// GetProfile retrieves an AccountProfile by ID within the tenant.
func (s *PGStore) GetProfile(ctx context.Context, tenantID, profileID int64) (*AccountProfile, error) {
	var prof *AccountProfile
	err := s.withProfileTx(ctx, tenantID, profileID, func(tx pgx.Tx) error {
		var err error
		prof, err = scanProfile(tx.QueryRow(ctx,
			`SELECT `+profileColumns+`
			 FROM mailbox.account_profiles
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, profileID,
		))
		return err
	})
	return prof, err
}

// CreateLinkedAccount persists a new external LinkedAccount under the given profile.
func (s *PGStore) CreateLinkedAccount(ctx context.Context, tenantID, profileID int64, in LinkExternalAccountInput) (*LinkedAccount, error) {
	var acct *LinkedAccount
	err := s.withProfileTx(ctx, tenantID, profileID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM mailbox.account_profiles WHERE tenant_id = $1 AND id = $2)`,
			tenantID, profileID,
		).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}

		var err error
		acct, err = scanLinkedAccount(tx.QueryRow(ctx,
			`INSERT INTO mailbox.linked_accounts (
				tenant_id, account_profile_id, provider, email_address,
				imap_host, imap_port, smtp_host, smtp_port,
				credentials_encrypted, oauth_app_id, sync_window_days, status
			) VALUES (
				$1, $2, $3, $4,
				NULLIF($5, ''), NULLIF($6, 0), NULLIF($7, ''), NULLIF($8, 0),
				$9, $10, $11, 'active'
			)
			RETURNING `+linkedAccountColumns,
			tenantID, profileID, in.Provider, in.EmailAddress,
			in.IMAPHost, in.IMAPPort, in.SMTPHost, in.SMTPPort,
			in.CredentialsEncrypted, in.OAuthAppID, in.SyncWindowDays,
		))
		return err
	})
	return acct, err
}

// GetLinkedAccount retrieves a LinkedAccount belonging to profileID within the tenant.
func (s *PGStore) GetLinkedAccount(ctx context.Context, tenantID, profileID, linkedAccountID int64) (*LinkedAccount, error) {
	var acct *LinkedAccount
	err := s.withProfileTx(ctx, tenantID, profileID, func(tx pgx.Tx) error {
		var err error
		acct, err = scanLinkedAccount(tx.QueryRow(ctx,
			`SELECT `+linkedAccountColumns+`
			 FROM mailbox.linked_accounts
			 WHERE tenant_id = $1 AND account_profile_id = $2 AND id = $3`,
			tenantID, profileID, linkedAccountID,
		))
		return err
	})
	return acct, err
}

// ListLinkedAccountsForProfile returns all linked accounts owned by profileID ordered by ID.
func (s *PGStore) ListLinkedAccountsForProfile(ctx context.Context, tenantID, profileID int64) ([]LinkedAccount, error) {
	var out []LinkedAccount
	err := s.withProfileTx(ctx, tenantID, profileID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT `+linkedAccountColumns+`
			 FROM mailbox.linked_accounts
			 WHERE tenant_id = $1 AND account_profile_id = $2
			 ORDER BY id ASC`,
			tenantID, profileID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			acct, err := scanLinkedAccount(rows)
			if err != nil {
				return err
			}
			out = append(out, *acct)
		}
		return rows.Err()
	})
	return out, err
}

// DeleteLinkedAccount removes a linked account belonging to profileID.
func (s *PGStore) DeleteLinkedAccount(ctx context.Context, tenantID, profileID, linkedAccountID int64) error {
	return s.withProfileTx(ctx, tenantID, profileID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`DELETE FROM mailbox.linked_accounts
			 WHERE tenant_id = $1 AND account_profile_id = $2 AND id = $3`,
			tenantID, profileID, linkedAccountID,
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

// SetAIConsent updates the AI consent flag on a linked account.
func (s *PGStore) SetAIConsent(ctx context.Context, tenantID, profileID, linkedAccountID int64, granted bool) error {
	return s.withProfileTx(ctx, tenantID, profileID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`UPDATE mailbox.linked_accounts
			 SET ai_consent_granted = $4, updated_at = now()
			 WHERE tenant_id = $1 AND account_profile_id = $2 AND id = $3`,
			tenantID, profileID, linkedAccountID, granted,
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

// AdminListLinkedAccounts lists linked accounts across the tenant matching filter.
func (s *PGStore) AdminListLinkedAccounts(ctx context.Context, tenantID int64, filter AdminListFilter) ([]AdminLinkedAccountSummary, error) {
	var out []AdminLinkedAccountSummary
	err := s.withProfileTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		conds := []string{"la.tenant_id = $1"}
		args := []any{tenantID}
		if filter.AccountProfileID > 0 {
			args = append(args, filter.AccountProfileID)
			conds = append(conds, fmt.Sprintf("la.account_profile_id = $%d", len(args)))
		}
		if filter.Provider != "" {
			args = append(args, filter.Provider)
			conds = append(conds, fmt.Sprintf("la.provider = $%d", len(args)))
		}
		if filter.Status != "" {
			args = append(args, filter.Status)
			conds = append(conds, fmt.Sprintf("la.status = $%d", len(args)))
		}

		limit := filter.Limit
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		offset := max(filter.Offset, 0)
		args = append(args, limit, offset)

		query := fmt.Sprintf(
			`SELECT la.id, la.tenant_id, la.account_profile_id, ap.email_identifier, ap.primary_mailbox_id,
			        la.provider, la.email_address, la.status, la.admin_disabled, la.ai_consent_granted,
			        la.last_sync_at, la.created_at, la.updated_at
			 FROM mailbox.linked_accounts la
			 JOIN mailbox.account_profiles ap ON ap.id = la.account_profile_id AND ap.tenant_id = la.tenant_id
			 WHERE %s
			 ORDER BY la.id ASC
			 LIMIT $%d OFFSET $%d`,
			strings.Join(conds, " AND "), len(args)-1, len(args),
		)

		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var item AdminLinkedAccountSummary
			if err := rows.Scan(
				&item.ID,
				&item.TenantID,
				&item.AccountProfileID,
				&item.UserEmail,
				&item.PrimaryMailboxID,
				&item.Provider,
				&item.EmailAddress,
				&item.Status,
				&item.AdminDisabled,
				&item.AIConsentGranted,
				&item.LastSyncAt,
				&item.CreatedAt,
				&item.UpdatedAt,
			); err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	return out, err
}

// AdminSetAccountDisabled enables or disables a linked account as an administrator.
func (s *PGStore) AdminSetAccountDisabled(ctx context.Context, tenantID, linkedAccountID int64, disabled bool) error {
	return s.withProfileTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		status := StatusActive
		if disabled {
			status = StatusDisabled
		}
		tag, err := tx.Exec(ctx,
			`UPDATE mailbox.linked_accounts
			 SET admin_disabled = $3, status = $4, updated_at = now()
			 WHERE tenant_id = $1 AND id = $2`,
			tenantID, linkedAccountID, disabled, status,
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

// AdminForceUnbind forcefully removes a non-local linked account as an administrator.
func (s *PGStore) AdminForceUnbind(ctx context.Context, tenantID, linkedAccountID int64) error {
	return s.withProfileTx(ctx, tenantID, 0, func(tx pgx.Tx) error {
		var prov string
		if err := tx.QueryRow(ctx,
			`SELECT provider FROM mailbox.linked_accounts WHERE tenant_id = $1 AND id = $2`,
			tenantID, linkedAccountID,
		).Scan(&prov); err != nil {
			return mapPGError(err)
		}
		if prov == provider.ProviderKindLocalDovecot {
			return ErrCannotUnlinkLocalAccount
		}
		tag, err := tx.Exec(ctx,
			`DELETE FROM mailbox.linked_accounts WHERE tenant_id = $1 AND id = $2`,
			tenantID, linkedAccountID,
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
