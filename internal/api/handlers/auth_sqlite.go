// auth_sqlite.go｜SQLiteAuthStore implements AuthStore via database/sql.
// Ported from internal/store/auth.sql.go (sqlc/pgx/v5) and
// platform_auth_security.sql.go.  All pgtype fields constructed from
// database/sql NULL-safe scans.  CAS semantics preserved.  SQLite-specific
// security methods implemented inline (not delegating to store.Querier
// whose DBTX requires pgx types).
package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"

	"github.com/bushixiucai/urmail/internal/store"
	"github.com/jackc/pgx/v5/pgtype"
)

type SQLiteAuthStore struct{ DB *sql.DB }

var _ AuthStore = (*SQLiteAuthStore)(nil)

func NewSQLiteAuthStore(db *sql.DB) *SQLiteAuthStore { return &SQLiteAuthStore{DB: db} }

func pgInt8(ni sql.NullInt64) pgtype.Int8  { return pgtype.Int8{Int64: ni.Int64, Valid: ni.Valid} }
func pgText(ns sql.NullString) pgtype.Text { return pgtype.Text{String: ns.String, Valid: ns.Valid} }

func (s *SQLiteAuthStore) GetUserByEmail(ctx context.Context, email string) (store.GetUserByEmailRow, error) {
	var r store.GetUserByEmailRow
	var dn, ms sql.NullString
	var rc []byte
	err := s.DB.QueryRowContext(ctx, `SELECT id,email,password_hash,display_name,locale,timezone,status,mfa_secret,mfa_recovery_codes,mfa_enabled,created_at,credential_version FROM users WHERE email=?1 AND status='active'`, email).Scan(&r.ID, &r.Email, &r.PasswordHash, &dn, &r.Locale, &r.Timezone, &r.Status, &ms, &rc, &r.MfaEnabled, &r.CreatedAt, &r.CredentialVersion)
	r.DisplayName, r.MfaSecret, r.MfaRecoveryCodes = pgText(dn), pgText(ms), rc
	return r, err
}

func (s *SQLiteAuthStore) GetUserByID(ctx context.Context, id int64) (store.GetUserByIDRow, error) {
	var r store.GetUserByIDRow
	var dn, ms sql.NullString
	var rc []byte
	err := s.DB.QueryRowContext(ctx, `SELECT id,email,password_hash,display_name,locale,timezone,status,mfa_secret,mfa_recovery_codes,mfa_enabled,created_at,credential_version FROM users WHERE id=?1 AND status='active'`, id).Scan(&r.ID, &r.Email, &r.PasswordHash, &dn, &r.Locale, &r.Timezone, &r.Status, &ms, &rc, &r.MfaEnabled, &r.CreatedAt, &r.CredentialVersion)
	r.DisplayName, r.MfaSecret, r.MfaRecoveryCodes = pgText(dn), pgText(ms), rc
	return r, err
}

func (s *SQLiteAuthStore) GetUserTenants(ctx context.Context, uid int64) ([]store.GetUserTenantsRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id,t.brand_id,t.name,t.slug,t.status,r.role FROM user_tenant_roles r JOIN tenants t ON r.tenant_id=t.id WHERE r.user_id=?1 AND t.status IN('active','pending') ORDER BY t.name ASC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []store.GetUserTenantsRow{}
	for rows.Next() {
		var i store.GetUserTenantsRow
		if err := rows.Scan(&i.ID, &i.BrandID, &i.Name, &i.Slug, &i.Status, &i.Role); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

func (s *SQLiteAuthStore) CheckPlatformAdmin(ctx context.Context, uid int64) (bool, error) {
	var b bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM platform_admins WHERE user_id=?1)`, uid).Scan(&b)
	return b, err
}

func (s *SQLiteAuthStore) GetSessionByID(ctx context.Context, id string) (store.Sessions, error) {
	var s_ store.Sessions
	var t sql.NullInt64
	var ua, ip sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT s.id,s.user_id,s.tenant_id,s.csrf_token,s.user_agent,s.ip,coalesce(s.expires_at,0),s.created_at,coalesce(s.mfa_verified_at,0),s.kind,s.credential_version,s.origin_host FROM sessions s JOIN users u ON u.id=s.user_id AND u.status='active' LEFT JOIN tenants t ON t.id=s.tenant_id WHERE s.id=?1 AND s.kind='panel' AND s.expires_at>(CAST(strftime('%s','now') AS INTEGER)*1000000) AND s.credential_version=u.credential_version AND(s.tenant_id IS NULL OR t.status IN('active','pending'))`, id).Scan(&s_.ID, &s_.UserID, &t, &s_.CsrfToken, &ua, &ip, &s_.ExpiresAt, &s_.CreatedAt, &s_.MfaVerifiedAt, &s_.Kind, &s_.CredentialVersion, &s_.OriginHost)
	if err != nil {
		return s_, err
	}
	s_.TenantID, s_.UserAgent = pgInt8(t), pgText(ua)
	if ip.Valid && ip.String != "" {
		if a, e := netip.ParseAddr(ip.String); e == nil {
			s_.Ip = &a
		}
	}
	return s_, nil
}

