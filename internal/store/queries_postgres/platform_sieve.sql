-- name: PlatformGetMailboxSieve :one
SELECT id,tenant_id,address,sieve_script,sieve_mode FROM mailboxes WHERE tenant_id=$1 AND id=$2 AND status='active';

-- name: PlatformSetMailboxSieve :execrows
UPDATE mailboxes SET sieve_script=sqlc.arg(sieve_script) WHERE tenant_id=sqlc.arg(tenant_id) AND id=sqlc.arg(id) AND status='active' AND sieve_mode='managed' AND coalesce(sieve_script,'')=sqlc.arg(expected_script)::text;

-- name: PlatformGetSieveActivationTarget :one
SELECT m.id,m.tenant_id,m.address,m.sieve_script,m.sieve_mode FROM mailboxes m
JOIN tenants t ON t.id=m.tenant_id JOIN domains d ON d.tenant_id=m.tenant_id AND d.id=m.domain_id
WHERE m.tenant_id=$1 AND m.id=$2 AND m.status='active' AND t.status='active' AND d.status='active' AND urmail_mail_allowed(m.tenant_id) FOR UPDATE OF m;

-- name: PlatformListSieveScripts :many
SELECT m.id,m.tenant_id,m.sieve_script FROM mailboxes m
JOIN tenants t ON t.id=m.tenant_id JOIN domains d ON d.tenant_id=m.tenant_id AND d.id=m.domain_id
WHERE m.sieve_mode='managed' AND m.sieve_script IS NOT NULL AND m.status='active' AND t.status='active' AND d.status='active' AND urmail_mail_allowed(m.tenant_id);

-- name: PlatformTakeoverLegacySieve :execrows
UPDATE mailboxes
SET sieve_mode = 'managed', sieve_script = sqlc.arg(sieve_script)
WHERE tenant_id = sqlc.arg(tenant_id) AND id = sqlc.arg(id) AND status = 'active' AND sieve_mode = 'legacy_v80';
