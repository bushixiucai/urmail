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
		var currentUser string
		if err := target.QueryRow(t.Context(), "SELECT current_user").Scan(&currentUser); err != nil {
			t.Fatal(err)
		}
		if currentUser == "urmail_migrate" {
			tx, err := target.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE urmail_platform"); err == nil {
				_, err = tx.Exec(t.Context(), pg)
			}
			if err != nil {
				_ = tx.Rollback(t.Context())
				t.Fatal(err)
			}
			if err := tx.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
		} else if _, err := target.Exec(t.Context(), pg); err != nil {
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

func TestPG16ReverseMigrationJSONArrayNullElements(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target,
		`CREATE TABLE items(id INTEGER PRIMARY KEY, labels TEXT NOT NULL); INSERT INTO items VALUES(1,'["read",null,"write"]')`,
		`CREATE TABLE items(id bigint PRIMARY KEY, labels text[])`)
	tm := datamigrate.TypeMap{"items": {
		"id":     {Table: "items", Column: "id", PGType: "bigint", Encoding: datamigrate.EncodingPassthrough},
		"labels": {Table: "items", Column: "labels", PGType: "text[]", Encoding: datamigrate.EncodingJSONArray},
	}}
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
	if err != nil || !rep.ZeroDiff {
		t.Fatalf("migration report %+v, error %v", rep, err)
	}
	var first, third string
	var nullElement bool
	if err := target.QueryRow(t.Context(), `SELECT labels[1], labels[2] IS NULL, labels[3] FROM items WHERE id=1`).Scan(&first, &nullElement, &third); err != nil {
		t.Fatal(err)
	}
	if first != "read" || !nullElement || third != "write" {
		t.Fatalf("stored text[] = [%q, NULL=%v, %q]", first, nullElement, third)
	}
}

func TestPG16ReverseMigrationTriggerModesPreserved(t *testing.T) {
	source, target := isolatedReversePair(t)
	seedReversePair(t, source, target,
		"CREATE TABLE items(id INTEGER PRIMARY KEY, tenant_id TEXT NOT NULL, payload TEXT NOT NULL); INSERT INTO items VALUES(1,'tenant-a','a'),(2,'tenant-b','b')",
		`CREATE TABLE items(id bigint PRIMARY KEY, tenant_id text NOT NULL, payload text NOT NULL);
		INSERT INTO items VALUES(1,'tenant-a','a'),(2,'tenant-b','b');
		ALTER TABLE items ENABLE ROW LEVEL SECURITY;
		ALTER TABLE items FORCE ROW LEVEL SECURITY;
		CREATE POLICY tenant_scope ON items USING (tenant_id=current_setting('urmail.tenant_id',true)) WITH CHECK (tenant_id=current_setting('urmail.tenant_id',true));
		CREATE FUNCTION keep_trigger() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
		CREATE TRIGGER always_trigger BEFORE INSERT ON items FOR EACH ROW EXECUTE FUNCTION keep_trigger();
		ALTER TABLE items ENABLE ALWAYS TRIGGER always_trigger;
		CREATE TRIGGER disabled_trigger BEFORE INSERT ON items FOR EACH ROW EXECUTE FUNCTION keep_trigger();
		ALTER TABLE items DISABLE TRIGGER disabled_trigger`)
	var currentUser string
	if err := target.QueryRow(t.Context(), "SELECT current_user").Scan(&currentUser); err != nil {
		t.Fatal(err)
	}
	if currentUser == "urmail_migrate" {
		if _, err := target.Exec(t.Context(), "ALTER TABLE items OWNER TO urmail_platform; ALTER FUNCTION keep_trigger() OWNER TO urmail_platform"); err != nil {
			t.Fatalf("migration role could not prepare platform-owned fixture: %v", err)
		}
	}
	tm := reverseMap("items", map[string]string{"id": "bigint", "tenant_id": "text", "payload": "text"})
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
	if err != nil || !rep.ZeroDiff {
		t.Fatalf("migration report %+v, error %v", rep, err)
	}
	rows, err := target.Query(t.Context(), `SELECT tgname,tgenabled FROM pg_trigger WHERE tgrelid='items'::regclass AND NOT tgisinternal ORDER BY tgname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]string{"always_trigger": "A", "disabled_trigger": "D"}
	for rows.Next() {
		var name, mode string
		if err := rows.Scan(&name, &mode); err != nil {
			t.Fatal(err)
		}
		if want[name] != mode {
			t.Errorf("trigger %s mode = %q, want %q", name, mode, want[name])
		}
		delete(want, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(want) > 0 {
		t.Fatalf("missing triggers after migration: %v", want)
	}
	var hidden int
	if err := target.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	if currentUser == "urmail_migrate" && hidden != 0 {
		t.Fatalf("migration role unexpectedly bypassed forced RLS after transaction: %d rows", hidden)
	}
	if currentUser == "urmail_migrate" {
		verifyTx, err := target.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := verifyTx.Exec(t.Context(), "SET LOCAL ROLE urmail_platform"); err != nil {
			_ = verifyTx.Rollback(t.Context())
			t.Fatal(err)
		}
		var visible int
		if err := verifyTx.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&visible); err != nil {
			_ = verifyTx.Rollback(t.Context())
			t.Fatal(err)
		}
		_ = verifyTx.Rollback(t.Context())
		if visible != 2 {
			t.Fatalf("platform owner sees %d rows after reverse migration, want 2", visible)
		}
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
		name, sequenceSetup, sourceSQL string
		next                           int64
	}{
		{"ascending", "START 7 INCREMENT 5", "CREATE TABLE items(id integer PRIMARY KEY); INSERT INTO items VALUES(23)", 27},
		{"descending", "START -7 INCREMENT -5", "CREATE TABLE items(id integer PRIMARY KEY); INSERT INTO items VALUES(-23)", -27},
		{"allocated ahead", "START 7 INCREMENT 5", "CREATE TABLE items(id integer PRIMARY KEY); INSERT INTO items VALUES(2)", 12},
		{"SQLite AUTOINCREMENT high-water", "START 1 INCREMENT 1", "CREATE TABLE items(id INTEGER PRIMARY KEY AUTOINCREMENT); INSERT INTO items DEFAULT VALUES; INSERT INTO items(id) VALUES(100); DELETE FROM items; INSERT INTO items(id) VALUES(1);", 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := isolatedReversePair(t)
			seedReversePair(t, source, target, tc.sourceSQL, "CREATE TABLE items(id bigint GENERATED ALWAYS AS IDENTITY ("+tc.sequenceSetup+") PRIMARY KEY); SELECT nextval('items_id_seq')")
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
