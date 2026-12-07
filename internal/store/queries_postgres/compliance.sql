-- Archive / legal hold (tenant-scoped).

-- name: GetArchiveEntryLegalHold :one
SELECT legal_hold
FROM archive_entries
WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL;

-- name: ListMailboxesWithLegalHold :many
SELECT DISTINCT mailbox_id
FROM archive_entries
WHERE tenant_id = $1 AND legal_hold = true AND mailbox_id IS NOT NULL AND deleted_at IS NULL;
