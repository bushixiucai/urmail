-- Rollback 0188: Recreate legacy core AI schema and tables.

CREATE SCHEMA IF NOT EXISTS ai;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_ai') THEN
        GRANT USAGE, CREATE ON SCHEMA ai TO urmail_svc_ai;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_app') THEN
        GRANT USAGE ON SCHEMA ai TO urmail_app;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT USAGE ON SCHEMA ai TO urmail_platform;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS ai_provider_configs (
    tenant_id bigint PRIMARY KEY REFERENCES tenants(id),
    mode text NOT NULL CHECK(mode IN('platform','byo','local')),
    provider text NOT NULL CHECK(provider IN('openai','azure','ollama')),
    endpoint text NOT NULL,
    model text NOT NULL,
    encrypted_key text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT false,
    local_only boolean NOT NULL DEFAULT true,
    input_micros_per_million bigint NOT NULL DEFAULT 0 CHECK(input_micros_per_million BETWEEN 0 AND 9007199254740991),
    output_micros_per_million bigint NOT NULL DEFAULT 0 CHECK(output_micros_per_million BETWEEN 0 AND 9007199254740991),
    cost_currency text NOT NULL DEFAULT 'CNY' CHECK(cost_currency IN('CNY','USD')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    configuration_version bigint NOT NULL DEFAULT 1,
    cloud_scope_hash text NOT NULL DEFAULT 'e2c6e77cf242166013d200a355f30a3c18f2798ae245d891d58c50ad8a57ab82',
    configuration_digest text NOT NULL DEFAULT '',
    tenant_local_only boolean NOT NULL DEFAULT true,
    cloud_consent_digest text NOT NULL DEFAULT '',
    cloud_consent_scope_hash text NOT NULL DEFAULT '',
    cloud_consent_by bigint REFERENCES users(id),
    cloud_consent_at timestamptz,
    cloud_consent_revoked_at timestamptz,
    daily_token_limit bigint NOT NULL DEFAULT 0 CHECK(daily_token_limit BETWEEN 0 AND 9007199254740991),
    daily_cost_micros bigint NOT NULL DEFAULT 0 CHECK(daily_cost_micros BETWEEN 0 AND 9007199254740991),
    monthly_token_limit bigint NOT NULL DEFAULT 0 CHECK(monthly_token_limit BETWEEN 0 AND 9007199254740991),
    monthly_cost_micros bigint NOT NULL DEFAULT 0 CHECK(monthly_cost_micros BETWEEN 0 AND 9007199254740991),
    nonplatform_call_limit bigint NOT NULL DEFAULT 0 CHECK(nonplatform_call_limit BETWEEN 0 AND 9007199254740991),
    nonplatform_mailbox_call_limit bigint NOT NULL DEFAULT 0 CHECK(nonplatform_mailbox_call_limit BETWEEN 0 AND 9007199254740991),
    nonplatform_concurrency_limit bigint NOT NULL DEFAULT 0 CHECK(nonplatform_concurrency_limit BETWEEN 0 AND 64),
    quota_timezone text NOT NULL DEFAULT '',
    platform_provider text NOT NULL DEFAULT 'openai' CHECK(platform_provider IN('openai','azure')),
    platform_endpoint text NOT NULL DEFAULT '',
    platform_model text NOT NULL DEFAULT '',
    platform_encrypted_key text NOT NULL DEFAULT '',
    platform_enabled boolean NOT NULL DEFAULT false,
    enterprise_mode text NOT NULL DEFAULT 'byo' CHECK(enterprise_mode IN('byo','local')),
    enterprise_provider text NOT NULL DEFAULT 'openai' CHECK(enterprise_provider IN('openai','azure','ollama')),
    enterprise_endpoint text NOT NULL DEFAULT '',
    enterprise_model text NOT NULL DEFAULT '',
    enterprise_encrypted_key text NOT NULL DEFAULT '',
    enterprise_enabled boolean NOT NULL DEFAULT false,
    enterprise_local_only boolean NOT NULL DEFAULT true,
    personal_mode text NOT NULL DEFAULT 'public' CHECK(personal_mode IN('disabled','approved','public')),
    approved_endpoints text[] NOT NULL DEFAULT '{}',
    active_service text NOT NULL DEFAULT 'enterprise' CHECK(active_service IN('platform','enterprise'))
);

CREATE TABLE IF NOT EXISTS ai_usage_requests (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    mailbox_id bigint NOT NULL,
    request_key text NOT NULL CHECK(length(request_key) BETWEEN 16 AND 200),
    input_digest text NOT NULL CHECK(input_digest ~ '^[a-f0-9]{64}$'),
    period_start timestamptz NOT NULL,
    period_end timestamptz NOT NULL CHECK(period_end>period_start),
    mode text NOT NULL CHECK(mode IN('platform','byo','local')),
    provider text NOT NULL,
    model text NOT NULL,
    cost_currency text NOT NULL CHECK(cost_currency IN('CNY','USD')),
    input_rate bigint NOT NULL CHECK(input_rate>=0),
    output_rate bigint NOT NULL CHECK(output_rate>=0),
    status text NOT NULL DEFAULT 'reserved' CHECK(status IN('reserved','completed','uncertain','released','resolved')),
    reserved_tokens bigint NOT NULL CHECK(reserved_tokens>0),
    reserved_cost_micros bigint NOT NULL CHECK(reserved_cost_micros BETWEEN 0 AND 9007199254740991),
    actual_tokens bigint CHECK(actual_tokens>=0),
    actual_cost_micros bigint CHECK(actual_cost_micros BETWEEN 0 AND 9007199254740991),
    result jsonb,
    review_reason text,
    reviewed_by bigint REFERENCES users(id),
    reviewed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY(tenant_id,mailbox_id) REFERENCES mailboxes(tenant_id,id),
    UNIQUE(tenant_id,request_key)
);

CREATE TABLE IF NOT EXISTS mailbox_ai_drafts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    subject text NOT NULL DEFAULT '',
    body text NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS mailbox_ai_chunks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    folder text NOT NULL,
    folder_uidvalidity bigint NOT NULL,
    message_uid bigint NOT NULL,
    chunk_index integer NOT NULL,
    content_version integer NOT NULL DEFAULT 1,
    content text NOT NULL,
    content_digest text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS mailbox_ai_phishing_findings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    mailbox_id bigint NOT NULL,
    folder text NOT NULL CHECK(length(folder) BETWEEN 1 AND 1024),
    uid_validity bigint NOT NULL CHECK(uid_validity BETWEEN 1 AND 4294967295),
    uid bigint NOT NULL CHECK(uid BETWEEN 1 AND 4294967295),
    input_digest text NOT NULL CHECK(input_digest ~ '^[a-f0-9]{64}$'),
    result jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(mailbox_id, folder, uid_validity, uid),
    FOREIGN KEY(tenant_id, mailbox_id) REFERENCES mailboxes(tenant_id, id) ON DELETE CASCADE
);

ALTER TABLE ai_provider_configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE ai_usage_requests ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox_ai_drafts ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox_ai_chunks ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox_ai_phishing_findings ENABLE ROW LEVEL SECURITY;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform')
       AND pg_has_role(current_user, 'urmail_platform', 'MEMBER') THEN
        ALTER TABLE ai_provider_configs OWNER TO urmail_platform;
        ALTER TABLE ai_usage_requests OWNER TO urmail_platform;
        ALTER TABLE mailbox_ai_drafts OWNER TO urmail_platform;
        ALTER TABLE mailbox_ai_chunks OWNER TO urmail_platform;
        ALTER TABLE mailbox_ai_phishing_findings OWNER TO urmail_platform;
    END IF;
END $$;

DELETE FROM integration.plugin_kv WHERE plugin_id = 'urmail-ai' AND key = '_migration:platform_config';
