-- 0187_migrate_telegram_and_drop_legacy_plugins.down.sql
-- Recreate legacy plugin and Telegram-specific tables for rollback compatibility.

ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS platform_config_encrypted TEXT NOT NULL DEFAULT '';

UPDATE integration.plugins
SET platform_config_encrypted = config_encrypted
WHERE platform_config_encrypted = ''
  AND config_encrypted <> '';

CREATE TABLE IF NOT EXISTS integration.tenant_plugins (
    id              BIGSERIAL PRIMARY KEY,
    tenant_id       BIGINT NOT NULL,
    plugin_id       TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    oauth_client_id TEXT NOT NULL,
    config          JSONB NOT NULL DEFAULT '{}',
    enabled         BOOLEAN NOT NULL DEFAULT true,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, plugin_id)
);

CREATE INDEX IF NOT EXISTS tenant_plugins_tenant_enabled_idx
    ON integration.tenant_plugins (tenant_id, enabled);

ALTER TABLE integration.tenant_plugins ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.tenant_plugins FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenant_plugins_tenant ON integration.tenant_plugins;
CREATE POLICY tenant_plugins_tenant ON integration.tenant_plugins
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE IF NOT EXISTS integration.plugin_hooks (
    id          BIGSERIAL PRIMARY KEY,
    plugin_id   TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    stage       TEXT NOT NULL CHECK (stage IN ('smtp.inbound', 'smtp.submission')),
    endpoint    TEXT NOT NULL,
    timeout_ms  INT NOT NULL DEFAULT 3000 CHECK (timeout_ms > 0 AND timeout_ms <= 3000),
    fail_policy TEXT NOT NULL DEFAULT 'fail-open' CHECK (fail_policy IN ('fail-open', 'fail-closed')),
    enabled     BOOLEAN NOT NULL DEFAULT true
);

CREATE INDEX IF NOT EXISTS plugin_hooks_stage_enabled_idx
    ON integration.plugin_hooks (stage, enabled);

