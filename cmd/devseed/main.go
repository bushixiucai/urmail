// devseed seeds the development stack (scripts/dev.sh) with the synthetic
// brand174 fixtures the browser e2e specs (web/e2e/brand174-render.spec.ts)
// require, mirroring the internal/api harness recipe exactly: brands 40/41/42,
// brand hosts, brand settings, platform admin 200, tenant 50, domain 45
// (provisioned), mailbox 30 alice@brand174.test. Test tooling; not part of
// the product.
//
// Idempotent: rows that already exist are left untouched (check-then-insert
// by primary key), so repeated `make dev` runs are safe.
//
// DSN forms:
//   - sqlite file path: migrated first (migrations_sqlite from -migrations-root)
//   - postgres:// URL: must already be migrated (scripts/dev.sh runs
//     urmailctl migrate up before invoking this tool)
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/sqlitedb"
)

func main() {
	dsn := flag.String("database-url", os.Getenv("URMAIL_DATABASE_URL"), "postgres:// DSN or sqlite file path")
	migrationsRoot := flag.String("migrations-root", ".", "repo root holding migrations_sqlite/ (sqlite DSN only)")
	migrateOnly := flag.Bool("migrate-only", false, "apply SQLite migrations only (file DSN), seed nothing")
	flag.Parse()
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "devseed: -database-url (or URMAIL_DATABASE_URL) is required")
		os.Exit(2)
	}
	ctx := context.Background()

	var db *sql.DB
	var err error
	if strings.HasPrefix(*dsn, "postgres://") || strings.HasPrefix(*dsn, "postgresql://") {
		db, err = sql.Open("pgx", *dsn)
	} else {
		db, err = sql.Open("sqlite", *dsn)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "devseed open:", err)
		os.Exit(1)
	}
	defer db.Close()

	if !strings.HasPrefix(*dsn, "postgres://") && !strings.HasPrefix(*dsn, "postgresql://") {
		if err := sqlitedb.Migrate(ctx, db, os.DirFS(*migrationsRoot), "migrations_sqlite"); err != nil {
			fmt.Fprintln(os.Stderr, "devseed migrate:", err)
			os.Exit(1)
		}
	}
	if *migrateOnly {
		fmt.Println("DEVSEED-MIGRATED-ONLY")
		return
	}

	panelHash, err := panelpassword.Hash("b174-synthetic-password")
	if err != nil {
		fmt.Fprintln(os.Stderr, "devseed panel hash:", err)
		os.Exit(1)
	}
	mailboxHash, err := domainMail.HashPassword("slice1-mailbox-password")
	if err != nil {
		fmt.Fprintln(os.Stderr, "devseed mailbox hash:", err)
		os.Exit(1)
	}
	nowUs := time.Now().UnixMicro()

	// Each entry: exists-check query, insert statement (mirrors the
	// internal/api harness seeding exactly).
	type seed struct {
		name   string
		check  string
		insert string
		args   []any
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
			fmt.Fprintf(os.Stderr, "devseed check %s: %v\n", s.name, err)
			os.Exit(1)
		}
		if existing > 0 {
			continue
		}
		if _, err := db.ExecContext(ctx, s.insert); err != nil {
			fmt.Fprintf(os.Stderr, "devseed insert %s: %v\n", s.name, err)
			os.Exit(1)
		}
	}
	fmt.Println("DEVSEED-OK")
}
