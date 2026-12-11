package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/db/isolation"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/testdb"
)

// seedSetupMailbox provides what `urmailctl init` leaves behind before `setup` runs:
// accounts are mailbox-primary, so setup binds the administrator to an existing mailbox.
func seedSetupMailbox(t *testing.T, ctx context.Context, p *db.Pool, address string) {
	t.Helper()
	var brandID, tenantID, domainID int64
	if err := p.QueryRow(ctx, "INSERT INTO brands(slug,name) VALUES('default','default') ON CONFLICT (slug) DO UPDATE SET name=EXCLUDED.name RETURNING id").Scan(&brandID); err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, "INSERT INTO tenants(brand_id,name,slug,status) VALUES($1,'Default','default','pending') ON CONFLICT (brand_id,slug) DO UPDATE SET name=EXCLUDED.name RETURNING id", brandID).Scan(&tenantID); err != nil {
		t.Fatal(err)
	}
	local, fqdn, _ := strings.Cut(address, "@")
	if err := p.QueryRow(ctx, "INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token) VALUES($1,$2,'delegated','pending_dns',$3) RETURNING id", tenantID, fqdn, strings.Repeat("b", 64)).Scan(&domainID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Exec(ctx, "INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,quota_bytes,status) VALUES($1,$2,$3,$4,'{SHA512-CRYPT}placeholder',0,'active')", tenantID, domainID, local, address); err != nil {
		t.Fatal(err)
	}
}

