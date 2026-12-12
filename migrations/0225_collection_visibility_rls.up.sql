-- M1-A：集合的可见性谓词（EX-13）与行级安全策略。
--
-- 可见性由数据库自己判定，不信任应用 / 服务层传入的任何「成员集合」：
--   urmail_collection_visible_apps()   当前邮箱（urmail.mailbox_id）可用的应用 ID：
--                                      应用已启用且获准、安装域范围覆盖、AppAccess 启用范围（含拒绝名单）覆盖。
--   urmail_collection_member_scopes()  当前邮箱所属的 (域名 / 部门 / 群组) 范围，供 scoped 记录判定。
-- 两个函数返回「与行无关」的集合，策略以 `IN (SELECT ...)` 引用，PostgreSQL 把它们作为
-- hashed SubPlan 每条语句只算一次（spike 实测 100 万行下翻页仍为毫秒级）。
-- 函数为 SECURITY DEFINER（属主为 BYPASSRLS 的 urmail_platform），因此受限角色即使直接写 SQL，
-- 也只能看到自己邮箱的可见性结果，无法借助函数枚举他人。

CREATE OR REPLACE FUNCTION public.urmail_collection_member_scopes() RETURNS TABLE (kind text, ref bigint)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public AS $$
    SELECT 'domain'::text, m.domain_id
      FROM public.mailboxes m
     WHERE m.tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
       AND m.id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
       AND m.status = 'active' AND m.domain_id IS NOT NULL
    UNION ALL
    SELECT 'department'::text, dm.department_id
      FROM public.mailboxes m
      JOIN identity.department_members dm ON dm.mailbox_id = m.id
      JOIN identity.departments d ON d.id = dm.department_id AND d.tenant_id = m.tenant_id
     WHERE m.tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
       AND m.id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
       AND m.status = 'active'
    UNION ALL
    SELECT 'group'::text, gm.group_id
      FROM public.mailboxes m
      JOIN identity.group_members gm ON gm.mailbox_id = m.id
      JOIN identity.groups g ON g.id = gm.group_id AND g.tenant_id = m.tenant_id
     WHERE m.tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
       AND m.id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
       AND m.status = 'active'
$$;

CREATE OR REPLACE FUNCTION public.urmail_collection_visible_apps() RETURNS SETOF text
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public AS $$
    WITH me AS (
        SELECT m.domain_id,
               ARRAY(SELECT dm.department_id FROM identity.department_members dm
                       JOIN identity.departments d ON d.id = dm.department_id
                      WHERE dm.mailbox_id = m.id AND d.tenant_id = m.tenant_id) AS depts,
               ARRAY(SELECT gm.group_id FROM identity.group_members gm
                       JOIN identity.groups g ON g.id = gm.group_id
                      WHERE gm.mailbox_id = m.id AND g.tenant_id = m.tenant_id) AS grps
          FROM public.mailboxes m
         WHERE m.tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND m.id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
           AND m.status = 'active'
    )
    SELECT p.id
      FROM integration.plugins p, me
     WHERE p.enabled
       AND (p.status = 'running' OR (p.status = 'pending_reapproval' AND p.active_version <> '' AND p.approved_by_operator))
       AND (p.domain_scope = 'all' OR (p.domain_scope = 'selected' AND EXISTS (
              SELECT 1 FROM integration.plugin_domain_scopes ds WHERE ds.plugin_id = p.id AND ds.domain_id = me.domain_id)))
       AND EXISTS (
              SELECT 1 FROM integration.app_access_policies a
               WHERE a.app_kind = 'plugin' AND a.app_id = p.id
                 AND NOT a.deny_all
                 AND NOT (me.domain_id = ANY (a.denied_domain_ids))
                 AND NOT (me.depts && a.denied_department_ids)
                 AND NOT (me.grps && a.denied_group_ids)
                 AND (a.visibility_mode IN ('', 'all')
                      OR (a.visibility_mode IN ('domains', 'custom') AND me.domain_id = ANY (a.domain_ids))
                      OR (a.visibility_mode IN ('departments', 'custom') AND me.depts && a.department_ids)
                      OR (a.visibility_mode IN ('groups', 'custom') AND me.grps && a.group_ids)))
$$;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        ALTER FUNCTION public.urmail_collection_member_scopes() OWNER TO urmail_platform;
        ALTER FUNCTION public.urmail_collection_visible_apps() OWNER TO urmail_platform;
    END IF;
END $$;
REVOKE ALL ON FUNCTION public.urmail_collection_member_scopes() FROM PUBLIC;
REVOKE ALL ON FUNCTION public.urmail_collection_visible_apps() FROM PUBLIC;

-- 行级安全策略（重复执行幂等：回滚重升时表被接回，策略需重建）。
DROP POLICY IF EXISTS collection_defs_member_read ON integration.collection_defs;
CREATE POLICY collection_defs_member_read ON integration.collection_defs FOR SELECT
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND app_id IN (SELECT public.urmail_collection_visible_apps()));

DROP POLICY IF EXISTS collection_usage_member_read ON integration.collection_usage;
CREATE POLICY collection_usage_member_read ON integration.collection_usage FOR SELECT
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND app_id IN (SELECT public.urmail_collection_visible_apps()));

