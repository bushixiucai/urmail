package oauth

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Compile-time checks that PGStore implements Store and extension interfaces.
var (
	_ Store            = (*PGStore)(nil)
	_ deviceFlowStore  = (*PGStore)(nil)
	_ deviceTokenStore = (*PGStore)(nil)
)

// PGStore implements Store against PostgreSQL identity.oauth_clients,
// identity.oauth_authorization_codes, and identity.oauth_tokens.
// Tenant-scoped writes set urmail.tenant_id via transaction-local set_config(..., true).
// Cross-tenant token lookups and revocations require a pool role with BYPASSRLS
// (e.g. urmail_platform).
type PGStore struct {
	pool *pgxpool.Pool
}

// NewPGStore returns a PostgreSQL-backed OAuth 2.1 Store.
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (s *PGStore) withTx(ctx context.Context, tenantID *int64, fn func(tx pgx.Tx) error) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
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

func (s *PGStore) withTenantTx(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	return s.withTx(ctx, &tenantID, fn)
}

// CreateClient persists a new OAuth 2.1 client record.
func (s *PGStore) CreateClient(ctx context.Context, rec *ClientRecord) (*ClientRecord, error) {
	if rec == nil {
		return nil, ErrInvalidInput
	}
	redirects := nonNilStrings(rec.RedirectURIs)
	grants := nonNilStrings(rec.GrantTypes)
	scopes := nonNilStrings(rec.AllowedScopes)
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	var out ClientRecord
	trustTier := rec.TrustTier
	if trustTier == "" {
		switch {
		case rec.IsOfficialPublic:
			trustTier = TrustTierOfficialPublic
		case rec.Approved:
			trustTier = TrustTierApproved
		default:
			trustTier = TrustTierUnverified
		}
	}
	err := s.withTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.oauth_clients (
				client_id, client_secret_hash, tenant_id, name,
				redirect_uris, grant_types, allowed_scopes,
				dynamic_registered, approved, trust_tier, is_official_public,
				revoked_at, created_at
			)
			VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			RETURNING id, client_id, COALESCE(client_secret_hash, ''), tenant_id, name,
			          redirect_uris, grant_types, allowed_scopes,
			          dynamic_registered, approved, trust_tier, is_official_public,
			          revoked_at, created_at`,
			rec.ClientID,
			rec.ClientSecretHash,
			rec.TenantID,
			rec.Name,
			redirects,
			grants,
			scopes,
			rec.DynamicRegistered,
			rec.Approved,
			trustTier,
			rec.IsOfficialPublic,
			rec.RevokedAt,
			createdAt,
		).Scan(
			&out.ID,
			&out.ClientID,
			&out.ClientSecretHash,
			&out.TenantID,
			&out.Name,
			&out.RedirectURIs,
			&out.GrantTypes,
			&out.AllowedScopes,
			&out.DynamicRegistered,
			&out.Approved,
			&out.TrustTier,
			&out.IsOfficialPublic,
			&out.RevokedAt,
			&out.CreatedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetClientByID retrieves an OAuth 2.1 client record by client_id.
func (s *PGStore) GetClientByID(ctx context.Context, clientID string) (*ClientRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out ClientRecord
	err := s.pool.QueryRow(ctx,
		`SELECT id, client_id, COALESCE(client_secret_hash, ''), tenant_id, name,
		        redirect_uris, grant_types, allowed_scopes,
		        dynamic_registered, approved, trust_tier, is_official_public,
		        revoked_at, created_at
		 FROM identity.oauth_clients
		 WHERE client_id = $1`,
		clientID,
	).Scan(
		&out.ID,
		&out.ClientID,
		&out.ClientSecretHash,
		&out.TenantID,
		&out.Name,
		&out.RedirectURIs,
		&out.GrantTypes,
		&out.AllowedScopes,
		&out.DynamicRegistered,
		&out.Approved,
		&out.TrustTier,
		&out.IsOfficialPublic,
		&out.RevokedAt,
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

// CreateAuthCode persists a new OAuth 2.1 authorization code.
func (s *PGStore) CreateAuthCode(ctx context.Context, rec *AuthCodeRecord) error {
	if rec == nil || rec.TenantID <= 0 {
		return ErrInvalidInput
	}
	subType := rec.SubType
	if subType == "" {
		subType = SubTypeMailbox
	}
	scopes := nonNilStrings(rec.Scopes)
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	return s.withTenantTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`INSERT INTO identity.oauth_authorization_codes (
				code_hash, client_id, tenant_id, sub_type, user_id, mailbox_id,
				account_profile_id, device_id,
				redirect_uri, scopes, code_challenge, code_challenge_method,
				expires_at, consumed_at, created_at
			)
			VALUES ($1, $2, $3, $4, NULLIF($5, 0), NULLIF($6, 0), NULLIF($7, 0), $8, $9, $10, $11, $12, $13, $14, $15)`,
			rec.CodeHash,
			rec.ClientID,
			rec.TenantID,
			subType,
			rec.UserID,
			rec.MailboxID,
			rec.AccountProfileID,
			rec.DeviceID,
			rec.RedirectURI,
			scopes,
			rec.CodeChallenge,
			rec.CodeChallengeMethod,
			rec.ExpiresAt,
			rec.ConsumedAt,
			createdAt,
		)
		return err
	})
}

// ConsumeAuthCode atomically marks an authorization code as consumed and returns it.
func (s *PGStore) ConsumeAuthCode(ctx context.Context, codeHash string, consumedAt time.Time) (*AuthCodeRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out AuthCodeRecord
	err := s.pool.QueryRow(ctx,
		`UPDATE identity.oauth_authorization_codes
		 SET consumed_at = $2
		 WHERE code_hash = $1
		   AND consumed_at IS NULL
		   AND expires_at > $2
		 RETURNING code_hash, client_id, tenant_id, sub_type,
		           COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0), device_id,
		           redirect_uri, scopes, code_challenge, code_challenge_method,
		           expires_at, consumed_at, created_at`,
		codeHash, consumedAt,
	).Scan(
		&out.CodeHash,
		&out.ClientID,
		&out.TenantID,
		&out.SubType,
		&out.UserID,
		&out.MailboxID,
		&out.AccountProfileID,
		&out.DeviceID,
		&out.RedirectURI,
		&out.Scopes,
		&out.CodeChallenge,
		&out.CodeChallengeMethod,
		&out.ExpiresAt,
		&out.ConsumedAt,
		&out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateToken persists a new OAuth 2.1 access/refresh token record.
func (s *PGStore) CreateToken(ctx context.Context, rec *TokenRecord) (*TokenRecord, error) {
	if rec == nil || rec.TenantID <= 0 {
		return nil, ErrInvalidInput
	}
	subType := rec.SubType
	if subType == "" {
		subType = SubTypeMailbox
	}
	scopes := nonNilStrings(rec.Scopes)
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	var out TokenRecord
	err := s.withTenantTx(ctx, rec.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`INSERT INTO identity.oauth_tokens (
				client_id, tenant_id, sub_type, user_id, mailbox_id, account_profile_id, device_id,
				access_token_hash, refresh_token_hash, family_id,
				scopes, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at
			)
			VALUES ($1, $2, $3, NULLIF($4, 0), NULLIF($5, 0), NULLIF($6, 0), $7, $8, NULLIF($9, ''), NULLIF($10, ''), $11, $12, $13, $14, $15, $16)
			RETURNING id, client_id, tenant_id, sub_type,
			          COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0), device_id,
			          access_token_hash, COALESCE(refresh_token_hash, ''), COALESCE(family_id, ''),
			          scopes, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at`,
			rec.ClientID,
			rec.TenantID,
			subType,
			rec.UserID,
			rec.MailboxID,
			rec.AccountProfileID,
			rec.DeviceID,
			rec.AccessTokenHash,
			rec.RefreshTokenHash,
			rec.FamilyID,
			scopes,
			rec.ExpiresAt,
			rec.RefreshExpiresAt,
			rec.RotatedAt,
			rec.RevokedAt,
			createdAt,
		).Scan(
			&out.ID,
			&out.ClientID,
			&out.TenantID,
			&out.SubType,
			&out.UserID,
			&out.MailboxID,
			&out.AccountProfileID,
			&out.DeviceID,
			&out.AccessTokenHash,
			&out.RefreshTokenHash,
			&out.FamilyID,
			&out.Scopes,
			&out.ExpiresAt,
			&out.RefreshExpiresAt,
			&out.RotatedAt,
			&out.RevokedAt,
			&out.CreatedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTokenByAccessHash retrieves a token record by its access token hash.
func (s *PGStore) GetTokenByAccessHash(ctx context.Context, accessHash string) (*TokenRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out TokenRecord
	err := s.pool.QueryRow(ctx,
		`SELECT id, client_id, tenant_id, sub_type,
		        COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0), device_id,
		        access_token_hash, COALESCE(refresh_token_hash, ''), COALESCE(family_id, ''),
		        scopes, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at
		 FROM identity.oauth_tokens
		 WHERE access_token_hash = $1`,
		accessHash,
	).Scan(
		&out.ID,
		&out.ClientID,
		&out.TenantID,
		&out.SubType,
		&out.UserID,
		&out.MailboxID,
		&out.AccountProfileID,
		&out.DeviceID,
		&out.AccessTokenHash,
		&out.RefreshTokenHash,
		&out.FamilyID,
		&out.Scopes,
		&out.ExpiresAt,
		&out.RefreshExpiresAt,
		&out.RotatedAt,
		&out.RevokedAt,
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

// GetTokenByRefreshHash retrieves a token record by its refresh token hash.
func (s *PGStore) GetTokenByRefreshHash(ctx context.Context, refreshHash string) (*TokenRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out TokenRecord
	err := s.pool.QueryRow(ctx,
		`SELECT id, client_id, tenant_id, sub_type,
		        COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0), device_id,
		        access_token_hash, COALESCE(refresh_token_hash, ''), COALESCE(family_id, ''),
		        scopes, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at
		 FROM identity.oauth_tokens
		 WHERE refresh_token_hash = $1`,
		refreshHash,
	).Scan(
		&out.ID,
		&out.ClientID,
		&out.TenantID,
		&out.SubType,
		&out.UserID,
		&out.MailboxID,
		&out.AccountProfileID,
		&out.DeviceID,
		&out.AccessTokenHash,
		&out.RefreshTokenHash,
		&out.FamilyID,
		&out.Scopes,
		&out.ExpiresAt,
		&out.RefreshExpiresAt,
		&out.RotatedAt,
		&out.RevokedAt,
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

// MarkTokenRotated marks a token record as rotated at rotatedAt.
func (s *PGStore) MarkTokenRotated(ctx context.Context, id int64, rotatedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.oauth_tokens
		 SET rotated_at = $2,
		     revoked_at = COALESCE(revoked_at, $2)
		 WHERE id = $1`,
		id, rotatedAt,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeTokenByHash revokes a token matching the given access or refresh hash.
