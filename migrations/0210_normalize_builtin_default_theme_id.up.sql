-- 0210_normalize_builtin_default_theme_id.up.sql
--
-- Migration 0208 renamed the built-in theme to 'builtin-default', but Go code
-- kept writing the legacy literal 'builtin-vellum' (appearance draft bootstrap,
-- theme deletion fall-back) until this release. Re-run the rewrite so no row
-- references the legacy id any more. The read-side alias in the application
-- ('builtin-vellum' -> 'builtin-default') stays until the next wave.
-- Idempotent: every statement is a no-op when nothing references the legacy id.

-- 1. Make sure the target theme row exists before anything is re-pointed at it
--    (appearance_settings has no FK, theme_options does).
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
        '{name}', '"Default"'::jsonb, true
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

-- 2. Appearance assignments (platform / domain), drafts and user-choice lists.
UPDATE integration.appearance_settings
SET theme_id = CASE WHEN theme_id = 'builtin-vellum' THEN 'builtin-default' ELSE theme_id END,
    draft_theme_id = CASE WHEN draft_theme_id = 'builtin-vellum' THEN 'builtin-default' ELSE draft_theme_id END,
    user_choice_theme_ids = array_replace(user_choice_theme_ids, 'builtin-vellum', 'builtin-default'),
    updated_at = now()
WHERE theme_id = 'builtin-vellum'
   OR draft_theme_id = 'builtin-vellum'
   OR 'builtin-vellum' = ANY(user_choice_theme_ids);

-- 3. Per-theme options: move when the target slot is free, otherwise keep the
--    already-migrated default row and drop the stale legacy one.
UPDATE integration.theme_options
SET theme_id = 'builtin-default'
WHERE theme_id = 'builtin-vellum'
  AND NOT EXISTS (
      SELECT 1 FROM integration.theme_options o2
      WHERE o2.scope = integration.theme_options.scope
        AND o2.domain_id IS NOT DISTINCT FROM integration.theme_options.domain_id
        AND o2.theme_id = 'builtin-default'
  );
DELETE FROM integration.theme_options WHERE theme_id = 'builtin-vellum';

-- 4. Stored packages and preserved options.
UPDATE integration.theme_packages
SET theme_id = 'builtin-default'
WHERE theme_id = 'builtin-vellum'
  AND NOT EXISTS (
      SELECT 1 FROM integration.theme_packages p2
      WHERE p2.theme_id = 'builtin-default'
        AND p2.version = integration.theme_packages.version
  );
DELETE FROM integration.theme_packages WHERE theme_id = 'builtin-vellum';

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
        DELETE FROM integration.theme_preserved_options WHERE theme_id = 'builtin-vellum';
    END IF;
END $$;

-- 4b. Legacy assignment table (superseded by appearance_settings but still present).
DO $$
BEGIN
    IF to_regclass('integration.theme_assignments') IS NOT NULL THEN
        UPDATE integration.theme_assignments
        SET theme_id = 'builtin-default'
        WHERE theme_id = 'builtin-vellum'
          AND NOT EXISTS (
              SELECT 1 FROM integration.theme_assignments a2
              WHERE a2.scope = integration.theme_assignments.scope
                AND a2.domain_id IS NOT DISTINCT FROM integration.theme_assignments.domain_id
                AND a2.theme_id = 'builtin-default'
          );
    END IF;
END $$;

-- 5. Finally drop the legacy theme row (theme_assignments/theme_options FKs
--    cascade; nothing references it any more).
DELETE FROM integration.themes WHERE id = 'builtin-vellum';
