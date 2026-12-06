-- 0187_migrate_telegram_and_drop_legacy_plugins.up.sql
-- Migrate legacy Telegram plugin state into generic WASM v2 tables and drop
-- legacy multi-tenant/Telegram-specific tables and triggers.

-- 1. Migrate platform_config_encrypted -> config_encrypted on integration.plugins.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = 'integration'
          AND table_name = 'plugins'
          AND column_name = 'platform_config_encrypted'
    ) THEN
        UPDATE integration.plugins
        SET config_encrypted = platform_config_encrypted,
            updated_at = now()
        WHERE config_encrypted = ''
          AND platform_config_encrypted <> '';
    END IF;
END
$$;

-- 2. Migrate integration.telegram_mailbox_bindings -> integration.plugin_account_links.
DO $$
BEGIN
    IF to_regclass('integration.telegram_mailbox_bindings') IS NOT NULL THEN
        INSERT INTO integration.plugin_account_links (
            tenant_id,
            plugin_id,
            mailbox_id,
            user_id,
            external_subject,
            external_chat_id,
            delegated_scopes,
            is_active_selection,
            preferences,
            created_at
        )
        SELECT
            tb.tenant_id,
            'telegram-bot',
            tb.mailbox_id,
            NULL,
            tb.telegram_user_id::text,
            tb.telegram_chat_id,
            ARRAY['mail:read', 'mail:send', 'ai:summarize'],
            tb.is_default,
            jsonb_build_object(
                'kind', 'mailbox',
                'mailbox_address', tb.mailbox_address,
                'telegram_username', tb.telegram_username,
                'locale', tb.locale,
                'notify_enabled', tb.notify_enabled,
                'filters', tb.filters,
                'auto_summary_on_match', tb.auto_summary_on_match
            ),
            tb.created_at
        FROM integration.telegram_mailbox_bindings tb
        ON CONFLICT DO NOTHING;
    END IF;
END
$$;

-- 3. Migrate integration.telegram_panel_bindings -> integration.plugin_account_links.
DO $$
BEGIN
    IF to_regclass('integration.telegram_panel_bindings') IS NOT NULL THEN
        INSERT INTO integration.plugin_account_links (
            tenant_id,
            plugin_id,
            mailbox_id,
            user_id,
            external_subject,
            external_chat_id,
            delegated_scopes,
            is_active_selection,
            preferences,
            created_at
        )
        SELECT
            1,
            'telegram-bot',
            0,
            tp.user_id,
            tp.telegram_user_id::text,
            tp.telegram_chat_id,
            ARRAY['auth:challenge:respond'],
            false,
            jsonb_build_object(
                'kind', 'panel',
                'telegram_username', tp.telegram_username,
                'locale', tp.locale,
                'receive_ops_alerts', tp.receive_ops_alerts,
                'receive_tenant_alerts', tp.receive_tenant_alerts
            ),
            tp.created_at
        FROM integration.telegram_panel_bindings tp
        ON CONFLICT DO NOTHING;
    END IF;
END
$$;

-- 4. Migrate integration.telegram_chat_sessions -> integration.plugin_kv.
DO $$
BEGIN
    IF to_regclass('integration.telegram_chat_sessions') IS NOT NULL THEN
        INSERT INTO integration.plugin_kv (
            plugin_id,
            key,
            value,
            expires_at,
            updated_at
        )
        SELECT
            'telegram-bot',
            'chat_session:' || cs.telegram_chat_id::text,
            convert_to(
                jsonb_build_object(
                    'mode', cs.mode,
                    'tenant_id', cs.tenant_id,
                    'mailbox_id', cs.mailbox_id,
                    'reply_folder', cs.reply_folder,
                    'reply_uid', cs.reply_uid,
                    'reply_uid_validity', cs.reply_uid_validity,
                    'reply_to_address', cs.reply_to_address,
                    'reply_subject', cs.reply_subject
                )::text,
                'UTF8'
            ),
            cs.expires_at,
            cs.updated_at
        FROM integration.telegram_chat_sessions cs
        WHERE cs.expires_at > now()
        ON CONFLICT (plugin_id, key) DO NOTHING;
    END IF;
