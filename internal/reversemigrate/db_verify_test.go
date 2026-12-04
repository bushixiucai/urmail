package reversemigrate

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/datamigrate"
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
			var execErr error
			if _, execErr = tx.Exec(t.Context(), "SET LOCAL ROLE urmail_platform"); execErr == nil {
				_, execErr = tx.Exec(t.Context(), pg)
			}
			if execErr != nil {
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

func TestCanonicalCompositeRowKeyBoundaries(t *testing.T) {
	mapping := map[string]datamigrate.ColumnMap{
		"left":  {Table: "items", Column: "left", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"right": {Table: "items", Column: "right", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
	}
	keyAB, err := canonicalCompositeRowKey("items", []string{"left", "right"}, []any{"ab", "c"}, mapping)
	if err != nil {
		t.Fatal(err)
	}
	keyBC, err := canonicalCompositeRowKey("items", []string{"left", "right"}, []any{"a", "bc"}, mapping)
	if err != nil {
		t.Fatal(err)
	}
	if keyAB == keyBC {
		t.Fatalf("shared-prefix tuples collided: %q", keyAB)
	}
	for _, tc := range []struct {
		name   string
		values []any
		want   string
	}{
		{name: "null component", values: []any{"x", nil}, want: "contains NULL"},
		{name: "ambiguous typed value", values: []any{int64(1), "x"}, want: "ambiguous text key value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := canonicalCompositeRowKey("items", []string{"left", "right"}, tc.values, mapping); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q refusal, got %v", tc.want, err)
			}
		})
	}
	numericMapping := map[string]datamigrate.ColumnMap{
		"left":  mapping["left"],
		"right": {Table: "items", Column: "right", PGType: "numeric", Encoding: datamigrate.EncodingPassthrough},
	}
	numericOne, err := canonicalCompositeRowKey("items", []string{"left", "right"}, []any{"x", "1.0"}, numericMapping)
	if err != nil {
		t.Fatal(err)
	}
	numericOnePointZeroZero, err := canonicalCompositeRowKey("items", []string{"left", "right"}, []any{"x", "1.00"}, numericMapping)
	if err != nil || numericOne != numericOnePointZeroZero {
		t.Fatalf("numeric tuple canonicalization differs for equal values: %q %q err=%v", numericOne, numericOnePointZeroZero, err)
	}
	if _, err := canonicalCompositeRowKey("items", []string{"left", "right"}, []any{"x", float64(1)}, numericMapping); err == nil || !strings.Contains(err.Error(), "ambiguous numeric key value") {
		t.Fatalf("expected ambiguous numeric key value refusal, got %v", err)
	}
}

