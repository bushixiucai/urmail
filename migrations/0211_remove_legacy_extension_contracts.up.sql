-- 0211_remove_legacy_extension_contracts.up.sql
--
-- Phase 1 of a two-phase removal of the old plugin/theme contracts (decision D-10).
-- This migration is deliberately rollback/rolling-deploy safe: it does NOT drop any
-- column or rewrite any stored manifest, so the previous binary (which still selects
-- integration.themes.theme_type and still reads stored theme manifests) keeps working
-- against the migrated schema.
--
--   * integration.plugins.approved_host_capabilities used to be completed at read
--     time from the manifest for operator-approved plugins whose column was empty
--     (legacy rows written before 0189). The read-side fallback is gone, so the
--     stored approval is materialised here with the value the fallback produced for
--     Plugin Manifest v4 rows (the manifest's host_capabilities, de-duplicated, in
--     declaration order). Without this backfill the live permission snapshot of such a
--     plugin would be empty and its next upgrade would be mistaken for a permission
--     expansion. The backfill does NOT look at manifest.schema_version: any
--     operator-approved plugin with an empty approved_host_capabilities and a non-empty
--     manifest host_capabilities array is filled, so rows with a v3 (or other legacy)
--     manifest are backfilled too. That is harmless: such rows are marked
--     disabled_incompatible by the boot reconciler and never activate their
--     capabilities until the operator upgrades the package and re-approves.
--   * integration.themes.theme_type (skin/app/theme) no longer carries meaning: every
--     theme is a complete Theme Manifest v2 theme and the application neither reads nor
--     writes the column. It is relaxed here (nullable, DEFAULT 'theme', no CHECK) so
--     new inserts that omit it succeed, while every existing row keeps its value.
--     The default is 'theme' (the only value 0203 allowed and the value the previous
--     binary normalises every legacy type to), not the pre-0203 'skin'.
--   * The theme_type key inside stored theme manifests (integration.themes.manifest,
--     integration.theme_packages.manifest) is intentionally left in place: the previous
--     binary may still read it and the new code decodes manifests leniently, ignoring
--     it.
--
-- FOLLOW-UP (next release, migration 0213 or later (0212 is taken by catalog_index_ratchet)): DROP COLUMN
-- integration.themes.theme_type once no deployed binary selects it any more, and strip
-- the dead theme_type key from stored manifests at that point.
--
-- Permission snapshots themselves are never persisted (they are derived from
-- approved_* columns and manifests on demand), so no snapshot rewrite is needed.
-- approved_backend_hooks is intentionally NOT backfilled: backend hooks have always
-- required an explicit approval and an empty column means "nothing approved".
--
-- Rows whose manifest is not schema_version 4 (plugins) or 2 (themes) are not
-- specially handled: the boot reconciler marks them disabled_incompatible with a
-- manifest_schema failed contract and the operator must upgrade the package.

-- 1. Backfill approved host capabilities from the stored manifest.
UPDATE integration.plugins
SET approved_host_capabilities = ARRAY(
        SELECT x.cap
        FROM (
            SELECT t.cap, min(t.ord) AS first_ord
            FROM jsonb_array_elements_text(integration.plugins.manifest -> 'host_capabilities')
                 WITH ORDINALITY AS t(cap, ord)
            GROUP BY t.cap
        ) AS x
        ORDER BY x.first_ord
    )
WHERE approved_by_operator
  AND COALESCE(cardinality(approved_host_capabilities), 0) = 0
  AND CASE WHEN jsonb_typeof(manifest -> 'host_capabilities') = 'array'
           THEN jsonb_array_length(manifest -> 'host_capabilities')
           ELSE 0
      END > 0;

-- 2. Relax integration.themes.theme_type without dropping it.
ALTER TABLE integration.themes
    DROP CONSTRAINT IF EXISTS themes_theme_type_check;

ALTER TABLE integration.themes
    ALTER COLUMN theme_type DROP NOT NULL;

ALTER TABLE integration.themes
    ALTER COLUMN theme_type SET DEFAULT 'theme';
