-- Keep the old grant on its installation row for whole-stack rollback.
-- An uninstall removes the snapshot; a reinstall cannot inherit it.
ALTER TABLE integration.plugins ADD COLUMN legacy_esm_snapshot jsonb;
ALTER TABLE integration.themes ADD COLUMN legacy_esm_snapshot jsonb;
DO $retire$
DECLARE relation_name text;
BEGIN
    FOREACH relation_name IN ARRAY ARRAY['plugins','themes'] LOOP
        EXECUTE format($save$
            UPDATE integration.%I AS installed SET legacy_esm_snapshot = jsonb_build_object(
                'authorized', esm_authorized, 'publisher', esm_authorized_publisher,
                'at', esm_authorized_at, 'by', esm_authorized_by, 'mode', esm_render_mode,
                'package_publisher', COALESCE(installed.publisher,''),
                'publisher_key', (SELECT t.public_key_b64 FROM integration.plugin_trusted_publishers t WHERE t.publisher=installed.publisher))
        $save$, relation_name);
    END LOOP;
END $retire$;

ALTER TABLE integration.plugins DROP COLUMN esm_authorized, DROP COLUMN esm_authorized_publisher,
    DROP COLUMN esm_authorized_at, DROP COLUMN esm_authorized_by, DROP COLUMN esm_render_mode;

ALTER TABLE integration.themes DROP COLUMN esm_authorized, DROP COLUMN esm_authorized_publisher,
    DROP COLUMN esm_authorized_at, DROP COLUMN esm_authorized_by, DROP COLUMN esm_render_mode;

UPDATE integration.themes
SET legacy_esm_snapshot=legacy_esm_snapshot || jsonb_build_object('theme_type',theme_type);
ALTER TABLE integration.themes DROP COLUMN theme_type;
