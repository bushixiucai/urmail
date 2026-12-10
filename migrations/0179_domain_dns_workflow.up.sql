-- Domain management, platform DNS credentials vault, auto-verify on provider bind,
-- unified lifecycle & live DNS health tracking.

CREATE TABLE platform_dns_credentials (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL REFERENCES tenants(id),
    name text NOT NULL,
    provider text NOT NULL CHECK (provider IN ('cloudflare', 'aliyun', 'dnspod', 'tencent')),
    encrypted_secret text NOT NULL CHECK (encrypted_secret LIKE 'enc:v1:%'),
    enabled boolean NOT NULL DEFAULT true,
    verified_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, id),
    UNIQUE (tenant_id, name)
);

ALTER TABLE platform_dns_credentials OWNER TO urmail_platform;
REVOKE ALL ON platform_dns_credentials FROM PUBLIC, urmail_app, urmail_dovecot;
ALTER TABLE platform_dns_credentials ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON platform_dns_credentials
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);
REVOKE ALL ON SEQUENCE platform_dns_credentials_id_seq FROM PUBLIC, urmail_app, urmail_dovecot;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_roundcube') THEN
        REVOKE ALL ON platform_dns_credentials FROM urmail_roundcube;
        REVOKE ALL ON SEQUENCE platform_dns_credentials_id_seq FROM urmail_roundcube;
    END IF;
END
$$;
GRANT SELECT (id, tenant_id, name, provider, enabled, verified_at, created_at, updated_at)
    ON platform_dns_credentials TO urmail_app;

ALTER TABLE dns_credentials
    ADD COLUMN platform_credential_id bigint REFERENCES platform_dns_credentials(id) ON DELETE SET NULL;
GRANT SELECT (platform_credential_id) ON dns_credentials TO urmail_app;

ALTER TABLE domains
    ADD COLUMN dns_setup_mode text NOT NULL DEFAULT 'manual'
        CHECK (dns_setup_mode IN ('provider', 'manual', 'managed')),
    ADD COLUMN dns_health_status text NOT NULL DEFAULT 'unknown'
        CHECK (dns_health_status IN ('unknown', 'healthy', 'warning', 'drifted')),
    ADD COLUMN dns_last_checked_at timestamptz,
    ADD COLUMN dns_health_detail jsonb;

-- Backfill dns_setup_mode for existing domains
UPDATE domains SET dns_setup_mode = 'managed' WHERE mode = 'managed';
UPDATE domains d SET dns_setup_mode = 'provider'
WHERE d.mode = 'delegated'
  AND EXISTS (SELECT 1 FROM dns_credentials c WHERE c.domain_id = d.id AND c.enabled AND c.revoked_at IS NULL);

GRANT UPDATE (dns_setup_mode) ON domains TO urmail_app;

-- Helper: check whether current actor can write domains (RBAC or legacy role) and access domain p_domain.
CREATE OR REPLACE FUNCTION urmail_dns_actor(p_tenant bigint, p_domain bigint) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    uid bigint := nullif(current_setting('urmail.user_id', true), '')::bigint;
    has_perm boolean := false;
    in_scope boolean := false;
BEGIN
    IF p_tenant IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint OR uid IS NULL THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;

    has_perm := public.urmail_admin_has_permission(uid, 'domains:write')
        OR EXISTS (SELECT 1 FROM user_tenant_roles WHERE tenant_id = p_tenant AND user_id = uid AND role IN ('owner', 'admin'));
    IF NOT has_perm THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;

    in_scope := NOT EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = uid AND ap.domain_scope = 'selected')
        OR EXISTS (SELECT 1 FROM identity.admin_domain_scopes ads WHERE ads.user_id = uid AND ads.domain_id = p_domain);
    IF NOT in_scope THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM domains
        WHERE tenant_id = p_tenant AND id = p_domain
          AND status IN ('active', 'disabled')
          AND verified_at IS NOT NULL AND verified_at <= now()
    ) THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;

    RETURN uid;
