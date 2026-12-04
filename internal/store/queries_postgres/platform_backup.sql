-- Platform backup run history queries (platform role only; backup_runs denies tenant access).

-- name: PlatformListBackupRuns :many
SELECT id, run_uid, state, scope, started_at, finished_at, bytes, duration_ms, error, manifest_name, offsite_uri, offsite_state
FROM backup_runs
ORDER BY started_at DESC, id DESC
LIMIT 25;
