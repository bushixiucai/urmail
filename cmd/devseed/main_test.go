package main

import (
	"context"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	// Registers the "sqlite" driver (same registration the product uses) and
	// provides the migration helper the main flow applies before seeding.
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

const secretMarker = "s3cret-password-marker"

// loopbackListener opens a connectable loopback listener and counts accepted
// connections, so tests can prove a refused target never dialed.
func loopbackListener(t *testing.T) (addr string, accepted func() int, closeFn func()) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	count := make(chan int, 64)
	go func() {
		n := 0
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			n++
			count <- n
			conn.Close()
		}
	}()
	return ln.Addr().String(), func() int {
		select {
		case n := <-count:
			return n
		default:
			return 0
		}
	}, func() { ln.Close() }
}

// A refused target must be rejected BEFORE any connection attempt: even when
// the (wrong) target address is a live loopback listener, zero connections
// may arrive, and the refusal error must not leak credentials.
func TestRefusedPGTargetsNeverDial(t *testing.T) {
	addr, accepted, closeFn := loopbackListener(t)
	defer closeFn()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	dsn := "postgres://" + devPGUser + ":" + secretMarker + "@" + host + ":" + port + "/postgres"

	cases := []struct {
		name string
		dsn  string
	}{
		{"wrong database", dsn},
		{"multi-host", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1:" + port + "," + host + ":5432/urmail_development"},
		{"hostaddr override", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1:" + port + "/urmail_development?hostaddr=127.0.0.1"},
		{"host override", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1:" + port + "/urmail_development?host=" + host},
		{"port override", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1/urmail_development?port=" + port},
		{"options override", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1:" + port + "/urmail_development?options=-c%20search_path hacker"},
		{"service file", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1:" + port + "/urmail_development?service=prod"},
		{"keyword form", "host=127.0.0.1 dbname=urmail_development user=" + devPGUser + " password=" + secretMarker},
		{"wrong user", "postgres://admin:" + secretMarker + "@127.0.0.1:" + port + "/urmail_development"},
		{"non-loopback", "postgres://" + devPGUser + ":" + secretMarker + "@db.internal.example:5432/urmail_development"},
		{"fragment", "postgres://" + devPGUser + ":" + secretMarker + "@127.0.0.1:" + port + "/urmail_development#frag"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tgt, err := validateTarget(context.Background(), tc.dsn)
			if err == nil {
				t.Fatalf("expected refusal for %s, got endpoint %q", tc.name, tgt.endpoint)
			}
			if !strings.Contains(err.Error(), "refused") {
				t.Fatalf("refusal error should be marked refused: %v", err)
			}
			if strings.Contains(err.Error(), secretMarker) {
				t.Fatalf("refusal error leaked credentials: %v", err)
			}
			if tgt != nil {
				t.Fatalf("refused target must not produce an openable target")
			}
		})
	}
	if got := accepted(); got != 0 {
		t.Fatalf("refused targets dialed the listener %d time(s)", got)
	}
}

// The known development entry (exactly what scripts/dev.sh exports) is the
// only accepted postgres shape.
func TestAcceptedPGTargetIsTheDevEntry(t *testing.T) {
	legal := []string{
		"postgres://urmail:pw@127.0.0.1:56002/urmail_development?sslmode=disable",
		"postgres://urmail:pw@127.0.0.1:56002/urmail_development",
		"postgresql://urmail:pw@localhost:56002/urmail_development?sslmode=disable",
		"postgres://urmail:pw@[::1]:56002/urmail_development",
	}
	for _, dsn := range legal {
		tgt, err := validateTarget(context.Background(), dsn)
		if err != nil {
			t.Fatalf("dev entry %q must be accepted: %v", dsn, err)
		}
		if tgt.kind != "pg" {
			t.Fatalf("expected pg kind for %q", dsn)
		}
		if strings.Contains(tgt.endpoint, "pw@") {
			t.Fatalf("sanitized endpoint leaked credentials: %s", tgt.endpoint)
		}
	}
}

// sqlite isolation: fresh files inside the roots are fine; outside-root
// paths, symlink escapes, and pre-existing foreign databases (even inside a
// root, marker alone does not authorize arbitrary existing libraries) are
// refused before any write.
func TestSQLiteIsolation(t *testing.T) {
	root := t.TempDir()
	t.Setenv(sqliteRootsVar, root)

	// t.TempDir() is always under os.TempDir() (sanctioned by construction),
	// so the true outside-root cases live under the package directory.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	outsideDir := filepath.Join(cwd, "test-outside-isolation")
	if err := os.MkdirAll(outsideDir, 0o700); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(outsideDir) })
	outside := filepath.Join(outsideDir, "outside.db")

	t.Run("fresh inside root accepted", func(t *testing.T) {
		tgt, err := validateTarget(context.Background(), filepath.Join(root, "fresh.db"))
		if err != nil {
			t.Fatalf("fresh file inside root must be accepted: %v", err)
		}
		if tgt.kind != "sqlite" {
			t.Fatalf("expected sqlite kind")
		}
	})

	t.Run("outside root refused", func(t *testing.T) {
		if _, err := validateTarget(context.Background(), outside); err == nil {
			t.Fatalf("path outside isolation roots must be refused")
		}
	})

	t.Run("symlink escape refused", func(t *testing.T) {
		if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
			t.Fatalf("seed outside file: %v", err)
		}
		link := filepath.Join(root, "escape.db")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := validateTarget(context.Background(), link); err == nil {
			t.Fatalf("symlink escape must be refused")
		}
	})

	// A symlink INSIDE the root is refused too — even when its target is a
	// devseed-managed database inside the same root. Links are not accepted
	// anywhere in the path; opening always goes through the confined
	// construction, never the caller's link path.
	t.Run("in-root final symlink to managed database refused", func(t *testing.T) {
		managed := filepath.Join(root, "managed.db")
		mdb, err := sql.Open("sqlite", managed)
		if err != nil {
			t.Fatalf("open managed: %v", err)
		}
		if _, err := mdb.ExecContext(context.Background(),
			"CREATE TABLE IF NOT EXISTS "+markerTable+" (created_at_utc TEXT NOT NULL)"); err != nil {
			t.Fatalf("marker: %v", err)
		}
		mdb.Close()
		link := filepath.Join(root, "alias.db")
		if err := os.Symlink(managed, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := validateTarget(context.Background(), link); err == nil {
			t.Fatalf("in-root symlink to a managed database must be refused")
		}
	})

	// An intermediate directory symlink is refused before any component of
	// the path is opened.
	t.Run("in-root intermediate directory symlink refused", func(t *testing.T) {
		inner := filepath.Join(root, "realdir")
		if err := os.MkdirAll(inner, 0o700); err != nil {
			t.Fatalf("mkdir inner: %v", err)
		}
		dirLink := filepath.Join(root, "dirlink")
		if err := os.Symlink(inner, dirLink); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := validateTarget(context.Background(), filepath.Join(dirLink, "dev.db")); err == nil {
			t.Fatalf("intermediate directory symlink must be refused")
		}
	})

	t.Run("relative path refused", func(t *testing.T) {
		if _, err := validateTarget(context.Background(), "relative/dev.db"); err == nil {
			t.Fatalf("relative sqlite path must be refused")
		}
	})

	t.Run("existing foreign database refused before write", func(t *testing.T) {
		foreign := filepath.Join(root, "foreign.db")
		db, err := sql.Open("sqlite", foreign)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		if _, err := db.ExecContext(context.Background(), "CREATE TABLE production_ish(id INTEGER); INSERT INTO production_ish VALUES (1)"); err != nil {
			t.Fatalf("seed foreign: %v", err)
		}
		db.Close()
		before, err := os.ReadFile(foreign)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if _, err := validateTarget(context.Background(), foreign); err == nil {
			t.Fatalf("foreign database without marker must be refused")
		}
		after, err := os.ReadFile(foreign)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if string(before) != string(after) {
			t.Fatalf("foreign database bytes changed during validation")
		}
	})
}

// The full happy path: migrate + marker + fixtures, then a second run is a
// no-op (idempotent), and the marker authorizes the re-open.
func TestSeedHappyPathAndIdempotency(t *testing.T) {
	root := t.TempDir()
	t.Setenv(sqliteRootsVar, root)
	file := filepath.Join(root, "dev.db")

	ctx := context.Background()
	// Mirror the main flow's real ordering: validate the fresh target first,
	// then open + migrate + marker, seed, and finally prove a re-open of the
	// now non-empty database is authorized by the marker.
	if _, err := validateTarget(context.Background(), file); err != nil {
		t.Fatalf("fresh target must validate: %v", err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("abs repo root: %v", err)
	}
	if err := sqlitedb.Migrate(ctx, db, os.DirFS(repoRoot), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE IF NOT EXISTS "+markerTable+" (created_at_utc TEXT NOT NULL)"); err != nil {
		t.Fatalf("marker: %v", err)
	}
	if err := seedFixtures(ctx, db, false); err != nil {
		t.Fatalf("first seed: %v", err)
	}
	// Re-open scenario: the non-empty managed database must validate again.
	if _, err := validateTarget(context.Background(), file); err != nil {
		t.Fatalf("managed database must re-validate: %v", err)
	}
	var brands int
	if err := db.QueryRowContext(context.Background(), "SELECT count(*) FROM brands WHERE id IN (40,41,42)").Scan(&brands); err != nil {
		t.Fatalf("count brands: %v", err)
	}
	if brands != 3 {
		t.Fatalf("expected 3 brands, got %d", brands)
	}
	var mailboxes int
	if err := db.QueryRowContext(context.Background(), "SELECT count(*) FROM mailboxes WHERE address='alice@brand174.test'").Scan(&mailboxes); err != nil {
		t.Fatalf("count mailboxes: %v", err)
	}
	if mailboxes != 1 {
		t.Fatalf("expected 1 mailbox, got %d", mailboxes)
	}
	if err := seedFixtures(ctx, db, false); err != nil {
		t.Fatalf("second seed (idempotent): %v", err)
	}
	if err := db.QueryRowContext(context.Background(), "SELECT count(*) FROM brands WHERE id IN (40,41,42)").Scan(&brands); err != nil {
		t.Fatalf("recount brands: %v", err)
	}
	if brands != 3 {
		t.Fatalf("idempotent run changed row set: %d brands", brands)
	}
}

// A setup-initialized dev database already holds slug='default' (name
// 'default', id != 42) from cmd/urmailctl setup before the seeder runs. The
// negative leg proves that constraint is real: inserting the fixture brand 42
// row blindly violates brands_slug_key — the exact CI first-error. The
// positive leg proves seeding survives it: no dial-out, the setup row keeps
// its id, only the display name the browser specs assert on is taken over,
// the remaining fixtures still land, and a second run stays idempotent.
func TestSeedSurvivesSetupDefaultBrandRow(t *testing.T) {
	root := t.TempDir()
	t.Setenv(sqliteRootsVar, root)
	file := filepath.Join(root, "dev.db")

	ctx := context.Background()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("abs repo root: %v", err)
	}
	if err := sqlitedb.Migrate(ctx, db, os.DirFS(repoRoot), "migrations_sqlite"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+markerTable+" (created_at_utc TEXT NOT NULL)"); err != nil {
		t.Fatalf("marker: %v", err)
	}

	// Negative leg: seed the product setup row exactly as cmd/urmailctl
	// setup would have left it, then prove the blind fixture INSERT is the
	// recorded CI failure against the slug unique constraint.
	if _, err := db.ExecContext(ctx, "INSERT INTO brands(slug,name) VALUES('default','default')"); err != nil {
		t.Fatalf("seed setup row: %v", err)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(42,'default','Default174 Brand','{}',NULL,NULL,NULL,'active')")
	if err == nil {
		t.Fatalf("blind fixture insert must violate the slug unique constraint (the CI first-error), got nil error")
	}
	// Clean the partial insert if the engine wrote nothing; on SQLite a
	// failed insert leaves no row, but assert rather than assume.
	var partial int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM brands WHERE id=42").Scan(&partial); err != nil {
		t.Fatalf("count partial: %v", err)
	}
	if partial != 0 {
		t.Fatalf("failed insert must leave no row, found %d", partial)
	}

	// Positive leg: the seeder survives the setup-owned slug.
	if err := seedFixtures(ctx, db, false); err != nil {
		t.Fatalf("seed on setup-initialized database: %v", err)
	}
	var setupID int64
	var setupName string
	if err := db.QueryRowContext(ctx, "SELECT id, name FROM brands WHERE slug='default'").Scan(&setupID, &setupName); err != nil {
		t.Fatalf("read default brand: %v", err)
	}
	if setupID == 42 {
		t.Fatalf("setup row id must survive, got the fixture id 42")
	}
	if setupName != "Default174 Brand" {
		t.Fatalf("fixture must take over the display name, got %q", setupName)
	}
	var fixtureBrands int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM brands WHERE id IN (40,41)").Scan(&fixtureBrands); err != nil {
		t.Fatalf("count fixture brands: %v", err)
	}
	if fixtureBrands != 2 {
		t.Fatalf("expected fixture brands 40 and 41, got %d", fixtureBrands)
	}
	var totalBrands int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM brands").Scan(&totalBrands); err != nil {
		t.Fatalf("count all brands: %v", err)
	}
	if totalBrands != 3 {
		t.Fatalf("expected setup row + brands 40/41 = 3 rows, got %d", totalBrands)
	}
	var mailboxes int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM mailboxes WHERE address='alice@brand174.test'").Scan(&mailboxes); err != nil {
		t.Fatalf("count mailboxes: %v", err)
	}
	if mailboxes != 1 {
		t.Fatalf("expected 1 mailbox, got %d", mailboxes)
	}
	if err := seedFixtures(ctx, db, false); err != nil {
		t.Fatalf("second seed (idempotent): %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM brands WHERE slug='default' AND name='Default174 Brand'").Scan(&totalBrands); err != nil {
		t.Fatalf("recount default brand: %v", err)
	}
	if totalBrands != 1 {
		t.Fatalf("idempotent run changed the default brand: %d", totalBrands)
	}
}
