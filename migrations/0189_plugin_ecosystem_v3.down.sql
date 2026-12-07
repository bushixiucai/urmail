-- 0189_plugin_ecosystem_v3.down.sql

DROP TABLE IF EXISTS integration.theme_assignments;
DROP TABLE IF EXISTS integration.themes;
DROP TABLE IF EXISTS integration.theme_packages;
DROP TABLE IF EXISTS integration.catalog_sources;
DROP TABLE IF EXISTS integration.plugin_capabilities;
DROP TABLE IF EXISTS integration.plugin_hooks;
DROP TABLE IF EXISTS integration.hook_stage_safe_mode;
DROP TABLE IF EXISTS integration.plugin_domain_scopes;

ALTER TABLE integration.plugin_trusted_publishers
    DROP COLUMN IF EXISTS revoked_at,
    DROP COLUMN IF EXISTS added_by;

ALTER TABLE integration.plugins
    DROP COLUMN IF EXISTS safe_mode_ack_at,
    DROP COLUMN IF EXISTS auto_update,
    DROP COLUMN IF EXISTS domain_scope,
    DROP COLUMN IF EXISTS approved_hooks,
    DROP COLUMN IF EXISTS approved_host_capabilities,
    DROP COLUMN IF EXISTS was_enabled_before_incompat,
    DROP COLUMN IF EXISTS checked_core_version,
    DROP COLUMN IF EXISTS incompatible_reason;
