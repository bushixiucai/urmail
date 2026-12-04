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
//     under that root (symlink escapes refused — resolution happens through
//     filepath.EvalSymlinks plus an under-root re-check, never through direct
//     Stat/Lstat on the caller-controlled path). A pre-existing database file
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
	"strconv"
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
	failedExitCode  = 1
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
	ctx := context.Background()
	tgt, err := validateTarget(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devseed: %v\n", err)
		os.Exit(refusedExitCode)
	}
	if *migrateOnly && tgt.kind != "sqlite" {
		fmt.Fprintln(os.Stderr, "devseed: -migrate-only applies to sqlite file targets only")
		os.Exit(refusedExitCode)
	}

	// All resources are opened and closed inside runTarget; main never exits
	// while a defer is pending.
	if err := runTarget(ctx, tgt, *migrationsRoot, *migrateOnly); err != nil {
		fmt.Fprintf(os.Stderr, "devseed %s: %v\n", tgt.endpoint, err)
		if errors.Is(err, errRefused) {
			os.Exit(refusedExitCode)
		}
		os.Exit(failedExitCode)
	}
}

// runTarget opens the validated target, closes it on return, applies the
// sqlite migrations/marker when applicable, and seeds the fixtures.
func runTarget(ctx context.Context, tgt *target, migrationsRoot string, migrateOnly bool) error {
	var db *sql.DB
	var err error
	if tgt.kind == "pg" {
		db, err = sql.Open("pgx", tgt.dsn)
	} else {
		db, err = sql.Open("sqlite", tgt.file)
	}
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = db.Close() }()

	if tgt.kind == "sqlite" {
		if err := sqlitedb.Migrate(ctx, db, os.DirFS(migrationsRoot), "migrations_sqlite"); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
		if !migrateOnly {
			if _, err := db.ExecContext(ctx,
				"CREATE TABLE IF NOT EXISTS "+markerTable+" (created_at_utc TEXT NOT NULL)"); err != nil {
				return fmt.Errorf("marker: %w", err)
			}
		}
	}
	if migrateOnly {
		fmt.Println("DEVSEED-MIGRATED-ONLY", tgt.endpoint)
		return nil
	}
	if err := seedFixtures(ctx, db, tgt.kind == "pg"); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	fmt.Println("DEVSEED-OK", tgt.endpoint)
	return nil
}

// validateTarget runs the full fail-closed gate. Pure with respect to the
// caller-controlled target: no network, no writes; the only filesystem reads
// are the sanitized isolation-root resolution and a read-only marker lookup.
func validateTarget(ctx context.Context, dsn string) (*target, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return validatePGTarget(dsn)
	}
	if strings.HasPrefix(dsn, "file:") {
		return nil, fmt.Errorf("%w: sqlite DSN must be a plain absolute file path, not a URI", errRefused)
	}
	if dsn != strings.TrimSpace(dsn) || strings.ContainsAny(dsn, " \t\n") {
		return nil, fmt.Errorf("%w: keyword-style DSNs are not accepted (unknown connection method)", errRefused)
	}
	return validateSQLiteTarget(ctx, dsn)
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
	resolvedRoots := make([]string, 0, len(roots))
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
		resolvedRoots = append(resolvedRoots, resolved)
	}
	return resolvedRoots, nil
}

func underRoot(realPath, root string) bool {
	return realPath == root || strings.HasPrefix(realPath, root+string(filepath.Separator))
}

