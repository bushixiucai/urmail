CREATE SCHEMA IF NOT EXISTS messaging;
CREATE SCHEMA IF NOT EXISTS compliance;

CREATE TABLE messaging.transactional_senders (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    domain_id BIGINT NOT NULL,
    address TEXT NOT NULL,
    rate_limit_per_min INT NOT NULL DEFAULT 60,
    daily_quota INT NOT NULL DEFAULT 10000,
    enabled BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, address)
);

CREATE INDEX transactional_senders_tenant_enabled_idx
    ON messaging.transactional_senders (tenant_id, enabled);

ALTER TABLE messaging.transactional_senders ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging.transactional_senders FORCE ROW LEVEL SECURITY;
CREATE POLICY transactional_senders_tenant ON messaging.transactional_senders
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE messaging.transactional_messages (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    sender_address TEXT NOT NULL,
    recipient TEXT NOT NULL,
    subject TEXT NOT NULL,
    status TEXT NOT NULL,
    provider_message_id TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX transactional_messages_tenant_created_idx
    ON messaging.transactional_messages (tenant_id, created_at DESC);

ALTER TABLE messaging.transactional_messages ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging.transactional_messages FORCE ROW LEVEL SECURITY;
CREATE POLICY transactional_messages_tenant ON messaging.transactional_messages
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE messaging.inbound_routes (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    domain_id BIGINT NOT NULL,
    pattern TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('webhook_only', 'webhook_and_deliver')),
    webhook_url TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX inbound_routes_tenant_enabled_idx
    ON messaging.inbound_routes (tenant_id, enabled);

ALTER TABLE messaging.inbound_routes ENABLE ROW LEVEL SECURITY;
ALTER TABLE messaging.inbound_routes FORCE ROW LEVEL SECURITY;
CREATE POLICY inbound_routes_tenant ON messaging.inbound_routes
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE compliance.mailbox_read_grants (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    target_mailbox_id BIGINT NOT NULL,
    granted_to_user_id BIGINT NOT NULL,
    approved_by_user_id BIGINT NOT NULL,
    reason TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX mailbox_read_grants_lookup_idx
    ON compliance.mailbox_read_grants (tenant_id, target_mailbox_id, granted_to_user_id, expires_at DESC)
    WHERE revoked_at IS NULL;

ALTER TABLE compliance.mailbox_read_grants ENABLE ROW LEVEL SECURITY;
ALTER TABLE compliance.mailbox_read_grants FORCE ROW LEVEL SECURITY;
CREATE POLICY mailbox_read_grants_tenant ON compliance.mailbox_read_grants
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);
