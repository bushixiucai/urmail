-- M1-A：集合记录表（含固定类型化槽位列与固定复合索引）、唯一键表、请求幂等账本。
--
-- 物理设计（spike 结论见 docs/urmailcn-collections-spike.md）：
--   * 单一记录表 + 14 个类型化槽位列（4 text / 4 numeric / 4 timestamptz / 2 boolean）。
--     应用声明的 indexes[] 字段在安装时映射到槽位，核心在槽位列上建**固定**的部分索引；
--     全程没有运行时 DDL（不给任何运行角色授予 CREATE / 建索引权限）。
--   * 文本槽位使用 "C" 排序规则：btree 直接支持前缀范围扫描，排序为字节序，结果确定。
--   * 索引均为部分索引：WHERE deleted_at IS NULL，槽位索引再加 slot IS NOT NULL，
--     未使用的槽位几乎不占空间；按槽位字段排序时缺失该字段的记录不出现在结果里（文档已说明）。
--   * data jsonb 是记录的事实源，槽位列只是它在已声明索引字段上的投影，由服务层写入。

CREATE TABLE integration.collection_records (
    tenant_id        bigint      NOT NULL,
    app_id           text        NOT NULL,
    collection       text        NOT NULL,
    id               uuid        NOT NULL DEFAULT gen_random_uuid(),
    owner_mailbox_id bigint      NOT NULL CHECK (owner_mailbox_id > 0),
    visibility       text        NOT NULL CHECK (visibility IN ('owner', 'app', 'scoped')),
    scope_kind       text        CHECK (scope_kind IN ('domain', 'department', 'group')),
    scope_ref        bigint      CHECK (scope_ref > 0),
    data             jsonb       NOT NULL CHECK (jsonb_typeof(data) = 'object'),
    version          integer     NOT NULL DEFAULT 1 CHECK (version >= 1),
    -- 写入该记录时集合的 schema_version（降级检测依据）。
    schema_version   integer     NOT NULL CHECK (schema_version >= 1),
    size_bytes       integer     NOT NULL CHECK (size_bytes >= 0),
    s_t1  text COLLATE "C", s_t2  text COLLATE "C", s_t3  text COLLATE "C", s_t4  text COLLATE "C",
    s_n1  numeric, s_n2  numeric, s_n3  numeric, s_n4  numeric,
    s_ts1 timestamptz, s_ts2 timestamptz, s_ts3 timestamptz, s_ts4 timestamptz,
    s_b1  boolean, s_b2  boolean,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    deleted_at       timestamptz,
    PRIMARY KEY (tenant_id, app_id, collection, id),
    CONSTRAINT collection_records_scope_shape CHECK (
        (visibility = 'scoped') = (scope_kind IS NOT NULL AND scope_ref IS NOT NULL)
        AND (visibility = 'scoped' OR (scope_kind IS NULL AND scope_ref IS NULL))
    )
);

-- 系统字段排序与过滤。
CREATE INDEX collection_records_updated ON integration.collection_records (tenant_id, app_id, collection, updated_at, id) WHERE deleted_at IS NULL;
CREATE INDEX collection_records_created ON integration.collection_records (tenant_id, app_id, collection, created_at, id) WHERE deleted_at IS NULL;
CREATE INDEX collection_records_owner   ON integration.collection_records (tenant_id, app_id, collection, owner_mailbox_id, updated_at, id) WHERE deleted_at IS NULL;
-- 单槽位索引：text / numeric / boolean 槽位以 (槽位, updated_at, id) 为序，
-- 同时支持「槽位 = x 按更新时间排序」与「按槽位排序」。
CREATE INDEX collection_records_t1 ON integration.collection_records (tenant_id, app_id, collection, s_t1, updated_at, id) WHERE deleted_at IS NULL AND s_t1 IS NOT NULL;
CREATE INDEX collection_records_t2 ON integration.collection_records (tenant_id, app_id, collection, s_t2, updated_at, id) WHERE deleted_at IS NULL AND s_t2 IS NOT NULL;
CREATE INDEX collection_records_t3 ON integration.collection_records (tenant_id, app_id, collection, s_t3, updated_at, id) WHERE deleted_at IS NULL AND s_t3 IS NOT NULL;
CREATE INDEX collection_records_t4 ON integration.collection_records (tenant_id, app_id, collection, s_t4, updated_at, id) WHERE deleted_at IS NULL AND s_t4 IS NOT NULL;
CREATE INDEX collection_records_n1 ON integration.collection_records (tenant_id, app_id, collection, s_n1, updated_at, id) WHERE deleted_at IS NULL AND s_n1 IS NOT NULL;
CREATE INDEX collection_records_n2 ON integration.collection_records (tenant_id, app_id, collection, s_n2, updated_at, id) WHERE deleted_at IS NULL AND s_n2 IS NOT NULL;
CREATE INDEX collection_records_n3 ON integration.collection_records (tenant_id, app_id, collection, s_n3, updated_at, id) WHERE deleted_at IS NULL AND s_n3 IS NOT NULL;
CREATE INDEX collection_records_n4 ON integration.collection_records (tenant_id, app_id, collection, s_n4, updated_at, id) WHERE deleted_at IS NULL AND s_n4 IS NOT NULL;
CREATE INDEX collection_records_b1 ON integration.collection_records (tenant_id, app_id, collection, s_b1, updated_at, id) WHERE deleted_at IS NULL AND s_b1 IS NOT NULL;
CREATE INDEX collection_records_b2 ON integration.collection_records (tenant_id, app_id, collection, s_b2, updated_at, id) WHERE deleted_at IS NULL AND s_b2 IS NOT NULL;
-- 时间槽位以 (槽位, id) 为序（时间槽位按自身排序，平局按 id）。
CREATE INDEX collection_records_ts1 ON integration.collection_records (tenant_id, app_id, collection, s_ts1, id) WHERE deleted_at IS NULL AND s_ts1 IS NOT NULL;
CREATE INDEX collection_records_ts2 ON integration.collection_records (tenant_id, app_id, collection, s_ts2, id) WHERE deleted_at IS NULL AND s_ts2 IS NOT NULL;
CREATE INDEX collection_records_ts3 ON integration.collection_records (tenant_id, app_id, collection, s_ts3, id) WHERE deleted_at IS NULL AND s_ts3 IS NOT NULL;
CREATE INDEX collection_records_ts4 ON integration.collection_records (tenant_id, app_id, collection, s_ts4, id) WHERE deleted_at IS NULL AND s_ts4 IS NOT NULL;
-- 配对复合索引：text 槽位 i 与时间槽位 i 配对，服务「按状态过滤并按截止时间排序」。
CREATE INDEX collection_records_t1_ts1 ON integration.collection_records (tenant_id, app_id, collection, s_t1, s_ts1, id) WHERE deleted_at IS NULL AND s_t1 IS NOT NULL AND s_ts1 IS NOT NULL;
CREATE INDEX collection_records_t2_ts2 ON integration.collection_records (tenant_id, app_id, collection, s_t2, s_ts2, id) WHERE deleted_at IS NULL AND s_t2 IS NOT NULL AND s_ts2 IS NOT NULL;
CREATE INDEX collection_records_t3_ts3 ON integration.collection_records (tenant_id, app_id, collection, s_t3, s_ts3, id) WHERE deleted_at IS NULL AND s_t3 IS NOT NULL AND s_ts3 IS NOT NULL;
CREATE INDEX collection_records_t4_ts4 ON integration.collection_records (tenant_id, app_id, collection, s_t4, s_ts4, id) WHERE deleted_at IS NULL AND s_t4 IS NOT NULL AND s_ts4 IS NOT NULL;
-- 生命周期：保留期清理与邮箱删除时的 owner 记录软删除。
CREATE INDEX collection_records_retention ON integration.collection_records (deleted_at) WHERE deleted_at IS NOT NULL;
CREATE INDEX collection_records_owner_lifecycle ON integration.collection_records (tenant_id, owner_mailbox_id) WHERE deleted_at IS NULL AND visibility = 'owner';

