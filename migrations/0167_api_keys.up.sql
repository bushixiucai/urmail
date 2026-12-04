CREATE SCHEMA IF NOT EXISTS identity;

CREATE TABLE identity.api_keys (
    id                 BIGSERIAL PRIMARY KEY,
    tenant_id          BIGINT,
    created_by_user_id BIGINT NOT NULL,
    name               TEXT NOT NULL,
    prefix             TEXT NOT NULL UNIQUE,
    key_hash           TEXT NOT NULL,
    scope_level        TEXT NOT NULL CHECK (scope_level IN ('platform', 'tenant')),
    scopes             TEXT[] NOT NULL DEFAULT '{}',
    ip_allowlist       CIDR[] NOT NULL DEFAULT '{}',
    expires_at         TIMESTAMPTZ,
    revoked_at         TIMESTAMPTZ,
    last_used_at       TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT api_keys_scope_tenant_consistency CHECK (
        (scope_level = 'platform' AND tenant_id IS NULL)
        OR (scope_level = 'tenant' AND tenant_id IS NOT NULL AND tenant_id > 0)
    )
);

CREATE INDEX idx_api_keys_tenant_id
    ON identity.api_keys (tenant_id)
    WHERE tenant_id IS NOT NULL;

ALTER TABLE identity.api_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE identity.api_keys FORCE ROW LEVEL SECURITY;

-- Fail-closed tenant isolation: evaluates to NULL (no rows visible) when
-- urmail.tenant_id is unset or empty, and never exposes platform-level keys
-- (tenant_id IS NULL) to tenant-scoped sessions.
CREATE POLICY api_keys_tenant_isolation ON identity.api_keys
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
