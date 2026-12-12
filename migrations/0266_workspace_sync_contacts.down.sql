DROP INDEX IF EXISTS workspace.dav_source_items_remote_uid;
ALTER TABLE workspace.dav_source_items DROP COLUMN IF EXISTS remote_vcard_version;
ALTER TABLE workspace.dav_sources DROP COLUMN IF EXISTS vcard_version;
