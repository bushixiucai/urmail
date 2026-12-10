package catalog

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const ratchetMigration = 212

func openRatchetPG(t *testing.T, version uint) (dsn string, pool *db.Pool) {
	t.Helper()
	dsn = testdb.New(t)
	// Migration 0179 still references a retired role: apply the history in two steps.
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, version)
	return dsn, nil
}

// Migration 0212 backfills the ratchet from already-cached indexes, is reversible
// and idempotent (down -> up keeps working and drops/creates the table cleanly).
func TestPGMigration0212BackfillAndReversible(t *testing.T) {
	ctx := context.Background()
	dsn, _ := openRatchetPG(t, ratchetMigration-1)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	insert := func(name, url, cached string) {
		mustExec(`INSERT INTO integration.catalog_sources (name, index_url, publisher, public_key_b64, enabled, cached_index)
		          VALUES ($1, $2, 'p', 'k', true, $3::jsonb)`, name, url, nilIfEmpty(cached))
	}
	insert("seq", "https://a.example/index.json", `{"sequence": 42, "plugins": []}`)
	insert("legacy", "https://b.example/index.json", `{"plugins": []}`)
	insert("nocache", "https://c.example/index.json", "")
	insert("zero", "https://d.example/index.json", `{"sequence": 0}`)
	insert("string", "https://e.example/index.json", `{"sequence": "9"}`)
	insert("array", "https://f.example/index.json", `[1,2]`)

	testdb.MigrateTo(t, dsn, ratchetMigration)
	rows, err := conn.Query(ctx, `SELECT index_url, max_sequence, content_digest FROM integration.catalog_index_ratchet ORDER BY index_url`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]IndexRatchet{}
	for rows.Next() {
		var url string
		var r IndexRatchet
		if err := rows.Scan(&url, &r.MaxSequence, &r.ContentDigest); err != nil {
			t.Fatal(err)
		}
		got[url] = r
	}
	rows.Close()
	if len(got) != 1 || got["https://a.example/index.json"] != (IndexRatchet{MaxSequence: 42}) {
		t.Fatalf("only the sequenced cached index must be backfilled (digest unknown), got %+v", got)
	}

	// No foreign key: removing the source keeps the ratchet.
	mustExec(`DELETE FROM integration.catalog_sources`)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM integration.catalog_index_ratchet`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("ratchet must outlive its source row: n=%d err=%v", n, err)
	}

	// Down drops the table, up recreates it (and re-runs the backfill harmlessly).
	testdb.MigrateTo(t, dsn, ratchetMigration-1)
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('integration.catalog_index_ratchet') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("down must drop the table: exists=%v err=%v", exists, err)
	}
	testdb.MigrateTo(t, dsn, ratchetMigration)
	if err := conn.QueryRow(ctx, `SELECT to_regclass('integration.catalog_index_ratchet') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		t.Fatalf("up after down must recreate the table: exists=%v err=%v", exists, err)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// The PostgreSQL ratchet is monotonic, adopts an unknown digest exactly once and
// keeps protecting the URL after DeleteSource + AddSource (full service flow).
func TestPGStoreRatchetThroughService(t *testing.T) {
	ctx := context.Background()
	dsn, _ := openRatchetPG(t, ratchetMigration)
	platform, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(platform.Close)
	store := NewPGStore(platform.Pool)

	// Raw store semantics.
	const url = "https://ratchet.example/index.json"
	if r, err := store.GetIndexRatchet(ctx, url); err != nil || r != (IndexRatchet{}) {
		t.Fatalf("unknown URL = %+v, %v", r, err)
	}
	for _, step := range []struct {
		seq    int64
		digest string
		want   IndexRatchet
	}{
		{5, "sha256:a", IndexRatchet{5, "sha256:a"}},
		{3, "sha256:old", IndexRatchet{5, "sha256:a"}}, // lower never wins
		{5, "sha256:b", IndexRatchet{5, "sha256:a"}},   // same sequence, known digest: kept
		{6, "sha256:c", IndexRatchet{6, "sha256:c"}},   // higher wins
		{6, "sha256:c", IndexRatchet{6, "sha256:c"}},   // idempotent
		{2, "", IndexRatchet{6, "sha256:c"}},           // lower, empty digest: ignored
	} {
		if err := store.AdvanceIndexRatchet(ctx, url, step.seq, step.digest); err != nil {
			t.Fatal(err)
		}
		if got, _ := store.GetIndexRatchet(ctx, url); got != step.want {
			t.Fatalf("after advance(%d,%q) = %+v, want %+v", step.seq, step.digest, got, step.want)
		}
	}
	// Unknown digest (backfill) is adopted once at the same sequence.
	if err := store.AdvanceIndexRatchet(ctx, "https://u2.example/i.json", 7, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceIndexRatchet(ctx, "https://u2.example/i.json", 7, "sha256:z"); err != nil {
		t.Fatal(err)
	}
	if err := store.AdvanceIndexRatchet(ctx, "https://u2.example/i.json", 7, "sha256:y"); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.GetIndexRatchet(ctx, "https://u2.example/i.json"); got != (IndexRatchet{7, "sha256:z"}) {
		t.Fatalf("digest adoption = %+v", got)
	}

	// Service flow on the PG store: swap the in-memory env store for PostgreSQL.
	env := newFreshnessEnv(t)
	env.svc.store = store
	old := env.src
	env.src, err = env.svc.AddSource(ctx, SourceRecord{Name: old.Name, IndexURL: old.IndexURL, Publisher: old.Publisher, PublicKeyB64: old.PublicKeyB64, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	env.publish(baseIndex(9, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("seq 9: %v", err)
	}
	env.publish(baseIndex(9, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("idempotent resync: %v", err)
	}
	same := baseIndex(9, inDays(30))
	same.Plugins[0].Releases[0].Digest = "sha256:evil"
	env.publish(same)
	if _, err := env.sync(); !errors.Is(err, ErrIndexSequenceReused) {
		t.Fatalf("same sequence, different content: %v", err)
	}
	env.recreateSource()
	env.publish(baseIndex(4, inDays(30)))
	if _, err := env.sync(); !errors.Is(err, ErrIndexRollback) {
		t.Fatalf("rollback after delete+add must be rejected by the persisted ratchet, got %v", err)
	}
	env.publish(baseIndex(10, inDays(30)))
	if _, err := env.sync(); err != nil {
		t.Fatalf("newer sequence: %v", err)
	}
	if got, _ := store.GetIndexRatchet(ctx, old.IndexURL); got.MaxSequence != 10 {
		t.Fatalf("ratchet = %+v, want sequence 10", got)
	}
}
