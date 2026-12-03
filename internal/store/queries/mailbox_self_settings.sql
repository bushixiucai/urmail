-- Mailbox-user self-service settings, identities and quota (WEBMAIL-005/006).
-- Every statement is bound to the tenant_id and mailbox_id of the verified
-- mailbox bearer session; cross-mailbox rows are unreachable by construction.

-- name: PlatformGetMailboxSettings :one
-- scope: platform

SELECT display_name,signature_text,signature_html,preferences,identity_profiles,version,updated_at
FROM mailbox_settings WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id);

-- name: PlatformUpdateMailboxSettings :execrows
-- scope: platform

UPDATE mailbox_settings
SET display_name=sqlc.arg(display_name),
    signature_text=sqlc.arg(signature_text),
    signature_html=sqlc.arg(signature_html),
    preferences=sqlc.arg(preferences),
    identity_profiles=COALESCE(sqlc.narg(identity_profiles),identity_profiles),
    version=version+1,
    updated_at=(CAST(strftime('%s','now') AS INTEGER)*1000000)
WHERE tenant_id=sqlc.arg(tenant_id) AND mailbox_id=sqlc.arg(mailbox_id)
  AND version=sqlc.arg(expected_version);

-- name: PlatformInsertMailboxSettings :execrows
-- scope: platform

INSERT INTO mailbox_settings(tenant_id,mailbox_id,display_name,signature_text,signature_html,preferences,identity_profiles)
VALUES(sqlc.arg(tenant_id),sqlc.arg(mailbox_id),sqlc.arg(display_name),sqlc.arg(signature_text),sqlc.arg(signature_html),sqlc.arg(preferences),COALESCE(sqlc.narg(identity_profiles),'{}'))
ON CONFLICT(mailbox_id) DO NOTHING;

-- name: PlatformGetMailboxQuota :one
-- scope: platform

SELECT m.bytes_used,m.quota_bytes FROM mailboxes m
WHERE m.tenant_id=sqlc.arg(tenant_id) AND m.id=sqlc.arg(mailbox_id) AND m.status='active';

-- name: PlatformListMailboxSenderIdentities :many
-- scope: platform

SELECT DISTINCT a.local_part,d.fqdn FROM mailbox_aliases a
JOIN domains d ON d.id=a.domain_id AND d.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant_id) AND a.active
  AND d.status='active' AND d.provisioning_state='ready'
  AND EXISTS(SELECT 1 FROM json_each(a.sender_logins) je WHERE je.value = sqlc.arg(sender))
ORDER BY a.local_part,d.fqdn;

-- name: PlatformMailboxSenderIdentityAllowed :execrows
-- scope: platform

SELECT 1 FROM mailbox_aliases a
JOIN domains d ON d.id=a.domain_id AND d.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant_id) AND a.active
  AND d.status='active' AND d.provisioning_state='ready'
  AND EXISTS(SELECT 1 FROM json_each(a.sender_logins) je WHERE je.value = sqlc.arg(sender))
  AND sqlc.arg(from_address)=a.local_part||'@'||d.fqdn
LIMIT 1;

-- name: PlatformListMailboxLabels :many
-- scope: platform

SELECT id, tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at
FROM labels
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id)
ORDER BY sort ASC, id ASC;

-- name: PlatformCreateMailboxLabel :one
-- scope: platform

INSERT INTO labels(tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at)
VALUES(sqlc.arg(tenant_id), sqlc.arg(mailbox_id), sqlc.arg(name), sqlc.arg(color_idx), sqlc.arg(sort), (CAST(strftime('%s','now') AS INTEGER)*1000000), (CAST(strftime('%s','now') AS INTEGER)*1000000))
RETURNING id, tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at;

-- name: PlatformUpdateMailboxLabel :one
-- scope: platform

UPDATE labels
SET name = sqlc.arg(name), color_idx = sqlc.arg(color_idx), sort = sqlc.arg(sort), updated_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND id = sqlc.arg(id)
RETURNING id, tenant_id, mailbox_id, name, color_idx, sort, created_at, updated_at;

-- name: PlatformDeleteMailboxLabel :execrows
-- scope: platform

DELETE FROM labels
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND id = sqlc.arg(id);

-- name: PlatformListMailboxSnoozes :many
-- scope: platform

SELECT id, tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status, created_at, updated_at
FROM snoozes
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND status = 'pending'
ORDER BY snooze_until ASC;

-- name: PlatformUpsertMailboxSnooze :one
-- scope: platform

INSERT INTO snoozes(tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status, created_at, updated_at)
VALUES(sqlc.arg(tenant_id), sqlc.arg(mailbox_id), sqlc.arg(folder), sqlc.arg(uid), sqlc.arg(uid_validity), sqlc.arg(snooze_until), 'pending', (CAST(strftime('%s','now') AS INTEGER)*1000000), (CAST(strftime('%s','now') AS INTEGER)*1000000))
ON CONFLICT(mailbox_id, uid_validity, uid) DO UPDATE
SET folder = excluded.folder, snooze_until = excluded.snooze_until, status = 'pending', updated_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
RETURNING id, tenant_id, mailbox_id, folder, uid, uid_validity, snooze_until, status, created_at, updated_at;