func (s *PGStore) RevokeTokenByHash(ctx context.Context, tokenHash string, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE identity.oauth_tokens
		 SET revoked_at = COALESCE(revoked_at, $2)
		 WHERE access_token_hash = $1 OR refresh_token_hash = $1`,
		tokenHash, revokedAt,
	)
	return err
}

// RevokeTokenFamily revokes all tokens belonging to familyID.
func (s *PGStore) RevokeTokenFamily(ctx context.Context, familyID string, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	_, err := s.pool.Exec(ctx,
		`UPDATE identity.oauth_tokens
		 SET revoked_at = COALESCE(revoked_at, $2)
		 WHERE family_id = $1`,
		familyID, revokedAt,
	)
	return err
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// GetSettings retrieves the platform-level OAuth 2.1 registration settings.
func (s *PGStore) GetSettings(ctx context.Context) (OAuthSettings, error) {
	if s == nil || s.pool == nil {
		return OAuthSettings{}, errors.New("oauth: nil pgx pool")
	}
	var out OAuthSettings
	err := s.pool.QueryRow(ctx,
		`SELECT dynamic_registration_enabled, require_operator_approval, updated_at
		 FROM identity.oauth_settings WHERE id = 1`,
	).Scan(&out.DynamicRegistrationEnabled, &out.RequireOperatorApproval, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthSettings{DynamicRegistrationEnabled: false, RequireOperatorApproval: true}, nil
	}
	return out, err
}

// UpdateSettings updates the platform-level OAuth 2.1 registration settings.
func (s *PGStore) UpdateSettings(ctx context.Context, dynamicRegEnabled, requireApproval bool) (OAuthSettings, error) {
	if s == nil || s.pool == nil {
		return OAuthSettings{}, errors.New("oauth: nil pgx pool")
	}
	var out OAuthSettings
	err := s.pool.QueryRow(ctx,
		`INSERT INTO identity.oauth_settings (id, dynamic_registration_enabled, require_operator_approval, updated_at)
		 VALUES (1, $1, $2, now())
		 ON CONFLICT (id) DO UPDATE SET
		   dynamic_registration_enabled = EXCLUDED.dynamic_registration_enabled,
		   require_operator_approval = EXCLUDED.require_operator_approval,
		   updated_at = now()
		 RETURNING dynamic_registration_enabled, require_operator_approval, updated_at`,
		dynamicRegEnabled, requireApproval,
	).Scan(&out.DynamicRegistrationEnabled, &out.RequireOperatorApproval, &out.UpdatedAt)
	return out, err
}

// ListClients lists registered OAuth 2.1 clients, optionally filtered by tenantID.
func (s *PGStore) ListClients(ctx context.Context, tenantID *int64) ([]*ClientRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var rows pgx.Rows
	var err error
	if tenantID != nil && *tenantID > 0 {
		rows, err = s.pool.Query(ctx,
			`SELECT id, client_id, COALESCE(client_secret_hash, ''), tenant_id, name,
			        redirect_uris, grant_types, allowed_scopes, dynamic_registered, approved,
			        trust_tier, is_official_public, revoked_at, created_at
			 FROM identity.oauth_clients
			 WHERE tenant_id = $1 OR tenant_id IS NULL
			 ORDER BY created_at DESC, id DESC`,
			*tenantID,
		)
	} else {
		rows, err = s.pool.Query(ctx,
			`SELECT id, client_id, COALESCE(client_secret_hash, ''), tenant_id, name,
			        redirect_uris, grant_types, allowed_scopes, dynamic_registered, approved,
			        trust_tier, is_official_public, revoked_at, created_at
			 FROM identity.oauth_clients
			 ORDER BY created_at DESC, id DESC`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ClientRecord
	for rows.Next() {
		var rec ClientRecord
		if err := rows.Scan(
			&rec.ID, &rec.ClientID, &rec.ClientSecretHash, &rec.TenantID, &rec.Name,
			&rec.RedirectURIs, &rec.GrantTypes, &rec.AllowedScopes, &rec.DynamicRegistered, &rec.Approved,
			&rec.TrustTier, &rec.IsOfficialPublic, &rec.RevokedAt, &rec.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &rec)
	}
	return out, rows.Err()
}

// SetClientApproved updates the approval status of an OAuth 2.1 client.
func (s *PGStore) SetClientApproved(ctx context.Context, clientID string, approved bool) (*ClientRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var rec ClientRecord
	err := s.pool.QueryRow(ctx,
		`UPDATE identity.oauth_clients
		 SET approved = $2,
		     trust_tier = CASE
		       WHEN $2 AND trust_tier IN ('unverified', 'standard') THEN 'approved'
		       WHEN NOT $2 AND trust_tier = 'approved' THEN 'unverified'
		       ELSE trust_tier
		     END
		 WHERE client_id = $1
		 RETURNING id, client_id, COALESCE(client_secret_hash, ''), tenant_id, name,
		           redirect_uris, grant_types, allowed_scopes, dynamic_registered, approved,
		           trust_tier, is_official_public, revoked_at, created_at`,
		clientID, approved,
	).Scan(
		&rec.ID, &rec.ClientID, &rec.ClientSecretHash, &rec.TenantID, &rec.Name,
		&rec.RedirectURIs, &rec.GrantTypes, &rec.AllowedScopes, &rec.DynamicRegistered, &rec.Approved,
		&rec.TrustTier, &rec.IsOfficialPublic, &rec.RevokedAt, &rec.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// RevokeClient revokes an OAuth 2.1 client at revokedAt.
func (s *PGStore) RevokeClient(ctx context.Context, clientID string, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.oauth_clients SET revoked_at = COALESCE(revoked_at, $2) WHERE client_id = $1`,
		clientID, revokedAt,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListUserAuthorizations lists active OAuth 2.1 client authorizations for a user or mailbox.
func (s *PGStore) ListUserAuthorizations(ctx context.Context, tenantID, userID int64, mailboxID *int64) ([]*AuthorizationSummary, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out []*AuthorizationSummary
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT DISTINCT ON (t.client_id)
			        t.client_id, COALESCE(c.name, t.client_id), t.tenant_id,
			        COALESCE(t.user_id, 0), COALESCE(t.mailbox_id, 0),
			        t.scopes, t.created_at, t.expires_at
			 FROM identity.oauth_tokens t
			 LEFT JOIN identity.oauth_clients c ON c.client_id = t.client_id
			 WHERE t.tenant_id = $1
			   AND ($2::bigint = 0 OR t.user_id = $2)
			   AND ($3::bigint = 0 OR t.mailbox_id = $3)
			   AND t.revoked_at IS NULL
			   AND t.expires_at > now()
			 ORDER BY t.client_id, t.created_at DESC`,
			tenantID, userID, func() int64 {
				if mailboxID != nil {
					return *mailboxID
				}
				return 0
			}(),
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a AuthorizationSummary
			if err := rows.Scan(
				&a.ClientID, &a.ClientName, &a.TenantID, &a.UserID, &a.MailboxID,
				&a.Scopes, &a.AuthorizedAt, &a.ExpiresAt,
			); err != nil {
				return err
			}
			out = append(out, &a)
		}
		return rows.Err()
	})
	return out, err
}

// RevokeUserAuthorization revokes all tokens for a user's authorization of clientID.
func (s *PGStore) RevokeUserAuthorization(ctx context.Context, tenantID, userID int64, clientID string, revokedAt time.Time) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	return s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE identity.oauth_tokens
			 SET revoked_at = COALESCE(revoked_at, $4)
			 WHERE tenant_id = $1 AND user_id = $2 AND client_id = $3 AND revoked_at IS NULL`,
			tenantID, userID, clientID, revokedAt,
		)
		return err
	})
}

