-- 0212_catalog_index_ratchet.up.sql
--
-- Persistent anti-rollback ratchet for signed catalog indexes.
--
-- Until now the highest accepted index sequence was derived from
-- integration.catalog_sources.cached_index, so deleting a source and adding the
-- same URL again (or any cache reset) silently lowered the ratchet and let an
-- attacker replay an older signed index. The ratchet now lives in its own table,
-- keyed by index URL and deliberately WITHOUT a foreign key to catalog_sources, so
-- DeleteSource followed by AddSource of the same URL keeps the highest sequence.
--
--   max_sequence   highest sequence ever accepted for the URL (>= 0)
--   content_digest canonical "sha256:<hex>" digest of the signed raw index that was
--                  accepted at max_sequence; a different index at the same sequence
--                  is rejected. Empty = unknown (backfilled rows): the digest is
--                  adopted on the next sync at that sequence.

CREATE TABLE IF NOT EXISTS integration.catalog_index_ratchet (
    index_url      TEXT PRIMARY KEY,
    max_sequence   BIGINT NOT NULL CHECK (max_sequence >= 0),
    content_digest TEXT NOT NULL DEFAULT '',
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Backfill from indexes that were already accepted. cached_index is JSONB, so the
-- original signed bytes (and therefore their digest) are not recoverable here.
INSERT INTO integration.catalog_index_ratchet (index_url, max_sequence, content_digest)
SELECT index_url, (cached_index ->> 'sequence')::bigint, ''
FROM integration.catalog_sources
WHERE cached_index IS NOT NULL
  AND jsonb_typeof(cached_index) = 'object'
  AND jsonb_typeof(cached_index -> 'sequence') = 'number'
  AND (cached_index ->> 'sequence') ~ '^[0-9]{1,18}$'
  AND (cached_index ->> 'sequence')::bigint > 0
ON CONFLICT (index_url) DO NOTHING;

DO $$
DECLARE
    role_name text;
BEGIN
    FOREACH role_name IN ARRAY ARRAY['urmail_app', 'urmail_platform', 'urmail_svc_integration']
    LOOP
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = role_name) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA integration TO %I', role_name);
            EXECUTE format(
                'GRANT SELECT, INSERT, UPDATE, DELETE ON integration.catalog_index_ratchet TO %I',
                role_name
            );
        END IF;
    END LOOP;
END
$$;
