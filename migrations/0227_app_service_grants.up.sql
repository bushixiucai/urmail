-- 应用服务主体授权范围（应用扩展性设计 EX-11 / EX-31 / EC-06）。
--
-- 应用服务主体不是新的用户身份：它是「应用 + 管理员批准的组织级 scope + 范围」
-- 的受限主体。本表只记录管理员批准的范围（all | domains | departments | groups）
-- 与允许使用的组织级 scope 集合；应用是否仍启用、目标邮箱是否仍在范围内，
-- 由服务层在每次访问前重新检查，不在这里缓存。
CREATE TABLE integration.app_service_grants (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id bigint NOT NULL,
    plugin_id text NOT NULL REFERENCES integration.plugins(id) ON DELETE CASCADE,
    range_kind text NOT NULL CHECK (range_kind IN ('all', 'domains', 'departments', 'groups')),
    domain_ids bigint[] NOT NULL DEFAULT '{}'::bigint[],
    department_ids bigint[] NOT NULL DEFAULT '{}'::bigint[],
    group_ids bigint[] NOT NULL DEFAULT '{}'::bigint[],
    allowed_scopes text[] NOT NULL DEFAULT '{}'::text[],
    approved_by_user_id bigint NOT NULL DEFAULT 0,
    approved_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    -- 范围类型与对应的 ID 列表必须一致；all 不得携带 ID，避免「看似受限实为全量」。
    CONSTRAINT app_service_grants_range_ids CHECK (
        (range_kind = 'all'         AND cardinality(domain_ids) = 0 AND cardinality(department_ids) = 0 AND cardinality(group_ids) = 0)
     OR (range_kind = 'domains'     AND cardinality(domain_ids) > 0 AND cardinality(department_ids) = 0 AND cardinality(group_ids) = 0)
     OR (range_kind = 'departments' AND cardinality(department_ids) > 0 AND cardinality(domain_ids) = 0 AND cardinality(group_ids) = 0)
     OR (range_kind = 'groups'      AND cardinality(group_ids) > 0 AND cardinality(domain_ids) = 0 AND cardinality(department_ids) = 0)
    )
);
CREATE UNIQUE INDEX app_service_grants_active ON integration.app_service_grants (tenant_id, plugin_id)
    WHERE revoked_at IS NULL;

ALTER TABLE integration.app_service_grants ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.app_service_grants FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_scope ON integration.app_service_grants
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint)
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint);

DO $$
DECLARE role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', role_name);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.app_service_grants TO %I', role_name);
            EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE integration.app_service_grants_id_seq TO %I', role_name);
        END IF;
    END LOOP;
END $$;
