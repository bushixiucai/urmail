-- M5 (2.12.0)：多辐射预留（Q2=A：只预留，不开放；设计 §4.9）。
ALTER TABLE workspace.dav_sources
    ADD COLUMN topology text NOT NULL DEFAULT 'dedicated'
        CONSTRAINT dav_sources_topology_check CHECK (topology IN ('dedicated', 'shared'));
-- GA 只允许 dedicated：2.12.x 放开多辐射 = 删除下面这条 CHECK（不需要重写表或索引）。
ALTER TABLE workspace.dav_sources ADD CONSTRAINT dav_sources_topology_ga CHECK (topology = 'dedicated');

-- 唯一索引改为部分唯一：shared 链路之间可共享同一 collection_id。
-- 0216 原定义为 CREATE UNIQUE INDEX dav_sources_collection ON workspace.dav_sources (kind, collection_id) WHERE collection_id IS NOT NULL，
-- down 须原样恢复。
DROP INDEX workspace.dav_sources_collection;
CREATE UNIQUE INDEX dav_sources_collection ON workspace.dav_sources (kind, collection_id)
    WHERE collection_id IS NOT NULL AND topology = 'dedicated';
-- 捕获触发器（revoked_at IS NULL）与放行触发器（不过滤吊销）按集合查链路使用的索引。
CREATE INDEX dav_sources_hub ON workspace.dav_sources (kind, collection_id) WHERE revoked_at IS NULL;
CREATE INDEX dav_sources_collection_lookup ON workspace.dav_sources (kind, collection_id)
    WHERE collection_id IS NOT NULL;

ALTER TABLE workspace.dav_source_items
    ADD COLUMN origin_source_id bigint;
COMMENT ON COLUMN workspace.dav_source_items.origin_source_id IS
    'Link that wrote this local item (multi-spoke reservation: never replayed to its producer). GA: NULL or the item''s own source_id.';
