package reversemigrate

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/datamigrate"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
	sqlmigrations "github.com/bushixiucai/urmail/migrations_sqlite"
)

func sqliteV8TypeMap(t *testing.T) datamigrate.TypeMap {
	t.Helper()
	tm, err := datamigrate.ParseTypeMap(strings.NewReader(string(sqlmigrations.TypeMapTSV)), "embedded")
	if err != nil {
		t.Fatal(err)
	}
	return datamigrate.TypeMap{"mailbox_send_receipts": tm["mailbox_send_receipts"], "mailbox_jobs": tm["mailbox_jobs"]}
}

func sqliteV8Source(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlitedb.Open(context.Background(), filepath.Join(t.TempDir(), "source.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitedb.Migrate(context.Background(), db, sqlmigrations.FS, "."); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func migrateSQLiteV8Source(t *testing.T, source *sql.DB) {
	t.Helper()
	if err := sqlitedb.Migrate(context.Background(), source, sqlmigrations.FS, "."); err != nil {
		t.Fatal(err)
	}
}

func addSQLiteV8Meta(t *testing.T, source *sql.DB, ddl, state string) {
	t.Helper()
	if _, err := source.ExecContext(t.Context(), ddl); err != nil {
		t.Fatal(err)
	}
	if state != "" {
		if _, err := source.ExecContext(t.Context(), "INSERT INTO datamigrate_meta(state) VALUES(?)", state); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSQLiteV8MetaMarkerValidation(t *testing.T) {
	ctx := context.Background()
	const expected = "CREATE TABLE datamigrate_meta(state TEXT NOT NULL PRIMARY KEY, finished_at TEXT NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)))"
	t.Run("exact_done_marker_excluded", func(t *testing.T) {
		source := sqliteV8Source(t)
		addSQLiteV8Meta(t, source, expected, "done")
		tx, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		tables, err := inspectSourceTables(ctx, tx)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := tables["datamigrate_meta"]; ok {
			t.Fatal("valid metadata marker entered business table scan")
		}
	})
	t.Run("unknown_schema_rejected", func(t *testing.T) {
		source := sqliteV8Source(t)
		addSQLiteV8Meta(t, source, "CREATE TABLE datamigrate_meta(state TEXT, finished_at TEXT)", "done")
		tx, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := inspectSourceTables(ctx, tx); err == nil || !strings.Contains(err.Error(), "unknown schema") {
			t.Fatalf("expected unknown schema refusal, got %v", err)
		}
	})
	t.Run("unknown_state_rejected", func(t *testing.T) {
		source := sqliteV8Source(t)
		addSQLiteV8Meta(t, source, expected, "pending")
		tx, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := inspectSourceTables(ctx, tx); err == nil || !strings.Contains(err.Error(), "unknown state") {
			t.Fatalf("expected unknown state refusal, got %v", err)
		}
	})
}

func TestSQLiteV8AuxiliaryGeneratedColumnRejected(t *testing.T) {
	source := sqliteV8Source(t)
	if _, err := source.ExecContext(t.Context(), `ALTER TABLE mailbox_send_ledger ADD COLUMN unexpected TEXT GENERATED ALWAYS AS (request_key) VIRTUAL`); err != nil {
		t.Fatal(err)
	}
	tx, err := source.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	want := []string{"id", "tenant_id", "mailbox_id", "request_key", "request_hash", "message_id", "raw_secret", "smtp_secret", "smtp_password_version", "status", "claim_token", "lease_until", "sent_copy_state", "copy_attempts", "copy_pending_since", "accepted_at", "last_error", "draft_folder", "draft_uid", "draft_uidvalidity", "draft_released", "next_attempt_at", "created_at", "updated_at"}
	if err := validateSQLiteColumns(context.Background(), tx, "mailbox_send_ledger", want); err == nil || !strings.Contains(err.Error(), "unexpected hidden/generated column unexpected") {
		t.Fatalf("expected generated auxiliary column refusal, got %v", err)
	}
}

func createSQLiteV8PGTables(t *testing.T, target *pgxpool.Pool) {
	t.Helper()
	seedReversePair(t, nil, target, "", `CREATE TABLE mailbox_send_receipts (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, request_key text NOT NULL, request_hash text NOT NULL, message_id text NOT NULL, status text NOT NULL, sent_copy_state text NOT NULL, raw_secret text NOT NULL, smtp_secret text NOT NULL, smtp_password_version text NOT NULL, draft_folder text NOT NULL, draft_uid bigint NOT NULL, draft_uidvalidity bigint NOT NULL, draft_released boolean NOT NULL, claim_token bigint NOT NULL, lease_until timestamptz, next_attempt_at timestamptz NOT NULL, copy_attempts integer NOT NULL, copy_pending_since timestamptz, accepted_at timestamptz, last_error text NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, UNIQUE(tenant_id,mailbox_id,request_key));
CREATE TABLE mailbox_jobs (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, tenant_id bigint NOT NULL, mailbox_id bigint NOT NULL, kind text NOT NULL, idempotency_key text NOT NULL, payload jsonb NOT NULL, status text NOT NULL, claim_token bigint NOT NULL DEFAULT 0, lease_until timestamptz, attempts integer NOT NULL DEFAULT 0, last_error text, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL, UNIQUE(tenant_id,mailbox_id,kind,idempotency_key));`)
}

func seedSQLiteV8Ledger(t *testing.T, source *sql.DB, status string) {
	t.Helper()
	_, err := source.ExecContext(t.Context(), `INSERT INTO mailbox_send_ledger(id,tenant_id,mailbox_id,request_key,request_hash,message_id,raw_secret,smtp_secret,smtp_password_version,status,claim_token,lease_until,sent_copy_state,copy_attempts,copy_pending_since,accepted_at,last_error,draft_folder,draft_uid,draft_uidvalidity,draft_released,next_attempt_at,created_at,updated_at) VALUES(1,9,4,'send-key-000000000001',?, '<send.1@example.invalid>','ciphertext-raw','ciphertext-smtp','v7',?,3,0,'pending',2,0,0,'','Drafts',15,7,0,0,1795000000000001,1795000000000002)`, strings.Repeat("a", 64), status)
	if err != nil {
		t.Fatal(err)
	}
}

func seedSQLiteV8Draft(t *testing.T, source *sql.DB, status string) {
	t.Helper()
	payload := validSQLiteV8DraftPayload()
	if status != "done" {
		payload = ""
	}
	_, err := source.ExecContext(t.Context(), `INSERT INTO mailbox_draft_journal(id,tenant_id,mailbox_id,request_key,digest,message_id,status,result_json,folder,uid,uidvalidity,created_at) VALUES(1,9,4,'draft-key-000000000001',?, '<draft.1@urmail.invalid>', ?, ?, 'Drafts', 21, 9, 1795000000000003)`, strings.Repeat("b", 64), status, payload)
	if err != nil {
		t.Fatal(err)
	}
}

func validSQLiteV8DraftPayload() string {
	return `{"digest":"` + strings.Repeat("b", 64) + `","message_id":"<draft.1@urmail.invalid>","raw_digest":"` + strings.Repeat("c", 64) + `","previous_uid":0,"previous_validity":0,"result":{"folder":"Drafts","name_enc":"Drafts","uid":21,"uid_validity":9}}`
}

func TestSQLiteV8AuxiliaryMigrationSuccess(t *testing.T) {
	source, target := isolatedReversePair(t)
	migrateSQLiteV8Source(t, source)
	ctx := t.Context()
	createSQLiteV8PGTables(t, target)
	seedSQLiteV8Ledger(t, source, "created")
	seedSQLiteV8Draft(t, source, "done")
	addSQLiteV8Meta(t, source, "CREATE TABLE datamigrate_meta(state TEXT NOT NULL PRIMARY KEY, finished_at TEXT NOT NULL DEFAULT (CAST(strftime('%s','now') AS INTEGER)))", "done")
	rep, err := MigrateDBSQLiteToPG(ctx, source, target, sqliteV8TypeMap(t), nil, false)
	if err != nil || !rep.ZeroDiff || rep.RowsUpserted != 2 || rep.RowsVerified != 2 {
		t.Fatalf("migration report=%+v err=%v", rep, err)
	}
	var status, raw, smtp string
	var lease sql.NullTime
	var accepted sql.NullTime
	var next time.Time
	if err := target.QueryRow(ctx, `SELECT status,raw_secret,smtp_secret,lease_until,accepted_at,next_attempt_at FROM mailbox_send_receipts WHERE tenant_id=9 AND mailbox_id=4 AND request_key='send-key-000000000001'`).Scan(&status, &raw, &smtp, &lease, &accepted, &next); err != nil {
		t.Fatal(err)
	}
	if status != "prepared" || raw != "ciphertext-raw" || smtp != "ciphertext-smtp" || lease.Valid || accepted.Valid || !next.Equal(time.UnixMicro(0).UTC()) {
		t.Fatalf("receipt conversion status=%q raw=%q smtp=%q lease=%v accepted=%v next=%v", status, raw, smtp, lease, accepted, next)
	}
	var kind, key, jobStatus string
	var payload []byte
	if err := target.QueryRow(ctx, `SELECT kind,idempotency_key,status,payload FROM mailbox_jobs WHERE tenant_id=9 AND mailbox_id=4`).Scan(&kind, &key, &jobStatus, &payload); err != nil {
		t.Fatal(err)
	}
	if kind != "draft_save" || key != "draft-key-000000000001" || jobStatus != "done" || !strings.Contains(string(payload), `"raw_digest"`) {
		t.Fatalf("draft conversion kind=%q key=%q status=%q payload=%s", kind, key, jobStatus, payload)
	}
}

func TestSQLiteV8SendLedgerConflictRejected(t *testing.T) {
	source, target := isolatedReversePair(t)
	migrateSQLiteV8Source(t, source)
	ctx := t.Context()
	createSQLiteV8PGTables(t, target)
	seedSQLiteV8Ledger(t, source, "created")
	_, err := target.Exec(ctx, `INSERT INTO mailbox_send_receipts(id,tenant_id,mailbox_id,request_key,request_hash,message_id,status,sent_copy_state,raw_secret,smtp_secret,smtp_password_version,draft_folder,draft_uid,draft_uidvalidity,draft_released,claim_token,next_attempt_at,copy_attempts,last_error,created_at,updated_at) OVERRIDING SYSTEM VALUE VALUES(99,9,4,'send-key-000000000001',$1,'<send.1@example.invalid>','prepared','pending','different-secret','ciphertext-smtp','v7','Drafts',15,7,false,3,'1970-01-01 00:00:00+00',2,'','2026-11-30 00:00:00+00','2026-11-30 00:00:00+00')`, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := MigrateDBSQLiteToPG(ctx, source, target, sqliteV8TypeMap(t), map[string]map[string]bool{"mailbox_send_receipts": {"99": true}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Blockers, " "), "conflicts with PostgreSQL mailbox_send_receipts") {
		t.Fatalf("expected natural-key conflict blocker, got %+v", rep.Blockers)
	}
}

func TestSQLiteV8SendLedgerInvalidRequestHashRejected(t *testing.T) {
	source, target := isolatedReversePair(t)
	migrateSQLiteV8Source(t, source)
	createSQLiteV8PGTables(t, target)
	seedSQLiteV8Ledger(t, source, "created")
	if _, err := source.ExecContext(t.Context(), `UPDATE mailbox_send_ledger SET request_hash=? WHERE id=1`, strings.Repeat("g", 64)); err != nil {
		t.Fatal(err)
	}
	rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, sqliteV8TypeMap(t), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Blockers, " "), "request_hash must be a 64-character hexadecimal SHA-256") {
		t.Fatalf("expected invalid request hash blocker, got %+v", rep.Blockers)
	}
}

func TestSQLiteV8ClaimedDraftJournalRejected(t *testing.T) {
	source, target := isolatedReversePair(t)
	migrateSQLiteV8Source(t, source)
	ctx := t.Context()
	createSQLiteV8PGTables(t, target)
	seedSQLiteV8Draft(t, source, "claimed")
	rep, err := MigrateDBSQLiteToPG(ctx, source, target, sqliteV8TypeMap(t), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Blockers, " "), "unresolved status \"claimed\"") {
		t.Fatalf("expected claimed journal blocker, got %+v", rep.Blockers)
	}
}

func TestSQLiteV8DraftJournalInvalidResultRejected(t *testing.T) {
	tests := []struct {
		name   string
		want   string
		mutate func(*testing.T, *sql.DB)
	}{
		{
			name: "digest_not_sha256_hex",
			want: "invalid SHA-256 digest",
			mutate: func(t *testing.T, source *sql.DB) {
				_, err := source.ExecContext(t.Context(), `UPDATE mailbox_draft_journal SET digest='not-a-sha256' WHERE id=1`)
				if err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "raw_digest_not_sha256_hex",
			want: "invalid SHA-256 digest",
			mutate: func(t *testing.T, source *sql.DB) {
				payload := strings.Replace(validSQLiteV8DraftPayload(), `"raw_digest":"`+strings.Repeat("c", 64)+`"`, `"raw_digest":"bad"`, 1)
				_, err := source.ExecContext(t.Context(), `UPDATE mailbox_draft_journal SET result_json=? WHERE id=1`, payload)
				if err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "uid_zero",
			want: "invalid UID or UIDVALIDITY",
			mutate: func(t *testing.T, source *sql.DB) {
				payload := strings.Replace(validSQLiteV8DraftPayload(), `"uid":21`, `"uid":0`, 1)
				_, err := source.ExecContext(t.Context(), `UPDATE mailbox_draft_journal SET uid=0,result_json=? WHERE id=1`, payload)
				if err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "uid_exceeds_uint32",
			want: "incomplete or inconsistent result_json",
			mutate: func(t *testing.T, source *sql.DB) {
				payload := strings.Replace(validSQLiteV8DraftPayload(), `"uid":21`, `"uid":4294967296`, 1)
				_, err := source.ExecContext(t.Context(), `UPDATE mailbox_draft_journal SET uid=4294967296,result_json=? WHERE id=1`, payload)
				if err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "uidvalidity_zero",
			want: "invalid UID or UIDVALIDITY",
			mutate: func(t *testing.T, source *sql.DB) {
				payload := strings.Replace(validSQLiteV8DraftPayload(), `"uid_validity":9`, `"uid_validity":0`, 1)
				_, err := source.ExecContext(t.Context(), `UPDATE mailbox_draft_journal SET uidvalidity=0,result_json=? WHERE id=1`, payload)
				if err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "uidvalidity_exceeds_uint32",
			want: "incomplete or inconsistent result_json",
			mutate: func(t *testing.T, source *sql.DB) {
				payload := strings.Replace(validSQLiteV8DraftPayload(), `"uid_validity":9`, `"uid_validity":4294967296`, 1)
				_, err := source.ExecContext(t.Context(), `UPDATE mailbox_draft_journal SET uidvalidity=4294967296,result_json=? WHERE id=1`, payload)
				if err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source, target := isolatedReversePair(t)
			migrateSQLiteV8Source(t, source)
			createSQLiteV8PGTables(t, target)
			seedSQLiteV8Draft(t, source, "done")
			tt.mutate(t, source)
			rep, err := MigrateDBSQLiteToPG(t.Context(), source, target, sqliteV8TypeMap(t), nil, true)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(rep.Blockers, " "), tt.want) {
				t.Fatalf("expected %q blocker, got %+v", tt.want, rep.Blockers)
			}
		})
	}
}
