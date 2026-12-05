-- name: ListDomainsWorkflowFields :many
SELECT id, dns_setup_mode, dns_health_status, dns_last_checked_at, dns_health_detail
FROM domains
WHERE tenant_id = $1;

-- name: GetDomainWorkflowFields :one
SELECT id, dns_setup_mode, dns_health_status, dns_last_checked_at, dns_health_detail
FROM domains
WHERE tenant_id = $1 AND id = $2;

-- name: UpdateDomainDNSSetupMode :exec
UPDATE domains
SET dns_setup_mode = $3, updated_at = now()
WHERE tenant_id = $1 AND id = $2;

-- name: ListDomainCredentialLinks :many
SELECT domain_id, platform_credential_id
FROM dns_credentials
WHERE tenant_id = $1 AND domain_id = $2;

-- name: BindDomainDNSCredential :one
SELECT urmail_bind_domain_dns_credential(
    sqlc.arg(tenant_id)::bigint,
    sqlc.arg(domain_id)::bigint,
    sqlc.arg(provider)::text,
    sqlc.arg(zone_name)::text,
    sqlc.arg(zone_id)::text,
    sqlc.arg(encrypted_secret)::text,
    sqlc.narg(platform_credential_id)::bigint,
    sqlc.arg(auto_verify)::boolean
)::bigint AS id;

-- name: ListPlatformDNSCredentials :many
SELECT id, tenant_id, name, provider, enabled, verified_at, created_at, updated_at
FROM platform_dns_credentials
WHERE tenant_id = $1
ORDER BY id DESC;

-- name: SavePlatformDNSCredential :one
SELECT urmail_save_platform_dns_credential(
    sqlc.arg(tenant_id)::bigint,
    sqlc.arg(name)::text,
    sqlc.arg(provider)::text,
    sqlc.arg(encrypted_secret)::text
)::bigint AS id;

-- name: DeletePlatformDNSCredential :exec
SELECT urmail_delete_platform_dns_credential(
    sqlc.arg(tenant_id)::bigint,
    sqlc.arg(id)::bigint
);

-- name: PlatformGetPlatformDNSCredential :one
SELECT id, tenant_id, name, provider, encrypted_secret, enabled, verified_at, created_at, updated_at
FROM platform_dns_credentials
WHERE tenant_id = $1 AND id = $2 AND enabled;

-- name: PlatformGetDNSDomainWorkflow :one
SELECT id, tenant_id, fqdn, mode, status, verified_at, provisioning_state, dns_explicit, dkim_selector, dkim_private_key, mx_host, dns_setup_mode, dns_health_status, dns_last_checked_at, dns_health_detail, verification_token
FROM domains
WHERE tenant_id = $1 AND id = $2;

-- name: PlatformUpdateDomainDNSHealth :exec
UPDATE domains
SET dns_health_status = $3, dns_last_checked_at = now(), dns_health_detail = $4, updated_at = now()
WHERE tenant_id = $1 AND id = $2;

-- name: PlatformListReadyDomainsForHealthCheck :many
SELECT id, tenant_id, fqdn, mode, status, verified_at, provisioning_state, dns_explicit, dkim_selector, dkim_private_key, mx_host, dns_setup_mode, dns_health_status, dns_last_checked_at, dns_health_detail, verification_token
FROM domains
WHERE status = 'active' AND provisioning_state = 'ready'
ORDER BY dns_last_checked_at ASC NULLS FIRST
LIMIT $1;