END $$;
ALTER FUNCTION urmail_dns_actor(bigint, bigint) OWNER TO urmail_platform;
REVOKE ALL ON FUNCTION urmail_dns_actor(bigint, bigint) FROM PUBLIC;

-- Platform-level DNS credential management (requires all-domain scope + domains:write or system:manage).
CREATE FUNCTION urmail_save_platform_dns_credential(
    p_tenant bigint,
    p_name text,
    p_provider text,
    p_secret text
) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    uid bigint := nullif(current_setting('urmail.user_id', true), '')::bigint;
    has_perm boolean := false;
    cid bigint;
BEGIN
    IF p_tenant IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint OR uid IS NULL THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    has_perm := (
        (public.urmail_admin_has_permission(uid, 'domains:write') OR public.urmail_admin_has_permission(uid, 'system:manage'))
        AND NOT EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = uid AND ap.domain_scope = 'selected')
    ) OR EXISTS (SELECT 1 FROM user_tenant_roles WHERE tenant_id = p_tenant AND user_id = uid AND role IN ('owner', 'admin'));
    IF NOT has_perm THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    IF trim(p_name) = '' OR p_secret NOT LIKE 'enc:v1:%' THEN
        RAISE EXCEPTION 'DNS_CREDENTIAL_INVALID' USING ERRCODE = '23514';
    END IF;
    INSERT INTO platform_dns_credentials (tenant_id, name, provider, encrypted_secret)
    VALUES (p_tenant, trim(p_name), p_provider, p_secret)
    ON CONFLICT (tenant_id, name) DO UPDATE
        SET provider = EXCLUDED.provider,
            encrypted_secret = EXCLUDED.encrypted_secret,
            enabled = true,
            verified_at = now(),
            updated_at = now()
    RETURNING id INTO cid;
    RETURN cid;
END $$;
ALTER FUNCTION urmail_save_platform_dns_credential(bigint, text, text, text) OWNER TO urmail_platform;
REVOKE ALL ON FUNCTION urmail_save_platform_dns_credential(bigint, text, text, text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION urmail_save_platform_dns_credential(bigint, text, text, text) TO urmail_app;

CREATE FUNCTION urmail_delete_platform_dns_credential(p_tenant bigint, p_id bigint) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    uid bigint := nullif(current_setting('urmail.user_id', true), '')::bigint;
    has_perm boolean := false;
BEGIN
    IF p_tenant IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint OR uid IS NULL THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    has_perm := (
        (public.urmail_admin_has_permission(uid, 'domains:write') OR public.urmail_admin_has_permission(uid, 'system:manage'))
        AND NOT EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = uid AND ap.domain_scope = 'selected')
    ) OR EXISTS (SELECT 1 FROM user_tenant_roles WHERE tenant_id = p_tenant AND user_id = uid AND role IN ('owner', 'admin'));
    IF NOT has_perm THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    DELETE FROM platform_dns_credentials WHERE tenant_id = p_tenant AND id = p_id;
END $$;
ALTER FUNCTION urmail_delete_platform_dns_credential(bigint, bigint) OWNER TO urmail_platform;
REVOKE ALL ON FUNCTION urmail_delete_platform_dns_credential(bigint, bigint) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION urmail_delete_platform_dns_credential(bigint, bigint) TO urmail_app;

-- Bind domain DNS credential (supports platform credential reuse & auto-verifying pending_dns domains).
CREATE FUNCTION urmail_bind_domain_dns_credential(
    p_tenant bigint,
    p_domain bigint,
    p_provider text,
    p_zone text,
    p_zone_id text,
    p_secret text,
    p_platform_cred_id bigint,
    p_auto_verify boolean
) RETURNS bigint
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    uid bigint := nullif(current_setting('urmail.user_id', true), '')::bigint;
    has_perm boolean := false;
    in_scope boolean := false;
    d_row domains%ROWTYPE;
    resolved_secret text := p_secret;
    resolved_provider text := p_provider;
    cid bigint;
