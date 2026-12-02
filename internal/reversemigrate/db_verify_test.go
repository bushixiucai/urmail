package reversemigrate

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bushixiucai/urmail/internal/datamigrate"
	"github.com/jackc/pgx/v5/pgxpool"
)

func seedReversePair(t *testing.T, source *sql.DB, target *pgxpool.Pool, sq, pg string) {
	t.Helper()
	if sq != "" {
		if _, err := source.ExecContext(t.Context(), sq); err != nil {
			t.Fatal(err)
		}
	}
	if pg != "" {
		if _, err := target.Exec(t.Context(), pg); err != nil {
			t.Fatal(err)
		}
	}
}

func reverseMap(table string, columns map[string]string) datamigrate.TypeMap {
	m := map[string]datamigrate.ColumnMap{}
	for col, typ := range columns {
		m[col] = datamigrate.ColumnMap{Table: table, Column: col, PGType: typ, Encoding: datamigrate.EncodingPassthrough}
	}
	return datamigrate.TypeMap{table: m}
}

func TestPG16ReverseMigrationObjectCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, sq, pg, reason string
		mapped               bool
	}{
		{"unmapped source", "CREATE TABLE extra(id integer); INSERT INTO extra VALUES(1)", "", "no mapping", false},
		{"missing target", "CREATE TABLE extra(id integer); INSERT INTO extra VALUES(1)", "", "target table with a primary key", true},
		{"target without key", "CREATE TABLE extra(id integer); INSERT INTO extra VALUES(1)", "CREATE TABLE extra(id bigint)", "target table with a primary key", true},
		{"source-only column", "CREATE TABLE extra(id integer PRIMARY KEY, memo text); INSERT INTO extra VALUES(1,'fixture')", "CREATE TABLE extra(id bigint PRIMARY KEY)", "lacks a mapped target", true},
		{"unknown target table", "", "CREATE TABLE extra(id bigint); INSERT INTO extra VALUES (1)", "no mapping", false},
		{"reserved-looking business name", "CREATE TABLE archive_search_fts_data(id integer); INSERT INTO archive_search_fts_data VALUES(1)", "", "no mapping", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := isolatedReversePair(t)
			seedReversePair(t, source, target, "CREATE TABLE items(id integer PRIMARY KEY); INSERT INTO items VALUES(7)", "CREATE TABLE items(id bigint PRIMARY KEY)")
			seedReversePair(t, source, target, tc.sq, tc.pg)
			tm := reverseMap("items", map[string]string{"id": "bigint"})
			if tc.mapped {
				tm["extra"] = reverseMap("extra", map[string]string{"id": "bigint"})["extra"]
			}
			rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, true)
			if err != nil || rep.ZeroDiff || !strings.Contains(strings.Join(rep.Blockers, " "), tc.reason) {
				t.Fatalf("preview report %+v, error %v", rep, err)
			}
			rep, err = MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
			if err == nil || rep.ZeroDiff || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("apply report %+v, error %v", rep, err)
			}
			var n int
			if err := target.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
				t.Fatalf("partial apply: %d, %v", n, err)
			}
		})
	}
}

func TestPG16ReverseMigrationBooleanKeyAndDerivedObjects(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target, `CREATE TABLE restore_quarantine(singleton INTEGER PRIMARY KEY, payload TEXT);
		INSERT INTO restore_quarantine VALUES (1,'new'); CREATE TABLE empty_business(id INTEGER);
		CREATE TABLE schema_migrations(version INTEGER); INSERT INTO schema_migrations VALUES(8);
		CREATE VIRTUAL TABLE archive_search_fts USING fts5(body); INSERT INTO archive_search_fts VALUES('fixture')`,
		`CREATE TABLE restore_quarantine(singleton boolean PRIMARY KEY,payload text);
		INSERT INTO restore_quarantine VALUES(true,'old'); CREATE TABLE empty_target (id integer);
		CREATE TABLE schema_migrations(version integer); INSERT INTO schema_migrations VALUES(159)`)
	tm := reverseMap("restore_quarantine", map[string]string{"singleton": "boolean", "payload": "text"})
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
	if err != nil || !rep.ZeroDiff || rep.RowsDeleted != 0 || rep.RowsVerified != 1 {
		t.Fatalf("boolean key report %+v, error %v", rep, err)
	}
	var payload string
	if err := target.QueryRow(t.Context(), "SELECT payload FROM restore_quarantine WHERE singleton IS TRUE").Scan(&payload); err != nil || payload != "new" {
		t.Fatalf("readback: %q %v", payload, err)
	}
}

