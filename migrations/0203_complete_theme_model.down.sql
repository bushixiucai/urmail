-- Restore legacy theme_type values ('skin', 'app', 'theme') on rollback.
ALTER TABLE integration.themes
    DROP CONSTRAINT IF EXISTS themes_theme_type_check;

ALTER TABLE integration.themes
    ALTER COLUMN theme_type SET DEFAULT 'skin';

ALTER TABLE integration.themes
    ADD CONSTRAINT themes_theme_type_check CHECK (theme_type IN ('skin', 'app', 'theme'));