BEGIN
    IF p_tenant IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint OR uid IS NULL THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    has_perm := public.urmail_admin_has_permission(uid, 'domains:write')
        OR EXISTS (SELECT 1 FROM user_tenant_roles WHERE tenant_id = p_tenant AND user_id = uid AND role IN ('owner', 'admin'));
    IF NOT has_perm THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    in_scope := NOT EXISTS (SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = uid AND ap.domain_scope = 'selected')
        OR EXISTS (SELECT 1 FROM identity.admin_domain_scopes ads WHERE ads.user_id = uid AND ads.domain_id = p_domain);
    IF NOT in_scope THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;

    SELECT * INTO d_row FROM domains WHERE tenant_id = p_tenant AND id = p_domain FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'DOMAIN_NOT_FOUND' USING ERRCODE = '23514';
    END IF;
    IF d_row.status = 'disabled' THEN
        RAISE EXCEPTION 'DNS_DOMAIN_DISABLED' USING ERRCODE = '23514';
    END IF;
    IF d_row.status = 'pending_dns' AND NOT p_auto_verify THEN
        RAISE EXCEPTION 'DNS_AUTHORIZATION_REQUIRED' USING ERRCODE = '42501';
    END IF;
    IF p_zone = '' OR p_zone_id = '' OR (d_row.fqdn <> p_zone AND right(d_row.fqdn, length(p_zone) + 1) <> '.' || p_zone) THEN
        RAISE EXCEPTION 'DNS_ZONE_MISMATCH' USING ERRCODE = '23514';
    END IF;

    IF p_platform_cred_id IS NOT NULL THEN
        SELECT provider, encrypted_secret INTO resolved_provider, resolved_secret
        FROM platform_dns_credentials
        WHERE tenant_id = p_tenant AND id = p_platform_cred_id AND enabled;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'DNS_CREDENTIAL_UNAVAILABLE' USING ERRCODE = '23514';
        END IF;
    END IF;

    IF resolved_secret NOT LIKE 'enc:v1:%' THEN
        RAISE EXCEPTION 'DNS_CREDENTIAL_INVALID' USING ERRCODE = '23514';
    END IF;

    IF d_row.status = 'pending_dns' AND p_auto_verify THEN
        UPDATE domains
        SET status = 'active',
            verified_at = COALESCE(verified_at, now()),
            dns_setup_mode = CASE WHEN mode = 'managed' THEN 'managed' ELSE 'provider' END,
            updated_at = now()
        WHERE tenant_id = p_tenant AND id = p_domain;
    ELSIF d_row.mode = 'delegated' THEN
        UPDATE domains
        SET dns_setup_mode = 'provider',
            updated_at = now()
        WHERE tenant_id = p_tenant AND id = p_domain;
    END IF;

    PERFORM pg_advisory_xact_lock(51, hashtext(p_domain::text));
    INSERT INTO dns_credentials (tenant_id, domain_id, provider, zone_name, zone_id, encrypted_secret, platform_credential_id)
    VALUES (p_tenant, p_domain, resolved_provider, p_zone, p_zone_id, resolved_secret, p_platform_cred_id)
    ON CONFLICT (tenant_id, domain_id) DO UPDATE
        SET provider = EXCLUDED.provider,
            zone_name = EXCLUDED.zone_name,
            zone_id = EXCLUDED.zone_id,
            encrypted_secret = EXCLUDED.encrypted_secret,
            platform_credential_id = EXCLUDED.platform_credential_id,
            version = dns_credentials.version + 1,
            enabled = true,
            revoked_at = NULL,
            verified_at = now(),
            updated_at = now()
    RETURNING id INTO cid;

    UPDATE dns_change_plans
    SET status = CASE WHEN status = 'draft' THEN 'canceled' ELSE 'uncertain' END,
        fence = fence + 1,
        lease_owner = NULL,
        lease_until = NULL,
        last_error_code = 'DNS_CREDENTIAL_CHANGED',
        updated_at = now()
    WHERE tenant_id = p_tenant AND domain_id = p_domain AND status IN ('draft', 'confirmed', 'applying', 'rollback_pending');

    RETURN cid;
