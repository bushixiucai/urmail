-- 0212_catalog_index_ratchet.down.sql
-- Drops the persistent catalog index ratchet. The highest accepted sequence is then
-- derived from catalog_sources.cached_index again (the pre-0212 behaviour).

DROP TABLE IF EXISTS integration.catalog_index_ratchet;
