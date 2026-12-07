-- name: ListSettingsByScopes :many
-- sqllint:ignore-tenant
SELECT scope, scope_id, key, value, updated_at
FROM settings
WHERE key<>'billing_document_profile' AND ((scope = 'platform' AND scope_id = 0)
   OR (scope = 'brand' AND scope_id = $1)
   OR (scope = 'tenant' AND scope_id = $2))
ORDER BY key ASC;

-- name: GetTenantSetting :one
-- sqllint:ignore-tenant
SELECT scope, scope_id, key, value, updated_at
FROM settings
WHERE scope = 'tenant' AND scope_id = $1 AND key = $2;

-- name: UpsertTenantSetting :one
-- sqllint:ignore-tenant
INSERT INTO settings (scope, scope_id, key, value, updated_at)
VALUES ('tenant', $1, $2, $3, now())
ON CONFLICT (scope, scope_id, key)
DO UPDATE SET value = EXCLUDED.value, updated_at = now()
RETURNING scope, scope_id, key, value, updated_at;

-- name: DeleteTenantSetting :exec
-- sqllint:ignore-tenant
DELETE FROM settings
WHERE scope = 'tenant' AND scope_id = $1 AND key = $2;
