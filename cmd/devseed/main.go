// devseed seeds the development stack (scripts/dev.sh) with the synthetic
// brand174 fixtures the browser e2e specs (web/e2e/brand174-render.spec.ts)
// require, mirroring the internal/api harness recipe exactly: brands 40/41/42,
// brand hosts, brand settings, platform admin 200, tenant 50, domain 45
// (provisioned), mailbox 30 alice@brand174.test. Test tooling; not part of
// the product.
//
// Fail-closed by design — every check below runs BEFORE any connection or
// write:
//   - The target DSN comes from the URMAIL_DATABASE_URL environment variable
//     only (never argv, never logged). Errors name the sanitized endpoint
//     (host:port/db or file path), never credentials.
//   - postgres targets must be the known isolated development entry: URL form
//     only (keyword DSNs refused), exactly one loopback host (127.0.0.1, ::1,
//     localhost; no multi-host), user "urmail", database "urmail_development",
//     and no query parameters besides sslmode=disable. Anything that could
//     redirect the driver's real connection target (hostaddr/host/port/options/
//     service/... overrides, extra hosts) is refused before dialing.
//   - sqlite targets must be absolute paths inside a sanctioned isolation root
//     (os.TempDir() or URMAIL_DEVSEED_SQLITE_ROOTS), resolving to a real path
//     under that root (symlink escapes refused). A pre-existing database file
//     is only accepted when it carries this tool's devseed_marker table — the
//     marker alone never authorizes a database outside the roots.
//
// Idempotent: rows that already exist are left untouched (check-then-insert
// by primary key), so repeated `make dev` runs are safe.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

const (
	devPGUser       = "urmail"
	devPGDatabase   = "urmail_development"
	markerTable     = "devseed_marker"
	dsnEnvVar       = "URMAIL_DATABASE_URL"
	sqliteRootsVar  = "URMAIL_DEVSEED_SQLITE_ROOTS"
	refusedExitCode = 2
)

// errRefused marks a fail-closed target rejection (no connection was opened,
// nothing was written).
var errRefused = errors.New("refused target")

type target struct {
	kind     string // "pg" | "sqlite"
	dsn      string // pg: connection URL (contains credentials; never printed)
	file     string // sqlite: resolved real path
	endpoint string // sanitized, printable endpoint (no credentials)
}

func main() {
	migrationsRoot := flag.String("migrations-root", ".", "repo root holding migrations_sqlite/ (sqlite target only)")
	migrateOnly := flag.Bool("migrate-only", false, "apply SQLite migrations only (sqlite target), seed nothing")
	flag.Parse()

	dsn := os.Getenv(dsnEnvVar)
	if strings.TrimSpace(dsn) == "" {
		fmt.Fprintf(os.Stderr, "devseed: %s is required (target DSN is read from the environment, never argv)\n", dsnEnvVar)
		os.Exit(refusedExitCode)
	}
	tgt, err := validateTarget(dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devseed: %v\n", err)
		os.Exit(refusedExitCode)
	}
	if *migrateOnly && tgt.kind != "sqlite" {
		fmt.Fprintln(os.Stderr, "devseed: -migrate-only applies to sqlite file targets only")
		os.Exit(refusedExitCode)
	}

	ctx := context.Background()
	var db *sql.DB
	if tgt.kind == "pg" {
		db, err = sql.Open("pgx", tgt.dsn)
	} else {
		db, err = sql.Open("sqlite", tgt.file)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "devseed open %s: %v\n", tgt.endpoint, err)
		os.Exit(1)
	}
	defer db.Close()

	if tgt.kind == "sqlite" {
		if err := sqlitedb.Migrate(ctx, db, os.DirFS(*migrationsRoot), "migrations_sqlite"); err != nil {
			fmt.Fprintf(os.Stderr, "devseed migrate %s: %v\n", tgt.endpoint, err)
			os.Exit(1)
		}
		if !*migrateOnly {
			if _, err := db.ExecContext(ctx,
				"CREATE TABLE IF NOT EXISTS "+markerTable+" (created_at_utc TEXT NOT NULL)"); err != nil {
				fmt.Fprintf(os.Stderr, "devseed marker %s: %v\n", tgt.endpoint, err)
				os.Exit(1)
			}
		}
	}
	if *migrateOnly {
		fmt.Println("DEVSEED-MIGRATED-ONLY", tgt.endpoint)
		return
	}

	if err := seedFixtures(ctx, db); err != nil {
		fmt.Fprintf(os.Stderr, "devseed seed %s: %v\n", tgt.endpoint, err)
		os.Exit(1)
	}
	fmt.Println("DEVSEED-OK", tgt.endpoint)
}

