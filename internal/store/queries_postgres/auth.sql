-- name: GetUserByEmail :one
-- sqllint:ignore-tenant
SELECT id, email, password_hash, display_name, locale, timezone, status,
       mfa_secret, mfa_recovery_codes, mfa_enabled, created_at, credential_version
FROM users
WHERE email = $1 AND status = 'active';

-- name: GetUserByID :one
-- sqllint:ignore-tenant
SELECT id, email, password_hash, display_name, locale, timezone, status,
       mfa_secret, mfa_recovery_codes, mfa_enabled, created_at, credential_version
FROM users
WHERE id = $1 AND status = 'active';

-- name: GetUserTenants :many
SELECT t.id, t.brand_id, t.name, t.slug, t.status, r.role
FROM user_tenant_roles r
JOIN tenants t ON r.tenant_id = t.id
WHERE r.user_id = $1 AND t.status IN ('active', 'pending')
ORDER BY t.name ASC;

-- name: CheckPlatformAdmin :one
-- sqllint:ignore-tenant
SELECT EXISTS (
    SELECT 1 FROM platform_admins WHERE user_id = $1
) AS is_admin;

-- name: CreateSession :one
INSERT INTO sessions (
    id, user_id, tenant_id, csrf_token, user_agent, ip, expires_at, credential_version, origin_host
) SELECT sqlc.arg(id),u.id,sqlc.narg(tenant_id),sqlc.arg(csrf_token),sqlc.narg(user_agent),sqlc.narg(ip),sqlc.arg(expires_at),u.credential_version,sqlc.arg(origin_host)::text
FROM users u WHERE u.id=sqlc.arg(user_id) AND u.status='active' AND u.password_hash=sqlc.arg(expected_hash) AND u.credential_version=sqlc.arg(expected_version)
FOR UPDATE OF u
RETURNING id, user_id, tenant_id, csrf_token, user_agent, ip, expires_at, created_at, mfa_verified_at, kind, credential_version, origin_host;

-- name: GetSessionByID :one
-- Authentication is valid only while the user is active and, when the
-- session is bound to a tenant, while that tenant is active or pending.
-- This makes disabling a user / suspending a tenant take effect on the next
-- request instead of waiting for the session to expire.
SELECT s.id, s.user_id, s.tenant_id, s.csrf_token, s.user_agent, s.ip, s.expires_at, s.created_at, s.mfa_verified_at, s.kind, s.credential_version, s.origin_host
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.status = 'active'
LEFT JOIN tenants t ON t.id = s.tenant_id
WHERE s.id = $1 AND s.kind = 'panel'
  AND s.expires_at > now() AND s.credential_version=u.credential_version
  AND (s.tenant_id IS NULL OR t.status IN ('active', 'pending'));

-- name: DeleteSession :exec
-- sqllint:ignore-tenant
DELETE FROM sessions
WHERE id = $1;

-- name: DeleteExpiredSessions :exec
-- sqllint:ignore-tenant
DELETE FROM sessions
WHERE expires_at <= now();

-- name: GetUserRoleForTenant :one
SELECT r.role
FROM user_tenant_roles r
JOIN users u ON u.id=r.user_id AND u.status='active'
WHERE r.user_id = $1 AND r.tenant_id = $2;

-- name: UpdateSessionTenant :exec
UPDATE sessions
SET tenant_id = $2
WHERE id = $1;

-- name: SetMFASecret :exec
-- sqllint:ignore-tenant
UPDATE users
SET mfa_secret = $2
WHERE id = $1;

-- name: EnableUserMFA :exec
-- sqllint:ignore-tenant
UPDATE users
SET mfa_enabled = true, mfa_recovery_codes = $2
WHERE id = $1;

-- name: DisableUserMFA :exec
-- sqllint:ignore-tenant
UPDATE users
SET mfa_enabled = false, mfa_secret = NULL, mfa_recovery_codes = '[]'::jsonb
WHERE id = $1;

-- name: ConsumeRecoveryCode :execrows
-- sqllint:ignore-tenant
-- Removes one recovery code (given as its stored SHA-256 hex hash) from the
-- user's code list. Zero rows affected means the code did not match.
UPDATE users
SET mfa_recovery_codes = COALESCE((
    SELECT jsonb_agg(v ORDER BY ord)
    FROM jsonb_array_elements(mfa_recovery_codes) WITH ORDINALITY AS t(v, ord)
    WHERE v <> to_jsonb($2::text)
), '[]'::jsonb)
WHERE id = $1 AND mfa_recovery_codes @> to_jsonb($2::text);


-- name: UpdateUserPassword :exec
-- sqllint:ignore-tenant
UPDATE users SET password_hash = $2, password_changed_at = now() WHERE id = $1;

-- name: DeleteOtherUserSessions :exec
-- sqllint:ignore-tenant
DELETE FROM sessions WHERE user_id = $1 AND id <> $2;


-- name: ListSessionsForUser :many
SELECT id, user_id, tenant_id, user_agent, created_at, expires_at
FROM sessions
WHERE user_id = $1 AND expires_at > now()
ORDER BY created_at DESC;

-- name: DeleteUserSession :execrows
-- sqllint:ignore-tenant
DELETE FROM sessions WHERE user_id = $1 AND id = $2;


-- name: MarkSessionMFAVerified :exec
-- sqllint:ignore-tenant
UPDATE sessions SET mfa_verified_at = now() WHERE id = $1;