func TestCanonicalCompositeTimestamptzKey(t *testing.T) {
	mapping := map[string]datamigrate.ColumnMap{
		"tenant":  {Table: "items", Column: "tenant", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"created": {Table: "items", Column: "created", PGType: "timestamp with time zone", Encoding: datamigrate.EncodingUnixMicro},
	}
	created := time.Date(2026, time.December, 2, 3, 4, 5, 123456000, time.UTC)
	sourceKey, err := canonicalCompositeRowKey("items", []string{"tenant", "created"}, []any{"t1", created.UnixMicro()}, mapping)
	if err != nil {
		t.Fatal(err)
	}
	pgKey, err := canonicalPGCompositeRowKey("items", []string{"tenant", "created"}, []any{"t1", created}, mapping)
	if err != nil || sourceKey != pgKey {
		t.Fatalf("timestamptz source/PG keys differ: source=%q pg=%q err=%v", sourceKey, pgKey, err)
	}
	for _, sentinel := range []int64{datamigrate.MinUnixMicroSentinel, datamigrate.MaxUnixMicroSentinel} {
		if _, err := canonicalCompositeRowKey("items", []string{"tenant", "created"}, []any{"t1", sentinel}, mapping); err != nil {
			t.Fatalf("timestamptz infinity sentinel was rejected: %v", err)
		}
	}
}

func TestPG16ReverseMigrationCompositePrimaryKey(t *testing.T) {
	source, target := isolatedReversePair(t)
	ctx := t.Context()
	mapping := map[string]datamigrate.ColumnMap{
		"first":   {Table: "members", Column: "first", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"second":  {Table: "members", Column: "second", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
		"payload": {Table: "members", Column: "payload", PGType: "text", Encoding: datamigrate.EncodingPassthrough},
	}
	seedReversePair(t, source, target,
		`CREATE TABLE members(first TEXT NOT NULL, second TEXT NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(second,first));
		 INSERT INTO members VALUES('ab','c','sqlite-updated'),('a','bc','sqlite-second')`,
		`CREATE TABLE members(first text NOT NULL, second text NOT NULL, payload text NOT NULL, PRIMARY KEY(first,second));
		 INSERT INTO members VALUES('ab','c','pg-stale'),('pg-only','row','baseline-delete')`)
	composite := datamigrate.TypeMap{"members": mapping}
	deletedKey, err := canonicalCompositeRowKey("members", []string{"first", "second"}, []any{"pg-only", "row"}, mapping)
	if err != nil {
		t.Fatal(err)
	}
	baseline := map[string]map[string]bool{"members": {deletedKey: true}}
	rep, err := MigrateDBSQLiteToPG(ctx, source, target, composite, baseline, false)
	if err != nil || !rep.ZeroDiff || rep.RowsUpserted != 2 || rep.RowsDeleted != 1 || rep.RowsVerified != 2 {
		t.Fatalf("composite migration report %+v, error %v", rep, err)
	}
	var count int
	if err := target.QueryRow(ctx, "SELECT count(*) FROM members").Scan(&count); err != nil || count != 2 {
		t.Fatalf("composite delete sync count=%d err=%v", count, err)
	}
	var payload string
	if err := target.QueryRow(ctx, "SELECT payload FROM members WHERE first='ab' AND second='c'").Scan(&payload); err != nil || payload != "sqlite-updated" {
		t.Fatalf("composite upsert payload=%q err=%v", payload, err)
	}
	if err := target.QueryRow(ctx, "SELECT payload FROM members WHERE first='a' AND second='bc'").Scan(&payload); err != nil || payload != "sqlite-second" {
		t.Fatalf("shared-prefix second row payload=%q err=%v", payload, err)
	}

	// The row-level readback gate detects drift independently of the successful upsert.
	if _, err := target.Exec(ctx, "UPDATE members SET payload='corrupt' WHERE first='a' AND second='bc'"); err != nil {
		t.Fatal(err)
	}
	sourceTx, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sourceTx.Rollback()
	pgTx, err := target.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pgTx.Rollback(ctx)
	if _, err := verifyCopiedTable(ctx, sourceTx, pgTx, "members", []string{"first", "second"}, []string{"first", "second", "payload"}, mapping); err == nil || !strings.Contains(err.Error(), "stored PostgreSQL row differs") {
		t.Fatalf("expected composite readback mismatch, got %v", err)
	}
}

func TestPG16ReverseMigrationCompositeKeyRejectsNullAndTypeAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name, sourceDDL, insert, targetDDL string
		mapping                            datamigrate.TypeMap
		want                               string
	}{
		{
			name:      "null key component",
			sourceDDL: "CREATE TABLE items (a TEXT, b TEXT, payload TEXT, PRIMARY KEY(a,b))",
			insert:    "INSERT INTO items VALUES (NULL,'key','value')",
			targetDDL: "CREATE TABLE items (a text NOT NULL, b text NOT NULL, payload text, PRIMARY KEY(a,b))",
			mapping:   reverseMap("items", map[string]string{"a": "text", "b": "text", "payload": "text"}),
			want:      "contains NULL",
		},
		{
			name:      "ambiguous runtime type",
			sourceDDL: "CREATE TABLE items (a BLOB, b TEXT, payload TEXT, PRIMARY KEY(a,b))",
			insert:    "INSERT INTO items VALUES (1,'key','value')",
			targetDDL: "CREATE TABLE items (a text NOT NULL, b text NOT NULL, payload text, PRIMARY KEY(a,b))",
			mapping:   reverseMap("items", map[string]string{"a": "text", "b": "text", "payload": "text"}),
			want:      "ambiguous text key value",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, target := isolatedReversePair(t)
			seedReversePair(t, source, target, tc.sourceDDL+"; "+tc.insert, tc.targetDDL)
			tm := tc.mapping
			rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, tm, nil, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) || rep.ZeroDiff {
				t.Fatalf("expected fail-closed error containing %q, report=%+v err=%v", tc.want, rep, err)
			}
			var count int
			if err := target.QueryRow(t.Context(), "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
				t.Fatalf("target changed after rejected key: count=%d err=%v", count, err)
			}
		})
	}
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

