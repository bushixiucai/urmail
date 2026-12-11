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
//
// Idempotent: rows that already exist are left untouched (check-then-insert
// by primary key), so repeated `make dev` runs are safe.
package main

import (
	"context"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/secrets"
)

const (
	devPGUser       = "urmail"
	devPGDatabase   = "urmail_development"
	dsnEnvVar       = "URMAIL_DATABASE_URL"
	refusedExitCode = 2
	failedExitCode  = 1
)

// errRefused marks a fail-closed target rejection (no connection was opened,
// nothing was written).
var errRefused = errors.New("refused target")

type target struct {
	dsn      string // pg: connection URL (contains credentials; never printed)
	endpoint string // sanitized, printable endpoint (no credentials)
}

func main() {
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

	// All resources are opened and closed inside runTarget; main never exits
	// while a defer is pending.
	if err := runTarget(context.Background(), tgt); err != nil {
		fmt.Fprintf(os.Stderr, "devseed %s: %v\n", tgt.endpoint, err)
		if errors.Is(err, errRefused) {
			os.Exit(refusedExitCode)
		}
		os.Exit(failedExitCode)
	}
}

// runTarget opens the validated PG target, closes it on return, and seeds the fixtures.
func runTarget(ctx context.Context, tgt *target) error {
	db, err := sql.Open("pgx", tgt.dsn)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer func() { _ = db.Close() }()

	if err := seedFixtures(ctx, db, true); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	if key := os.Getenv("URMAIL_E2E_BRAND174_MFA_KEY"); key != "" {
		raw, err := hex.DecodeString(key)
		if err != nil || len(raw) != 20 {
			return errors.New("invalid test administrator TOTP key")
		}
		box, err := secrets.Load(os.Getenv("URMAIL_MASTER_KEY_PATH"))
		if err != nil {
			return err
		}
		secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
		var enabled bool
		var stored sql.NullString
		err = db.QueryRowContext(ctx, "SELECT mfa_enabled,mfa_secret FROM users WHERE id=200 AND email='admin@brand174.test'").Scan(&enabled, &stored)
		if err != nil {
			return fmt.Errorf("identify test administrator: %w", err)
		}
		if enabled {
			value, err := box.DecryptString(stored.String)
			if err != nil || value != secret {
				return errors.New("existing test administrator enrollment differs from this fixture")
			}
		} else {
			ciphertext, err := box.EncryptString(secret)
			if err != nil {
				return err
			}
			if _, err := db.ExecContext(ctx, "UPDATE users SET mfa_enabled=true,mfa_secret=$1 WHERE id=200 AND email='admin@brand174.test' AND NOT mfa_enabled", ciphertext); err != nil {
				return fmt.Errorf("enroll test administrator: %w", err)
			}
		}
	}
	fmt.Println("DEVSEED-OK", tgt.endpoint)
	return nil
}

// validateTarget runs the full fail-closed gate for PostgreSQL DSNs.
func validateTarget(dsn string) (*target, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return validatePGTarget(dsn)
	}
	return nil, fmt.Errorf("%w: only postgres:// or postgresql:// DSNs are supported", errRefused)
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
		dsn:      dsn,
		endpoint: fmt.Sprintf("pg:%s/%s", u.Host, devPGDatabase),
	}, nil
}

// seedFixtures mirrors the internal/api harness recipe exactly, check-then-
// insert by primary key so repeated runs are safe.
func seedFixtures(ctx context.Context, db *sql.DB, isPG bool) error {
	panelHash, err := panelpassword.Hash("b174-synthetic-password")
	if err != nil {
		return fmt.Errorf("panel hash: %w", err)
	}
	adminMailboxHash, err := domainMail.HashPassword("b174-synthetic-password")
	if err != nil {
		return fmt.Errorf("hash admin mailbox password: %w", err)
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
			insert: "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(40,'console174','Brand174 Console','{\"primary\":\"#0af\"}',NULL,NULL,'#0af','active')",
		},
		{
			name:   "brand 41 mail174",
			check:  "SELECT count(*) FROM brands WHERE id=41",
			insert: "INSERT INTO brands(id,slug,name,theme,logo_url,favicon_url,primary_color,status) VALUES(41,'mail174','Brand174 Mail','{\"primary\":\"#f70\"}',NULL,NULL,'#f70','active')",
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
			name:   "remove retired fixture logo URLs",
			check:  "SELECT CASE WHEN EXISTS(SELECT 1 FROM brands WHERE (id,slug,logo_url) IN ((40,'console174','https://cdn.test/console174.png'),(41,'mail174','https://cdn.test/mail174.png'))) THEN 0 ELSE 1 END",
			insert: "UPDATE brands SET logo_url=NULL WHERE (id,slug,logo_url) IN ((40,'console174','https://cdn.test/console174.png'),(41,'mail174','https://cdn.test/mail174.png'))",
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
			name:   "test administrator access profile",
			check:  "SELECT count(*) FROM identity.admin_profiles WHERE user_id=200",
			insert: "INSERT INTO identity.admin_profiles(user_id,role_preset,is_super_admin) SELECT id,'super_admin',true FROM users WHERE id=200 AND email='admin@brand174.test'",
		},
		{
			name:   "test administrator tenant membership",
			check:  "SELECT count(*) FROM user_tenant_roles WHERE user_id=200 AND tenant_id=50",
			insert: "INSERT INTO user_tenant_roles(user_id,tenant_id,role) SELECT id,50,'owner' FROM users WHERE id=200 AND email='admin@brand174.test'",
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
		{
			// Accounts are mailbox-primary: the test administrator signs in with its
			// mailbox, whose password is the same one the console copy carries.
			name:   "mailbox 31 test administrator",
			check:  "SELECT count(*) FROM mailboxes WHERE id=31",
			insert: fmt.Sprintf(`INSERT INTO mailboxes(id,tenant_id,domain_id,user_id,local_part,address,password_hash,quota_bytes,bytes_used,status,send_enabled) VALUES(31,50,45,200,'admin','admin@brand174.test','%s',8192,0,'active',%s)`, adminMailboxHash, boolTrue),
		},
		{
			name:   "test administrator mailbox link",
			check:  "SELECT count(*) FROM identity.admin_profiles WHERE user_id=200 AND mailbox_id=31",
			insert: "UPDATE identity.admin_profiles SET mailbox_id=31 WHERE user_id=200",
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
