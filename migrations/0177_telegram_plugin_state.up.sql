-- 0177_telegram_plugin_state.up.sql
-- Persist platform-wide Telegram Bot configuration, panel & mailbox bindings,
-- one-time Deep Link bind tokens, conversational reply sessions, IMAP UID
-- watermarks, and Push MFA/step-up approval challenges.

-- 1. Platform-wide encrypted plugin configuration (e.g. single Telegram Bot token).
ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS platform_config_encrypted TEXT NOT NULL DEFAULT '';

-- 2. Panel user Telegram bindings (1 panel user -> 1 Telegram chat, used for Push MFA & admin alerts).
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

-- 3. Mailbox Telegram bindings (1 Telegram chat -> N mailboxes across tenants, tenant RLS enforced).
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

-- Revoke Telegram mailbox credentials atomically whenever mailbox password or status changes.
CREATE OR REPLACE FUNCTION urmail_revoke_telegram_mailbox_bindings() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, integration AS $$
BEGIN
    IF NEW.password_hash IS DISTINCT FROM OLD.password_hash OR NEW.status IS DISTINCT FROM OLD.status THEN
        UPDATE public.mailbox_app_passwords ap
        SET revoked_at = COALESCE(ap.revoked_at, now())
        FROM integration.telegram_mailbox_bindings tb
        WHERE tb.tenant_id = NEW.tenant_id
          AND tb.mailbox_id = NEW.id
          AND tb.app_password_id = ap.id
          AND ap.revoked_at IS NULL;

        UPDATE integration.telegram_mailbox_bindings
        SET sealed_mail_secret = '',
            notify_enabled = false,
            updated_at = now()
        WHERE tenant_id = NEW.tenant_id
          AND mailbox_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_mailboxes_revoke_telegram_bindings ON public.mailboxes;
CREATE TRIGGER trg_mailboxes_revoke_telegram_bindings
    AFTER UPDATE ON public.mailboxes
    FOR EACH ROW
    EXECUTE FUNCTION urmail_revoke_telegram_mailbox_bindings();

-- 4. One-time Deep Link bind tokens (5m TTL).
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

-- 5. Conversational reply / compose session state (15m TTL).
CREATE TABLE IF NOT EXISTS integration.telegram_chat_sessions (
    telegram_chat_id  BIGINT PRIMARY KEY,
    mode              TEXT NOT NULL CHECK (mode IN ('reply', 'compose')),
    tenant_id         BIGINT NOT NULL,
    mailbox_id        BIGINT NOT NULL,
    reply_folder      TEXT NOT NULL DEFAULT '',
    reply_uid         BIGINT NOT NULL DEFAULT 0,
    reply_uid_validity BIGINT NOT NULL DEFAULT 0,
    reply_to_address  TEXT NOT NULL DEFAULT '',
    reply_subject     TEXT NOT NULL DEFAULT '',
    expires_at        TIMESTAMPTZ NOT NULL,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 6. Real IMAP UID watermarks per bound mailbox & folder (tenant RLS enforced).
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

-- 7. Push MFA / Step-Up approval challenges (60s TTL).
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

-- 8. Grant runtime privileges to app, platform, and service roles.
DO $$
DECLARE
    app_role text;
    svc_schema text;
BEGIN
    FOREACH app_role IN ARRAY ARRAY['urmail_app', 'urmail_platform']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = app_role) THEN
            FOREACH svc_schema IN ARRAY ARRAY['integration', 'mailbox', 'identity']
            LOOP
                EXECUTE format('GRANT USAGE ON SCHEMA %I TO %I', svc_schema, app_role);
                EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO %I', svc_schema, app_role);
                EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %I TO %I', svc_schema, app_role);
            END LOOP;
        END IF;
    END LOOP;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_integration') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            integration.telegram_panel_bindings,
            integration.telegram_mailbox_bindings,
            integration.telegram_bind_tokens,
            integration.telegram_chat_sessions
            TO urmail_svc_integration;
        GRANT USAGE, SELECT ON SEQUENCE
            integration.telegram_panel_bindings_id_seq,
            integration.telegram_mailbox_bindings_id_seq
            TO urmail_svc_integration;
    END IF;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_mailbox') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON mailbox.telegram_uid_watermarks TO urmail_svc_mailbox;
    END IF;

    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_svc_identity') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON identity.auth_push_challenges TO urmail_svc_identity;
    END IF;
END
$$;
