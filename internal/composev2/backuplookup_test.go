package composev2

// By-ID backup state lookup tests over a REAL in-memory SQLite ledger
// (modernc.org/sqlite, same driver family as production bookkeeping).

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func newBackupLedgerFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	schema := `
CREATE TABLE backup_runs (
  id INTEGER PRIMARY KEY,
  run_uid TEXT,
  state TEXT,
  offsite_state TEXT
);
INSERT INTO backup_runs (id, run_uid, state, offsite_state) VALUES
  (1, 'run-1', 'success', 'uploaded'),
  (2, 'run-2', 'success', 'pending_local_only'),
  (3, 'run-3', 'failed', 'uploaded');
`
	if _, err := db.ExecContext(t.Context(), schema); err != nil {
		t.Fatalf("fixture schema: %v", err)
	}
	return db
}

func TestSQLBackupLookupStates(t *testing.T) {
	ledger := newBackupLedgerFixture(t)
	lookup := SQLBackupLookup(ledger)
	ctx := context.Background()

	state, offsite, err := lookup(ctx, 1)
	if err != nil || state != "success" || offsite != "uploaded" {
		t.Fatalf("run 1 lookup state=%q offsite=%q err=%v", state, offsite, err)
	}
	state, offsite, err = lookup(ctx, 2)
	if err != nil || state != "success" || offsite != "pending_local_only" {
		t.Fatalf("run 2 lookup state=%q offsite=%q err=%v", state, offsite, err)
	}

	// Unknown id → error (fail-closed), never a silent success.
	if _, _, err := lookup(ctx, 999); err == nil || !strings.Contains(err.Error(), "no such row") {
		t.Fatalf("unknown id err=%v want no-such-row failure", err)
	}

	// NULL column → error.
	if _, err := ledger.ExecContext(t.Context(), "INSERT INTO backup_runs (id, state, offsite_state) VALUES (4, 'success', NULL)"); err != nil {
		t.Fatalf("insert null row: %v", err)
	}
	if _, _, err := lookup(ctx, 4); err == nil {
		t.Fatal("NULL offsite_state must be an error")
	}
}

func TestSQLBackupLookupIsReadOnlyShape(t *testing.T) {
	// The adapter only SELECTs; assert the query shape by inspection of
	// behavior: repeated lookups return identical results and no table
	// mutation happens.
	ledger := newBackupLedgerFixture(t)
	lookup := SQLBackupLookup(ledger)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		state, _, err := lookup(ctx, 3)
		if err != nil || state != "failed" {
			t.Fatalf("round %d lookup state=%q err=%v", i, state, err)
		}
	}
	var count int
	if err := ledger.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM backup_runs").Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 3 {
		t.Fatalf("row count=%d want 3 (lookup must not mutate)", count)
	}
}
