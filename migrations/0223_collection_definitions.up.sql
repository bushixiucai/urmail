-- M1-A：声明式集合 core:collections@1（EX-12 / EX-13 / EX-22）——集合定义与配额用量。
--
-- 集合数据只经 RLS，不暴露插件自有 schema 或 SQL。本迁移只建「定义」与「用量」两张表：
--   * integration.collection_defs   应用清单 collections[] 解析后的快照（槽位映射、schema_version、
--                                   只读 / 退役标记）。只有平台角色可写（安装 / 启用时 reconcile）。
--   * integration.collection_usage  每集合的记录数 / 字节用量与生效配额。成员角色只读，用量由
--                                   0226 的触发器在记录写入的同一事务里原子维护并强制配额。
-- 刻意不对 integration.plugins 建外键：停用保留数据，卸载只在超管 + Step-Up 的显式清除时删数据（EX-22）。

CREATE TABLE integration.collection_defs (
    tenant_id        bigint      NOT NULL,
    app_id           text        NOT NULL CHECK (app_id ~ '^[a-z0-9][a-z0-9._-]{1,63}$'),
    name             text        NOT NULL CHECK (name ~ '^[a-z][a-z0-9_]{0,39}$'),
    schema_version   integer     NOT NULL CHECK (schema_version >= 1),
    -- 规范化后的声明（schema / indexes / visibility / retention / quota），用于模式演进对比。
    declaration      jsonb       NOT NULL,
    -- 字段名 -> 槽位列（s_t1..s_t4 / s_n1..s_n4 / s_ts1..s_ts4 / s_b1..s_b2）。
    slot_map         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    -- 新分配槽位的字段在存量记录回填完成前不可查询。
    pending_fields   text[]      NOT NULL DEFAULT '{}',
    visibility_modes text[]      NOT NULL CHECK (visibility_modes <@ ARRAY['owner','app','scoped']::text[] AND cardinality(visibility_modes) >= 1),
    soft_delete_days integer     NOT NULL DEFAULT 30 CHECK (soft_delete_days BETWEEN 0 AND 3650),
    -- 降级遇到更高 schema_version 的数据时只读（禁止写入）并告警。
    read_only        boolean     NOT NULL DEFAULT false,
    read_only_reason text        NOT NULL DEFAULT '',
    -- 应用新版本不再声明该集合：数据保留，应用不可访问，重新声明后恢复。
    retired          boolean     NOT NULL DEFAULT false,
    app_version      text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, app_id, name)
);

CREATE TABLE integration.collection_usage (
    tenant_id            bigint      NOT NULL,
    app_id               text        NOT NULL,
    collection           text        NOT NULL,
    -- record_count 只计未软删除的记录；byte_count 计全部未清除记录（含保留期内的软删除记录）。
    record_count         bigint      NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    byte_count           bigint      NOT NULL DEFAULT 0 CHECK (byte_count >= 0),
    -- 生效配额：清单声明值，或管理员在控制台调整后的覆盖值（quota_overridden）。
    max_records          bigint      NOT NULL CHECK (max_records >= 1),
    max_bytes            bigint      NOT NULL CHECK (max_bytes >= 1),
    declared_max_records bigint      NOT NULL CHECK (declared_max_records >= 1),
    declared_max_bytes   bigint      NOT NULL CHECK (declared_max_bytes >= 1),
    quota_overridden     boolean     NOT NULL DEFAULT false,
    updated_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, app_id, collection),
    FOREIGN KEY (tenant_id, app_id, collection) REFERENCES integration.collection_defs (tenant_id, app_id, name) ON DELETE CASCADE
);

-- 后续迁移（0225）会在成员可见函数就绪后重建下面两张表的策略；此处先开启并强制 RLS，
-- 在策略创建之前默认拒绝所有非 BYPASSRLS 角色。
ALTER TABLE integration.collection_defs ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_defs FORCE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_usage FORCE ROW LEVEL SECURITY;

-- 升级到本版本之前若曾降级（0223 down 把数据留在回滚 schema），这里原样接回，保证回滚—重升不丢集合数据。
DO $resume$
BEGIN
    IF to_regnamespace('urmail_collections_rollback') IS NULL
       OR to_regclass('urmail_collections_rollback.collection_defs') IS NULL THEN
        RETURN;
    END IF;
    DROP TABLE integration.collection_usage, integration.collection_defs;
    ALTER TABLE urmail_collections_rollback.collection_defs SET SCHEMA integration;
    ALTER TABLE urmail_collections_rollback.collection_usage SET SCHEMA integration;
    -- 记录表（0224）若也曾被留在回滚 schema，会由 0224 接回并清理空 schema。
    IF NOT EXISTS (SELECT 1 FROM pg_class c WHERE c.relnamespace = 'urmail_collections_rollback'::regnamespace AND c.relkind = 'r') THEN
        DROP SCHEMA urmail_collections_rollback;
    END IF;
END $resume$;