END $$;
ALTER FUNCTION urmail_bind_domain_dns_credential(bigint, bigint, text, text, text, text, bigint, boolean) OWNER TO urmail_platform;
REVOKE ALL ON FUNCTION urmail_bind_domain_dns_credential(bigint, bigint, text, text, text, text, bigint, boolean) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION urmail_bind_domain_dns_credential(bigint, bigint, text, text, text, text, bigint, boolean) TO urmail_app;

-- Relax mandatory 10-char reason on cancel & onboarding retry so users can one-click cancel/retry.
CREATE OR REPLACE FUNCTION urmail_cancel_dns_plan(p_tenant bigint, p_id uuid, p_reason text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE p dns_change_plans%ROWTYPE;
BEGIN
    SELECT * INTO p FROM dns_change_plans WHERE tenant_id = p_tenant AND id = p_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'DNS_PLAN_NOT_FOUND' USING ERRCODE = '23514'; END IF;
    PERFORM urmail_dns_actor(p_tenant, p.domain_id);
    IF p.status NOT IN ('draft', 'confirmed') THEN RAISE EXCEPTION 'DNS_PLAN_CANCEL_INVALID' USING ERRCODE = '23514'; END IF;
    UPDATE dns_change_plans
    SET status = 'canceled', fence = fence + 1, lease_owner = NULL, lease_until = NULL,
        last_error_code = 'CANCELED_BY_TENANT', updated_at = now()
    WHERE tenant_id = p_tenant AND id = p_id;
END $$;
ALTER FUNCTION urmail_cancel_dns_plan(bigint, uuid, text) OWNER TO urmail_platform;

CREATE OR REPLACE FUNCTION urmail_request_onboarding(p_tenant bigint, p_domain bigint, p_reason text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
BEGIN
    PERFORM urmail_dns_actor(p_tenant, p_domain);
    IF NOT EXISTS (SELECT 1 FROM domains WHERE tenant_id = p_tenant AND id = p_domain AND status = 'active') THEN
        RAISE EXCEPTION 'ONBOARDING_RETRY_INVALID' USING ERRCODE = '23514';
    END IF;
    IF EXISTS (
        SELECT 1 FROM onboarding_tasks
        WHERE tenant_id = p_tenant AND domain_id = p_domain AND status = 'blocked'
          AND (coalesce(last_error_code, '') || coalesce(last_error, '')) LIKE '%RESTORE_RECONCILIATION_REQUIRED%'
    ) AND NOT EXISTS (
        SELECT 1 FROM dns_change_plans
        WHERE tenant_id = p_tenant AND domain_id = p_domain AND status = 'completed'
          AND updated_at > (SELECT max(updated_at) FROM onboarding_tasks WHERE tenant_id = p_tenant AND domain_id = p_domain AND status = 'blocked')
    ) THEN
        RAISE EXCEPTION 'RESTORE_DNS_RECONCILIATION_REQUIRED' USING ERRCODE = '23514';
    END IF;
    UPDATE onboarding_tasks
    SET status = 'failed', fence = fence + 1, leased_until = NULL, leased_by = NULL,
        last_error_code = 'SUPERSEDED_BY_EXPLICIT_RETRY', updated_at = now()
    WHERE tenant_id = p_tenant AND domain_id = p_domain AND status IN ('pending', 'running', 'failed', 'blocked');
    INSERT INTO onboarding_tasks (tenant_id, domain_id, status, step, max_attempts)
    VALUES (p_tenant, p_domain, 'pending', 'bootstrap_config', 12);
    UPDATE domains SET provisioning_state = 'pending' WHERE tenant_id = p_tenant AND id = p_domain;
END $$;
ALTER FUNCTION urmail_request_onboarding(bigint, bigint, text) OWNER TO urmail_platform;