func TestSetupRefusesAnAdministratorWithoutAMailbox(t *testing.T) {
	p, _ := testdb.OpenMigrated(t)
	ctx := isolation.WithScope(context.Background(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", p.Config().ConnString())
	t.Setenv("URMAIL_DATABASE_URL", p.Config().ConnString())
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	t.Setenv("URMAIL_MYHOSTNAME", "mail.example.test")
	err := runSetup(ctx, []string{"--email", "nomailbox@example.test", "--password", "fixture-initial-password-12345"})
	if err == nil || !strings.Contains(err.Error(), "urmailctl init") {
		t.Fatalf("setup must refuse a mailbox-less administrator and point at init, got %v", err)
	}
	var count int
	if err := p.QueryRow(ctx, "SELECT count(*) FROM users WHERE email='nomailbox@example.test'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("refused setup left a users row behind: count=%d err=%v", count, err)
	}
}

func TestSetupBindsTheAdministratorToItsMailboxWithOnePassword(t *testing.T) {
	p, _ := testdb.OpenMigrated(t)
	ctx := isolation.WithScope(context.Background(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", p.Config().ConnString())
	t.Setenv("URMAIL_DATABASE_URL", p.Config().ConnString())
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	t.Setenv("URMAIL_MYHOSTNAME", "mail.example.test")
	seedSetupMailbox(t, ctx, p, "one@example.test")
	const password = "fixture-initial-password-12345"
	if err := runSetup(ctx, []string{"--email", "one@example.test", "--password", password}); err != nil {
		t.Fatal(err)
	}
	var userID, mailboxID, owner int64
	var usersHash, mailboxHash string
	if err := p.QueryRow(ctx, "SELECT u.id, u.password_hash, ap.mailbox_id, m.password_hash, m.user_id FROM users u JOIN identity.admin_profiles ap ON ap.user_id=u.id JOIN mailboxes m ON m.id=ap.mailbox_id WHERE u.email='one@example.test'").Scan(&userID, &usersHash, &mailboxID, &mailboxHash, &owner); err != nil {
		t.Fatal(err)
	}
	if owner != userID {
		t.Fatalf("mailboxes.user_id=%d want %d", owner, userID)
	}
	if ok, err := panelpassword.VerifyContext(ctx, password, usersHash); err != nil || !ok {
		t.Fatalf("users hash does not carry the setup password: %v %v", ok, err)
	}
	if ok, err := panelpassword.VerifyContext(ctx, password, mailboxHash); err != nil || !ok {
		t.Fatalf("mailbox hash does not carry the setup password: %v %v", ok, err)
	}
}

func TestSetupCreatesPendingTenantAndRequiresExplicitFiniteGift(t *testing.T) {
	p, a := testdb.OpenMigrated(t)
	ctx := isolation.WithScope(context.Background(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	t.Setenv("URMAIL_DATABASE_URL_PLATFORM", p.Config().ConnString())
	t.Setenv("URMAIL_DATABASE_URL", p.Config().ConnString())
	t.Setenv("URMAIL_POLICY_ENABLED", "true")
	t.Setenv("URMAIL_MYHOSTNAME", "mail.example.test")
	seedSetupMailbox(t, ctx, p, "bootstrap@example.test")
	args := []string{"--email", "bootstrap@example.test", "--password", "fixture-initial-password-12345"}
	if err := runSetup(ctx, args); err != nil {
		t.Fatal(err)
	}
	var tenant int64
	var status string
	var count int
	if err := p.QueryRow(ctx, "SELECT id,status FROM tenants WHERE slug='default'").Scan(&tenant, &status); err != nil || status != "pending" {
		t.Fatalf("fresh tenant status=%s err=%v", status, err)
	}
	var allowed bool
	if err := p.QueryRow(ctx, "SELECT urmail_mail_allowed($1)", tenant).Scan(&allowed); err != nil || allowed {
		t.Fatalf("pending tenant granted mail: %v %v", allowed, err)
	}
	var owner int64
	if err := p.QueryRow(ctx, "SELECT owner_user_id FROM tenants WHERE id=$1", tenant).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	tx, err := a.UserTx(ctx, tenant, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token) VALUES($1,'bootstrap-proof.test','delegated','pending_dns',$2)", tenant, strings.Repeat("a", 64)); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("pending owner could not enroll a domain without a gift: %v", err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = p.QueryRow(ctx, "SELECT urmail_mail_allowed($1)", tenant).Scan(&allowed); err != nil || allowed {
		t.Fatalf("pending enrollment granted mail: %v %v", allowed, err)
	}
	until := time.Now().UTC().Add(14 * 24 * time.Hour).Truncate(time.Second)
	gifted := append(append([]string{}, args...), "--free-until", until.Format(time.RFC3339), "--free-reason", "Explicit finite operator gift in acceptance fixture")
	if err := runSetup(ctx, gifted); err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, "SELECT status FROM tenants WHERE id=$1", tenant).Scan(&status); err != nil || status != "active" {
		t.Fatalf("explicit grant status=%s err=%v", status, err)
	}
	if err := runSetup(ctx, args); err != nil {
		t.Fatal(err)
	}
	if err := p.QueryRow(ctx, "SELECT status FROM tenants WHERE id=$1", tenant).Scan(&status); err != nil || status != "active" {
		t.Fatalf("idempotent setup reverted tenant %s %v", status, err)
	}
	if err := p.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE tenant_id=$1 AND action='SETUP platform.bootstrap'", tenant).Scan(&count); err != nil || count != 3 {
		t.Fatalf("bootstrap audits=%d err=%v", count, err)
	}
}

func TestSetupPreflightReadsInstalledEnvironmentFile(t *testing.T) {
	p, _ := testdb.OpenMigrated(t)
	uri := strings.Replace(p.Config().ConnString(), "postgres://", "postgresql://", 1)
	path := filepath.Join(t.TempDir(), "urmaild.env")
	content := "URMAIL_DATABASE_URL=" + uri + "\nURMAIL_DATABASE_URL_PLATFORM=" + uri + "\nURMAIL_MYHOSTNAME=box.envfile.test\nURMAIL_POLICY_ENABLED=true\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("URMAIL_ENV_FILE", path)
	for _, key := range []string{"URMAIL_DATABASE_URL", "URMAIL_DATABASE_URL_PLATFORM", "URMAIL_MYHOSTNAME"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	ctx := isolation.WithScope(t.Context(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	seedSetupMailbox(t, ctx, p, "envfile@example.test")
	if err := runSetup(ctx, []string{"--email", "envfile@example.test", "--password", "isolated-envfile-password-1234"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := p.QueryRow(ctx, "SELECT count(*) FROM users WHERE email='envfile@example.test'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("installed env file did not bootstrap user: count=%d err=%v", count, err)
	}
}

func TestAdminResetPasswordSetsOneAccountPassword(t *testing.T) {
	p, _ := testdb.OpenMigrated(t)
	ctx := isolation.WithScope(context.Background(), isolation.ScopeContext{Scope: isolation.ScopePlatform})
	seedSetupMailbox(t, ctx, p, "reset@example.test")
	// The drifted state: an administrator row with its own password, bound to the mailbox.
	stale, err := panelpassword.Hash("stale-console-password-1")
	if err != nil {
		t.Fatal(err)
	}
	var userID, mailboxID int64
	if err = p.QueryRow(ctx, "INSERT INTO users(email,password_hash,status) VALUES('reset@example.test',$1,'active') RETURNING id", stale).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err = p.QueryRow(ctx, "SELECT id FROM mailboxes WHERE address='reset@example.test'").Scan(&mailboxID); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Exec(ctx, "INSERT INTO identity.admin_profiles(user_id,role_preset,is_super_admin) VALUES($1,'super_admin',true)", userID); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Exec(ctx, "INSERT INTO sessions(id,user_id,csrf_token,expires_at) VALUES('live-console-session',$1,'csrf',now()+interval '1 hour')", userID); err != nil {
		t.Fatal(err)
	}

	const fresh = "one-account-password-for-everything-1"
	if err = (&pgAdminOps{pool: p}).ResetPassword(ctx, "reset@example.test", fresh); err != nil {
		t.Fatal(err)
	}
	var usersHash, mailboxHash string
	var linked, owner int64
	var sessions int
	if err = p.QueryRow(ctx, "SELECT u.password_hash, m.password_hash, ap.mailbox_id, m.user_id FROM users u JOIN identity.admin_profiles ap ON ap.user_id=u.id JOIN mailboxes m ON m.id=$2 WHERE u.id=$1", userID, mailboxID).Scan(&usersHash, &mailboxHash, &linked, &owner); err != nil {
		t.Fatal(err)
	}
	for name, hash := range map[string]string{"users": usersHash, "mailbox": mailboxHash} {
		if ok, verr := panelpassword.VerifyContext(ctx, fresh, hash); verr != nil || !ok {
			t.Fatalf("%s credential does not carry the reset password: %v %v", name, ok, verr)
		}
	}
	if linked != mailboxID || owner != userID {
		t.Fatalf("binding after reset: mailbox_id=%d (want %d) mailboxes.user_id=%d (want %d)", linked, mailboxID, owner, userID)
	}
	if err = p.QueryRow(ctx, "SELECT count(*) FROM sessions WHERE user_id=$1", userID).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("console sessions survived the reset: %d %v", sessions, err)
	}
	if err = (&pgAdminOps{pool: p}).ResetPassword(ctx, "missing@example.test", fresh); err == nil {
		t.Fatal("resetting a mailbox that does not exist must fail")
	}
}
