package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/pquerna/otp/totp"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubUnifiedMailboxAuth struct {
	tenantID  int64
	mailboxID int64
	address   string
	hash      string
	err       error
}

func (s *stubUnifiedMailboxAuth) Lookup(_ context.Context, addr string) (int64, int64, string, string, error) {
	if s.err != nil {
		return 0, 0, "", "", s.err
	}
	if addr != s.address {
		return 0, 0, "", "", pgx.ErrNoRows
	}
	return s.tenantID, s.mailboxID, s.address, s.hash, nil
}

type stubUnifiedMailboxSessions struct {
	created int
	revoked []string
}

func (s *stubUnifiedMailboxSessions) Create(_ context.Context, tokenHash, address, _ string, _ bool) (webmail.Session, error) {
	s.created++
	return webmail.Session{
		TokenHash: tokenHash,
		Address:   address,
		TenantID:  1,
		MailboxID: 10,
		ExpiresAt: time.Now().Add(30 * time.Minute),
	}, nil
}

func (s *stubUnifiedMailboxSessions) Get(_ context.Context, _ string) (webmail.Session, error) {
	return webmail.Session{}, pgx.ErrNoRows
}

func (s *stubUnifiedMailboxSessions) Revoke(_ context.Context, hash string) error {
	s.revoked = append(s.revoked, hash)
	return nil
}

type stubUnifiedAdminStore struct {
	byUser    map[int64]*middleware.AdminAccess
	byMailbox map[int64]*middleware.AdminAccess
}

func (s *stubUnifiedAdminStore) LoadAdminAccess(_ context.Context, userID int64) (*middleware.AdminAccess, error) {
	return s.byUser[userID], nil
}

func (s *stubUnifiedAdminStore) LoadAdminAccessByMailboxID(_ context.Context, mailboxID int64) (*middleware.AdminAccess, error) {
	return s.byMailbox[mailboxID], nil
}

func (s *stubUnifiedAdminStore) PrimaryTenantID(_ context.Context) (int64, error) {
	return 1, nil
}

type stubUnifiedAuthStore struct {
	AuthStore
	usersByEmail map[string]store.GetUserByEmailRow
	usersByID    map[int64]store.GetUserByIDRow
	sessions     map[string]store.Sessions
	mfaVerified  map[string]bool
}

func (s *stubUnifiedAuthStore) GetUserByEmail(_ context.Context, email string) (store.GetUserByEmailRow, error) {
	u, ok := s.usersByEmail[email]
	if !ok {
		return store.GetUserByEmailRow{}, sql.ErrNoRows
	}
	return u, nil
}

func (s *stubUnifiedAuthStore) GetUserByID(_ context.Context, id int64) (store.GetUserByIDRow, error) {
	u, ok := s.usersByID[id]
	if !ok {
		return store.GetUserByIDRow{}, sql.ErrNoRows
	}
	return u, nil
}

func (s *stubUnifiedAuthStore) CreateSession(_ context.Context, arg store.CreateSessionParams) (store.Sessions, error) {
	if s.sessions == nil {
		s.sessions = make(map[string]store.Sessions)
	}
	sess := store.Sessions{
		ID:        arg.ID,
		UserID:    arg.UserID,
		TenantID:  arg.TenantID,
		CsrfToken: arg.CsrfToken,
		ExpiresAt: arg.ExpiresAt,
	}
	s.sessions[arg.ID] = sess
	return sess, nil
}

func (s *stubUnifiedAuthStore) MarkSessionMFAVerified(_ context.Context, id string) error {
	if s.mfaVerified == nil {
		s.mfaVerified = make(map[string]bool)
	}
	s.mfaVerified[id] = true
	return nil
}

func (s *stubUnifiedAuthStore) DeleteSession(_ context.Context, id string) error {
	delete(s.sessions, id)
	return nil
}

func TestUnifiedLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mboxHash, err := domainMail.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash mailbox password: %v", err)
	}
	panelHash, err := panelpassword.Hash("legacy-admin-password")
	if err != nil {
		t.Fatalf("hash panel password: %v", err)
	}
	totpKey, err := totp.Generate(totp.GenerateOpts{Issuer: "urMail", AccountName: "admin@example.com"})
	if err != nil {
		t.Fatalf("generate totp: %v", err)
	}

	t.Run("rejects app-specific password prefix", func(t *testing.T) {
		h := &UnifiedAuthHandler{}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"email":    "alice@example.com",
			"password": "urma_0123456789_abcdef",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for app password, got %d", w.Code)
		}
	})

	t.Run("regular mailbox member logs into workspace without admin", func(t *testing.T) {
		sessions := &stubUnifiedMailboxSessions{}
		h := &UnifiedAuthHandler{
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 10, address: "member@example.com", hash: mboxHash},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: &stubUnifiedAdminStore{},
		}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"email":    "member@example.com",
			"password": "correct-horse-battery",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["is_admin"] != false || resp["console_allowed"] != false {
			t.Fatalf("expected non-admin response, got %v", resp)
		}
		if _, ok := resp["user"].(map[string]any); !ok {
			t.Fatalf("expected user object in response, got %v", resp["user"])
		}
		if sessions.created != 1 {
			t.Fatalf("expected 1 mailbox session created, got %d", sessions.created)
		}
	})

	t.Run("admin mailbox with MFA enabled requires challenge then allows console with valid TOTP", func(t *testing.T) {
		authStore := &stubUnifiedAuthStore{
			usersByID: map[int64]store.GetUserByIDRow{
				5: {
					ID:           5,
					Email:        "admin@example.com",
					PasswordHash: panelHash,
					Status:       "active",
					MfaEnabled:   true,
					MfaSecret:    pgtype.Text{String: totpKey.Secret(), Valid: true},
				},
			},
		}
		adminStore := &stubUnifiedAdminStore{
			byMailbox: map[int64]*middleware.AdminAccess{
				20: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		h := &UnifiedAuthHandler{
			Auth: &AuthHandler{Store: authStore, AdminStore: adminStore},
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 20, address: "admin@example.com", hash: mboxHash},
				Sessions: &stubUnifiedMailboxSessions{},
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: adminStore,
		}
		r := gin.New()
		h.RegisterRoutes(r)

		// Without TOTP -> mfa_challenge_required
		body1, _ := json.Marshal(map[string]string{
			"email":    "admin@example.com",
			"password": "correct-horse-battery",
		})
		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body1))
		req1.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w1.Code)
		}
		var resp1 map[string]any
		_ = json.Unmarshal(w1.Body.Bytes(), &resp1)
		if resp1["is_admin"] != true || resp1["mfa_challenge_required"] != true || resp1["console_allowed"] != false {
			t.Fatalf("expected mfa_challenge_required, got %v", resp1)
		}

		// With valid TOTP -> console_allowed
		code, err := totp.GenerateCode(totpKey.Secret(), time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}
		body2, _ := json.Marshal(map[string]string{
			"email":     "admin@example.com",
			"password":  "correct-horse-battery",
			"totp_code": code,
		})
		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body2))
		req2.Header.Set("Content-Type", "application/json")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
		}
		var resp2 map[string]any
		_ = json.Unmarshal(w2.Body.Bytes(), &resp2)
		if resp2["console_allowed"] != true || len(authStore.mfaVerified) != 1 {
			t.Fatalf("expected console_allowed=true and MFA-verified session, got %v", resp2)
		}
	})

	t.Run("legacy unmigrated admin without mailbox falls back to public.users with needs_mailbox_binding", func(t *testing.T) {
		authStore := &stubUnifiedAuthStore{
			usersByEmail: map[string]store.GetUserByEmailRow{
				"legacy@example.com": {
					ID:           9,
					Email:        "legacy@example.com",
					PasswordHash: panelHash,
					Status:       "active",
					MfaEnabled:   false,
				},
			},
			usersByID: map[int64]store.GetUserByIDRow{
				9: {
					ID:           9,
					Email:        "legacy@example.com",
					PasswordHash: panelHash,
					Status:       "active",
					MfaEnabled:   false,
				},
			},
		}
		adminStore := &stubUnifiedAdminStore{
			byUser: map[int64]*middleware.AdminAccess{
				9: {UserID: 9, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		h := &UnifiedAuthHandler{
			Auth: &AuthHandler{Store: authStore, AdminStore: adminStore},
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{err: pgx.ErrNoRows},
				Sessions: &stubUnifiedMailboxSessions{},
			},
			AdminStore: adminStore,
		}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"email":    "legacy@example.com",
			"password": "legacy-admin-password",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["needs_mailbox_binding"] != true || resp["mfa_setup_required"] != true || resp["is_admin"] != true {
			t.Fatalf("expected needs_mailbox_binding and mfa_setup_required, got %v", resp)
		}
		if _, ok := resp["user"].(map[string]any); !ok {
			t.Fatalf("expected user object in response, got %v", resp["user"])
		}
	})

	t.Run("revokes inbound mailbox and admin cookies on login switch", func(t *testing.T) {
		sessions := &stubUnifiedMailboxSessions{}
		authStore := &stubUnifiedAuthStore{
			sessions: map[string]store.Sessions{
				middleware.HashSessionToken("old-admin-tok"): {ID: middleware.HashSessionToken("old-admin-tok"), UserID: 5},
			},
		}
		h := &UnifiedAuthHandler{
			Auth: &AuthHandler{Store: authStore},
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 10, address: "member@example.com", hash: mboxHash},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: &stubUnifiedAdminStore{},
		}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"email":    "member@example.com",
			"password": "correct-horse-battery",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: middleware.MailboxSessionCookieFallback, Value: "old-mbox-tok"})
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieFallback, Value: "old-admin-tok"})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		if len(sessions.revoked) != 1 {
			t.Fatalf("expected old mailbox session revoked, got %v", sessions.revoked)
		}
		if len(authStore.sessions) != 0 {
			t.Fatalf("expected old admin session deleted, got %d remaining", len(authStore.sessions))
		}
	})

	t.Run("backfilled argon2id mailbox hash authenticates and upgrades session hash", func(t *testing.T) {
		argonHash, err := panelpassword.Hash("correct-horse-battery")
		if err != nil {
			t.Fatalf("hash panel password: %v", err)
		}
		sessions := &stubUnifiedMailboxSessions{}
		h := &UnifiedAuthHandler{
			Mailbox: &MailboxNativeHandler{
				Auth: &stubUnifiedMailboxAuth{
					tenantID:  1,
					mailboxID: 92,
					address:   "ops@example.com",
					hash:      argonHash,
				},
				Sessions: sessions,
			},
		}
		r := gin.New()
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"email":    "ops@example.com",
			"password": "correct-horse-battery",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for backfilled argon2id mailbox, got %d: %s", w.Code, w.Body.String())
		}
		if sessions.created != 1 {
			t.Fatalf("expected mailbox session created, got %d", sessions.created)
		}
	})
}
