-- Revert single-platform multi-admin RBAC tables and archive permission helpers.
CREATE OR REPLACE FUNCTION public.urmail_archive_case_grant(t bigint, u bigint, s text)
RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public AS $$
    SELECT EXISTS (
        SELECT 1
        FROM compliance_grants g
        JOIN user_tenant_roles r ON r.tenant_id = g.tenant_id AND r.user_id = g.user_id
        WHERE t = nullif(current_setting('urmail.tenant_id', true), '')::bigint
          AND g.tenant_id = t
          AND g.user_id = u
          AND g.scope = s
          AND NOT g.revoked
          AND g.expires_at > statement_timestamp()
          AND g.owner_confirmed_at IS NOT NULL
          AND g.granted_by IS NOT NULL
          AND g.granted_by <> u
          AND length(btrim(g.reason)) > 0
          AND r.role IN ('owner', 'admin')
    );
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
          AND p.authorization_grant_id = NEW.authorization_grant_id
          AND p.confirmed_at IS NOT NULL
          AND p.expires_at > statement_timestamp()
    ) THEN
        RAISE EXCEPTION 'RETENTION_PREVIEW_REQUIRED' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END
$$;

CREATE OR REPLACE FUNCTION public.urmail_retention_authorized(p_tenant bigint, p_actor bigint, p_grant bigint)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE selected bigint;
BEGIN
    IF current_setting('role', true) NOT IN ('urmail_platform', 'urmail_migrate')
       AND p_tenant IS DISTINCT FROM nullif(current_setting('urmail.tenant_id', true), '')::bigint THEN
        RETURN false;
    END IF;
    SELECT g.id INTO selected
    FROM compliance_grants g
    JOIN user_tenant_roles r ON r.tenant_id = g.tenant_id AND r.user_id = g.user_id
    WHERE g.tenant_id = p_tenant AND g.id = p_grant AND g.user_id = p_actor AND g.scope = 'retention_manage'
      AND NOT g.revoked AND g.owner_confirmed_at IS NOT NULL AND g.owner_confirmed_at <= statement_timestamp()
      AND g.granted_by IS NOT NULL AND length(btrim(g.reason)) > 0 AND g.expires_at > statement_timestamp()
      AND r.role IN ('owner', 'admin')
    FOR SHARE OF g, r;
    RETURN selected IS NOT NULL;
END
$$;

DROP FUNCTION IF EXISTS public.urmail_admin_has_permission(bigint, text);
DROP TABLE IF EXISTS identity.admin_domain_scopes;
DROP TABLE IF EXISTS identity.admin_profiles;