-- 唯一索引：槽位索引无法在运行时按集合建唯一约束（无运行时 DDL），改用单独的唯一键表。
-- key_hash = sha256(唯一域 || 字段值)，不存明文；唯一域对 owner 记录包含所有者邮箱、对 scoped 记录
-- 包含范围，因此冲突只会暴露调用方本来就看得到的范围内的记录。
CREATE TABLE integration.collection_unique_keys (
    tenant_id   bigint NOT NULL,
    app_id      text   NOT NULL,
    collection  text   NOT NULL,
    index_name  text   NOT NULL,
    key_hash    bytea  NOT NULL CHECK (length(key_hash) = 32),
    record_id   uuid   NOT NULL,
    PRIMARY KEY (tenant_id, app_id, collection, index_name, key_hash),
    FOREIGN KEY (tenant_id, app_id, collection, record_id)
        REFERENCES integration.collection_records (tenant_id, app_id, collection, id) ON DELETE CASCADE
);
CREATE INDEX collection_unique_keys_record ON integration.collection_unique_keys (tenant_id, app_id, collection, record_id);

-- 写请求幂等账本：同一 (app, mailbox, request_id) 只执行一次；只存摘要与结果引用，不存集合内容。
CREATE TABLE integration.collection_requests (
    tenant_id      bigint      NOT NULL,
    app_id         text        NOT NULL,
    mailbox_id     bigint      NOT NULL,
    request_id     text        NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    op             text        NOT NULL,
    payload_hash   bytea       NOT NULL CHECK (length(payload_hash) = 32),
    collection     text        NOT NULL DEFAULT '',
    record_id      uuid,
    result_version integer,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, app_id, mailbox_id, request_id)
);
CREATE INDEX collection_requests_created ON integration.collection_requests (created_at);

ALTER TABLE integration.collection_records     ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_records     FORCE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_unique_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_unique_keys FORCE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_requests    ENABLE ROW LEVEL SECURITY;
ALTER TABLE integration.collection_requests    FORCE ROW LEVEL SECURITY;

-- 回滚后重升：把 0224 down 留存的记录原样接回。
DO $resume$
BEGIN
    IF to_regnamespace('urmail_collections_rollback') IS NULL
       OR to_regclass('urmail_collections_rollback.collection_records') IS NULL THEN
        RETURN;
    END IF;
    DROP TABLE integration.collection_requests, integration.collection_unique_keys, integration.collection_records;
    ALTER TABLE urmail_collections_rollback.collection_records SET SCHEMA integration;
    ALTER TABLE urmail_collections_rollback.collection_unique_keys SET SCHEMA integration;
    ALTER TABLE urmail_collections_rollback.collection_requests SET SCHEMA integration;
    IF NOT EXISTS (SELECT 1 FROM pg_class c WHERE c.relnamespace = 'urmail_collections_rollback'::regnamespace AND c.relkind = 'r') THEN
        DROP SCHEMA urmail_collections_rollback;
    END IF;
END $resume$;
