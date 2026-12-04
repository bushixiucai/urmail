-- Mailbox-user self-service settings, identities and quota (WEBMAIL-005/006).
-- Every statement is bound to the tenant_id and mailbox_id of the verified
-- mailbox bearer session; cross-mailbox rows are unreachable by construction.

-- name: PlatformGetMailboxSettings :one
SELECT display_name,signature_text,signature_html,preferences,identity_profiles,version,updated_at
FROM mailbox_settings WHERE tenant_id=sqlc.arg(tenant_id)::bigint AND mailbox_id=sqlc.arg(mailbox_id)::bigint;

-- name: PlatformUpdateMailboxSettings :execrows
UPDATE mailbox_settings
SET display_name=sqlc.arg(display_name)::text,
    signature_text=sqlc.arg(signature_text)::text,
    signature_html=sqlc.arg(signature_html)::text,
    preferences=sqlc.arg(preferences)::jsonb,
    identity_profiles=COALESCE(sqlc.narg(identity_profiles)::jsonb,identity_profiles),
    version=version+1,
    updated_at=now()
WHERE tenant_id=sqlc.arg(tenant_id)::bigint AND mailbox_id=sqlc.arg(mailbox_id)::bigint
  AND version=sqlc.arg(expected_version)::integer;

-- name: PlatformInsertMailboxSettings :execrows
INSERT INTO mailbox_settings(tenant_id,mailbox_id,display_name,signature_text,signature_html,preferences,identity_profiles)
VALUES(sqlc.arg(tenant_id)::bigint,sqlc.arg(mailbox_id)::bigint,sqlc.arg(display_name)::text,sqlc.arg(signature_text)::text,sqlc.arg(signature_html)::text,sqlc.arg(preferences)::jsonb,COALESCE(sqlc.narg(identity_profiles)::jsonb,'{}'::jsonb))
ON CONFLICT(mailbox_id) DO NOTHING;

-- name: PlatformGetMailboxQuota :one
SELECT m.bytes_used,m.quota_bytes FROM mailboxes m
WHERE m.tenant_id=sqlc.arg(tenant_id)::bigint AND m.id=sqlc.arg(mailbox_id)::bigint AND m.status='active';

-- name: PlatformListMailboxSenderIdentities :many
SELECT DISTINCT a.local_part,d.fqdn FROM mailbox_aliases a
JOIN domains d ON d.id=a.domain_id AND d.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant_id)::bigint AND a.active
  AND d.status='active' AND d.provisioning_state='ready'
  AND sqlc.arg(sender)::text=ANY(a.sender_logins)
ORDER BY a.local_part,d.fqdn;

-- name: PlatformMailboxSenderIdentityAllowed :execrows
SELECT 1 FROM mailbox_aliases a
JOIN domains d ON d.id=a.domain_id AND d.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant_id)::bigint AND a.active
  AND d.status='active' AND d.provisioning_state='ready'
  AND sqlc.arg(sender)::text=ANY(a.sender_logins)
  AND sqlc.arg(from_address)::text=a.local_part||'@'||d.fqdn
LIMIT 1;

-- name: PlatformListMailboxLabels :many
SELECT id, tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at
FROM labels
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint
ORDER BY sort ASC, id ASC;

-- name: PlatformCreateMailboxLabel :one
INSERT INTO labels(tenant_id, mailbox_id, name, color_idx, sort)
VALUES(sqlc.arg(tenant_id)::bigint, sqlc.arg(mailbox_id)::bigint, sqlc.arg(name)::text, sqlc.arg(color_idx)::integer, sqlc.arg(sort)::integer)
RETURNING id, tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at;

-- name: PlatformUpdateMailboxLabel :one
UPDATE labels
SET name = sqlc.arg(name)::text, color_idx = sqlc.arg(color_idx)::integer, sort = sqlc.arg(sort)::integer, updated_at = now()
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND id = sqlc.arg(id)::bigint
RETURNING id, tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at;

-- name: PlatformDeleteMailboxLabel :execrows
DELETE FROM labels
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND id = sqlc.arg(id)::bigint;

-- name: PlatformListMailboxSnoozes :many
SELECT id, tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status, created_at, updated_at
FROM snoozes
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND status = 'pending'
ORDER BY snooze_until ASC;

-- name: PlatformListMailboxSnoozesEnriched :many
SELECT s.id, s.tenant_id, s.mailbox_id, s.folder, s.uid, s.uid_validity, s.snooze_until, s.status, s.created_at, s.updated_at,
       COALESCE(m.subject, '')::text AS subject,
       COALESCE(m.sender, '')::text AS sender
FROM snoozes s
LEFT JOIN mailbox_conversation_messages m
  ON m.tenant_id = s.tenant_id
 AND m.mailbox_id = s.mailbox_id
 AND m.folder = s.folder
 AND m.uid_validity = s.uid_validity
 AND m.uid = s.uid
WHERE s.tenant_id = sqlc.arg(tenant_id)::bigint AND s.mailbox_id = sqlc.arg(mailbox_id)::bigint AND s.status = 'pending'
ORDER BY s.snooze_until ASC;

