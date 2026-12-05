-- Persist open-platform idempotency keys, transactional daily quotas,
-- marketplace remote indexes, OAuth 2.1 global settings, and plugin audit logs.

-- 1. ops.idempotency_keys: persistent idempotency store for POST open-api requests.
CREATE TABLE IF NOT EXISTS ops.idempotency_keys (
    cache_key     TEXT PRIMARY KEY,
    tenant_id     BIGINT NOT NULL DEFAULT 0,
    status        INTEGER NOT NULL,
    response_body BYTEA NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at    TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS ops_idempotency_keys_expires_idx
    ON ops.idempotency_keys (expires_at);

-- 2. messaging.transactional_daily_quotas: UTC natural-day quota counters per sender.
CREATE TABLE IF NOT EXISTS messaging.transactional_daily_quotas (
    tenant_id  BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    sender_id  BIGINT NOT NULL,
    quota_date DATE NOT NULL,
    sent_count INTEGER NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, sender_id, quota_date)
);

ALTER TABLE messaging.transactional_daily_quotas ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging.transactional_daily_quotas FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS messaging_tx_daily_quotas_tenant_isolation ON messaging.transactional_daily_quotas;
CREATE POLICY messaging_tx_daily_quotas_tenant_isolation ON messaging.transactional_daily_quotas
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 3. integration.marketplace_indexes: Ed25519-verified remote marketplace index subscriptions.
CREATE TABLE IF NOT EXISTS integration.marketplace_indexes (
    id             BIGSERIAL PRIMARY KEY,
    name           TEXT NOT NULL,
    index_url      TEXT NOT NULL UNIQUE,
    public_key_b64 TEXT NOT NULL,
    enabled        BOOLEAN NOT NULL DEFAULT true,
    last_synced_at TIMESTAMPTZ,
    last_error     TEXT NOT NULL DEFAULT '',
    cached_entries JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 4. identity.oauth_settings: singleton platform OAuth 2.1 policy configuration.
CREATE TABLE IF NOT EXISTS identity.oauth_settings (
    id                           SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    dynamic_registration_enabled BOOLEAN NOT NULL DEFAULT false,
    require_operator_approval    BOOLEAN NOT NULL DEFAULT true,
    updated_at                   TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO identity.oauth_settings (id, dynamic_registration_enabled, require_operator_approval)
VALUES (1, false, true)
ON CONFLICT (id) DO NOTHING;

-- 5. compliance.plugin_audit_logs: append-only audit trail for plugin lifecycle actions.
CREATE TABLE IF NOT EXISTS compliance.plugin_audit_logs (
    id            BIGSERIAL PRIMARY KEY,
    actor_user_id BIGINT NOT NULL DEFAULT 0,
    tenant_id     BIGINT NOT NULL DEFAULT 0,
    action        TEXT NOT NULL,
    plugin_id     TEXT NOT NULL,
    digest        TEXT NOT NULL DEFAULT '',
    auth_method   TEXT NOT NULL DEFAULT '',
    detail        TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS compliance_plugin_audit_logs_created_idx
    ON compliance.plugin_audit_logs (created_at DESC, id DESC);
