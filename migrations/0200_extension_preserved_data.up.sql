CREATE TABLE IF NOT EXISTS integration.plugin_preserved_configs (
  plugin_id TEXT PRIMARY KEY,
  config_encrypted TEXT NOT NULL DEFAULT '',
  domain_scope TEXT NOT NULL DEFAULT 'all',
  domain_ids BIGINT[] NOT NULL DEFAULT '{}',
  saved_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS integration.theme_preserved_options (
  theme_id TEXT PRIMARY KEY,
  options_json JSONB NOT NULL DEFAULT '{}'::jsonb,
  saved_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