-- name: PlatformUpdateMailboxSnoozeStatus :execrows
-- scope: platform

UPDATE snoozes
SET status = sqlc.arg(status), updated_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND id = sqlc.arg(id);

-- name: PlatformListMailboxForwardingTargets :many
-- scope: platform

SELECT id, tenant_id, mailbox_id, target_email, verified_at, verify_expires_at, last_forwarded_at, last_error, created_at, updated_at
FROM mailbox_forwarding_targets
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id)
ORDER BY id ASC;

-- name: PlatformUpsertMailboxForwardingTarget :one
-- scope: platform

INSERT INTO mailbox_forwarding_targets(tenant_id, mailbox_id, target_email, verified_at, verify_code_hash, verify_expires_at)
VALUES(sqlc.arg(tenant_id), sqlc.arg(mailbox_id), sqlc.arg(target_email), sqlc.narg(verified_at), sqlc.arg(verify_code_hash), sqlc.narg(verify_expires_at))
ON CONFLICT(tenant_id, mailbox_id, target_email) DO UPDATE
SET verified_at = COALESCE(excluded.verified_at, mailbox_forwarding_targets.verified_at),
    verify_code_hash = excluded.verify_code_hash,
    verify_expires_at = excluded.verify_expires_at,
    updated_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
RETURNING id, tenant_id, mailbox_id, target_email, verified_at, verify_expires_at, last_forwarded_at, last_error, created_at, updated_at;

-- name: PlatformVerifyMailboxForwardingTarget :execrows
-- scope: platform

UPDATE mailbox_forwarding_targets
SET verified_at = (CAST(strftime('%s','now') AS INTEGER)*1000000), verify_code_hash = '', verify_expires_at = NULL, updated_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND target_email = sqlc.arg(target_email)
  AND verify_code_hash = sqlc.arg(verify_code_hash) AND verify_expires_at > (CAST(strftime('%s','now') AS INTEGER)*1000000);

-- name: PlatformDeleteMailboxForwardingTarget :execrows
-- scope: platform

DELETE FROM mailbox_forwarding_targets
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND id = sqlc.arg(id);

-- name: PlatformListMailboxAppPasswords :many
-- scope: platform

SELECT id, tenant_id, mailbox_id, name, prefix, scopes, last_used_at, expires_at, revoked_at, created_at
FROM mailbox_app_passwords
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id)
ORDER BY id DESC;

-- name: PlatformCreateMailboxAppPassword :one
-- scope: platform

INSERT INTO mailbox_app_passwords(tenant_id, mailbox_id, name, prefix, password_hash, scopes, expires_at)
VALUES(sqlc.arg(tenant_id), sqlc.arg(mailbox_id), sqlc.arg(name), sqlc.arg(prefix), sqlc.arg(password_hash), sqlc.arg(scopes), sqlc.narg(expires_at))
RETURNING id, tenant_id, mailbox_id, name, prefix, scopes, last_used_at, expires_at, revoked_at, created_at;

-- name: PlatformRevokeMailboxAppPassword :execrows
-- scope: platform

UPDATE mailbox_app_passwords
SET revoked_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND id = sqlc.arg(id) AND revoked_at IS NULL;

-- name: PlatformGetMailboxMFAState :one
-- scope: platform

SELECT id, mfa_enabled, mfa_secret, mfa_recovery_codes, credential_version
FROM mailboxes
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(mailbox_id) AND status = 'active';

-- name: PlatformSetMailboxMFAConfig :execrows
-- scope: platform

UPDATE mailboxes
SET mfa_enabled = sqlc.arg(mfa_enabled),
    mfa_secret = sqlc.narg(mfa_secret),
    mfa_recovery_codes = sqlc.arg(mfa_recovery_codes),
    credential_version = credential_version + 1
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(mailbox_id) AND status = 'active';

-- name: PlatformGetMailboxAppPasswordByPrefix :one
-- scope: platform

SELECT id, password_hash, scopes
FROM mailbox_app_passwords
WHERE tenant_id = sqlc.arg(tenant_id)
  AND mailbox_id = sqlc.arg(mailbox_id)
  AND prefix = sqlc.arg(prefix)
  AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > (CAST(strftime('%s','now') AS INTEGER)*1000000))
LIMIT 1;

-- name: PlatformTouchMailboxAppPasswordLastUsed :exec
-- scope: platform

UPDATE mailbox_app_passwords
SET last_used_at = (CAST(strftime('%s','now') AS INTEGER)*1000000)
WHERE tenant_id = sqlc.arg(tenant_id) AND mailbox_id = sqlc.arg(mailbox_id) AND id = sqlc.arg(id);
