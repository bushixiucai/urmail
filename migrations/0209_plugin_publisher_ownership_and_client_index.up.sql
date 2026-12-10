-- 0209_plugin_publisher_ownership_and_client_index.up.sql
-- Record which publisher owned a plugin when its config/domain scope were preserved
-- on uninstall, so a reinstall under the same plugin id by a different publisher
-- can never inherit the previous owner's (encrypted) configuration.
-- Legacy rows keep publisher = '' and are only restored for the official publisher.

ALTER TABLE integration.plugin_preserved_configs
    ADD COLUMN IF NOT EXISTS publisher TEXT NOT NULL DEFAULT '';

-- Plugin API authentication resolves a plugin by its OAuth client id on every
-- request; index it so the lookup never degenerates into a table scan.
CREATE INDEX IF NOT EXISTS idx_plugins_oauth_client_id
    ON integration.plugins (oauth_client_id)
    WHERE oauth_client_id <> '';

-- Hook approval marker. approved_hooks / approved_backend_hooks are NOT NULL with a
-- '[]' default, so "never recorded" and "operator approved zero hooks" are
-- indistinguishable by value alone. hook_approval_recorded is set whenever an enable or
-- restore persists an explicit approval; a later enable without a hook list then
-- reuses the recorded decision (an empty list stays empty) instead of widening it to
-- every hook the manifest declares.
ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS hook_approval_recorded BOOLEAN NOT NULL DEFAULT false;

-- Plugins already approved by an operator keep their stored lists as the recorded
-- decision (they never widen implicitly, matching what the host activates today).
UPDATE integration.plugins
SET hook_approval_recorded = true
WHERE approved_by_operator
  AND NOT hook_approval_recorded;