// validateTarget runs the full fail-closed gate. Pure: no network, no file
// writes; sqlite existence/marker checks open read-only at most.
func validateTarget(dsn string) (*target, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return validatePGTarget(dsn)
	}
	if strings.HasPrefix(dsn, "file:") {
		return nil, fmt.Errorf("%w: sqlite DSN must be a plain absolute file path, not a URI", errRefused)
	}
	if dsn != strings.TrimSpace(dsn) || strings.ContainsAny(dsn, " \t\n") {
		return nil, fmt.Errorf("%w: keyword-style DSNs are not accepted (unknown connection method)", errRefused)
	}
	return validateSQLiteTarget(dsn)
}

// validatePGTarget accepts only the known isolated development entry: URL
// form, one loopback host, user/database identity fixed, and no query keys
// beyond sslmode=disable — any key that could override the driver's real
// connection target (hostaddr, host, port, options, service, ...) or select
// a different connection method is a refusal.
func validatePGTarget(dsn string) (*target, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("%w: unparseable postgres URL", errRefused)
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: fragment not accepted", errRefused)
	}
	if strings.Contains(u.Host, ",") {
		return nil, fmt.Errorf("%w: multi-host targets not accepted", errRefused)
	}
	if strings.Contains(u.Host, ":") && !strings.Contains(u.Host, "]:") && u.Port() == "" {
		// A colon without a valid numeric port means a malformed or
		// non-numeric port on the connection target.
		return nil, fmt.Errorf("%w: invalid port on postgres host", errRefused)
	}
	if u.User == nil || u.User.Username() != devPGUser {
		return nil, fmt.Errorf("%w: postgres user must be %q", errRefused, devPGUser)
	}
	switch u.Hostname() {
	case "127.0.0.1", "::1", "localhost":
	default:
		return nil, fmt.Errorf("%w: postgres host %q is not loopback", errRefused, u.Hostname())
	}
	if strings.TrimPrefix(u.Path, "/") != devPGDatabase {
		return nil, fmt.Errorf("%w: postgres database must be %q", errRefused, devPGDatabase)
	}
	for key := range u.Query() {
		if key != "sslmode" {
			return nil, fmt.Errorf("%w: postgres query parameter %q not accepted (connection-target override surface)", errRefused, key)
		}
	}
	if q := u.Query().Get("sslmode"); q != "" && q != "disable" {
		return nil, fmt.Errorf("%w: sslmode %q not accepted", errRefused, q)
	}
	return &target{
		kind:     "pg",
		dsn:      dsn,
		endpoint: fmt.Sprintf("pg:%s/%s", u.Host, devPGDatabase),
	}, nil
}

// sqliteIsolationRoots returns the sanctioned absolute roots (real paths).
func sqliteIsolationRoots() ([]string, error) {
	roots := []string{os.TempDir()}
	if extra := os.Getenv(sqliteRootsVar); extra != "" {
		roots = append(roots, filepath.SplitList(extra)...)
	}
	real := make([]string, 0, len(roots))
	for _, r := range roots {
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			return nil, err
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
		real = append(real, resolved)
	}
	return real, nil
}

func underRoot(realPath, root string) bool {
	return realPath == root || strings.HasPrefix(realPath, root+string(filepath.Separator))
}

// validateSQLiteTarget: absolute path inside a sanctioned isolation root,
// resolving to a real path under that root (symlink escapes refused). A
// pre-existing non-empty database file must carry this tool's marker table —
// checked read-only — before any writable open.
func validateSQLiteTarget(path string) (*target, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: sqlite path must be absolute", errRefused)
	}
	roots, err := sqliteIsolationRoots()
	if err != nil {
		return nil, fmt.Errorf("%w: isolation roots unavailable: %v", errRefused, err)
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("%w: parent directory does not resolve: %s", errRefused, filepath.Dir(path))
	}
	inside := false
	for _, root := range roots {
		if underRoot(realDir, root) {
			inside = true
			break
		}
	}
	if !inside {
		return nil, fmt.Errorf("%w: sqlite path is outside the sanctioned isolation roots", errRefused)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: sqlite path is a symbolic link", errRefused)
	}
	realFile := path
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		realFile, err = filepath.EvalSymlinks(path)
		if err != nil || !underRoot(realFile, realDir) {
			return nil, fmt.Errorf("%w: sqlite file resolves outside its isolation root", errRefused)
		}
		ro, err := sql.Open("sqlite", "file:"+realFile+"?mode=ro")
		if err != nil {
			return nil, fmt.Errorf("%w: existing database is not readable: %s", errRefused, filepath.Base(realFile))
		}
		defer ro.Close()
		var count int
		if err := ro.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", markerTable).Scan(&count); err != nil || count == 0 {
			return nil, fmt.Errorf("%w: existing database %s has no %s table (not a devseed-managed database)", errRefused, filepath.Base(realFile), markerTable)
		}
	}
	return &target{
		kind:     "sqlite",
		file:     realFile,
		endpoint: "sqlite:" + realFile,
	}, nil
}

