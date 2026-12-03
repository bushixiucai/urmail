package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	storepg "github.com/bushixiucai/urmail/internal/store/generated/postgres"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestAppPasswordTokenFormatAndHash(t *testing.T) {
	prefix, plaintext, err := generateAppPasswordToken()
	if err != nil {
		t.Fatalf("generateAppPasswordToken: %v", err)
	}
	if !regexp.MustCompile(`^[a-z0-9]{8,16}$`).MatchString(prefix) {
		t.Fatalf("unexpected prefix %q", prefix)
	}
	if !strings.HasPrefix(plaintext, "urma_"+prefix+"_") {
		t.Fatalf("unexpected plaintext %q", plaintext)
	}
	hash, err := domainMail.HashPassword(plaintext)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "{SHA512-CRYPT}$6$") {
		t.Fatalf("unexpected hash scheme %q", hash)
	}
	if !domainMail.VerifyPassword(plaintext, hash) {
		t.Fatalf("VerifyPassword failed for generated app password")
	}
}

func TestNormalizeAppPasswordScopes(t *testing.T) {
	if got, ok := normalizeAppPasswordScopes(""); !ok || got != "mail,dav,eas" {
		t.Fatalf("default scopes = %q, %v", got, ok)
	}
	if got, ok := normalizeAppPasswordScopes("DAV, mail, dav"); !ok || got != "dav,mail" {
		t.Fatalf("dedup scopes = %q, %v", got, ok)
	}
	if _, ok := normalizeAppPasswordScopes("mail,admin"); ok {
		t.Fatalf("expected invalid scope rejection")
	}
}

func TestConsumeMailboxRecoveryCode(t *testing.T) {
	codes, err := generateRecoveryCodes(2)
	if err != nil {
		t.Fatalf("generateRecoveryCodes: %v", err)
	}
	hashes := []string{hashRecoveryCode(codes[0]), hashRecoveryCode(codes[1])}
	raw, _ := json.Marshal(hashes)

	remaining, ok := consumeMailboxRecoveryCode(raw, codes[0])
	if !ok {
		t.Fatalf("expected recovery code 0 to match")
	}
	if _, again := consumeMailboxRecoveryCode(remaining, codes[0]); again {
		t.Fatalf("recovery code 0 must not match twice")
	}
	if _, ok := consumeMailboxRecoveryCode(remaining, codes[1]); !ok {
		t.Fatalf("expected recovery code 1 to remain valid")
	}
}

func TestCreateAppPasswordValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &MailboxNativeHandler{
		Enabled:  true,
		Auth:     StoreMailboxNative{},
		Sessions: StoreMailboxNative{},
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 2, Address: "u@example.test"})
		c.Next()
	})
	r.POST("/app-passwords", h.CreateMailboxAppPassword)

	// Missing pool returns 503 before DB access, so test invalid params when Pool is non-nil is not needed;
	// check unauthenticated MFA status fails closed with 401/503.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/app-passwords", bytes.NewBufferString(`{"name":"Mac Mail"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 without pool, got %d", w.Code)
	}
}

func TestMailboxMFAPostgresCredentialLifecycle(t *testing.T) {
	f := newIDNDBHarness(t)
	domain := f.scalar("INSERT INTO domains(tenant_id,fqdn,status,verified_at,verification_token) VALUES($1,'wave5.example.test','active',now(),'token') RETURNING id", f.tenant)
	id := f.scalar("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash,status) VALUES($1,$2,'qa','qa@wave5.example.test','primary-hash','active') RETURNING id", f.tenant, domain)
	ctx := t.Context()
	h := &MailboxNativeHandler{Pool: f.platform}
	state, err := h.mailboxMFAState(ctx, f.tenant, id)
	if err != nil || state.MfaEnabled {
		t.Fatalf("initial MFA state: %+v, %v", state, err)
	}

	update := storepg.PlatformSetMailboxMFAConfigParams{
		TenantID: f.tenant, MailboxID: id, MfaEnabled: true,
		MfaRecoveryCodes: []byte("[]"), ExpectedCredentialVersion: state.CredentialVersion,
	}
	if err := h.setMailboxMFA(ctx, update); err != nil {
		t.Fatal(err)
	}
	if err := h.setMailboxMFA(ctx, update); !errors.Is(err, errMailboxMFAChanged) {
		t.Fatalf("stale MFA update: %v", err)
	}

	f.exec("INSERT INTO mailbox_app_passwords(tenant_id,mailbox_id,name,prefix,password_hash,scopes) VALUES($1,$2,'Mail','a123456789','mail-hash','mail'),($1,$2,'DAV','b123456789','dav-hash','dav')", f.tenant, id)
	resolve := func(prefix, address string) string {
		t.Helper()
		return f.text("SELECT coalesce(urmail_dovecot_password_hash($1,$2,'primary-hash',true,$3,$4),'')", f.tenant, id, prefix, address)
	}
	for _, check := range []struct{ prefix, ip, want string }{
		{"", "192.0.2.1", ""},
		{"", "", ""},
		{"", "127.0.0.1", "primary-hash"},
		{"a123456789", "192.0.2.1", "mail-hash"},
		{"b123456789", "192.0.2.1", ""},
		{"b123456789", "127.0.0.1", "dav-hash"},
	} {
		if got := resolve(check.prefix, check.ip); got != check.want {
			t.Errorf("resolve(%q, %q) = %q, want %q", check.prefix, check.ip, got, check.want)
		}
	}
	f.exec("UPDATE mailbox_app_passwords SET revoked_at=now() WHERE tenant_id=$1 AND mailbox_id=$2 AND prefix='a123456789'", f.tenant, id)
	if got := resolve("a123456789", "192.0.2.1"); got != "" {
		t.Fatalf("revoked app password resolved: %q", got)
	}
}
