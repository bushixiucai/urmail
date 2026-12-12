-- 回滚到 2.7.x：集合记录属于业务数据，不直接删除；移入回滚 schema，重新升级时由 0224 up 接回。
CREATE SCHEMA IF NOT EXISTS urmail_collections_rollback;
REVOKE ALL ON SCHEMA urmail_collections_rollback FROM PUBLIC;
DO $$
BEGIN
    IF to_regclass('urmail_collections_rollback.collection_records') IS NOT NULL THEN
        DROP TABLE IF EXISTS urmail_collections_rollback.collection_requests;
        DROP TABLE IF EXISTS urmail_collections_rollback.collection_unique_keys;
        DROP TABLE urmail_collections_rollback.collection_records;
    END IF;
END $$;
ALTER TABLE integration.collection_records SET SCHEMA urmail_collections_rollback;
ALTER TABLE integration.collection_unique_keys SET SCHEMA urmail_collections_rollback;
ALTER TABLE integration.collection_requests SET SCHEMA urmail_collections_rollback;