func seedEmptyGuardTables(t *testing.T, target *pgxpool.Pool, mailboxTrigger, aliasTrigger string) {
	t.Helper()
	if _, err := target.Exec(t.Context(), `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='urmail_platform') THEN
			CREATE ROLE urmail_platform NOLOGIN;
		END IF;
	END $$`); err != nil {
		t.Fatal(err)
	}
	seedReversePair(t, nil, target, "", `
		CREATE TABLE domains(id bigint PRIMARY KEY, tenant_id bigint NOT NULL);
		INSERT INTO domains(id,tenant_id) VALUES(1,1);
		CREATE TABLE mailboxes(
			id bigint PRIMARY KEY, tenant_id bigint NOT NULL, domain_id bigint NOT NULL,
			local_part text NOT NULL, address text NOT NULL UNIQUE, password_hash text NOT NULL,
			password_version bigint NOT NULL, password_revoke_pending boolean NOT NULL);
		CREATE TABLE mailbox_aliases(
			id bigint PRIMARY KEY, tenant_id bigint NOT NULL, domain_id bigint NOT NULL,
			local_part text NOT NULL, target text NOT NULL, kind text NOT NULL, sender_logins text[] NOT NULL);
		CREATE FUNCTION mailbox_guard_probe() RETURNS trigger LANGUAGE plpgsql AS $$
		DECLARE trusted boolean;
		BEGIN
			trusted := current_setting('role',true)='urmail_platform';
			IF TG_OP='INSERT' THEN
				IF NOT trusted AND NEW.password_version<>0 THEN
					RAISE EXCEPTION 'MAILBOX_PASSWORD_VERSION_IMMUTABLE' USING ERRCODE='42501';
				END IF;
				RETURN NEW;
			END IF;
			IF NEW.password_hash IS DISTINCT FROM OLD.password_hash THEN
				IF OLD.password_version=9223372036854775807 THEN
					RAISE EXCEPTION 'MAILBOX_PASSWORD_VERSION_EXHAUSTED' USING ERRCODE='23514';
				END IF;
				NEW.password_version:=OLD.password_version+1;
			ELSIF NEW.password_version<>OLD.password_version THEN
				RAISE EXCEPTION 'MAILBOX_PASSWORD_VERSION_IMMUTABLE' USING ERRCODE='42501';
			END IF;
			RETURN NEW;
		END $$;
		CREATE FUNCTION alias_guard_probe() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF '__e7_probe_invalid__'=ANY(NEW.sender_logins) THEN
				RAISE EXCEPTION 'ALIAS_SENDER_LOGIN_NOT_TENANT_MAILBOX' USING ERRCODE='23514';
			END IF;
			RETURN NEW;
		END $$;
		`+mailboxTrigger+aliasTrigger)
	var schema string
	if err := target.QueryRow(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := target.Exec(t.Context(), fmt.Sprintf(`
		ALTER SCHEMA %s OWNER TO urmail_platform;
		ALTER TABLE %s.domains OWNER TO urmail_platform;
		ALTER TABLE %s.mailboxes OWNER TO urmail_platform;
		ALTER TABLE %s.mailbox_aliases OWNER TO urmail_platform;
		ALTER FUNCTION %s.mailbox_guard_probe() OWNER TO urmail_platform;
		ALTER FUNCTION %s.alias_guard_probe() OWNER TO urmail_platform;`, quotedSchema, quotedSchema, quotedSchema, quotedSchema, quotedSchema, quotedSchema)); err != nil {
		t.Fatal(err)
	}
}

const mailboxGuardTriggerDDL = `CREATE TRIGGER mailbox_password_version_guard BEFORE INSERT OR UPDATE ON mailboxes FOR EACH ROW EXECUTE FUNCTION mailbox_guard_probe();`
const aliasGuardTriggerDDL = `CREATE TRIGGER alias_sender_logins_guard BEFORE INSERT OR UPDATE ON mailbox_aliases FOR EACH ROW EXECUTE FUNCTION alias_guard_probe();`

func TestPG16ReverseMigrationEmptyMailboxAndAliasGuardProbes(t *testing.T) {
	_, target := isolatedReversePair(t)
	seedEmptyGuardTables(t, target, mailboxGuardTriggerDDL, aliasGuardTriggerDDL)
	tx, err := target.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), "SET LOCAL ROLE urmail_platform"); err != nil {
		t.Fatal(err)
	}
	saved, err := snapshotPGTriggers(t.Context(), tx)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreAndVerifyPGTriggers(t.Context(), tx, saved); err != nil {
		t.Fatalf("valid guards should be exercised with rollback-only fixtures on empty tables: %v", err)
	}
	for _, table := range []string{"mailboxes", "mailbox_aliases"} {
		var count int
		if err := tx.QueryRow(t.Context(), "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize()).Scan(&count); err != nil || count != 0 {
			t.Fatalf("probe fixture leaked into %s: count=%d err=%v", table, count, err)
		}
	}
}

