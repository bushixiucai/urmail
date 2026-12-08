ALTER TABLE integration.plugins ADD COLUMN IF NOT EXISTS install_source TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE integration.themes ADD COLUMN IF NOT EXISTS install_source TEXT NOT NULL DEFAULT 'unknown';
UPDATE integration.themes SET install_source = 'builtin' WHERE is_builtin = true;
