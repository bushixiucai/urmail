-- 0177_telegram_plugin_state.down.sql

DROP TABLE IF EXISTS identity.auth_push_challenges;
DROP TABLE IF EXISTS mailbox.telegram_uid_watermarks;
DROP TABLE IF EXISTS integration.telegram_chat_sessions;
DROP TABLE IF EXISTS integration.telegram_bind_tokens;

DROP TRIGGER IF EXISTS trg_mailboxes_revoke_telegram_bindings ON public.mailboxes;
DROP FUNCTION IF EXISTS urmail_revoke_telegram_mailbox_bindings();

DROP TABLE IF EXISTS integration.telegram_mailbox_bindings;
DROP TABLE IF EXISTS integration.telegram_panel_bindings;

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS platform_config_encrypted;