// seedFixtures mirrors the internal/api harness recipe exactly, check-then-
// insert by primary key so repeated runs are safe.
func seedFixtures(ctx context.Context, db *sql.DB) error {
	panelHash, err := panelpassword.Hash("b174-synthetic-password")
	if err != nil {
		return fmt.Errorf("panel hash: %w", err)
	}
	mailboxHash, err := domainMail.HashPassword("slice1-mailbox-password")
	if err != nil {
		return fmt.Errorf("mailbox hash: %w", err)
	}
	nowUs := time.Now().UnixMicro()

	type seed struct {
		name   string
		check  string
		insert string
	}
	seeds := []seed{
		{
			name:   "brand 40 console174",
			check:  "SELECT count(*) FROM brands WHERE id=40",
			insert: "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(40,'console174','Brand174 Console','{\"primary\":\"#0af\"}','https://cdn.test/console174.png',NULL,'#0af','active')",
		},
		{
			name:   "brand 41 mail174",
			check:  "SELECT count(*) FROM brands WHERE id=41",
			insert: "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(41,'mail174','Brand174 Mail','{\"primary\":\"#f70\"}','https://cdn.test/mail174.png',NULL,'#f70','active')",
		},
		{
			name:   "brand 42 default",
			check:  "SELECT count(*) FROM brands WHERE id=42",
			insert: "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(42,'default','Default174 Brand','{}',NULL,NULL,NULL,'active')",
		},
		{
			name:   "brand host mail.brand174.test",
			check:  "SELECT count(*) FROM brand_hosts WHERE hostname='mail.brand174.test'",
			insert: "INSERT INTO brand_hosts(hostname,brand_id,status) VALUES('mail.brand174.test',41,'active')",
		},
		{
			name:   "brand host console.brand174.test",
			check:  "SELECT count(*) FROM brand_hosts WHERE hostname='console.brand174.test'",
			insert: "INSERT INTO brand_hosts(hostname,brand_id,status) VALUES('console.brand174.test',40,'active')",
		},
		{
			name:   "brand 40 settings",
			check:  "SELECT count(*) FROM settings WHERE scope='brand' AND scope_id=40 AND key='accent'",
			insert: "INSERT INTO settings(scope,scope_id,key,value) VALUES('brand',40,'accent','#0af'),('brand',40,'login_banner','B174')",
		},
		{
			name:   "brand 41 settings",
			check:  "SELECT count(*) FROM settings WHERE scope='brand' AND scope_id=41 AND key='accent'",
			insert: "INSERT INTO settings(scope,scope_id,key,value) VALUES('brand',41,'accent','#f70')",
		},
		{
			name:   "platform admin 200",
			check:  "SELECT count(*) FROM users WHERE id=200",
			insert: fmt.Sprintf(`INSERT INTO users(id,email,password_hash,display_name,locale,timezone,status,mfa_enabled,credential_version,created_at) VALUES(200,'admin@brand174.test','%s','Admin174','en','UTC','active',0,1,%d)`, panelHash, nowUs),
		},
		{
			name:   "platform admin membership 200",
			check:  "SELECT count(*) FROM platform_admins WHERE user_id=200",
			insert: "INSERT INTO platform_admins(user_id) VALUES(200)",
		},
		{
			name:   "tenant 50",
			check:  "SELECT count(*) FROM tenants WHERE id=50",
			insert: "INSERT INTO tenants(id,brand_id,name,slug,status) VALUES(50,40,'Brand174Tenant','brand174-tenant','active')",
		},
		{
			name:   "domain 45",
			check:  "SELECT count(*) FROM domains WHERE id=45",
			insert: fmt.Sprintf(`INSERT INTO domains(id,tenant_id,fqdn,status,verification_token,verified_at,provisioning_state) VALUES(45,50,'brand174.test','active','tok',%d,'pending')`, nowUs),
		},
		{
			// Explicit UPDATE only: the provisioning trigger forces 'pending'
			// at INSERT; UPDATE models an already-provisioned domain (the
			// same slice1 fixture convention the harness uses).
			name:   "domain 45 ready",
			check:  "SELECT count(*) FROM domains WHERE id=45 AND provisioning_state='ready'",
			insert: "UPDATE domains SET provisioning_state='ready' WHERE id=45",
		},
		{
			name:   "mailbox 30 alice",
			check:  "SELECT count(*) FROM mailboxes WHERE id=30",
			insert: fmt.Sprintf(`INSERT INTO mailboxes(id,tenant_id,domain_id,local_part,address,password_hash,quota_bytes,bytes_used,status,send_enabled) VALUES(30,50,45,'alice','alice@brand174.test','%s',8192,0,'active',1)`, mailboxHash),
		},
	}

	for _, s := range seeds {
		var existing int
		if err := db.QueryRowContext(ctx, s.check).Scan(&existing); err != nil {
			return fmt.Errorf("check %s: %w", s.name, err)
		}
		if existing > 0 {
			continue
		}
		if _, err := db.ExecContext(ctx, s.insert); err != nil {
			return fmt.Errorf("insert %s: %w", s.name, err)
		}
	}
	return nil
}
