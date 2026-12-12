DO $$
BEGIN
    -- GA 下不可能出现 shared 行（CHECK 禁止）；若出现说明已手工放开多辐射，拒绝回退。
    IF EXISTS (SELECT 1 FROM workspace.dav_sources WHERE topology <> 'dedicated') THEN
        RAISE EXCEPTION 'cannot roll back 0267: topology=''shared'' links exist' USING ERRCODE = '55000';
    END IF;
END $$;

ALTER TABLE workspace.dav_source_items DROP COLUMN IF EXISTS origin_source_id;
DROP INDEX IF EXISTS workspace.dav_sources_collection_lookup;
DROP INDEX IF EXISTS workspace.dav_sources_hub;
DROP INDEX IF EXISTS workspace.dav_sources_collection;
CREATE UNIQUE INDEX dav_sources_collection
    ON workspace.dav_sources (kind, collection_id) WHERE collection_id IS NOT NULL;
ALTER TABLE workspace.dav_sources DROP CONSTRAINT IF EXISTS dav_sources_topology_ga;
ALTER TABLE workspace.dav_sources DROP COLUMN IF EXISTS topology;
