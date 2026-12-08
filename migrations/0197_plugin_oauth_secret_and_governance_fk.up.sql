-- 0197: Add oauth_client_secret_encrypted to integration.plugins,
-- enforce FK integrity on plugin_visibility_policies & mailbox_plugin_grants,
-- and enable tenant RLS on mailbox_plugin_grants.

ALTER TABLE integration.plugins
    ADD COLUMN IF NOT EXISTS oauth_client_secret_encrypted TEXT NOT NULL DEFAULT '';

DELETE FROM integration.plugin_visibility_policies
WHERE plugin_id NOT IN (SELECT id FROM integration.plugins);

DELETE FROM integration.mailbox_plugin_grants
WHERE plugin_id NOT IN (SELECT id FROM integration.plugins);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_plugin_visibility_policies_plugin'
          AND conrelid = 'integration.plugin_visibility_policies'::regclass
    ) THEN
        ALTER TABLE integration.plugin_visibility_policies
            ADD CONSTRAINT fk_plugin_visibility_policies_plugin
            FOREIGN KEY (plugin_id) REFERENCES integration.plugins(id) ON DELETE CASCADE;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'fk_mailbox_plugin_grants_plugin'
          AND conrelid = 'integration.mailbox_plugin_grants'::regclass
    ) THEN
        ALTER TABLE integration.mailbox_plugin_grants
            ADD CONSTRAINT fk_mailbox_plugin_grants_plugin
            FOREIGN KEY (plugin_id) REFERENCES integration.plugins(id) ON DELETE CASCADE;
    END IF;
END
$$;

ALTER TABLE integration.mailbox_plugin_grants ENABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS mailbox_plugin_grants_tenant ON integration.mailbox_plugin_grants;
CREATE POLICY mailbox_plugin_grants_tenant ON integration.mailbox_plugin_grants
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);
