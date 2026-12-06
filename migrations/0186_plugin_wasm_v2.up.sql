-- 0186_plugin_wasm_v2.up.sql
-- Core foundation tables for WASM plugin runtime, .urplug package registry,
-- trusted publishers, generic mailbox<->external account links, bind tokens,
-- plugin KV store, event subscriptions, approval challenges, and inbound watermarks.

CREATE SCHEMA IF NOT EXISTS integration;
CREATE SCHEMA IF NOT EXISTS identity;
CREATE SCHEMA IF NOT EXISTS mailbox;

-- 1. Signed .urplug package archive store (multi-version for instant rollback).
CREATE TABLE IF NOT EXISTS integration.plugin_packages (
    id            BIGSERIAL PRIMARY KEY,
    plugin_id     TEXT NOT NULL,
    version       TEXT NOT NULL,
    digest        TEXT NOT NULL,
    package_bytes BYTEA NOT NULL,
    signature     TEXT NOT NULL,
    publisher     TEXT NOT NULL,
    manifest      JSONB NOT NULL,
    installed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (plugin_id, version)
);

CREATE INDEX IF NOT EXISTS idx_plugin_packages_plugin_installed
    ON integration.plugin_packages (plugin_id, installed_at DESC);

-- 2. Extend integration.plugins with WASM v2 runtime & security state.
ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS active_version   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS publisher        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS approved_scopes  TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS approved_hosts   TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS oauth_client_id  TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS config_encrypted TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS status           TEXT NOT NULL DEFAULT 'stopped',
    ADD COLUMN IF NOT EXISTS last_error       TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS updated_at       TIMESTAMPTZ NOT NULL DEFAULT now();

-- 3. Trusted Ed25519 publisher public keys.
CREATE TABLE IF NOT EXISTS integration.plugin_trusted_publishers (
    publisher      TEXT PRIMARY KEY,
    public_key_b64 TEXT NOT NULL,
    builtin        BOOLEAN NOT NULL DEFAULT false,
    added_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 4. Generic mailbox <-> external account link & delegation grants (RLS).
CREATE TABLE IF NOT EXISTS integration.plugin_account_links (
    id                  BIGSERIAL PRIMARY KEY,
    tenant_id           BIGINT NOT NULL DEFAULT 1,
    plugin_id           TEXT NOT NULL,
    mailbox_id          BIGINT NOT NULL,
    user_id             BIGINT,
    external_subject    TEXT NOT NULL,
    external_chat_id    BIGINT,
    delegated_scopes    TEXT[] NOT NULL DEFAULT '{}',
    is_active_selection BOOLEAN NOT NULL DEFAULT false,
    preferences         JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at          TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_plugin_account_links_active_uniq
    ON integration.plugin_account_links (tenant_id, plugin_id, mailbox_id, external_subject)
    WHERE revoked_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_plugin_account_links_subject
    ON integration.plugin_account_links (tenant_id, plugin_id, external_subject)
    WHERE revoked_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_plugin_account_links_mailbox
    ON integration.plugin_account_links (tenant_id, mailbox_id)
    WHERE revoked_at IS NULL;

ALTER TABLE integration.plugin_account_links ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.plugin_account_links FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS plugin_account_links_tenant ON integration.plugin_account_links;
CREATE POLICY plugin_account_links_tenant ON integration.plugin_account_links
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 5. Generic one-time deep-link / OAuth bind tokens (RLS).
CREATE TABLE IF NOT EXISTS integration.plugin_bind_tokens (
    token_hash       TEXT PRIMARY KEY,
    tenant_id        BIGINT NOT NULL DEFAULT 1,
    plugin_id        TEXT NOT NULL,
    mailbox_id       BIGINT NOT NULL,
    user_id          BIGINT,
    delegated_scopes TEXT[] NOT NULL DEFAULT '{}',
    expires_at       TIMESTAMPTZ NOT NULL,
    consumed_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_plugin_bind_tokens_expires
    ON integration.plugin_bind_tokens (expires_at);

ALTER TABLE integration.plugin_bind_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.plugin_bind_tokens FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS plugin_bind_tokens_tenant ON integration.plugin_bind_tokens;
CREATE POLICY plugin_bind_tokens_tenant ON integration.plugin_bind_tokens
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 6. Plugin-namespaced key-value store with optional TTL.
CREATE TABLE IF NOT EXISTS integration.plugin_kv (
    plugin_id  TEXT NOT NULL,
    key        TEXT NOT NULL,
    value      BYTEA NOT NULL,
    expires_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, key)
);

CREATE INDEX IF NOT EXISTS idx_plugin_kv_expires
    ON integration.plugin_kv (expires_at)
    WHERE expires_at IS NOT NULL;

-- 7. Manifest-driven outbox event subscriptions per plugin.
CREATE TABLE IF NOT EXISTS integration.plugin_event_subscriptions (
    plugin_id  TEXT NOT NULL,
    event_type TEXT NOT NULL,
    enabled    BOOLEAN NOT NULL DEFAULT true,
    PRIMARY KEY (plugin_id, event_type)
);

CREATE INDEX IF NOT EXISTS idx_plugin_event_subscriptions_type_enabled
    ON integration.plugin_event_subscriptions (event_type, enabled);

-- 8. Generic asynchronous approval challenges (replaces Telegram-specific push challenges).
CREATE TABLE IF NOT EXISTS identity.approval_challenges (
    id               TEXT PRIMARY KEY,
    tenant_id        BIGINT NOT NULL DEFAULT 1,
    user_id          BIGINT,
    mailbox_id       BIGINT,
    plugin_id        TEXT NOT NULL DEFAULT '',
    external_subject TEXT NOT NULL DEFAULT '',
    token_hash       TEXT NOT NULL,
    status           TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'approved', 'denied', 'expired')),
    metadata         JSONB NOT NULL DEFAULT '{}'::jsonb,
    expires_at       TIMESTAMPTZ NOT NULL,
    responded_at     TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_approval_challenges_token_hash
    ON identity.approval_challenges (token_hash);

CREATE INDEX IF NOT EXISTS idx_approval_challenges_status_expires
    ON identity.approval_challenges (status, expires_at);

-- 9. Generic inbound IMAP UID watermarks (RLS).
CREATE TABLE IF NOT EXISTS mailbox.inbound_watermarks (
    tenant_id  BIGINT NOT NULL DEFAULT 1,
    mailbox_id BIGINT NOT NULL,
    folder     TEXT NOT NULL DEFAULT 'INBOX',
    last_uid   BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, mailbox_id, folder)
);

