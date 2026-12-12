package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/webmail"
	"github.com/bushixiucai/urmail/migrations"
)

type mailboxPrimaryFixture struct {
	pool      *db.Pool
	tenantID  int64
	domainID  int64
	handler   *AuthHandler
	fqdn      string
	mailboxPW string
	usersPW   string
}

func newMailboxPrimaryFixture(t *testing.T) mailboxPrimaryFixture {
	t.Helper()
	s := newMailboxTenant(t)
	var domainID int64
	if err := s.p.QueryRow(t.Context(), "SELECT id FROM domains WHERE tenant_id=$1 ORDER BY id LIMIT 1", s.tid).Scan(&domainID); err != nil {
		t.Fatal(err)
	}
	h := NewAuthHandler(db.Querier(s.p))
	h.PlatformPool = s.p
	return mailboxPrimaryFixture{
		pool: s.p, tenantID: s.tid, domainID: domainID, handler: h,
		fqdn: "mailbox-fixture.test", mailboxPW: "mailbox-account-password-1", usersPW: "stale-console-password-2",
	}
}

// admin creates a console administrator (users + admin_profiles) and, when
// withMailbox is set, a same-address mailbox whose password differs from the
// users password: the drifted state the account model has to converge.
func (f mailboxPrimaryFixture) admin(t *testing.T, local string, withMailbox, linked bool) (userID, mailboxID int64, address string) {
	t.Helper()
	ctx := t.Context()
	address = local + "@" + f.fqdn
	usersHash, err := panelpassword.Hash(f.usersPW)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.pool.QueryRow(ctx, "INSERT INTO users(email,password_hash,status) VALUES($1,$2,'active') RETURNING id", address, usersHash).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, "INSERT INTO identity.admin_profiles(user_id,role_preset,is_super_admin) VALUES($1,'super_admin',true)", userID); err != nil {
		t.Fatal(err)
	}
	if !withMailbox {
		return userID, 0, address
	}
	mailboxHash, err := domainMail.HashPassword(f.mailboxPW)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.pool.QueryRow(ctx,
		"INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,quota_bytes,status) VALUES($1,$2,$3,$4,$5,128,'active') RETURNING id",
		f.tenantID, f.domainID, local, address, mailboxHash).Scan(&mailboxID); err != nil {
		t.Fatal(err)
	}
	if linked {
		if _, err = f.pool.Exec(ctx, "UPDATE identity.admin_profiles SET mailbox_id=$2 WHERE user_id=$1", userID, mailboxID); err != nil {
			t.Fatal(err)
		}
	}
	return userID, mailboxID, address
}

