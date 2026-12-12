-- 回滚：撤销授权、删除策略与可见性函数。表与数据由 0224 / 0223 的回滚迁移保留。
DO $$
DECLARE grantee text;
BEGIN
    FOREACH grantee IN ARRAY ARRAY['urmail_app', 'urmail_svc_integration', 'urmail_platform'] LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = grantee) THEN
            EXECUTE format('REVOKE ALL ON integration.collection_defs, integration.collection_usage, integration.collection_records, integration.collection_unique_keys, integration.collection_requests FROM %I', grantee);
        END IF;
    END LOOP;
END $$;
DROP POLICY IF EXISTS collection_requests_member ON integration.collection_requests;
DROP POLICY IF EXISTS collection_unique_keys_member ON integration.collection_unique_keys;
DROP POLICY IF EXISTS collection_records_update ON integration.collection_records;
DROP POLICY IF EXISTS collection_records_insert ON integration.collection_records;
DROP POLICY IF EXISTS collection_records_select ON integration.collection_records;
DROP POLICY IF EXISTS collection_usage_member_read ON integration.collection_usage;
DROP POLICY IF EXISTS collection_defs_member_read ON integration.collection_defs;
DROP FUNCTION IF EXISTS public.urmail_collection_visible_apps();
DROP FUNCTION IF EXISTS public.urmail_collection_member_scopes();
