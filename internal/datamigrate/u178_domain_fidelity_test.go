package datamigrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

// #178 P1: a legal PG domain row may be pending even with status=active and
// verified_at set (pg guard exempts urmail_migrate / urmail_platform, and the
// onboarding trigger enqueues bootstrap for that state). The migrator must
// copy it verbatim; no post-copy reconciliation may complete it.

type u178FailSource struct{}

func (u178FailSource) Query(context.Context, string, ...any) (Rows, error) {
	return nil, errors.New("injected source failure")
}

func u178Target(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "u178-domains.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitedb.Migrate(ctx, db, os.DirFS("../.."), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate target schema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func u178TriggerNames(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	trigs, err := snapshotTriggers(ctx, &Target{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(trigs))
	for _, tr := range trigs {
		names = append(names, tr.name)
	}
	return names
}

func TestU178LegalDomainStatesSurviveReconciliation(t *testing.T) {
	ctx := context.Background()
	db := u178Target(t)
	target := &Target{DB: db}
	restore, err := suppressTriggers(ctx, target, "domains")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO brands(id,slug,name,status) VALUES(1,'u178','U178','active')`,
		`INSERT INTO tenants(id,brand_id,name,slug,status) VALUES(1,1,'U178','u178','active')`,
		`INSERT INTO domains(id,tenant_id,fqdn,status,verification_token,verified_at,provisioning_state)
		 VALUES(10,1,'pending.example.invalid','active','tok',1793577600000000,'pending'),
		       (11,1,'ready.example.invalid','active','tok',1793577600000000,'ready')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	if err := restore(ctx); err != nil {
		t.Fatalf("restore triggers: %v", err)
	}
	beforeTriggers := u178TriggerNames(t, ctx, db)
	n, err := ReconcileImport(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("per-table reconciliation must be empty, got %d statements", n)
	}
	for _, tc := range []struct {
		id    int64
		state string
	}{
		{10, "pending"},
		{11, "ready"},
	} {
		var state string
		if err := db.QueryRowContext(ctx, "SELECT provisioning_state FROM domains WHERE id=?", tc.id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != tc.state {
			t.Fatalf("domain %d state=%q want %q (legal source state rewritten)", tc.id, state, tc.state)
		}
	}
	afterTriggers := u178TriggerNames(t, ctx, db)
	if fmt.Sprint(beforeTriggers) != fmt.Sprint(afterTriggers) || len(afterTriggers) == 0 {
		t.Fatalf("protection triggers drifted: before=%v after=%v", beforeTriggers, afterTriggers)
	}
}

func TestU178FailedImportDoesNotPublishAndRestoresTriggers(t *testing.T) {
	ctx := context.Background()
	db := u178Target(t)
	target := &Target{DB: db}
	tm, err := LoadTypeMap(absTestPath(t, filepath.Join("..", "..", "migrations_sqlite", "type-map.tsv")))
	if err != nil {
		t.Fatal(err)
	}
	beforeTriggers := u178TriggerNames(t, ctx, db)
	if _, err := Migrate(ctx, u178FailSource{}, target, tm, Config{SkipTables: []string{"schema_migrations"}}); err == nil {
		t.Fatal("failed source must abort import")
	}
	var rows int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM domains").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("failed import published rows=%d err=%v", rows, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM datamigrate_meta").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("failed import published marker rows=%d err=%v", rows, err)
	}
	afterTriggers := u178TriggerNames(t, ctx, db)
	if fmt.Sprint(beforeTriggers) != fmt.Sprint(afterTriggers) || len(afterTriggers) == 0 {
		t.Fatalf("protection triggers not restored after failure: before=%v after=%v", beforeTriggers, afterTriggers)
	}
}