ALTER TABLE mailbox.inbound_watermarks ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.inbound_watermarks FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS inbound_watermarks_tenant ON mailbox.inbound_watermarks;
CREATE POLICY inbound_watermarks_tenant ON mailbox.inbound_watermarks
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

-- 10. Runtime grants for app, platform, and service roles.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration, identity, mailbox TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.plugin_packages, integration.plugin_trusted_publishers, integration.plugin_account_links, integration.plugin_bind_tokens, integration.plugin_kv, integration.plugin_event_subscriptions, identity.approval_challenges, mailbox.inbound_watermarks TO %I',
                role_name
            );
            EXECUTE format(
                'GRANT USAGE, SELECT ON SEQUENCE integration.plugin_packages_id_seq, integration.plugin_account_links_id_seq TO %I',
                role_name
            );
        END IF;
    END LOOP;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_integration') THEN
        GRANT USAGE ON SCHEMA integration TO urmail_svc_integration;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            integration.plugin_packages,
            integration.plugin_trusted_publishers,
            integration.plugin_account_links,
            integration.plugin_bind_tokens,
            integration.plugin_kv,
            integration.plugin_event_subscriptions
        TO urmail_svc_integration;
        GRANT USAGE, SELECT ON SEQUENCE
            integration.plugin_packages_id_seq,
            integration.plugin_account_links_id_seq
        TO urmail_svc_integration;
    END IF;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_identity') THEN
        GRANT USAGE ON SCHEMA identity TO urmail_svc_identity;
        GRANT SELECT, INSERT, UPDATE, DELETE ON identity.approval_challenges TO urmail_svc_identity;
    END IF;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_mailbox') THEN
        GRANT USAGE ON SCHEMA mailbox TO urmail_svc_mailbox;
        GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox.inbound_watermarks TO urmail_svc_mailbox;
    END IF;
END
$$;
