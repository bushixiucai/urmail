-- 0208_rename_builtin_vellum_to_default.up.sql
-- Rename builtin-vellum theme ID to theme-agnostic builtin-default.

ALTER TABLE integration.appearance_settings
    ALTER COLUMN theme_id SET DEFAULT 'builtin-default';

INSERT INTO integration.themes (
    id, theme_type, active_version, publisher, manifest, is_builtin,
    auto_update, status, incompatible_reason, checked_core_version,
    was_active_before_incompat, config_encrypted, installed_at, updated_at,
    esm_authorized, esm_authorized_publisher, esm_authorized_at,
    esm_authorized_by, esm_render_mode
)
SELECT
    'builtin-default',
    theme_type,
    active_version,
    publisher,
    jsonb_set(
        jsonb_set(COALESCE(manifest, '{}'::jsonb), '{id}', '"builtin-default"'::jsonb, true),
        '{name}',
        '"Default"'::jsonb,
        true
    ),
    is_builtin,
    auto_update,
    status,
    incompatible_reason,
    checked_core_version,
    was_active_before_incompat,
    config_encrypted,
    installed_at,
    now(),
    esm_authorized,
    esm_authorized_publisher,
    esm_authorized_at,
    esm_authorized_by,
    esm_render_mode
FROM integration.themes
WHERE id = 'builtin-vellum'
ON CONFLICT (id) DO NOTHING;

UPDATE integration.theme_options
SET theme_id = 'builtin-default'
WHERE theme_id = 'builtin-vellum'
  AND NOT EXISTS (
      SELECT 1 FROM integration.theme_options o2
      WHERE o2.scope = integration.theme_options.scope
        AND o2.domain_id IS NOT DISTINCT FROM integration.theme_options.domain_id
        AND o2.theme_id = 'builtin-default'
  );

UPDATE integration.appearance_settings
SET theme_id = CASE WHEN theme_id = 'builtin-vellum' THEN 'builtin-default' ELSE theme_id END,
    draft_theme_id = CASE WHEN draft_theme_id = 'builtin-vellum' THEN 'builtin-default' ELSE draft_theme_id END,
    user_choice_theme_ids = array_replace(user_choice_theme_ids, 'builtin-vellum', 'builtin-default')
WHERE theme_id = 'builtin-vellum'
   OR draft_theme_id = 'builtin-vellum'
   OR 'builtin-vellum' = ANY(user_choice_theme_ids);

UPDATE integration.theme_packages
SET theme_id = 'builtin-default'
WHERE theme_id = 'builtin-vellum'
  AND NOT EXISTS (
      SELECT 1 FROM integration.theme_packages p2
      WHERE p2.theme_id = 'builtin-default'
        AND p2.version = integration.theme_packages.version
  );

DO $$
BEGIN
    IF to_regclass('integration.theme_preserved_options') IS NOT NULL THEN
        UPDATE integration.theme_preserved_options
        SET theme_id = 'builtin-default'
        WHERE theme_id = 'builtin-vellum'
          AND NOT EXISTS (
              SELECT 1 FROM integration.theme_preserved_options t2
              WHERE t2.theme_id = 'builtin-default'
          );
    END IF;
END $$;

DELETE FROM integration.themes
WHERE id = 'builtin-vellum';