func TestPG16ReverseMigrationMissingAndDamagedGuardRejected(t *testing.T) {
	t.Run("partial_guard_schema", func(t *testing.T) {
		_, target := isolatedReversePair(t)
		seedReversePair(t, nil, target, "", `
			CREATE TABLE mailboxes(id bigint PRIMARY KEY, password_version bigint NOT NULL);
			CREATE TABLE mailbox_aliases(marker bigint PRIMARY KEY);`)
		tx, err := target.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(t.Context())
		saved, err := snapshotPGTriggers(t.Context(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if err := restoreAndVerifyPGTriggers(t.Context(), tx, saved); err == nil || !strings.Contains(err.Error(), "incomplete PostgreSQL guard schema for mailboxes: missing columns password_hash, password_revoke_pending") {
			t.Fatalf("partial guard schema must be rejected, got %v", err)
		}
	})
	t.Run("missing_guard", func(t *testing.T) {
		_, target := isolatedReversePair(t)
		seedEmptyGuardTables(t, target, "", aliasGuardTriggerDDL)
		tx, err := target.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(t.Context())
		saved, err := snapshotPGTriggers(t.Context(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if err := restoreAndVerifyPGTriggers(t.Context(), tx, saved); err == nil || !strings.Contains(err.Error(), "required PostgreSQL guard trigger mailbox_password_version_guard is missing") {
			t.Fatalf("missing guard must block reconciliation, got %v", err)
		}
	})
	t.Run("wrong_message_same_sqlstate", func(t *testing.T) {
		_, target := isolatedReversePair(t)
		seedEmptyGuardTables(t, target, mailboxGuardTriggerDDL, `
			CREATE OR REPLACE FUNCTION alias_guard_probe() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF '__e7_probe_invalid__'=ANY(NEW.sender_logins) THEN
					RAISE EXCEPTION 'ALIAS_SENDER_LOGIN_NOT_TENANT_MAILBOX: spoof' USING ERRCODE='23514';
				END IF;
				RETURN NEW;
			END $$;
			`+aliasGuardTriggerDDL)
		tx, err := target.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(t.Context())
		saved, err := snapshotPGTriggers(t.Context(), tx)
		if err != nil {
			t.Fatal(err)
		}
		if err := restoreAndVerifyPGTriggers(t.Context(), tx, saved); err == nil || !strings.Contains(err.Error(), "returned SQLSTATE 23514; expected SQLSTATE 23514") || strings.Contains(err.Error(), "spoof") {
			t.Fatalf("unrelated constraint error must not certify the alias guard, got %v", err)
		}
	})
}

func TestPG16ReverseMigrationGuardProbeLookupErrorsRejected(t *testing.T) {
	_, target := isolatedReversePair(t)
	seedReversePair(t, nil, target, "", `
		CREATE TABLE mailboxes(marker bigint PRIMARY KEY);
		CREATE TABLE mailbox_aliases(marker bigint PRIMARY KEY);
		CREATE FUNCTION mailbox_guard_probe() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
		CREATE FUNCTION alias_guard_probe() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
		CREATE TRIGGER mailbox_password_version_guard BEFORE UPDATE ON mailboxes FOR EACH ROW EXECUTE FUNCTION mailbox_guard_probe();
		CREATE TRIGGER alias_sender_logins_guard BEFORE UPDATE ON mailbox_aliases FOR EACH ROW EXECUTE FUNCTION alias_guard_probe();`)
	tx, err := target.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	saved, err := snapshotPGTriggers(t.Context(), tx)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreAndVerifyPGTriggers(t.Context(), tx, saved); err == nil ||
		!strings.Contains(err.Error(), "load mailbox_password_version_guard probe row: PostgreSQL lookup failed (SQLSTATE 42703)") ||
		!strings.Contains(err.Error(), "load alias_sender_logins_guard probe row: PostgreSQL lookup failed (SQLSTATE 42703)") ||
		strings.Contains(err.Error(), "column \"id\" does not exist") {
		t.Fatalf("expected every guard lookup error to reject reconciliation, got %v", err)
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
	seedReversePair(t, source, target, "PRAGMA user_version=11; CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, dirty INTEGER); INSERT INTO schema_migrations VALUES(11,0)", "")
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
		if pw, ok := u.User.Password(); ok {
			u.User = url.UserPassword("urmail_migrate", pw)
		} else {
			u.User = url.User("urmail_migrate")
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

func TestValidateColumnCoverageScheduledSendsSQLiteOnlyDefaults(t *testing.T) {
	openSQLite := func(t *testing.T, insertSQL string) *sql.Tx {
		t.Helper()
		raw, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		if _, err := raw.ExecContext(t.Context(), `CREATE TABLE mailbox_scheduled_sends (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL,
			scheduled_at INTEGER,
			slot_tz TEXT NOT NULL DEFAULT 'UTC',
			retry_count INTEGER NOT NULL DEFAULT 0
		)`); err != nil {
			t.Fatal(err)
		}
		if insertSQL != "" {
			if _, err := raw.ExecContext(t.Context(), insertSQL); err != nil {
				t.Fatal(err)
			}
		}
		tx, err := raw.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		return tx
	}

	tm := reverseMap("mailbox_scheduled_sends", map[string]string{"id": "bigint", "status": "text"})["mailbox_scheduled_sends"]
	targetCols := []string{"id", "status"}

	t.Run("default_only_allowed", func(t *testing.T) {
		tx := openSQLite(t, `INSERT INTO mailbox_scheduled_sends(id, status, scheduled_at, slot_tz, retry_count) VALUES (1, 'sent', NULL, 'UTC', 0)`)
		if err := validateColumnCoverage(t.Context(), tx, "mailbox_scheduled_sends", targetCols, tm); err != nil {
			t.Fatalf("expected nil for default-only columns, got %v", err)
		}
	})

	t.Run("non_null_scheduled_at_rejected", func(t *testing.T) {
		tx := openSQLite(t, `INSERT INTO mailbox_scheduled_sends(id, status, scheduled_at, slot_tz, retry_count) VALUES (1, 'sent', 1792982409682912, 'UTC', 0)`)
		err := validateColumnCoverage(t.Context(), tx, "mailbox_scheduled_sends", targetCols, tm)
		if err == nil || !strings.Contains(err.Error(), "non-default rows") {
			t.Fatalf("expected non-default rows error, got %v", err)
		}
	})

	t.Run("non_utc_slot_tz_rejected", func(t *testing.T) {
		tx := openSQLite(t, `INSERT INTO mailbox_scheduled_sends(id, status, scheduled_at, slot_tz, retry_count) VALUES (1, 'sent', NULL, 'Asia/Shanghai', 0)`)
		err := validateColumnCoverage(t.Context(), tx, "mailbox_scheduled_sends", targetCols, tm)
		if err == nil || !strings.Contains(err.Error(), "non-default rows") {
			t.Fatalf("expected non-default rows error, got %v", err)
		}
	})

	t.Run("non_zero_retry_count_rejected", func(t *testing.T) {
		tx := openSQLite(t, `INSERT INTO mailbox_scheduled_sends(id, status, scheduled_at, slot_tz, retry_count) VALUES (1, 'sent', NULL, 'UTC', 2)`)
		err := validateColumnCoverage(t.Context(), tx, "mailbox_scheduled_sends", targetCols, tm)
		if err == nil || !strings.Contains(err.Error(), "non-default rows") {
			t.Fatalf("expected non-default rows error, got %v", err)
		}
	})

	t.Run("unknown_extra_column_still_rejected", func(t *testing.T) {
		raw, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		if _, err := raw.ExecContext(t.Context(), `CREATE TABLE mailbox_scheduled_sends (
			id INTEGER PRIMARY KEY,
			status TEXT NOT NULL,
			scheduled_at INTEGER,
			slot_tz TEXT NOT NULL DEFAULT 'UTC',
			retry_count INTEGER NOT NULL DEFAULT 0,
			extra_col TEXT
		)`); err != nil {
			t.Fatal(err)
		}
		tx, err := raw.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback() })
		gotErr := validateColumnCoverage(t.Context(), tx, "mailbox_scheduled_sends", targetCols, tm)
		if gotErr == nil || !strings.Contains(gotErr.Error(), "lacks a mapped target") {
			t.Fatalf("expected lacks a mapped target error, got %v", gotErr)
		}
	})
}
