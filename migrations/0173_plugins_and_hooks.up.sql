CREATE SCHEMA IF NOT EXISTS integration;

CREATE TABLE integration.plugins (
    id TEXT PRIMARY KEY,
    version TEXT NOT NULL,
    image_digest TEXT NOT NULL,
    manifest JSONB NOT NULL,
    approved_by_operator BOOLEAN NOT NULL DEFAULT false,
    enabled BOOLEAN NOT NULL DEFAULT false,
    installed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE integration.tenant_plugins (
    id BIGSERIAL PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    plugin_id TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    oauth_client_id TEXT NOT NULL,
    config JSONB NOT NULL DEFAULT '{}',
    enabled BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, plugin_id)
);

CREATE INDEX tenant_plugins_tenant_enabled_idx
    ON integration.tenant_plugins (tenant_id, enabled);

ALTER TABLE integration.tenant_plugins ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.tenant_plugins FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_plugins_tenant ON integration.tenant_plugins
    USING (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = NULLIF(current_setting('urmail.tenant_id', true), '')::bigint);

CREATE TABLE integration.plugin_hooks (
    id BIGSERIAL PRIMARY KEY,
    plugin_id TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    stage TEXT NOT NULL CHECK (stage IN ('smtp.inbound', 'smtp.submission')),
    endpoint TEXT NOT NULL,
    timeout_ms INT NOT NULL DEFAULT 3000 CHECK (timeout_ms > 0 AND timeout_ms <= 3000),
    fail_policy TEXT NOT NULL DEFAULT 'fail-open' CHECK (fail_policy IN ('fail-open', 'fail-closed')),
    enabled BOOLEAN NOT NULL DEFAULT true
);

CREATE INDEX plugin_hooks_stage_enabled_idx
    ON integration.plugin_hooks (stage, enabled);

CREATE TABLE integration.plugin_ui_slots (
    id BIGSERIAL PRIMARY KEY,
    plugin_id TEXT NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    slot TEXT NOT NULL CHECK (slot IN ('nav_menu', 'tenant_settings', 'user_settings', 'mail_sidebar', 'toolbar_button')),
    label_key TEXT NOT NULL,
    iframe_url TEXT NOT NULL
);

CREATE INDEX plugin_ui_slots_plugin_idx
    ON integration.plugin_ui_slots (plugin_id);