-- name: PlatformUpsertMailboxSnooze :one
INSERT INTO snoozes(tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status)
VALUES(sqlc.arg(tenant_id)::bigint, sqlc.arg(mailbox_id)::bigint, sqlc.arg(folder)::text, sqlc.arg(uid)::bigint, sqlc.arg(uid_validity)::bigint, sqlc.arg(snooze_until)::timestamptz, 'pending')
ON CONFLICT(mailbox_id, uid_validity, uid) DO UPDATE
SET folder = EXCLUDED.folder, snooze_until = EXCLUDED.snooze_until, status = 'pending', updated_at = now()
RETURNING id, tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status, created_at, updated_at;

-- name: PlatformUpdateMailboxSnoozeStatus :execrows
UPDATE snoozes
SET status = sqlc.arg(status)::text, updated_at = now()
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND id = sqlc.arg(id)::bigint;

-- name: PlatformListMailboxForwardingTargets :many
SELECT id, tenant_id, mailbox_id, target_email, verified_at, verify_expires_at, last_forwarded_at, last_error, created_at, updated_at
FROM mailbox_forwarding_targets
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint
ORDER BY id ASC;

-- name: PlatformUpsertMailboxForwardingTarget :one
INSERT INTO mailbox_forwarding_targets(tenant_id, mailbox_id, target_email, verified_at, verify_code_hash, verify_expires_at)
VALUES(sqlc.arg(tenant_id)::bigint, sqlc.arg(mailbox_id)::bigint, sqlc.arg(target_email)::text, sqlc.narg(verified_at)::timestamptz, sqlc.arg(verify_code_hash)::text, sqlc.narg(verify_expires_at)::timestamptz)
ON CONFLICT(tenant_id, mailbox_id, target_email) DO UPDATE
SET verified_at = COALESCE(EXCLUDED.verified_at, mailbox_forwarding_targets.verified_at),
    verify_code_hash = EXCLUDED.verify_code_hash,
    verify_expires_at = EXCLUDED.verify_expires_at,
    updated_at = now()
RETURNING id, tenant_id, mailbox_id, target_email, verified_at, verify_expires_at, last_forwarded_at, last_error, created_at, updated_at;

-- name: PlatformVerifyMailboxForwardingTarget :execrows
UPDATE mailbox_forwarding_targets
SET verified_at = now(), verify_code_hash = '', verify_expires_at = NULL, updated_at = now()
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND target_email = sqlc.arg(target_email)::text
  AND verify_code_hash = sqlc.arg(verify_code_hash)::text AND verify_expires_at > now();

-- name: PlatformLockMailboxForwardingRules :one
SELECT coalesce(sieve_script, '') AS sieve_script, sieve_mode
FROM mailboxes
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(mailbox_id)::bigint AND status = 'active'
FOR UPDATE;

-- name: PlatformDeleteMailboxForwardingTarget :execrows
DELETE FROM mailbox_forwarding_targets
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND id = sqlc.arg(id)::bigint;

-- name: PlatformListMailboxAppPasswords :many
SELECT id, tenant_id, mailbox_id, name, prefix, scopes, last_used_at, expires_at, revoked_at, created_at
FROM mailbox_app_passwords
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint
ORDER BY id DESC;

-- name: PlatformCreateMailboxAppPassword :one
INSERT INTO mailbox_app_passwords(tenant_id, mailbox_id, name, prefix, password_hash, scopes, expires_at)
VALUES(sqlc.arg(tenant_id)::bigint, sqlc.arg(mailbox_id)::bigint, sqlc.arg(name)::text, sqlc.arg(prefix)::text, sqlc.arg(password_hash)::text, sqlc.arg(scopes)::text, sqlc.narg(expires_at)::timestamptz)
RETURNING id, tenant_id, mailbox_id, name, prefix, scopes, last_used_at, expires_at, revoked_at, created_at;

-- name: PlatformRevokeMailboxAppPassword :execrows
UPDATE mailbox_app_passwords
SET revoked_at = now()
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND id = sqlc.arg(id)::bigint AND revoked_at IS NULL;

-- name: PlatformGetMailboxMFAState :one
SELECT id, mfa_enabled, mfa_secret, mfa_recovery_codes, credential_version
FROM mailboxes
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(mailbox_id)::bigint AND status = 'active';

-- name: PlatformSetMailboxMFAConfig :execrows
UPDATE mailboxes
SET mfa_enabled = sqlc.arg(mfa_enabled)::boolean,
    mfa_secret = sqlc.narg(mfa_secret)::text,
    mfa_recovery_codes = sqlc.arg(mfa_recovery_codes)::jsonb,
    credential_version = credential_version + 1
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND id = sqlc.arg(mailbox_id)::bigint AND status = 'active'
  AND credential_version = sqlc.arg(expected_credential_version)::bigint;

-- name: PlatformGetMailboxAppPasswordByPrefix :one
SELECT id, password_hash, scopes
FROM mailbox_app_passwords
WHERE tenant_id = sqlc.arg(tenant_id)::bigint
  AND mailbox_id = sqlc.arg(mailbox_id)::bigint
  AND prefix = sqlc.arg(prefix)::text
  AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > now())
LIMIT 1;

-- name: PlatformTouchMailboxAppPasswordLastUsed :exec
UPDATE mailbox_app_passwords
SET last_used_at = now()
WHERE tenant_id = sqlc.arg(tenant_id)::bigint AND mailbox_id = sqlc.arg(mailbox_id)::bigint AND id = sqlc.arg(id)::bigint;
