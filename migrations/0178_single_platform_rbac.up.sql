-- Single-platform multi-admin RBAC & domain scoping.
CREATE TABLE IF NOT EXISTS identity.admin_profiles (
    user_id BIGINT PRIMARY KEY REFERENCES public.users(id) ON DELETE CASCADE,
    role_preset TEXT NOT NULL DEFAULT 'custom'
        CHECK (role_preset IN ('super_admin', 'mail_admin', 'ops_admin', 'security_auditor', 'marketing_admin', 'custom')),
    is_super_admin BOOLEAN NOT NULL DEFAULT false,
    permissions TEXT[] NOT NULL DEFAULT '{}'::text[],
    domain_scope TEXT NOT NULL DEFAULT 'all'
        CHECK (domain_scope IN ('all', 'selected')),
    created_by BIGINT REFERENCES public.users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS identity.admin_domain_scopes (
    user_id BIGINT NOT NULL REFERENCES identity.admin_profiles(user_id) ON DELETE CASCADE,
    domain_id BIGINT NOT NULL REFERENCES public.domains(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, domain_id)
);

CREATE INDEX IF NOT EXISTS idx_admin_domain_scopes_domain ON identity.admin_domain_scopes (domain_id);

-- Grant runtime permissions to platform, app, and identity service roles.
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app', 'urmail_svc_identity', 'urmail_identity']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA identity TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON identity.admin_profiles, identity.admin_domain_scopes TO %I', role_name);
        END IF;
    END LOOP;
END
$$;

-- Backfill existing platform_admins as super_admin, and ensure they own the primary active tenant.
INSERT INTO identity.admin_profiles (user_id, role_preset, is_super_admin, permissions, domain_scope)
SELECT pa.user_id, 'super_admin', true, '{}'::text[], 'all'
FROM public.platform_admins pa
JOIN public.users u ON u.id = pa.user_id
ON CONFLICT (user_id) DO UPDATE
SET role_preset = 'super_admin',
    is_super_admin = true,
    domain_scope = 'all',
    updated_at = now();

INSERT INTO public.user_tenant_roles (user_id, tenant_id, role)
SELECT pa.user_id, t.id, 'owner'
FROM public.platform_admins pa
CROSS JOIN LATERAL (
    SELECT id FROM public.tenants WHERE status = 'active' ORDER BY id ASC LIMIT 1
) t
ON CONFLICT (user_id, tenant_id) DO UPDATE SET role = 'owner';

-- Backfill any remaining active owner/admin tenant roles as mail_admin.
INSERT INTO identity.admin_profiles (user_id, role_preset, is_super_admin, permissions, domain_scope)
SELECT DISTINCT utr.user_id,
       'mail_admin',
       false,
       ARRAY[
           'domains:read', 'domains:write',
           'mailboxes:read', 'mailboxes:write',
           'aliases:read', 'aliases:write',
           'delivery:read',
           'notifications:read'
       ]::text[],
       'all'
FROM public.user_tenant_roles utr
JOIN public.users u ON u.id = utr.user_id
WHERE u.status = 'active'
  AND utr.role IN ('owner', 'admin')
  AND NOT EXISTS (
      SELECT 1 FROM identity.admin_profiles ap WHERE ap.user_id = utr.user_id
  )
ON CONFLICT (user_id) DO NOTHING;

-- Helper used by archive/retention triggers to authorize granular admin permissions.
CREATE OR REPLACE FUNCTION public.urmail_admin_has_permission(p_user bigint, p_perm text)
RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public, identity AS $$
    SELECT EXISTS (
        SELECT 1
        FROM public.users u
        JOIN identity.admin_profiles ap ON ap.user_id = u.id
        WHERE u.id = p_user
          AND u.status = 'active'
          AND (ap.is_super_admin OR p_perm = ANY(ap.permissions))
    );
$$;

ALTER FUNCTION public.urmail_admin_has_permission(bigint, text) OWNER TO urmail_platform;
REVOKE ALL ON FUNCTION public.urmail_admin_has_permission(bigint, text) FROM PUBLIC;
DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_platform', 'urmail_app']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT EXECUTE ON FUNCTION public.urmail_admin_has_permission(bigint, text) TO %I', role_name);
        END IF;
    END LOOP;
