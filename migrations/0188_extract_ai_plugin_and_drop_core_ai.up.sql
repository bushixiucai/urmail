-- Migration 0188: Extract AI capabilities to urmail-ai WASM plugin and drop core AI tables/functions/schema.

-- Switch to urmail_platform (BYPASSRLS) when available so Steps 1-5 can read and
-- update RLS-protected tables during migration without setting urmail.tenant_id.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform')
       AND pg_has_role(current_user, 'urmail_platform', 'MEMBER') THEN
        PERFORM set_config('role', 'urmail_platform', true);
    END IF;
END $$;

-- 1. Migrate legacy platform/enterprise AI config (if any) into integration.plugin_kv
-- for one-time secret decryption and plugin configuration bootstrap.
DO $$
DECLARE
    cfg RECORD;
    use_platform BOOLEAN;
    eff_enabled BOOLEAN;
    eff_provider TEXT;
    eff_endpoint TEXT;
    eff_model TEXT;
    eff_key TEXT;
    eff_local_only BOOLEAN;
    payload JSONB;
BEGIN
    IF to_regclass('public.ai_provider_configs') IS NOT NULL THEN
        SELECT * INTO cfg
        FROM ai_provider_configs
        ORDER BY enabled DESC, (tenant_id = 1) DESC, tenant_id ASC
        LIMIT 1;

        IF FOUND THEN
            use_platform := (cfg.active_service = 'platform') AND (cfg.platform_enabled OR cfg.platform_endpoint <> '');
            IF use_platform THEN
                eff_enabled := cfg.platform_enabled;
                eff_provider := COALESCE(NULLIF(cfg.platform_provider, ''), 'openai');
                eff_endpoint := cfg.platform_endpoint;
                eff_model := cfg.platform_model;
                eff_key := cfg.platform_encrypted_key;
                eff_local_only := false;
            ELSE
                eff_enabled := COALESCE(cfg.enterprise_enabled, cfg.enabled, false);
                eff_provider := COALESCE(NULLIF(cfg.enterprise_provider, ''), NULLIF(cfg.provider, ''), 'openai');
                eff_endpoint := COALESCE(NULLIF(cfg.enterprise_endpoint, ''), cfg.endpoint, '');
                eff_model := COALESCE(NULLIF(cfg.enterprise_model, ''), cfg.model, '');
                eff_key := COALESCE(NULLIF(cfg.enterprise_encrypted_key, ''), cfg.encrypted_key, '');
                eff_local_only := COALESCE(cfg.enterprise_local_only, cfg.local_only, false);
            END IF;

            payload := jsonb_build_object(
                'enabled', eff_enabled,
                'provider', eff_provider,
                'endpoint', eff_endpoint,
                'model', eff_model,
                'encrypted_key', eff_key,
                'allow_private_endpoint', (eff_provider = 'ollama' OR eff_local_only),
                'personal_byok_mode', COALESCE(NULLIF(cfg.personal_mode, ''), 'approved'),
                'approved_byok_endpoints', to_jsonb(COALESCE(cfg.approved_endpoints, '{}'::text[])),
                'daily_token_limit_per_mailbox', COALESCE(cfg.daily_token_limit, 0),
                'daily_call_limit_per_mailbox', COALESCE(cfg.nonplatform_mailbox_call_limit, 0)
            );

            INSERT INTO integration.plugin_kv (plugin_id, key, value, updated_at)
            VALUES ('urmail-ai', '_migration:platform_config', convert_to(payload::text, 'UTF8'), now())
            ON CONFLICT (plugin_id, key) DO NOTHING;
        END IF;
    END IF;
END $$;

-- 2. Migrate per-mailbox AI preferences into integration.plugin_kv and remove 'ai' key from mailbox_settings.
INSERT INTO integration.plugin_kv (plugin_id, key, value, updated_at)
SELECT
    'urmail-ai',
    'user_cfg:' || mailbox_id::text,
    convert_to((preferences->'ai')::text, 'UTF8'),
    now()
FROM mailbox_settings
WHERE preferences ? 'ai'
ON CONFLICT (plugin_id, key) DO NOTHING;

UPDATE mailbox_settings
SET preferences = preferences - 'ai',
    updated_at = now()
WHERE preferences ? 'ai';

-- 3. Migrate unexpired phishing verdicts into integration.plugin_kv (30-day TTL).
DO $$
BEGIN
    IF to_regclass('public.mailbox_ai_phishing_findings') IS NOT NULL THEN
        INSERT INTO integration.plugin_kv (plugin_id, key, value, expires_at, updated_at)
        SELECT
            'urmail-ai',
            'phishing:' || mailbox_id::text || ':' || substr(encode(sha256(convert_to(folder, 'UTF8')), 'hex'), 1, 24) || ':' || uid_validity::text || ':' || uid::text,
            convert_to(result::text, 'UTF8'),
            created_at + interval '30 days',
            now()
        FROM mailbox_ai_phishing_findings
        WHERE created_at > now() - interval '30 days'
        ON CONFLICT (plugin_id, key) DO NOTHING;
    END IF;
END $$;

-- 4. Strip legacy ai:read / ai:manage RBAC permissions and API key scopes.
UPDATE identity.admin_profiles
SET permissions = array_remove(array_remove(permissions, 'ai:read'), 'ai:manage'),
    updated_at = now()
WHERE permissions && ARRAY['ai:read', 'ai:manage']::text[];

UPDATE identity.api_keys
SET scopes = array_remove(array_remove(scopes, 'ai:read'), 'ai:manage')
WHERE scopes && ARRAY['ai:read', 'ai:manage']::text[];

-- 5. Clean up legacy AI operational alerts.
DELETE FROM operational_alerts
WHERE alert_key LIKE 'ai:%' OR alert_key LIKE 'ai_%';

-- 6. Drop legacy AI triggers, functions, tables, and schema.
-- Reset back to the session migration role (urmail_migrate) so it can drop both
-- public objects (via urmail_platform membership) and schema ai (owned by urmail_migrate).
RESET ROLE;

DROP TRIGGER IF EXISTS ai_configuration_consent_guard ON ai_provider_configs;
DROP TRIGGER IF EXISTS nonplatform_ai_quota_guard ON ai_provider_configs;

DO $$
DECLARE
    fn RECORD;
BEGIN
    FOR fn IN
        SELECT oid::regprocedure AS sig
        FROM pg_proc
        WHERE pronamespace = 'public'::regnamespace
          AND proname IN (
              'urmail_configure_tenant_ai',
              'urmail_configure_tenant_ai_governance',
              'urmail_consent_tenant_ai',
              'urmail_ai_cloud_authorized',
              'urmail_ai_configuration_consent_guard',
              'urmail_guard_nonplatform_ai_quota'
          )
    LOOP
        EXECUTE format('DROP FUNCTION IF EXISTS %s CASCADE', fn.sig);
    END LOOP;
END $$;

DROP TABLE IF EXISTS mailbox_ai_phishing_findings CASCADE;
DROP TABLE IF EXISTS mailbox_ai_chunks CASCADE;
DROP TABLE IF EXISTS mailbox_ai_drafts CASCADE;
DROP TABLE IF EXISTS ai_usage_requests CASCADE;
DROP TABLE IF EXISTS ai_provider_configs CASCADE;

DROP SCHEMA IF EXISTS ai CASCADE;
