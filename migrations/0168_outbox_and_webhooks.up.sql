CREATE SCHEMA IF NOT EXISTS integration;

CREATE TABLE integration.outbox_events (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    event_type TEXT NOT NULL,
    payload JSONB NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    locked_until TIMESTAMPTZ,
    locked_by TEXT,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    dispatched_at TIMESTAMPTZ
);

CREATE INDEX outbox_events_claim_idx
    ON integration.outbox_events (next_attempt_at ASC, id ASC)
    WHERE status IN ('pending', 'processing');

CREATE INDEX outbox_events_tenant_created_idx
    ON integration.outbox_events (tenant_id, created_at DESC);

CREATE TABLE integration.webhook_endpoints (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    url TEXT NOT NULL,
    secret_encrypted TEXT NOT NULL,
    event_types TEXT[] NOT NULL DEFAULT '{}',
    enabled BOOLEAN NOT NULL DEFAULT true,
    consecutive_failures INT NOT NULL DEFAULT 0,
    disabled_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX webhook_endpoints_tenant_enabled_idx
    ON integration.webhook_endpoints (tenant_id, enabled);

ALTER TABLE integration.webhook_endpoints ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.webhook_endpoints FORCE ROW LEVEL SECURITY;
CREATE POLICY webhook_endpoints_tenant ON integration.webhook_endpoints
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE integration.webhook_deliveries (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    endpoint_id BIGINT NOT NULL REFERENCES integration.webhook_endpoints(id) ON DELETE CASCADE,
    event_id BIGINT NOT NULL,
    event_type TEXT NOT NULL,
    attempt INT NOT NULL,
    status TEXT NOT NULL,
    http_status INT,
    error TEXT,
    next_retry_at TIMESTAMPTZ,
    first_failed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at TIMESTAMPTZ
);

CREATE INDEX webhook_deliveries_tenant_endpoint_idx
    ON integration.webhook_deliveries (tenant_id, endpoint_id, created_at DESC);

CREATE INDEX webhook_deliveries_retry_idx
    ON integration.webhook_deliveries (next_retry_at ASC)
    WHERE status = 'failed' AND next_retry_at IS NOT NULL;

ALTER TABLE integration.webhook_deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.webhook_deliveries FORCE ROW LEVEL SECURITY;
CREATE POLICY webhook_deliveries_tenant ON integration.webhook_deliveries
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);