END
$$;

-- Update retention & archive case DB triggers so admins with archive:manage / archive:content
-- can operate directly without temporary compliance_grants (Decision 4.C).
CREATE OR REPLACE FUNCTION public.urmail_retention_authorized(p_tenant bigint, p_actor bigint, p_grant bigint)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    selected bigint;
BEGIN
    IF current_setting('role', true) NOT IN ('urmail_platform', 'urmail_migrate')
       AND p_tenant IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint THEN
        RETURN false;
    END IF;
    IF public.urmail_admin_has_permission(p_actor, 'archive:manage') THEN
        RETURN true;
    END IF;
    IF p_grant IS NULL THEN
        RETURN false;
    END IF;
    SELECT g.id INTO selected
    FROM compliance_grants g
    JOIN user_tenant_roles r ON r.tenant_id = g.tenant_id AND r.user_id = g.user_id
    WHERE g.tenant_id = p_tenant
      AND g.id = p_grant
      AND g.user_id = p_actor
      AND g.scope = 'retention_manage'
      AND NOT g.revoked
      AND g.owner_confirmed_at IS NOT NULL
      AND g.owner_confirmed_at <= statement_timestamp()
      AND g.granted_by IS NOT NULL
      AND length(btrim(g.reason)) > 0
      AND g.expires_at > statement_timestamp()
      AND r.role IN ('owner', 'admin')
    FOR SHARE OF g, r;
    RETURN selected IS NOT NULL;
END
$$;

CREATE OR REPLACE FUNCTION public.urmail_retention_management_guard()
RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    actor bigint;
    tid bigint;
    grant_id bigint;
    has_direct_perm boolean;