func TestPG16ReverseMigrationValueMismatchRollsBackSequence(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target, `CREATE TABLE items(id integer PRIMARY KEY, value real); INSERT INTO items VALUES(101,1.25)`,
		`CREATE TABLE items(id bigint GENERATED ALWAYS AS IDENTITY (START 7 INCREMENT 5) PRIMARY KEY, value numeric(6,0))`)
	tm := reverseMap("items", map[string]string{"id": "bigint", "value": "numeric"})
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
	if err == nil || !strings.Contains(err.Error(), "stored PostgreSQL row differs") || rep.ZeroDiff || rep.SequencesReset != 1 {
		t.Fatalf("late failure report %+v, error %v", rep, err)
	}
	var last int64
	var called bool
	if err := target.QueryRow(t.Context(), "SELECT last_value,is_called FROM items_id_seq").Scan(&last, &called); err != nil || last != 7 || called {
		t.Fatalf("sequence changed after rollback: last=%d called=%v error=%v", last, called, err)
	}
	var n int
	if err := target.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial apply: %d %v", n, err)
	}
}

func TestPG16ReverseMigrationSequenceProgression(t *testing.T) {
	for _, tc := range []struct {
		name, sequenceSetup, sourceID string
		next                          int64
	}{
		{"ascending", "START 7 INCREMENT 5", "23", 27},
		{"descending", "START -7 INCREMENT -5", "-23", -27},
		{"allocated ahead", "START 7 INCREMENT 5", "2", 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := isolatedReversePair(t)
			seedReversePair(t, source, target, "CREATE TABLE items(id integer PRIMARY KEY); INSERT INTO items VALUES("+tc.sourceID+")", "CREATE TABLE items(id bigint GENERATED ALWAYS AS IDENTITY ("+tc.sequenceSetup+") PRIMARY KEY); SELECT nextval('items_id_seq')")
			rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, reverseMap("items", map[string]string{"id": "bigint"}), nil, false)
			if err != nil || !rep.ZeroDiff {
				t.Fatalf("apply: %+v %v", rep, err)
			}
			var next int64
			if err := target.QueryRow(t.Context(), "SELECT nextval('items_id_seq')").Scan(&next); err != nil || next != tc.next {
				t.Fatalf("next=%d want=%d err=%v", next, tc.next, err)
			}
		})
	}
}

func TestPG16ReverseMigrationDryRunCannotCertifyIncompleteDB(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target, "PRAGMA user_version=8; CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, dirty INTEGER); INSERT INTO schema_migrations VALUES(8,0)", "")
	var seq int
	var name, path string
	if err := source.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(t.TempDir(), "upgrade.hold")
	if err := os.WriteFile(hold, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv("URMAIL_TEST_DATABASE_URL")
	var schema string
	if err := target.QueryRow(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dsn, "://") {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		dsn = u.String()
	} else {
		dsn += " search_path=" + schema
	}
	cfg := Config{DryRun: true, SQLitePath: path, TargetPGURL: dsn, Isolation: IsolationCheckInput{HoldFilePath: hold, ListenersStopped: boolPtr(true), WritersStopped: boolPtr(true), SQLiteWALClean: boolPtr(true), PGActiveWritersZero: boolPtr(true)}}
	check := func(want string) {
		t.Helper()
		rep, err := Run(context.Background(), cfg)
		if err != nil || rep.Reconciliation == nil || rep.Reconciliation.Passed || rep.DB == nil || !strings.Contains(strings.Join(rep.DB.Blockers, " "), want) {
			t.Fatalf("unexpected preview %+v, error %v", rep, err)
		}
	}
	check("no mapped tables")
	seedReversePair(t, source, target, "CREATE TABLE schema8_business(id integer); INSERT INTO schema8_business VALUES (1)", "")
	check("no mapping")
}