func (f mailboxPrimaryFixture) verify(t *testing.T, userID int64, email, password string) (matches, available, healed bool) {
	t.Helper()
	var usersHash string
	if err := f.pool.QueryRow(t.Context(), "SELECT password_hash FROM users WHERE id=$1", userID).Scan(&usersHash); err != nil {
		t.Fatal(err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	return f.handler.verifyAdminPassword(c, userID, email, usersHash, password)
}

func (f mailboxPrimaryFixture) usersHash(t *testing.T, userID int64) string {
	t.Helper()
	var h string
	if err := f.pool.QueryRow(t.Context(), "SELECT password_hash FROM users WHERE id=$1", userID).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAdminPasswordIsTheMailboxPasswordAndHealsTheUsersCopy(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	userID, mailboxID, address := f.admin(t, "drift", true, true)

	// The stale console password must no longer work.
	if m, a, healed := f.verify(t, userID, address, f.usersPW); m || !a || healed {
		t.Fatalf("stale users password accepted: matches=%v available=%v healed=%v", m, a, healed)
	}
	before := f.usersHash(t, userID)
	if panelpassword.Verify(f.mailboxPW, before) {
		t.Fatal("fixture must start drifted")
	}
	var versionBefore int64
	if err := f.pool.QueryRow(t.Context(), "SELECT credential_version FROM users WHERE id=$1", userID).Scan(&versionBefore); err != nil {
		t.Fatal(err)
	}

	// The mailbox password is the account password, and verifying it refreshes the copy.
	m, a, healed := f.verify(t, userID, address, f.mailboxPW)
	if !m || !a || !healed {
		t.Fatalf("mailbox password: matches=%v available=%v healed=%v", m, a, healed)
	}
	if !panelpassword.Verify(f.mailboxPW, f.usersHash(t, userID)) {
		t.Fatal("users.password_hash was not refreshed from the mailbox credential")
	}
	var versionAfter int64
	if err := f.pool.QueryRow(t.Context(), "SELECT credential_version FROM users WHERE id=$1", userID).Scan(&versionAfter); err != nil {
		t.Fatal(err)
	}
	if versionAfter != versionBefore+1 {
		t.Fatalf("credential_version %d -> %d: a drifted credential must revoke older console sessions", versionBefore, versionAfter)
	}
	if m, a, healed = f.verify(t, userID, address, f.mailboxPW); !m || !a || healed {
		t.Fatalf("second verification must be a no-op: matches=%v available=%v healed=%v", m, a, healed)
	}
	// Linking was already present and must stay on the same mailbox.
	var linkedTo int64
	if err := f.pool.QueryRow(t.Context(), "SELECT mailbox_id FROM identity.admin_profiles WHERE user_id=$1", userID).Scan(&linkedTo); err != nil || linkedTo != mailboxID {
		t.Fatalf("linked mailbox=%d err=%v", linkedTo, err)
	}
}

func TestAdminWithoutMailboxCanNeverAuthenticate(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	userID, _, address := f.admin(t, "orphan", false, false)
	for _, pw := range []string{f.usersPW, f.mailboxPW} {
		if m, a, _ := f.verify(t, userID, address, pw); m || !a {
			t.Fatalf("mailbox-less administrator authenticated with %q: matches=%v available=%v", pw, m, a)
		}
	}
}

func TestEmailShapedAdminLinksToSameAddressMailbox(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	userID, mailboxID, address := f.admin(t, "unlinked", true, false)

	if m, a, _ := f.verify(t, userID, address, f.mailboxPW); !m || !a {
		t.Fatalf("same-address mailbox password rejected: matches=%v available=%v", m, a)
	}
	var linkedTo, owner int64
	if err := f.pool.QueryRow(t.Context(), "SELECT mailbox_id FROM identity.admin_profiles WHERE user_id=$1", userID).Scan(&linkedTo); err != nil || linkedTo != mailboxID {
		t.Fatalf("admin_profiles.mailbox_id=%d want %d err=%v", linkedTo, mailboxID, err)
	}
	if err := f.pool.QueryRow(t.Context(), "SELECT user_id FROM mailboxes WHERE id=$1", mailboxID).Scan(&owner); err != nil || owner != userID {
		t.Fatalf("mailboxes.user_id=%d want %d err=%v", owner, userID, err)
	}
}

func TestMailboxSideChangeReachesTheAdministratorCopy(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	userID, mailboxID, address := f.admin(t, "mirror", true, true)
	if m, _, _ := f.verify(t, userID, address, f.mailboxPW); !m {
		t.Fatal("precondition: mailbox password must verify")
	}
	const replacement = "replacement-account-password-3"
	newHash, err := domainMail.HashPassword(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(t.Context(), "UPDATE mailboxes SET password_hash=$2 WHERE id=$1", mailboxID, newHash); err != nil {
		t.Fatal(err)
	}
	if err = mirrorMailboxPasswordToAdmins(t.Context(), f.pool, mailboxID, replacement); err != nil {
		t.Fatal(err)
	}
	if !panelpassword.Verify(replacement, f.usersHash(t, userID)) {
		t.Fatal("mailbox-side password change did not reach users.password_hash")
	}
	if m, a, healed := f.verify(t, userID, address, replacement); !m || !a || healed {
		t.Fatalf("after mirror: matches=%v available=%v healed=%v", m, a, healed)
	}
}

func TestLegacyLoginEndpointRequiresTheMailboxPassword(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	_, _, address := f.admin(t, "legacy", true, true)
	_, _, orphan := f.admin(t, "legacyorphan", false, false)

	router := gin.New()
	router.POST("/login", f.handler.Login)
	login := func(email, password string) (int, string) {
		raw, _ := json.Marshal(map[string]string{"email": email, "password": password})
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/login", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	if code, body := login(address, f.usersPW); code != http.StatusUnauthorized {
		t.Fatalf("stale users password login: %d %s", code, body)
	}
	if code, body := login(orphan, f.usersPW); code != http.StatusUnauthorized {
		t.Fatalf("mailbox-less administrator login: %d %s", code, body)
	}
	if code, body := login(address, f.mailboxPW); code != http.StatusOK || !strings.Contains(body, `"token"`) {
		t.Fatalf("mailbox password login: %d %s", code, body)
	}
}

func TestUnifiedLoginUsesTheMailboxPasswordAndClosesTheUsersOnlyPath(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	userID, _, address := f.admin(t, "unified", true, true)
	_, _, orphan := f.admin(t, "unifiedorphan", false, false)

	principal := StoreMailboxNative{Q: db.Queries(f.pool)}
	native := &MailboxNativeHandler{Enabled: true, Auth: principal, Sessions: principal, Vault: webmail.NewMemoryVault(), Pool: f.pool}
	adminStore := middleware.NewPGAdminAccessStore(f.pool)
	f.handler.AdminStore = adminStore
	unified := &UnifiedAuthHandler{PlatformPool: f.pool, Auth: f.handler, Mailbox: native, AdminStore: adminStore}

	router := gin.New()
	router.POST("/unified-login", unified.UnifiedLogin)
	login := func(email, password string) (int, string) {
		raw, _ := json.Marshal(map[string]string{"email": email, "password": password})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/unified-login", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}

	if code, body := login(address, f.usersPW); code != http.StatusUnauthorized {
		t.Fatalf("stale users password via mailbox address: %d %s", code, body)
	}
	if code, body := login(orphan, f.usersPW); code != http.StatusUnauthorized {
		t.Fatalf("mailbox-less administrator must not sign in: %d %s", code, body)
	}
	code, body := login(address, f.mailboxPW)
	if code != http.StatusOK || !strings.Contains(body, `"console_allowed"`) {
		t.Fatalf("mailbox password login: %d %s", code, body)
	}
	if !panelpassword.Verify(f.mailboxPW, f.usersHash(t, userID)) {
		t.Fatal("unified login did not refresh the derived users credential")
	}
	var sessions int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM sessions WHERE user_id=$1", userID).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("console sessions=%d err=%v: the session must bind to the refreshed credential", sessions, err)
	}
}

func TestAccountMailboxPrimaryMigrationConvergesExistingData(t *testing.T) {
	f := newMailboxPrimaryFixture(t)
	ctx := t.Context()
	unlinkedID, unlinkedMailbox, _ := f.admin(t, "mig-unlinked", true, false)
	orphanID, _, _ := f.admin(t, "mig-orphan", false, false)
	mfaID, mfaMailbox, _ := f.admin(t, "mig-mfa", true, true)
	protectedID, protectedMailbox, _ := f.admin(t, "mig-protected", true, true)
	if _, err := f.pool.Exec(ctx, "UPDATE users SET mfa_enabled=true, mfa_secret='enc:v1:users-secret' WHERE id=$1", unlinkedID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE users SET mfa_enabled=true, mfa_secret='enc:v1:users-secret' WHERE id=$1", mfaID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE mailboxes SET mfa_enabled=true, mfa_secret='enc:v1:mailbox-secret' WHERE id=$1", mfaMailbox); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE users SET mfa_enabled=true, mfa_secret='enc:v1:only-users' WHERE id=$1", protectedID); err != nil {
		t.Fatal(err)
	}

	sqlBytes, err := migrations.FS.ReadFile("0222_account_mailbox_primary.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // idempotent
		if _, err = f.pool.Exec(ctx, string(sqlBytes)); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}

	var linked, owner int64
	if err = f.pool.QueryRow(ctx, "SELECT mailbox_id FROM identity.admin_profiles WHERE user_id=$1", unlinkedID).Scan(&linked); err != nil || linked != unlinkedMailbox {
		t.Fatalf("email-shaped administrator not bound to its mailbox: %d %v", linked, err)
	}
	if err = f.pool.QueryRow(ctx, "SELECT user_id FROM mailboxes WHERE id=$1", unlinkedMailbox).Scan(&owner); err != nil || owner != unlinkedID {
		t.Fatalf("mailboxes.user_id=%d want %d err=%v", owner, unlinkedID, err)
	}
	var exists bool
	if err = f.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE id=$1)", orphanID).Scan(&exists); err != nil || exists {
		t.Fatalf("mailbox-less administrator survived: exists=%v err=%v", exists, err)
	}
	var secret string
	if err = f.pool.QueryRow(ctx, "SELECT mfa_secret FROM users WHERE id=$1", mfaID).Scan(&secret); err != nil || secret != "enc:v1:mailbox-secret" {
		t.Fatalf("mailbox MFA must be authoritative, users secret=%q err=%v", secret, err)
	}
	var enabled bool
	if err = f.pool.QueryRow(ctx, "SELECT mfa_enabled FROM mailboxes WHERE id=$1", protectedMailbox).Scan(&enabled); err != nil || !enabled {
		t.Fatalf("protection that only the administrator row had was dropped: %v %v", enabled, err)
	}
	if err = f.pool.QueryRow(ctx, "SELECT mfa_enabled FROM mailboxes WHERE id=$1", unlinkedMailbox).Scan(&enabled); err != nil || !enabled {
		t.Fatalf("bound mailbox did not inherit administrator MFA: %v %v", enabled, err)
	}
}

func TestSetupBootstrapCreatesOneLinkedMailboxAccount(t *testing.T) {
	pool, _ := authIntegrationDatabase(t)
	store := &PGSetupBootstrapStore{Pool: pool}
	ctx := t.Context()
	mailboxHash, err := domainMail.HashPassword("bootstrap-account-password-1")
	if err != nil {
		t.Fatal(err)
	}
	panelHash, err := panelpassword.Hash("bootstrap-account-password-1")
	if err != nil {
		t.Fatal(err)
	}
	in := SetupBootstrapInput{Domain: "primary.example.test", Email: "admin@elsewhere.example.test", MailboxHash: mailboxHash, PanelHash: panelHash, BrandName: "Fixture"}
	if _, err = store.Bootstrap(ctx, in); err == nil || !errors.Is(err, ErrSetupEmailDomainMismatch) {
		t.Fatalf("an administrator address outside the primary domain must be refused, got %v", err)
	}
	in.Email = "admin@primary.example.test"
	res, err := store.Bootstrap(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	var owner, linked int64
	if err = pool.QueryRow(ctx, "SELECT user_id FROM mailboxes WHERE id=$1", res.MailboxID).Scan(&owner); err != nil || owner != res.UserID {
		t.Fatalf("mailboxes.user_id=%d want %d err=%v", owner, res.UserID, err)
	}
	if err = pool.QueryRow(ctx, "SELECT mailbox_id FROM identity.admin_profiles WHERE user_id=$1", res.UserID).Scan(&linked); err != nil || linked != res.MailboxID {
		t.Fatalf("admin_profiles.mailbox_id=%d want %d err=%v", linked, res.MailboxID, err)
	}
}