func (s *SQLiteAuthStore) CreateSession(ctx context.Context, arg store.CreateSessionParams) (store.Sessions, error) {
	var sess store.Sessions
	var t sql.NullInt64
	var ua, ip sql.NullString
	err := s.DB.QueryRowContext(ctx, `INSERT INTO sessions(id,user_id,tenant_id,csrf_token,user_agent,ip,expires_at,credential_version,origin_host) SELECT ?1,u.id,?2,?3,?4,?5,?6,u.credential_version,?7 FROM users u WHERE u.id=?8 AND u.status='active' AND u.password_hash=?9 AND u.credential_version=?10 RETURNING id,user_id,tenant_id,csrf_token,user_agent,ip,coalesce(expires_at,0),created_at,coalesce(mfa_verified_at,0),kind,credential_version,origin_host`, arg.ID, arg.TenantID, arg.CsrfToken, arg.UserAgent, arg.Ip, arg.ExpiresAt, arg.OriginHost, arg.UserID, arg.ExpectedHash, arg.ExpectedVersion).Scan(&sess.ID, &sess.UserID, &t, &sess.CsrfToken, &ua, &ip, &sess.ExpiresAt, &sess.CreatedAt, &sess.MfaVerifiedAt, &sess.Kind, &sess.CredentialVersion, &sess.OriginHost)
	if err != nil {
		return sess, err
	}
	sess.TenantID, sess.UserAgent = pgInt8(t), pgText(ua)
	if ip.Valid && ip.String != "" {
		if a, e := netip.ParseAddr(ip.String); e == nil {
			sess.Ip = &a
		}
	}
	return sess, nil
}