// CreateDeviceCode persists a new OAuth 2.0 device authorization code record.
func (s *PGStore) CreateDeviceCode(ctx context.Context, rec *DeviceCodeRecord) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	if rec == nil {
		return ErrInvalidInput
	}
	subType := rec.SubType
	if subType == "" {
		subType = SubTypeMailbox
	}
	tenantID := rec.TenantID
	if tenantID <= 0 {
		tenantID = 1
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO identity.oauth_device_codes (
			device_code_hash, user_code, client_id, sub_type, scopes, status,
			tenant_id, user_id, mailbox_id, account_profile_id,
			expires_at, interval_seconds, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, 0), NULLIF($9, 0), NULLIF($10, 0), $11, $12, $13)`,
		rec.DeviceCodeHash,
		rec.UserCode,
		rec.ClientID,
		subType,
		nonNilStrings(rec.Scopes),
		rec.Status,
		tenantID,
		rec.UserID,
		rec.MailboxID,
		rec.AccountProfileID,
		rec.ExpiresAt,
		rec.IntervalSeconds,
		createdAt,
	)
	return err
}

// GetDeviceCodeByHash retrieves a device authorization code record by device_code_hash.
func (s *PGStore) GetDeviceCodeByHash(ctx context.Context, deviceCodeHash string) (*DeviceCodeRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out DeviceCodeRecord
	err := s.pool.QueryRow(ctx,
		`SELECT device_code_hash, user_code, client_id, sub_type, scopes, status,
		        tenant_id, COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0),
		        expires_at, interval_seconds, created_at
		 FROM identity.oauth_device_codes
		 WHERE device_code_hash = $1`,
		deviceCodeHash,
	).Scan(
		&out.DeviceCodeHash, &out.UserCode, &out.ClientID, &out.SubType, &out.Scopes, &out.Status,
		&out.TenantID, &out.UserID, &out.MailboxID, &out.AccountProfileID,
		&out.ExpiresAt, &out.IntervalSeconds, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetDeviceCodeByUserCode retrieves a device authorization code record by user_code.
func (s *PGStore) GetDeviceCodeByUserCode(ctx context.Context, userCode string) (*DeviceCodeRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out DeviceCodeRecord
	err := s.pool.QueryRow(ctx,
		`SELECT device_code_hash, user_code, client_id, sub_type, scopes, status,
		        tenant_id, COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0),
		        expires_at, interval_seconds, created_at
		 FROM identity.oauth_device_codes
		 WHERE user_code = $1`,
		userCode,
	).Scan(
		&out.DeviceCodeHash, &out.UserCode, &out.ClientID, &out.SubType, &out.Scopes, &out.Status,
		&out.TenantID, &out.UserID, &out.MailboxID, &out.AccountProfileID,
		&out.ExpiresAt, &out.IntervalSeconds, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateDeviceCode updates the status and subject fields of a device code record.
func (s *PGStore) UpdateDeviceCode(ctx context.Context, rec *DeviceCodeRecord) error {
	if s == nil || s.pool == nil {
		return errors.New("oauth: nil pgx pool")
	}
	if rec == nil {
		return ErrInvalidInput
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE identity.oauth_device_codes
		 SET status = $2,
		     sub_type = $3,
		     tenant_id = $4,
		     user_id = NULLIF($5, 0),
		     mailbox_id = NULLIF($6, 0),
		     account_profile_id = NULLIF($7, 0),
		     interval_seconds = $8
		 WHERE device_code_hash = $1`,
		rec.DeviceCodeHash,
		rec.Status,
		rec.SubType,
		rec.TenantID,
		rec.UserID,
		rec.MailboxID,
		rec.AccountProfileID,
		rec.IntervalSeconds,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ConsumeDeviceCode atomically marks an authorized device code as consumed and returns it.