END
$$;

-- 5. Migrate integration.telegram_bind_tokens -> integration.plugin_bind_tokens.
DO $$
BEGIN
    IF to_regclass('integration.telegram_bind_tokens') IS NOT NULL THEN
        INSERT INTO integration.plugin_bind_tokens (
            token_hash,
            tenant_id,
            plugin_id,
            mailbox_id,
            user_id,
            delegated_scopes,
            expires_at,
            created_at
        )
        SELECT
            bt.token_hash,
            CASE WHEN bt.tenant_id > 0 THEN bt.tenant_id ELSE 1 END,
            'telegram-bot',
            bt.mailbox_id,
            NULLIF(bt.user_id, 0),
            CASE
                WHEN bt.kind = 'panel' THEN ARRAY['auth:challenge:respond']
                ELSE ARRAY['mail:read', 'mail:send', 'ai:summarize']
            END,
            bt.expires_at,
            bt.created_at
        FROM integration.telegram_bind_tokens bt
        WHERE bt.expires_at > now()
        ON CONFLICT (token_hash) DO NOTHING;
    END IF;
END
$$;

-- 6. Migrate mailbox.telegram_uid_watermarks -> mailbox.inbound_watermarks.
DO $$
BEGIN
    IF to_regclass('mailbox.telegram_uid_watermarks') IS NOT NULL THEN
        INSERT INTO mailbox.inbound_watermarks (
            tenant_id,
            mailbox_id,
            folder,
            last_uid,
            updated_at
        )
        SELECT
            tw.tenant_id,
            tw.mailbox_id,
            tw.folder,
            tw.last_uid,
            tw.updated_at
        FROM mailbox.telegram_uid_watermarks tw
        ON CONFLICT (tenant_id, mailbox_id, folder) DO UPDATE
        SET last_uid = GREATEST(mailbox.inbound_watermarks.last_uid, EXCLUDED.last_uid),
            updated_at = GREATEST(mailbox.inbound_watermarks.updated_at, EXCLUDED.updated_at);
    END IF;
END
$$;

-- 7. Migrate identity.auth_push_challenges -> identity.approval_challenges.
DO $$
BEGIN
    IF to_regclass('identity.auth_push_challenges') IS NOT NULL THEN
        INSERT INTO identity.approval_challenges (
            id,
            tenant_id,
            user_id,
            mailbox_id,
            plugin_id,
            external_subject,
            token_hash,
            status,
            metadata,
            expires_at,
            responded_at,
            created_at
        )
        SELECT
            ac.challenge_id,
            1,
            ac.user_id,
            NULL,
            'telegram-bot',
            '',
            '',
            ac.status,
            jsonb_build_object(
                'purpose', ac.purpose,
                'mfa_pending_token', ac.mfa_pending_token,
                'origin_host', ac.origin_host,
                'request_ip', ac.request_ip,
                'user_agent', ac.user_agent
            ),
            ac.expires_at,
            ac.decided_at,
            ac.created_at
        FROM identity.auth_push_challenges ac
        ON CONFLICT (id) DO NOTHING;
    END IF;
END
$$;

-- 8. Drop legacy trigger, function, column, and tables.
DROP TRIGGER IF EXISTS trg_mailboxes_revoke_telegram_bindings ON public.mailboxes;
DROP FUNCTION IF EXISTS urmail_revoke_telegram_mailbox_bindings();

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS platform_config_encrypted;

DROP TABLE IF EXISTS integration.tenant_plugins;
DROP TABLE IF EXISTS integration.plugin_hooks;
DROP TABLE IF EXISTS integration.plugin_ui_slots;
DROP TABLE IF EXISTS integration.telegram_panel_bindings;
DROP TABLE IF EXISTS integration.telegram_mailbox_bindings;
DROP TABLE IF EXISTS integration.telegram_bind_tokens;
DROP TABLE IF EXISTS integration.telegram_chat_sessions;
DROP TABLE IF EXISTS mailbox.telegram_uid_watermarks;
DROP TABLE IF EXISTS identity.auth_push_challenges;
