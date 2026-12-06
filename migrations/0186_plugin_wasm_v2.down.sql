-- 0186_plugin_wasm_v2.down.sql

DROP POLICY IF EXISTS inbound_watermarks_tenant ON mailbox.inbound_watermarks;
DROP TABLE IF EXISTS mailbox.inbound_watermarks;

DROP TABLE IF EXISTS identity.approval_challenges;

DROP TABLE IF EXISTS integration.plugin_event_subscriptions;
DROP TABLE IF EXISTS integration.plugin_kv;

DROP POLICY IF EXISTS plugin_bind_tokens_tenant ON integration.plugin_bind_tokens;
DROP TABLE IF EXISTS integration.plugin_bind_tokens;

DROP POLICY IF EXISTS plugin_account_links_tenant ON integration.plugin_account_links;
DROP TABLE IF EXISTS integration.plugin_account_links;

DROP TABLE IF EXISTS integration.plugin_trusted_publishers;

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS last_error,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS config_encrypted,
    DROP COLUMN IF EXISTS oauth_client_id,
    DROP COLUMN IF EXISTS approved_hosts,
    DROP COLUMN IF EXISTS approved_scopes,
    DROP COLUMN IF EXISTS publisher,
    DROP COLUMN IF EXISTS active_version;

DROP TABLE IF EXISTS integration.plugin_packages;
