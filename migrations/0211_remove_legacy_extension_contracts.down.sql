-- 0211_remove_legacy_extension_contracts.down.sql
--
-- Restores the constraints 0211 relaxed on integration.themes.theme_type (always
-- 'theme', the only value 0203 allowed). The column itself is never dropped by the up
-- migration, so it is still present here. The approved_host_capabilities backfill
-- cannot be reverted: the backfilled values are identical to what the removed
-- read-side fallback computed.

-- Rows written while the constraint was relaxed (NULL or any other value) are
-- normalised first so the restored NOT NULL / CHECK can be applied.
UPDATE integration.themes
SET theme_type = 'theme'
WHERE theme_type IS DISTINCT FROM 'theme';

ALTER TABLE integration.themes
    ALTER COLUMN theme_type SET DEFAULT 'theme';

ALTER TABLE integration.themes
    ALTER COLUMN theme_type SET NOT NULL;

ALTER TABLE integration.themes
    DROP CONSTRAINT IF EXISTS themes_theme_type_check;

ALTER TABLE integration.themes
    ADD CONSTRAINT themes_theme_type_check CHECK (theme_type IN ('theme'));
