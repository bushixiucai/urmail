-- 0220_retire_theme_extensions.up.sql
-- Retire external theme extensions: archive legacy theme tables & non-builtin
-- state into a private rollback schema, normalize appearance_settings to the
-- built-in theme, prune non-builtin theme_options, and drop external theme
-- extension tables.

CREATE SCHEMA IF NOT EXISTS urmail_theme_0220_rollback;
REVOKE ALL ON SCHEMA urmail_theme_0220_rollback FROM PUBLIC;

-- 1. Snapshot tables and rows needed for symmetrical rollback.
DO $snapshot$
BEGIN
    IF to_regclass('integration.themes') IS NOT NULL
       AND to_regclass('urmail_theme_0220_rollback.themes') IS NULL THEN
        CREATE TABLE urmail_theme_0220_rollback.themes AS
            SELECT * FROM integration.themes;
    END IF;

    IF to_regclass('integration.theme_packages') IS NOT NULL
       AND to_regclass('urmail_theme_0220_rollback.theme_packages') IS NULL THEN
        CREATE TABLE urmail_theme_0220_rollback.theme_packages AS
            SELECT * FROM integration.theme_packages;
    END IF;

    IF to_regclass('integration.theme_assignments') IS NOT NULL
       AND to_regclass('urmail_theme_0220_rollback.theme_assignments') IS NULL THEN
        CREATE TABLE urmail_theme_0220_rollback.theme_assignments AS
            SELECT * FROM integration.theme_assignments;
    END IF;

    IF to_regclass('integration.appearance_settings') IS NOT NULL
       AND to_regclass('urmail_theme_0220_rollback.appearance_settings') IS NULL THEN
        CREATE TABLE urmail_theme_0220_rollback.appearance_settings AS
            SELECT id, scope, domain_id, theme_id, draft_theme_id,
                   user_choice_enabled, user_choice_theme_ids
            FROM integration.appearance_settings;
    END IF;

    IF to_regclass('integration.theme_options') IS NOT NULL
       AND to_regclass('urmail_theme_0220_rollback.theme_options') IS NULL THEN
        CREATE TABLE urmail_theme_0220_rollback.theme_options AS
            SELECT * FROM integration.theme_options
            WHERE theme_id <> 'builtin-default';
    END IF;
END
$snapshot$;

-- 2. Normalize appearance_settings while preserving identity, identity_draft,
--    and all per-domain rows.
UPDATE integration.appearance_settings
SET theme_id = 'builtin-default',
    draft_theme_id = CASE
        WHEN draft_theme_id IS NOT NULL THEN 'builtin-default'
        ELSE NULL
    END,
    user_choice_enabled = false,
    user_choice_theme_ids = '{}'::text[],
    updated_at = now()
WHERE theme_id <> 'builtin-default'
   OR (draft_theme_id IS NOT NULL AND draft_theme_id <> 'builtin-default')
   OR user_choice_enabled IS DISTINCT FROM false
   OR cardinality(user_choice_theme_ids) > 0;

-- 3. Remove non-builtin theme_options rows and detach the FK to integration.themes
--    so builtin-default options survive dropping integration.themes.
DELETE FROM integration.theme_options
WHERE theme_id <> 'builtin-default';

ALTER TABLE integration.theme_options
    DROP CONSTRAINT IF EXISTS theme_options_theme_id_fkey;

-- 4. Drop retired external theme extension tables.
DROP TABLE IF EXISTS integration.theme_assignments;
DROP TABLE IF EXISTS integration.theme_packages;
DROP TABLE IF EXISTS integration.themes;
