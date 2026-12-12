-- 回滚到 2.7.x：集合定义与用量属于业务数据，不直接删除；移入回滚 schema，
-- 重新升级时由 0223 up 原样接回（与 0214 / 0217 的回滚约定一致）。
CREATE SCHEMA IF NOT EXISTS urmail_collections_rollback;
REVOKE ALL ON SCHEMA urmail_collections_rollback FROM PUBLIC;
DO $$
BEGIN
    IF to_regclass('urmail_collections_rollback.collection_defs') IS NOT NULL THEN
        -- 上一次回滚的残留（重升后未接回的极端情形）：以当前数据为准，旧残留丢弃。
        DROP TABLE urmail_collections_rollback.collection_usage;
        DROP TABLE urmail_collections_rollback.collection_defs;
    END IF;
END $$;
ALTER TABLE integration.collection_defs SET SCHEMA urmail_collections_rollback;
ALTER TABLE integration.collection_usage SET SCHEMA urmail_collections_rollback;