// validateSQLiteTarget: absolute path inside a sanctioned isolation root.
// Every path component is checked component-wise through os.Root (scoped to
// the resolved root) with Lstat, so a symbolic link ANYWHERE in the path —
// final component even when it points inside the root, or an intermediate
// directory link — is refused; ".." components are refused as root-escape
// attempts. The caller-controlled path itself is never handed to Stat/Lstat
// and never reopened: the pre-existing database marker check and every later
// operation run on the confined construction realDir+"/"+cleanRel. A
// pre-existing database file must carry this tool's marker table — checked
// via a read-only connection — before any writable open.
func validateSQLiteTarget(ctx context.Context, path string) (*target, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("%w: sqlite path must be absolute", errRefused)
	}
	roots, err := sqliteIsolationRoots()
	if err != nil {
		return nil, fmt.Errorf("%w: isolation roots unavailable: %w", errRefused, err)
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
	rel, err := filepath.Rel(realDir, path)
	if err != nil {
		return nil, fmt.Errorf("%w: sqlite path is not relative to its resolved root", errRefused)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for _, part := range parts {
		if part == ".." {
			return nil, fmt.Errorf("%w: sqlite path must not traverse out of the isolation root", errRefused)
		}
	}
	rootFD, err := os.OpenRoot(realDir)
	if err != nil {
		return nil, fmt.Errorf("%w: isolation root %s is not operable", errRefused, filepath.Base(realDir))
	}
	defer func() { _ = rootFD.Close() }()
	acc := "."
	for i, part := range parts {
		acc = filepath.Join(acc, part)
		info, lstatErr := rootFD.Lstat(acc)
		if lstatErr != nil {
			if i == len(parts)-1 && os.IsNotExist(lstatErr) {
				// Fresh creation: the final component does not exist yet; the
				// writable open and migration in runTarget create it inside
				// the validated root.
				break
			}
			return nil, fmt.Errorf("%w: sqlite path component %q does not resolve", errRefused, part)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: sqlite path component %q is a symbolic link (links are not accepted anywhere in the path)", errRefused, part)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, fmt.Errorf("%w: sqlite path component %q is not a directory", errRefused, part)
		}
	}
	// Confined construction: realDir is the resolved sanctioned root and rel
	// carries no "..", so this path is provably inside the root — the raw
	// caller-controlled string is never opened.
	realFile := filepath.Join(realDir, rel)
	last := parts[len(parts)-1]
	exists := true
	if _, lstatErr := rootFD.Lstat(rel); lstatErr != nil {
		if os.IsNotExist(lstatErr) {
			exists = false
		} else {
			return nil, fmt.Errorf("%w: sqlite file %q does not resolve", errRefused, last)
		}
	}
	if exists {
		ro, err := sql.Open("sqlite", "file:"+realFile+"?mode=ro")
		if err != nil {
			return nil, fmt.Errorf("%w: existing database is not readable: %s", errRefused, last)
		}
		var count int
		queryErr := ro.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", markerTable).Scan(&count)
		closeErr := ro.Close()
		if queryErr != nil || count == 0 {
			return nil, fmt.Errorf("%w: existing database %s has no %s table (not a devseed-managed database)", errRefused, last, markerTable)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("%w: closing read-only check on %s: %w", errRefused, last, closeErr)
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
func seedFixtures(ctx context.Context, db *sql.DB, isPG bool) error {
	panelHash, err := panelpassword.Hash("b174-synthetic-password")
	if err != nil {
		return fmt.Errorf("panel hash: %w", err)
	}
	mailboxHash, err := domainMail.HashPassword("slice1-mailbox-password")
	if err != nil {
		return fmt.Errorf("mailbox hash: %w", err)
	}
	nowUs := time.Now().UnixMicro()
	nowExpr := strconv.FormatInt(nowUs, 10)
	boolFalse, boolTrue := "0", "1"
	brand40Settings := `('brand',40,'accent','#0af'),('brand',40,'login_banner','B174')`
	brand41Settings := `('brand',41,'accent','#f70')`
	if isPG {
		nowExpr = "now()"
		boolFalse, boolTrue = "false", "true"
		brand40Settings = `('brand',40,'accent','"#0af"'),('brand',40,'login_banner','"B174"')`
		brand41Settings = `('brand',41,'accent','"#f70"')`
	}

	type seed struct {
		name           string
		check          string
		insert         string
		asPlatformRole bool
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
			// The product setup path (cmd/urmailctl setup) upserts
			// slug='default' before this tool runs on a dev database, so the
			// existence check must cover the slug, not only the fixture id:
			// checking id=42 alone would INSERT into the brands_slug_key
			// unique constraint (CI first-error, SQLSTATE 23505).
			name:   "brand 42 default",
			check:  "SELECT count(*) FROM brands WHERE id=42 OR slug='default'",
			insert: "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(42,'default','Default174 Brand','{}',NULL,NULL,NULL,'active')",
		},
		{
			// When the setup row already owns slug='default' the entry above
			// is skipped and the browser-spec default fallback row is that
			// setup row. Take over only its display name (the specs assert
			// the "Default174 Brand" title), leaving its id and every other
			// column untouched, so the setup record survives. Explicit
			// check-then-UPDATE only: no UPSERT, and any other conflict
			// still fails closed.
			name:   "brand default display name",
			check:  "SELECT count(*) FROM brands WHERE slug='default' AND name='Default174 Brand'",
			insert: "UPDATE brands SET name='Default174 Brand' WHERE slug='default'",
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
			insert: "INSERT INTO settings(scope,scope_id,key,value) VALUES" + brand40Settings,
		},
		{
			name:   "brand 41 settings",
			check:  "SELECT count(*) FROM settings WHERE scope='brand' AND scope_id=41 AND key='accent'",
			insert: "INSERT INTO settings(scope,scope_id,key,value) VALUES" + brand41Settings,
		},
		{
			name:   "platform admin 200",
			check:  "SELECT count(*) FROM users WHERE id=200",
			insert: fmt.Sprintf(`INSERT INTO users(id,email,password_hash,display_name,locale,timezone,status,mfa_enabled,credential_version,created_at) VALUES(200,'admin@brand174.test','%s','Admin174','en','UTC','active',%s,1,%s)`, panelHash, boolFalse, nowExpr),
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
			insert: fmt.Sprintf(`INSERT INTO domains(id,tenant_id,fqdn,status,verification_token,verified_at,provisioning_state) VALUES(45,50,'brand174.test','active','tok',%s,'pending')`, nowExpr),
		},
		{
			// Explicit UPDATE only: the provisioning trigger forces 'pending'
			// at INSERT; UPDATE models an already-provisioned domain (the
			// same slice1 fixture convention the harness uses).
			name:           "domain 45 ready",
			check:          "SELECT count(*) FROM domains WHERE id=45 AND provisioning_state='ready'",
			insert:         "UPDATE domains SET provisioning_state='ready' WHERE id=45",
			asPlatformRole: true,
		},
		{
			name:   "mailbox 30 alice",
			check:  "SELECT count(*) FROM mailboxes WHERE id=30",
			insert: fmt.Sprintf(`INSERT INTO mailboxes(id,tenant_id,domain_id,local_part,address,password_hash,quota_bytes,bytes_used,status,send_enabled) VALUES(30,50,45,'alice','alice@brand174.test','%s',8192,0,'active',%s)`, mailboxHash, boolTrue),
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
		if isPG && s.asPlatformRole {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return fmt.Errorf("begin %s: %w", s.name, err)
			}
			if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE urmail_platform"); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("role %s: %w", s.name, err)
			}
			if _, err := tx.ExecContext(ctx, s.insert); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("insert %s: %w", s.name, err)
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit %s: %w", s.name, err)
			}
			continue
		}
		if _, err := db.ExecContext(ctx, s.insert); err != nil {
			return fmt.Errorf("insert %s: %w", s.name, err)
		}
	}
	return nil
}
