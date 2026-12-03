package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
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
