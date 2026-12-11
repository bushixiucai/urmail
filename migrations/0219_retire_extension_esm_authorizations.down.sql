ALTER TABLE integration.plugins
    ADD COLUMN esm_authorized boolean NOT NULL DEFAULT false,
    ADD COLUMN esm_authorized_publisher text NOT NULL DEFAULT '',
    ADD COLUMN esm_authorized_at timestamptz, ADD COLUMN esm_authorized_by bigint,
    ADD COLUMN esm_render_mode text NOT NULL DEFAULT 'iframe';
ALTER TABLE integration.themes
    ADD COLUMN esm_authorized boolean NOT NULL DEFAULT false,
    ADD COLUMN esm_authorized_publisher text NOT NULL DEFAULT '',
    ADD COLUMN esm_authorized_at timestamptz, ADD COLUMN esm_authorized_by bigint,
    ADD COLUMN esm_render_mode text NOT NULL DEFAULT 'none';

DO $restore$
DECLARE relation_name text;
BEGIN
    FOREACH relation_name IN ARRAY ARRAY['plugins','themes'] LOOP
        EXECUTE format($recover$
            UPDATE integration.%I AS installed SET
                esm_authorized = (legacy_esm_snapshot->>'authorized')::boolean,
                esm_authorized_publisher = legacy_esm_snapshot->>'publisher',
                esm_authorized_at = (legacy_esm_snapshot->>'at')::timestamptz,
                esm_authorized_by = (legacy_esm_snapshot->>'by')::bigint,
                esm_render_mode = legacy_esm_snapshot->>'mode'
            WHERE legacy_esm_snapshot IS NOT NULL AND installed.status <> 'disabled_corrupt'
                AND COALESCE(installed.publisher,'') = legacy_esm_snapshot->>'package_publisher'
                AND NOT EXISTS(SELECT 1 FROM integration.plugin_trusted_publishers t
                    WHERE t.publisher=installed.publisher AND t.revoked_at IS NOT NULL)
                AND (SELECT t.public_key_b64 FROM integration.plugin_trusted_publishers t WHERE t.publisher=installed.publisher)
                    IS NOT DISTINCT FROM (legacy_esm_snapshot->>'publisher_key')
        $recover$, relation_name);
    END LOOP;
END $restore$;
ALTER TABLE integration.plugins DROP COLUMN legacy_esm_snapshot;
ALTER TABLE integration.themes ADD COLUMN theme_type text NOT NULL DEFAULT 'theme' CHECK (theme_type IN ('theme'));
UPDATE integration.themes SET theme_type=legacy_esm_snapshot->>'theme_type'
WHERE legacy_esm_snapshot->>'theme_type' IS NOT NULL;
ALTER TABLE integration.themes DROP COLUMN legacy_esm_snapshot;