CREATE TABLE IF NOT EXISTS integration.plugin_ui_slots (
    id         BIGSERIAL PRIMARY KEY,
    plugin_id  TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    slot       TEXT NOT NULL CHECK (slot IN ('nav_menu', 'tenant_settings', 'user_settings', 'mail_sidebar', 'toolbar_button')),
    label_key  TEXT NOT NULL,
    iframe_url TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS plugin_ui_slots_plugin_idx
    ON integration.plugin_ui_slots (plugin_id);

CREATE TABLE IF NOT EXISTS integration.telegram_panel_bindings (
    id                    BIGSERIAL PRIMARY KEY,
    user_id               BIGINT NOT NULL UNIQUE REFERENCES public.users(id) ON DELETE CASCADE,
    telegram_chat_id      BIGINT NOT NULL,
    telegram_user_id      BIGINT NOT NULL,
    telegram_username     TEXT NOT NULL DEFAULT '',
    locale                TEXT NOT NULL DEFAULT 'zh-CN',
    receive_ops_alerts    BOOLEAN NOT NULL DEFAULT true,
    receive_tenant_alerts BOOLEAN NOT NULL DEFAULT true,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_telegram_panel_bindings_chat
    ON integration.telegram_panel_bindings (telegram_chat_id);

CREATE TABLE IF NOT EXISTS integration.telegram_mailbox_bindings (
    id                    BIGSERIAL PRIMARY KEY,
    tenant_id             BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id            BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    mailbox_address       TEXT NOT NULL,
    telegram_chat_id      BIGINT NOT NULL,
    telegram_user_id      BIGINT NOT NULL,
    telegram_username     TEXT NOT NULL DEFAULT '',
    locale                TEXT NOT NULL DEFAULT 'zh-CN',
    is_default            BOOLEAN NOT NULL DEFAULT false,
    app_password_id       BIGINT REFERENCES public.mailbox_app_passwords(id) ON DELETE SET NULL,
    sealed_mail_secret    TEXT NOT NULL DEFAULT '',
    notify_enabled        BOOLEAN NOT NULL DEFAULT true,
    filters               JSONB NOT NULL DEFAULT '{}'::jsonb,
    auto_summary_on_match BOOLEAN NOT NULL DEFAULT false,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, mailbox_id, telegram_chat_id)
);

CREATE INDEX IF NOT EXISTS idx_telegram_mailbox_bindings_chat
    ON integration.telegram_mailbox_bindings (telegram_chat_id);

CREATE INDEX IF NOT EXISTS idx_telegram_mailbox_bindings_tenant_mailbox
    ON integration.telegram_mailbox_bindings (tenant_id, mailbox_id);

ALTER TABLE integration.telegram_mailbox_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.telegram_mailbox_bindings FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS telegram_mailbox_bindings_tenant ON integration.telegram_mailbox_bindings;
CREATE POLICY telegram_mailbox_bindings_tenant ON integration.telegram_mailbox_bindings
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE IF NOT EXISTS integration.telegram_bind_tokens (
    token_hash         TEXT PRIMARY KEY,
    kind               TEXT NOT NULL CHECK (kind IN ('panel', 'mailbox')),
    tenant_id          BIGINT NOT NULL DEFAULT 0,
    user_id            BIGINT NOT NULL DEFAULT 0,
    mailbox_id         BIGINT NOT NULL DEFAULT 0,
    mailbox_address    TEXT NOT NULL DEFAULT '',
    app_password_id    BIGINT,
    sealed_mail_secret TEXT NOT NULL DEFAULT '',
    locale             TEXT NOT NULL DEFAULT 'zh-CN',
    expires_at         TIMESTAMPTZ NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_telegram_bind_tokens_expires
    ON integration.telegram_bind_tokens (expires_at);

CREATE TABLE IF NOT EXISTS integration.telegram_chat_sessions (
    telegram_chat_id   BIGINT PRIMARY KEY,
    mode               TEXT NOT NULL CHECK (mode IN ('reply', 'compose')),
    tenant_id          BIGINT NOT NULL,
    mailbox_id         BIGINT NOT NULL,
    reply_folder       TEXT NOT NULL DEFAULT '',
    reply_uid          BIGINT NOT NULL DEFAULT 0,
    reply_uid_validity BIGINT NOT NULL DEFAULT 0,
    reply_to_address   TEXT NOT NULL DEFAULT '',
    reply_subject      TEXT NOT NULL DEFAULT '',
    expires_at         TIMESTAMPTZ NOT NULL,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS mailbox.telegram_uid_watermarks (
    tenant_id    BIGINT NOT NULL REFERENCES public.tenants(id) ON DELETE CASCADE,
    mailbox_id   BIGINT NOT NULL REFERENCES public.mailboxes(id) ON DELETE CASCADE,
    folder       TEXT NOT NULL,
    uid_validity BIGINT NOT NULL DEFAULT 0,
    last_uid     BIGINT NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, mailbox_id, folder)
);

ALTER TABLE mailbox.telegram_uid_watermarks ENABLE ROW LEVEL SECURITY;
ALTER TABLE mailbox.telegram_uid_watermarks FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS telegram_uid_watermarks_tenant ON mailbox.telegram_uid_watermarks;
CREATE POLICY telegram_uid_watermarks_tenant ON mailbox.telegram_uid_watermarks
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE IF NOT EXISTS identity.auth_push_challenges (
    challenge_id      TEXT PRIMARY KEY,
    purpose           TEXT NOT NULL CHECK (purpose IN ('login_mfa', 'step_up')),
    user_id           BIGINT NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    mfa_pending_token TEXT NOT NULL DEFAULT '',
    origin_host       TEXT NOT NULL DEFAULT '',
    request_ip        TEXT NOT NULL DEFAULT '',
    user_agent        TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied', 'expired')),
    expires_at        TIMESTAMPTZ NOT NULL,
    decided_at        TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_auth_push_challenges_user_expires
    ON identity.auth_push_challenges (user_id, expires_at DESC);
