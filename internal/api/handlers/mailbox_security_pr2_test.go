package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubNativeAuth struct {
	tenantID  int64
	mailboxID int64
	address   string
	hash      string
}

func (s stubNativeAuth) Lookup(_ context.Context, addr string) (int64, int64, string, string, error) {
	if addr != s.address {
		return 0, 0, "", "", errNotFoundForTest
	}
	return s.tenantID, s.mailboxID, s.address, s.hash, nil
}

var errNotFoundForTest = context.Canceled

func TestCleanAddrsRejectsESMTPInjection(t *testing.T) {
	got := cleanAddrs([]string{
		"ok@example.com",
		"victim@example.com> NOTIFY=NEVER",
		"Name <other@example.com>",
		"bad\r\n@example.com",
	})
	if len(got) != 1 || got[0] != "ok@example.com" {
		t.Fatalf("cleanAddrs = %v, want [ok@example.com]", got)
	}
}

func TestCreateSessionBrandCheckRunsAfterPasswordVerification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hash, err := domainMail.HashPassword("CorrectPassword123!")
	if err != nil {
		t.Fatal(err)
	}
	h := &MailboxNativeHandler{
		Enabled: true,
		Auth: stubNativeAuth{
			tenantID:  2,
			mailboxID: 9,
			address:   "alice@other.test",
			hash:      hash,
		},
		Sessions: stubBrandSessions{},
	}

	body, _ := json.Marshal(map[string]any{
		"email":    "alice@other.test",
		"password": "WrongPassword!",
	})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/session", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.RemoteAddr = "198.51.100.10:12345"
	c.Set(middleware.ContextBrandID, int64(1))
	h.CreateSession(c)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password on foreign brand returned %d (%s), want 401 to avoid enumeration", rec.Code, rec.Body.String())
	}
}

type stubBrandSessions struct {
	MailboxNativeSessions
}

func (stubBrandSessions) BrandTenantMatches(_ context.Context, _, _ int64) bool { return false }

func TestMailboxImportsFreshEnforcesBruteForceLockout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hash, err := domainMail.HashPassword("RightPass123!")
	if err != nil {
		t.Fatal(err)
	}
	imp := &MailboxImports{
		Native: &MailboxNativeHandler{
			Enabled: true,
			Auth: stubNativeAuth{
				tenantID:  1,
				mailboxID: 2,
				address:   "lockout-test@example.test",
				hash:      hash,
			},
		},
	}
	sess := webmail.Session{TenantID: 1, MailboxID: 2, Address: "lockout-test@example.test"}

	var lastCode int
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/imports/1/resume", nil)
		c.Request.RemoteAddr = "198.51.100.77:5555"
		ok := imp.fresh(c, sess, "WrongGuess!")
		if ok {
			t.Fatal("wrong password succeeded")
		}
		lastCode = rec.Code
		if lastCode == http.StatusTooManyRequests {
			return
		}
	}
	t.Fatalf("expected 429 AUTH_RATE_LIMITED after repeated wrong passwords, last code=%d", lastCode)
}
