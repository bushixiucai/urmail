package composev2

// Read-only by-ID backup state lookup (wiring item 4, gap §1 line 4): the
// ReleaseStateMachine.LookupBackup seam needs (backupRunID) → (backupState,
// offsiteState, err). The existing preflightFreshBackup is a freshness-window
// query, not a by-row read; this adapter is the minimal read-only SELECT.
// No writes, no ledger mutation — fail-closed on missing rows.

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/bushixiucai/urmail/internal/db"
)

// BackupStateQuery reads one backup_runs row by its numeric id.
type BackupStateQuery func(ctx context.Context, id int64) (backupState, offsiteState string, err error)

// SQLQuerier is the minimal database/sql surface needed (satisfied by
// *sql.DB and *sql.Tx).
type SQLQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// SQLBackupLookup binds a SQL querier over the backup ledger. Read-only
// SELECT state, offsite_state FROM backup_runs WHERE id=$1; unknown id,
// NULL states or query errors are all errors (never silently "success").
func SQLBackupLookup(q SQLQuerier) BackupStateQuery {
	return func(ctx context.Context, id int64) (string, string, error) {
		var state, offsite sql.NullString
		row := q.QueryRowContext(ctx, "SELECT state, offsite_state FROM backup_runs WHERE id=$1", id)
		if err := row.Scan(&state, &offsite); err != nil {
			if err == sql.ErrNoRows {
				return "", "", fmt.Errorf("backup run %d: no such row (fail-closed)", id)
			}
			return "", "", fmt.Errorf("backup run %d lookup: %w", id, err)
		}
		if !state.Valid || !offsite.Valid {
			return "", "", fmt.Errorf("backup run %d: NULL state/offsite_state (fail-closed)", id)
		}
		return state.String, offsite.String, nil
	}
}

// PoolBackupLookup binds the production db.Pool (both engines; $1
// placeholders are translated for SQLite internally). No-rows and empty
// states are errors — never silently "success".
func PoolBackupLookup(pool *db.Pool) BackupStateQuery {
	return func(ctx context.Context, id int64) (string, string, error) {
		var state, offsite string
		if err := pool.QueryRow(ctx, "SELECT state, offsite_state FROM backup_runs WHERE id=$1", id).Scan(&state, &offsite); err != nil {
			return "", "", fmt.Errorf("backup run %d lookup: %w", id, err)
		}
		if state == "" || offsite == "" {
			return "", "", fmt.Errorf("backup run %d: empty state/offsite_state (fail-closed)", id)
		}
		return state, offsite, nil
	}
}
