-- 0210_normalize_builtin_default_theme_id.down.sql
--
-- Intentionally a no-op. The up migration only rewrote residual rows that
-- should never have contained the legacy id 'builtin-vellum' (it was already
-- retired by 0208). Re-introducing the legacy id would put the data back into
-- an inconsistent state that the application no longer writes, and the
-- original per-row values cannot be recovered. Reverting to the pre-rename
-- naming is the job of 0208's down migration.
SELECT 1;
