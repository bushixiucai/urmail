-- Unify integration.themes.theme_type to the single complete-theme model ('theme').
ALTER TABLE integration.themes
    DROP CONSTRAINT IF EXISTS themes_theme_type_check;

UPDATE integration.themes
SET theme_type = 'theme',
    updated_at = now()
WHERE theme_type IN ('skin', 'app')
   OR theme_type IS DISTINCT FROM 'theme';

ALTER TABLE integration.themes
    ALTER COLUMN theme_type SET DEFAULT 'theme';

ALTER TABLE integration.themes
    ADD CONSTRAINT themes_theme_type_check CHECK (theme_type IN ('theme'));