func (s *SQLiteAuthStore) DeleteSession(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id=?1`, id)
	return err
}
func (s *SQLiteAuthStore) MarkSessionMFAVerified(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET mfa_verified_at=(CAST(strftime('%s','now') AS INTEGER)*1000000) WHERE id=?1`, id)
	return err
}
func (s *SQLiteAuthStore) MarkSessionLegacyOnly(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET kind='legacy' WHERE id=?1`, id)
	return err
}
func (s *SQLiteAuthStore) UpdateSessionTenant(ctx context.Context, arg store.UpdateSessionTenantParams) error {
	if !arg.TenantID.Valid {
		_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET tenant_id=NULL WHERE id=?1`, arg.ID)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE sessions SET tenant_id=?2 WHERE id=?1`, arg.ID, arg.TenantID.Int64)
	return err
}
func (s *SQLiteAuthStore) SetMFASecret(ctx context.Context, arg store.SetMFASecretParams) error {
	if !arg.MfaSecret.Valid {
		_, err := s.DB.ExecContext(ctx, `UPDATE users SET mfa_secret=NULL WHERE id=?1`, arg.ID)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET mfa_secret=?2 WHERE id=?1`, arg.ID, arg.MfaSecret.String)
	return err
}
func (s *SQLiteAuthStore) EnableUserMFA(ctx context.Context, arg store.EnableUserMFAParams) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET mfa_enabled=1,mfa_recovery_codes=?2 WHERE id=?1`, arg.ID, arg.MfaRecoveryCodes)
	return err
}
func (s *SQLiteAuthStore) DisableUserMFA(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET mfa_enabled=0,mfa_secret=NULL,mfa_recovery_codes='[]' WHERE id=?1`, id)
	return err
}
func (s *SQLiteAuthStore) UpdateUserPassword(ctx context.Context, arg store.UpdateUserPasswordParams) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash=?2,password_changed_at=(CAST(strftime('%s','now') AS INTEGER)*1000000) WHERE id=?1`, arg.ID, arg.PasswordHash)
	return err
}
func (s *SQLiteAuthStore) DeleteOtherUserSessions(ctx context.Context, arg store.DeleteOtherUserSessionsParams) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?1 AND id<>?2`, arg.UserID, arg.ID)
	return err
}
func (s *SQLiteAuthStore) ListSessionsForUser(ctx context.Context, uid int64) ([]store.ListSessionsForUserRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id,user_id,tenant_id,user_agent,created_at,coalesce(expires_at,0) FROM sessions WHERE user_id=?1 AND expires_at>(CAST(strftime('%s','now') AS INTEGER)*1000000) ORDER BY created_at DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []store.ListSessionsForUserRow{}
	for rows.Next() {
		var i store.ListSessionsForUserRow
		var t sql.NullInt64
		var ua sql.NullString
		if err := rows.Scan(&i.ID, &i.UserID, &t, &ua, &i.CreatedAt, &i.ExpiresAt); err != nil {
			return nil, err
		}
		i.TenantID, i.UserAgent = pgInt8(t), pgText(ua)
		items = append(items, i)
	}
	return items, rows.Err()
}
func (s *SQLiteAuthStore) DeleteUserSession(ctx context.Context, arg store.DeleteUserSessionParams) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?1 AND id=?2`, arg.UserID, arg.ID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---- security methods (inline SQLite implementations) ----

func (s *SQLiteAuthStore) PlatformRotatePanelPassword(ctx context.Context, arg store.PlatformRotatePanelPasswordParams) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var storedHash string
	err = tx.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id=?1`, arg.UserID).Scan(&storedHash)
	if err != nil {
		return 0, err
	}
	if storedHash != arg.ExpectedHash {
		return 0, errors.New("hash mismatch")
	}
	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash=?2 WHERE id=?1 AND password_hash=?3`, arg.UserID, arg.PasswordHash, arg.ExpectedHash)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if arg.KeepSession == "" {
		_, _ = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id=?1`, arg.UserID)
	}
	return n, tx.Commit()
}

func (s *SQLiteAuthStore) PlatformChangePanelMFA(ctx context.Context, arg store.PlatformChangePanelMFAParams) (int64, error) {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET mfa_secret=?,mfa_enabled=?,mfa_recovery_codes=? WHERE id=?1 AND credential_version=?2`, arg.Secret, arg.Enabled, arg.Codes, arg.UserID, arg.ExpectedVersion)
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func (s *SQLiteAuthStore) PlatformRehashPanelPassword(ctx context.Context, arg store.PlatformRehashPanelPasswordParams) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash=?2 WHERE id=?1 AND password_hash=?3`, arg.UserID, arg.PasswordHash, arg.ExpectedHash)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLiteAuthStore) ConsumeRecoveryCode(ctx context.Context, arg store.ConsumeRecoveryCodeParams) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var codesJSON []byte
	if err := tx.QueryRowContext(ctx, `SELECT mfa_recovery_codes FROM users WHERE id=?1`, arg.ID).Scan(&codesJSON); err != nil {
		return 0, err
	}
	var codes []string
	if err := json.Unmarshal(codesJSON, &codes); err != nil {
		return 0, fmt.Errorf("unmarshal: %w", err)
	}
	remaining := int64(-1)
	for i, c := range codes {
		if c == arg.Column2 {
			remaining = int64(len(codes) - 1 - i)
			codes = append(codes[:i], codes[i+1:]...)
			break
		}
	}
	if remaining < 0 {
		return -1, errors.New("recovery code not found")
	}
	updated, _ := json.Marshal(codes)
	if _, err = tx.ExecContext(ctx, `UPDATE users SET mfa_recovery_codes=?2 WHERE id=?1`, arg.ID, updated); err != nil {
		return 0, err
	}
	return remaining, tx.Commit()
}