func (s *PGStore) ConsumeDeviceCode(ctx context.Context, deviceCodeHash string) (*DeviceCodeRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out DeviceCodeRecord
	err := s.pool.QueryRow(ctx,
		`UPDATE identity.oauth_device_codes
		 SET status = 'consumed'
		 WHERE device_code_hash = $1
		   AND status = 'authorized'
		 RETURNING device_code_hash, user_code, client_id, sub_type, scopes, status,
		           tenant_id, COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0),
		           expires_at, interval_seconds, created_at`,
		deviceCodeHash,
	).Scan(
		&out.DeviceCodeHash, &out.UserCode, &out.ClientID, &out.SubType, &out.Scopes, &out.Status,
		&out.TenantID, &out.UserID, &out.MailboxID, &out.AccountProfileID,
		&out.ExpiresAt, &out.IntervalSeconds, &out.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListTokensByDevice lists token records issued to a given deviceID within a tenant.
func (s *PGStore) ListTokensByDevice(ctx context.Context, tenantID int64, deviceID string) ([]*TokenRecord, error) {
	if s == nil || s.pool == nil {
		return nil, errors.New("oauth: nil pgx pool")
	}
	var out []*TokenRecord
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT id, client_id, tenant_id, sub_type,
			        COALESCE(user_id, 0), COALESCE(mailbox_id, 0), COALESCE(account_profile_id, 0), device_id,
			        access_token_hash, COALESCE(refresh_token_hash, ''), COALESCE(family_id, ''),
			        scopes, expires_at, refresh_expires_at, rotated_at, revoked_at, created_at
			 FROM identity.oauth_tokens
			 WHERE tenant_id = $1
			   AND device_id = $2
			   AND revoked_at IS NULL
			 ORDER BY created_at DESC, id DESC`,
			tenantID, deviceID,
		)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var rec TokenRecord
			if err := rows.Scan(
				&rec.ID, &rec.ClientID, &rec.TenantID, &rec.SubType,
				&rec.UserID, &rec.MailboxID, &rec.AccountProfileID, &rec.DeviceID,
				&rec.AccessTokenHash, &rec.RefreshTokenHash, &rec.FamilyID,
				&rec.Scopes, &rec.ExpiresAt, &rec.RefreshExpiresAt, &rec.RotatedAt, &rec.RevokedAt, &rec.CreatedAt,
			); err != nil {
				return err
			}
			out = append(out, &rec)
		}
		return rows.Err()
	})
	return out, err
}

// RevokeTokensByDevice revokes all active tokens for deviceID within a tenant and returns the count.
func (s *PGStore) RevokeTokensByDevice(ctx context.Context, tenantID int64, deviceID string, revokedAt time.Time) (int64, error) {
	if s == nil || s.pool == nil {
		return 0, errors.New("oauth: nil pgx pool")
	}
	var revoked int64
	err := s.withTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx,
			`WITH target_families AS (
				SELECT DISTINCT family_id
				FROM identity.oauth_tokens
				WHERE tenant_id = $1 AND device_id = $2 AND family_id IS NOT NULL AND family_id <> ''
			)
			UPDATE identity.oauth_tokens
			SET revoked_at = COALESCE(revoked_at, $3)
			WHERE tenant_id = $1
			  AND revoked_at IS NULL
			  AND (device_id = $2 OR family_id IN (SELECT family_id FROM target_families))`,
			tenantID, deviceID, revokedAt,
		)
		if err != nil {
			return err
		}
		revoked = tag.RowsAffected()
		return nil
	})
	return revoked, err
}