DROP POLICY IF EXISTS collection_records_select ON integration.collection_records;
CREATE POLICY collection_records_select ON integration.collection_records FOR SELECT
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND app_id IN (SELECT public.urmail_collection_visible_apps())
           AND ((visibility = 'owner' AND owner_mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint)
                OR visibility = 'app'
                OR (visibility = 'scoped' AND (scope_kind, scope_ref) IN (SELECT kind, ref FROM public.urmail_collection_member_scopes()))));

-- 新建记录：所有者必须是当前邮箱；scoped 记录的范围必须是当前邮箱自己所属的范围。
DROP POLICY IF EXISTS collection_records_insert ON integration.collection_records;
CREATE POLICY collection_records_insert ON integration.collection_records FOR INSERT
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
                AND owner_mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
                AND app_id IN (SELECT public.urmail_collection_visible_apps())
                AND (visibility IN ('owner', 'app')
                     OR (visibility = 'scoped' AND (scope_kind, scope_ref) IN (SELECT kind, ref FROM public.urmail_collection_member_scopes()))));

-- 更新记录（含软删除）：旧行与新行都必须对当前邮箱可见；owner / 应用 / 集合 / id 不可变由 0226 的触发器保证。
DROP POLICY IF EXISTS collection_records_update ON integration.collection_records;
CREATE POLICY collection_records_update ON integration.collection_records FOR UPDATE
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND app_id IN (SELECT public.urmail_collection_visible_apps())
           AND ((visibility = 'owner' AND owner_mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint)
                OR visibility = 'app'
                OR (visibility = 'scoped' AND (scope_kind, scope_ref) IN (SELECT kind, ref FROM public.urmail_collection_member_scopes()))))
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
                AND app_id IN (SELECT public.urmail_collection_visible_apps())
                AND ((visibility = 'owner' AND owner_mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint)
                     OR visibility = 'app'
                     OR (visibility = 'scoped' AND (scope_kind, scope_ref) IN (SELECT kind, ref FROM public.urmail_collection_member_scopes()))));
-- 成员角色没有 DELETE 策略也没有 DELETE 授权：只有平台角色（保留期清理 / 显式清除）能物理删除。

DROP POLICY IF EXISTS collection_unique_keys_member ON integration.collection_unique_keys;
-- 唯一键只对「能看到对应记录」的成员可见 / 可写：子查询按调用者身份套用 collection_records 的策略。
CREATE POLICY collection_unique_keys_member ON integration.collection_unique_keys
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND app_id IN (SELECT public.urmail_collection_visible_apps())
           AND EXISTS (SELECT 1 FROM integration.collection_records r
                        WHERE r.tenant_id = collection_unique_keys.tenant_id AND r.app_id = collection_unique_keys.app_id
                          AND r.collection = collection_unique_keys.collection AND r.id = collection_unique_keys.record_id))
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
                AND app_id IN (SELECT public.urmail_collection_visible_apps())
                AND EXISTS (SELECT 1 FROM integration.collection_records r
                             WHERE r.tenant_id = collection_unique_keys.tenant_id AND r.app_id = collection_unique_keys.app_id
                               AND r.collection = collection_unique_keys.collection AND r.id = collection_unique_keys.record_id));

DROP POLICY IF EXISTS collection_requests_member ON integration.collection_requests;
CREATE POLICY collection_requests_member ON integration.collection_requests
    USING (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
           AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
           AND app_id IN (SELECT public.urmail_collection_visible_apps()))
    WITH CHECK (tenant_id = nullif(current_setting('urmail.tenant_id', true), '')::bigint
                AND mailbox_id = nullif(current_setting('urmail.mailbox_id', true), '')::bigint
                AND app_id IN (SELECT public.urmail_collection_visible_apps()));

-- 授权：成员路径（urmail_app / urmail_svc_integration）只读定义与用量，读写记录但不能物理删除记录；
-- 平台角色 BYPASSRLS，用于 reconcile、保留期清理与显式清除。
DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_svc_integration'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', grantee);
            EXECUTE format('GRANT SELECT ON integration.collection_defs, integration.collection_usage TO %I', grantee);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE ON integration.collection_records TO %I', grantee);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON integration.collection_unique_keys TO %I', grantee);
            EXECUTE format('GRANT SELECT, INSERT ON integration.collection_requests TO %I', grantee);
            EXECUTE format('GRANT EXECUTE ON FUNCTION public.urmail_collection_member_scopes(), public.urmail_collection_visible_apps() TO %I', grantee);
        END IF;
    END LOOP;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_platform') THEN
        GRANT USAGE ON SCHEMA integration TO urmail_platform;
        GRANT SELECT, INSERT, UPDATE, DELETE ON integration.collection_defs, integration.collection_usage,
            integration.collection_records, integration.collection_unique_keys, integration.collection_requests TO urmail_platform;
        GRANT EXECUTE ON FUNCTION public.urmail_collection_member_scopes(), public.urmail_collection_visible_apps() TO urmail_platform;
    END IF;
END $$;
