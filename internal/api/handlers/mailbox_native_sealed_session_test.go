package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type sealedFakeSessions struct {
	byHash   map[string]webmail.Session
	tenantID int64
	mailbox  int64
	pwVer    string
}

func (s *sealedFakeSessions) Create(ctx context.Context, tokenHash, address, expectedHash string, remember bool) (webmail.Session, error) {
	return s.CreateWithSecret(ctx, tokenHash, address, expectedHash, remember, "")
}

func (s *sealedFakeSessions) CreateWithSecret(_ context.Context, tokenHash, address, _ string, remember bool, imapSecret string) (webmail.Session, error) {
	ttl := 30 * time.Minute
	if remember {
		ttl = 30 * 24 * time.Hour
	}
	sess := webmail.Session{
		TokenHash:       tokenHash,
		TenantID:        s.tenantID,
		MailboxID:       s.mailbox,
		Address:         address,
		PasswordVersion: s.pwVer,
		IMAPSecret:      imapSecret,
		ExpiresAt:       time.Now().Add(ttl),
	}
	s.byHash[tokenHash] = sess
	return sess, nil
}

func (s *sealedFakeSessions) Get(_ context.Context, tokenHash string) (webmail.Session, error) {
	sess, ok := s.byHash[tokenHash]
	if !ok {
		return webmail.Session{}, webmail.ErrRevoked
	}
	return sess, nil
}

func (s *sealedFakeSessions) Revoke(_ context.Context, tokenHash string) error {
	delete(s.byHash, tokenHash)
	return nil
}

func (s *sealedFakeSessions) GetMailboxSession(ctx context.Context, tokenHash string) (webmail.Session, error) {
	return s.Get(ctx, tokenHash)
}

func TestRememberedSessionRecoversVaultAfterRestart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hash, err := mail.HashPassword("secret-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	// Fake mailbox auth returns the same hash; compute md5-like pwVer via CreateSession.
	sessions := &sealedFakeSessions{
		byHash:   map[string]webmail.Session{},
		tenantID: 7,
		mailbox:  9,
		pwVer:    "",
	}
	// Match md5(hash) computed inside CreateSession.
	auth := fakeMailboxAuth{tenantID: 7, mailboxID: 9, address: "alice@example.test", hash: hash}
	secrets := authFixtureSecrets()
	vault := webmail.NewMemoryVault()
	dialer := &fakeDialer{wantAddress: "alice@example.test", client: &fakeIMAPClient{folders: []webmail.Folder{{Name: "INBOX", NameEnc: "INBOX", Delimiter: "/"}}}}

	h := &MailboxNativeHandler{
		Enabled:  true,
		Auth:     auth,
		Sessions: sessions,
		Vault:    vault,
		Dialer:   dialer,
		Secrets:  secrets,
	}

	router := gin.New()
	router.POST("/api/v1/mailbox/session", h.CreateSession)
	authed := router.Group("/api/v1/mailbox", middleware.RequireMailboxAuth(sessions, vault))
	authed.GET("/folders", h.ListFolders)

	doLogin := func(remember bool) string {
		body, _ := json.Marshal(map[string]any{"email": "alice@example.test", "password": "secret-pass-123", "remember": remember})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/session", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("login remember=%v status=%d body=%s", remember, w.Code, w.Body.String())
		}
		var resp struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Token
	}

	rememberedToken := doLogin(true)
	rememberedHash := mailboxprincipal.HashToken(rememberedToken)
	// Simulate matching SQL md5(password_hash) stored on the session row.
	var sealedEnv sealedSessionCredential
	plain, err := secrets.DecryptString(sessions.byHash[rememberedHash].IMAPSecret)
	if err != nil {
		t.Fatalf("expected sealed imap_secret for remembered session: %v", err)
	}
	if err := json.Unmarshal([]byte(plain), &sealedEnv); err != nil {
		t.Fatal(err)
	}
	sess := sessions.byHash[rememberedHash]
	sess.PasswordVersion = sealedEnv.PasswordVersion
	sessions.byHash[rememberedHash] = sess
	sessions.pwVer = sealedEnv.PasswordVersion

	nonRememberedToken := doLogin(false)
	nonRememberedHash := mailboxprincipal.HashToken(nonRememberedToken)
	if sessions.byHash[nonRememberedHash].IMAPSecret == "" {
		t.Fatal("non-remembered active session must also seal imap_secret within its validity period")
	}
	nonRemSess := sessions.byHash[nonRememberedHash]
	nonRemSess.PasswordVersion = sealedEnv.PasswordVersion
	sessions.byHash[nonRememberedHash] = nonRemSess

	// Simulate process restart by replacing Vault with an empty MemoryVault.
	h.Vault = webmail.NewMemoryVault()

	// Both remembered and non-remembered active sessions recover transparently within expires_at.
	for _, tc := range []struct {
		name  string
		token string
		hash  string
	}{
		{"remembered", rememberedToken, rememberedHash},
		{"non-remembered", nonRememberedToken, nonRememberedHash},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/folders", nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s recovery failed: status=%d body=%s", tc.name, w.Code, w.Body.String())
		}
		if pw, ok := h.Vault.Get(tc.hash); !ok || pw != "secret-pass-123" {
			t.Fatalf("%s expected vault backfill after recovery, got ok=%v", tc.name, ok)
		}
	}

	// Mismatched password_version must fail closed.
	h.Vault = webmail.NewMemoryVault()
	tampered := sessions.byHash[rememberedHash]
	tampered.PasswordVersion = "different-version"
	sessions.byHash[rememberedHash] = tampered
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/mailbox/folders", nil)
	req.Header.Set("Authorization", "Bearer "+rememberedToken)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "MAILBOX_REAUTH_REQUIRED") {
		t.Fatalf("mismatched password_version expected 401 MAILBOX_REAUTH_REQUIRED, got %d %s", w.Code, w.Body.String())
	}
}