BEGIN
    actor := nullif(current_setting('urmail.user_id', true), '')::bigint;
    tid := CASE WHEN TG_OP = 'DELETE' THEN OLD.tenant_id ELSE NEW.tenant_id END;
    IF current_setting('role', true) IN ('urmail_platform', 'urmail_migrate') THEN
        IF TG_TABLE_NAME = 'retention_policies' THEN
            IF TG_OP <> 'DELETE' THEN
                IF NEW.active AND NOT urmail_retention_authorized(tid, NEW.created_by, NEW.authorization_grant_id) THEN
                    RAISE EXCEPTION 'RETENTION_MANAGE_REQUIRED' USING ERRCODE = '42501';
                END IF;
            END IF;
            RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
        END IF;
        IF TG_OP = 'DELETE' THEN
            RETURN OLD;
        END IF;
        actor := NEW.created_by;
    ELSIF tid IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint THEN
        RAISE EXCEPTION 'RETENTION_MANAGE_REQUIRED' USING ERRCODE = '42501';
    END IF;

    has_direct_perm := public.urmail_admin_has_permission(actor, 'archive:manage');
    IF NOT has_direct_perm AND NOT EXISTS (
        SELECT 1 FROM user_tenant_roles WHERE tenant_id = tid AND user_id = actor AND role IN ('owner', 'admin')
    ) THEN
        RAISE EXCEPTION 'RETENTION_MANAGE_REQUIRED' USING ERRCODE = '42501';
    END IF;

    IF TG_TABLE_NAME = 'retention_policies' AND TG_OP = 'UPDATE' THEN
        IF NOT NEW.active
           AND (NEW.tenant_id, NEW.retention_days, NEW.action, NEW.created_by, NEW.confirmed_preview, NEW.authorization_grant_id)
               IS NOT DISTINCT FROM
               (OLD.tenant_id, OLD.retention_days, OLD.action, OLD.created_by, OLD.confirmed_preview, OLD.authorization_grant_id) THEN
            RETURN NEW;
        END IF;
    END IF;

    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'RETENTION_POLICY_IMMUTABLE' USING ERRCODE = '42501';
    END IF;
    IF NEW.created_by IS DISTINCT FROM actor THEN
        RAISE EXCEPTION 'RETENTION_MANAGE_REQUIRED' USING ERRCODE = '42501';
    END IF;

    IF TG_TABLE_NAME = 'retention_policies' OR TG_OP = 'UPDATE' THEN
        grant_id := NEW.authorization_grant_id;
    ELSE
        SELECT id INTO grant_id
        FROM compliance_grants
        WHERE tenant_id = tid
          AND user_id = actor
          AND scope = 'retention_manage'
          AND NOT revoked
          AND owner_confirmed_at IS NOT NULL
          AND expires_at > statement_timestamp()
        ORDER BY id DESC LIMIT 1;
    END IF;

    IF NOT urmail_retention_authorized(tid, actor, grant_id) THEN
        RAISE EXCEPTION 'RETENTION_MANAGE_REQUIRED' USING ERRCODE = '42501';
    END IF;

    IF TG_TABLE_NAME = 'retention_previews' THEN
        IF TG_OP = 'INSERT' THEN
            NEW.authorization_grant_id := grant_id;
            NEW.created_at := statement_timestamp();
            NEW.expires_at := statement_timestamp() + interval '15 minutes';
            NEW.confirmed_at := NULL;
            SELECT count(*), md5(coalesce(string_agg(id::text, ',' ORDER BY id), ''))
            INTO NEW.candidate_count, NEW.candidate_digest
            FROM archive_entries
            WHERE tenant_id = tid
              AND NOT legal_hold
              AND deleted_at IS NULL
              AND received_at < NEW.created_at - make_interval(days => NEW.retention_days);
        ELSIF (NEW.id, NEW.tenant_id, NEW.retention_days, NEW.candidate_count, NEW.candidate_digest, NEW.created_by, NEW.created_at, NEW.expires_at, NEW.authorization_grant_id)
              IS DISTINCT FROM
              (OLD.id, OLD.tenant_id, OLD.retention_days, OLD.candidate_count, OLD.candidate_digest, OLD.created_by, OLD.created_at, OLD.expires_at, OLD.authorization_grant_id)
              OR OLD.confirmed_at IS NOT NULL
              OR NEW.confirmed_at IS NULL
              OR OLD.expires_at <= statement_timestamp() THEN
            RAISE EXCEPTION 'RETENTION_PREVIEW_STALE' USING ERRCODE = '23514';
        ELSE
            NEW.confirmed_at := statement_timestamp();
        END IF;
    END IF;
    RETURN NEW;
END
$$;

CREATE OR REPLACE FUNCTION public.urmail_retention_confirmation_guard()
RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
BEGIN
    IF NEW.active AND NOT EXISTS (
        SELECT 1
        FROM retention_previews p
        WHERE p.id = NEW.confirmed_preview
          AND p.tenant_id = NEW.tenant_id
          AND p.retention_days = NEW.retention_days
          AND p.created_by = NEW.created_by
          AND p.authorization_grant_id IS NOT DISTINCT FROM NEW.authorization_grant_id
          AND p.confirmed_at IS NOT NULL
          AND p.expires_at > statement_timestamp()
    ) THEN
        RAISE EXCEPTION 'RETENTION_PREVIEW_REQUIRED' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END
$$;

CREATE OR REPLACE FUNCTION public.urmail_archive_case_grant(t bigint, u bigint, s text)
RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public AS $$
    SELECT t = nullif(current_setting('urmail.tenant_id', true), '')::bigint
       AND (
           public.urmail_admin_has_permission(u, 'archive:content')
           OR EXISTS (
               SELECT 1
               FROM compliance_grants g
               JOIN user_tenant_roles r ON r.tenant_id = g.tenant_id AND r.user_id = g.user_id
               WHERE g.tenant_id = t
                 AND g.user_id = u
                 AND g.scope = s
                 AND NOT g.revoked
                 AND g.expires_at > statement_timestamp()
                 AND g.owner_confirmed_at IS NOT NULL
                 AND g.granted_by IS NOT NULL
                 AND g.granted_by <> u
                 AND length(btrim(g.reason)) > 0
                 AND r.role IN ('owner', 'admin')
           )
       );
$$;
