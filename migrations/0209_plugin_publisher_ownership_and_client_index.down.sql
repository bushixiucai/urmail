-- 0209_plugin_publisher_ownership_and_client_index.down.sql

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS hook_approval_recorded;

ALTER TABLE integration.plugin_preserved_configs
    DROP COLUMN IF EXISTS publisher;

DROP INDEX IF EXISTS integration.idx_plugins_oauth_client_id;
