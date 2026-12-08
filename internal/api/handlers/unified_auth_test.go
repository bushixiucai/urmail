package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/pquerna/otp/totp"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	domainMail "github.com/bushixiucai/urmail/internal/domain/mail"
	"github.com/bushixiucai/urmail/internal/domain/panelpassword"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubUnifiedMailboxAuth struct {
	tenantID      int64
	mailboxID     int64
	address       string
	hash          string
	err           error
	mfaEnabled    bool
	mfaSecret     pgtype.Text
	mfaStateErr   error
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

func (s *stubUnifiedMailboxAuth) MailboxMFAState(_ context.Context, _, _ int64) (store.PlatformGetMailboxMFAStateRow, error) {
	if s.mfaStateErr != nil {
		return store.PlatformGetMailboxMFAStateRow{}, s.mfaStateErr
	}
	return store.PlatformGetMailboxMFAStateRow{
		MfaEnabled: s.mfaEnabled,
		MfaSecret:  s.mfaSecret,
	}, nil
}

type stubUnifiedMailboxSessions struct {
	created           int
	revoked           []string
	brandMatchAllowed *bool
}

func (s *stubUnifiedMailboxSessions) BrandTenantMatches(_ context.Context, _, _ int64) bool {
	if s.brandMatchAllowed != nil {
		return *s.brandMatchAllowed
	}
	return true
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

func (s *stubUnifiedAuthStore) GetUserTenants(_ context.Context, _ int64) ([]store.GetUserTenantsRow, error) {
	return []store.GetUserTenantsRow{}, nil
}

func (s *stubUnifiedAuthStore) CheckPlatformAdmin(_ context.Context, _ int64) (bool, error) {
	return true, nil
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
			byUser: map[int64]*middleware.AdminAccess{
				5: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
			byMailbox: map[int64]*middleware.AdminAccess{
				20: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		sessions := &stubUnifiedMailboxSessions{}
		h := &UnifiedAuthHandler{
			Auth: &AuthHandler{Store: authStore, AdminStore: adminStore},
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 20, address: "admin@example.com", hash: mboxHash},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: adminStore,
		}
		r := gin.New()
		h.RegisterRoutes(r)

		// Without TOTP -> mfa_challenge_required, NO workspace session issued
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
		if sessions.created != 0 {
			t.Fatalf("expected 0 mailbox sessions before MFA completes, got %d", sessions.created)
		}
		if _, hasToken := resp1["mailbox_token"]; hasToken {
			t.Fatalf("expected no mailbox_token before MFA completes, got %v", resp1)
		}
		for _, ck := range w1.Result().Cookies() {
			if ck.Name == middleware.MailboxSessionCookieHost || ck.Name == middleware.MailboxSessionCookieFallback {
				if ck.Value != "" && ck.MaxAge >= 0 {
					t.Fatalf("expected no mailbox session cookie before MFA completes, got %+v", ck)
				}
			}
		}

		// With valid TOTP -> console_allowed and workspace session issued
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
		if resp2["console_allowed"] != true || len(authStore.mfaVerified) != 1 || sessions.created != 1 {
			t.Fatalf("expected console_allowed=true, MFA-verified session, and 1 mailbox session, got resp=%v created=%d", resp2, sessions.created)
		}
	})

	t.Run("mailbox MFA enabled blocks workspace session until valid TOTP", func(t *testing.T) {
		sessions := &stubUnifiedMailboxSessions{}
		h := &UnifiedAuthHandler{
			Mailbox: &MailboxNativeHandler{
				Auth: &stubUnifiedMailboxAuth{
					tenantID:   1,
					mailboxID:  30,
					address:    "mfa-member@example.com",
					hash:       mboxHash,
					mfaEnabled: true,
					mfaSecret:  pgtype.Text{String: totpKey.Secret(), Valid: true},
				},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: &stubUnifiedAdminStore{},
		}
		r := gin.New()
		h.RegisterRoutes(r)

		// Password-only -> mfa_challenge_required, NO workspace session
		body1, _ := json.Marshal(map[string]string{
			"email":    "mfa-member@example.com",
			"password": "correct-horse-battery",
		})
		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body1))
		req1.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
		}
		var resp1 map[string]any
		_ = json.Unmarshal(w1.Body.Bytes(), &resp1)
		if resp1["mfa_challenge_required"] != true {
			t.Fatalf("expected mfa_challenge_required=true, got %v", resp1)
		}
		if sessions.created != 0 {
			t.Fatalf("expected 0 mailbox sessions on password-only login with mailbox MFA, got %d", sessions.created)
		}
		if _, hasToken := resp1["mailbox_token"]; hasToken {
			t.Fatalf("expected no mailbox_token on password-only login with mailbox MFA, got %v", resp1)
		}

		// Invalid TOTP -> 401 MFA_INVALID_CODE, NO workspace session
		bodyBad, _ := json.Marshal(map[string]string{
			"email":     "mfa-member@example.com",
			"password":  "correct-horse-battery",
			"totp_code": "000000",
		})
		reqBad := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(bodyBad))
		reqBad.Header.Set("Content-Type", "application/json")
		wBad := httptest.NewRecorder()
		r.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusUnauthorized || sessions.created != 0 {
			t.Fatalf("expected 401 and 0 sessions on invalid TOTP, got %d created=%d", wBad.Code, sessions.created)
		}

		// Valid TOTP -> 200 and workspace session issued
		code, err := totp.GenerateCode(totpKey.Secret(), time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}
		body2, _ := json.Marshal(map[string]string{
			"email":     "mfa-member@example.com",
			"password":  "correct-horse-battery",
			"totp_code": code,
		})
		req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body2))
		req2.Header.Set("Content-Type", "application/json")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		if w2.Code != http.StatusOK || sessions.created != 1 {
			t.Fatalf("expected 200 and 1 session on valid TOTP, got %d created=%d body=%s", w2.Code, sessions.created, w2.Body.String())
		}
	})

	t.Run("brand tenant mismatch and loginAttempts lockout block login", func(t *testing.T) {
		origLoginAttempts := loginAttempts
		loginAttempts = newLoginLimiter()
		t.Cleanup(func() { loginAttempts = origLoginAttempts })

		brandFalse := false
		sessions := &stubUnifiedMailboxSessions{brandMatchAllowed: &brandFalse}
		h := &UnifiedAuthHandler{
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 10, address: "brand@example.com", hash: mboxHash},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: &stubUnifiedAdminStore{},
		}
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(middleware.ContextBrandID, int64(99))
			c.Next()
		})
		h.RegisterRoutes(r)

		body, _ := json.Marshal(map[string]string{
			"email":    "brand@example.com",
			"password": "correct-horse-battery",
		})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden || sessions.created != 0 {
			t.Fatalf("expected 403 BRAND_HOST_TENANT_MISMATCH and 0 sessions, got %d (%s)", w.Code, w.Body.String())
		}

		// Repeated bad passwords trigger loginAttempts 429 RATE_LIMITED
		sessions.brandMatchAllowed = nil
		badBody, _ := json.Marshal(map[string]string{
			"email":    "brand@example.com",
			"password": "wrong-password",
		})
		var lastCode int
		for i := 0; i < 10; i++ {
			reqFail := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(badBody))
			reqFail.Header.Set("Content-Type", "application/json")
			reqFail.RemoteAddr = "198.51.100.77:12345"
			wFail := httptest.NewRecorder()
			r.ServeHTTP(wFail, reqFail)
			lastCode = wFail.Code
			if lastCode == http.StatusTooManyRequests {
				break
			}
		}
		if lastCode != http.StatusTooManyRequests {
			t.Fatalf("expected 429 RATE_LIMITED after repeated failures, got %d", lastCode)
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

	t.Run("auth.before_login@1 policy allow, deny, challenge, fail-open, and super_admin anti-lockout", func(t *testing.T) {
		var policyAction string
		var policyErr error
		var hookCalls int
		var lastHookReq plugingo.HookRequest

		policyHandler := &AuthPolicyHookHandler{
			PluginHostBaseURL: "http://plugin-host.invalid",
			InternalSecret:    "sec-unified",
			AdminBypassToken:  "bypass-unified",
			HTTPClient: &http.Client{
				Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					hookCalls++
					raw, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(raw, &lastHookReq)
					if policyErr != nil {
						return nil, policyErr
					}
					respBytes, _ := json.Marshal(plugingo.HookPipelineResponse{
						Action: policyAction,
						Reason: "policy blocked",
					})
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(respBytes)),
						Header:     make(http.Header),
					}, nil
				}),
			},
		}

		sessions := &stubUnifiedMailboxSessions{}
		authStore := &stubUnifiedAuthStore{
			usersByID: map[int64]store.GetUserByIDRow{
				5: {
					ID:           5,
					Email:        "admin@example.com",
					PasswordHash: panelHash,
					Status:       "active",
					MfaEnabled:   false,
				},
			},
		}
		adminStore := &stubUnifiedAdminStore{
			byUser: map[int64]*middleware.AdminAccess{
				5: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
			byMailbox: map[int64]*middleware.AdminAccess{
				20: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		h := &UnifiedAuthHandler{
			Auth: &AuthHandler{Store: authStore, AdminStore: adminStore},
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 10, address: "member@example.com", hash: mboxHash},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: adminStore,
			AuthPolicy: policyHandler,
		}
		r := gin.New()
		h.RegisterRoutes(r)

		doLogin := func(emailAddr, bypass string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(map[string]string{
				"email":    emailAddr,
				"password": "correct-horse-battery",
			})
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if bypass != "" {
				req.Header.Set("X-Urmail-Admin-Bypass", bypass)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			return w
		}

		// 1. Allow -> 200 and metadata carries service=workspace, protocol=http.
		policyAction = "allow"
		policyErr = nil
		wAllow := doLogin("member@example.com", "")
		if wAllow.Code != http.StatusOK {
			t.Fatalf("expected 200 on allow, got %d: %s", wAllow.Code, wAllow.Body.String())
		}
		if lastHookReq.Metadata["service"] != "workspace" || lastHookReq.Metadata["protocol"] != "http" {
			t.Fatalf("expected workspace/http metadata, got %+v", lastHookReq.Metadata)
		}

		// 2. Deny -> 403 AUTH_POLICY_DENIED, no new session.
		beforeSessions := sessions.created
		policyAction = "deny"
		wDeny := doLogin("member@example.com", "")
		if wDeny.Code != http.StatusForbidden || !strings.Contains(wDeny.Body.String(), "AUTH_POLICY_DENIED") {
			t.Fatalf("expected 403 AUTH_POLICY_DENIED, got %d: %s", wDeny.Code, wDeny.Body.String())
		}
		if sessions.created != beforeSessions {
			t.Fatalf("denied login must not create mailbox session")
		}

		// 3. Require challenge -> 403 AUTH_CHALLENGE_REQUIRED, no new session.
		policyAction = "require_challenge"
		wChall := doLogin("member@example.com", "")
		if wChall.Code != http.StatusForbidden || !strings.Contains(wChall.Body.String(), "AUTH_CHALLENGE_REQUIRED") {
			t.Fatalf("expected 403 AUTH_CHALLENGE_REQUIRED, got %d: %s", wChall.Code, wChall.Body.String())
		}
		if sessions.created != beforeSessions {
			t.Fatalf("challenged login must not create mailbox session")
		}

		// 4. Bypass header -> 200 even when plugin host would deny.
		policyAction = "deny"
		callsBeforeBypass := hookCalls
		wBypass := doLogin("member@example.com", "bypass-unified")
		if wBypass.Code != http.StatusOK {
			t.Fatalf("expected 200 with bypass token, got %d: %s", wBypass.Code, wBypass.Body.String())
		}
		if hookCalls != callsBeforeBypass {
			t.Fatalf("bypass token must skip plugin host call")
		}

		// 5. Fail-open -> 200 on plugin host transport error.
		policyErr = errors.New("plugin host down")
		wFailOpen := doLogin("member@example.com", "")
		if wFailOpen.Code != http.StatusOK {
			t.Fatalf("expected 200 fail-open, got %d: %s", wFailOpen.Code, wFailOpen.Body.String())
		}

		// 6. Super-admin anti-lockout -> never calls plugin host and succeeds even when policyAction=deny.
		policyErr = nil
		policyAction = "deny"
		h.Mailbox.Auth = &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 20, address: "admin@example.com", hash: mboxHash}
		callsBeforeAdmin := hookCalls
		wAdmin := doLogin("admin@example.com", "")
		if wAdmin.Code != http.StatusOK {
			t.Fatalf("expected 200 for super_admin anti-lockout, got %d: %s", wAdmin.Code, wAdmin.Body.String())
		}
		if hookCalls != callsBeforeAdmin {
			t.Fatalf("super_admin login must never call plugin host")
		}
	})
}

func TestUnifiedLogin_SingleMFASourceAndChallengeContract(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mboxHash, err := domainMail.HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash mailbox password: %v", err)
	}
	panelHash, err := panelpassword.Hash("legacy-admin-password")
	if err != nil {
		t.Fatalf("hash panel password: %v", err)
	}
	mboxKey, err := totp.Generate(totp.GenerateOpts{Issuer: "urMail", AccountName: "admin@example.com"})
	if err != nil {
		t.Fatalf("generate mailbox totp: %v", err)
	}
	staleAdminKey, err := totp.Generate(totp.GenerateOpts{Issuer: "urMail", AccountName: "admin-stale@example.com"})
	if err != nil {
		t.Fatalf("generate stale admin totp: %v", err)
	}

	t.Run("prefers single mailbox TOTP secret when mailbox and user secrets differ", func(t *testing.T) {
		authStore := &stubUnifiedAuthStore{
			usersByID: map[int64]store.GetUserByIDRow{
				5: {
					ID:           5,
					Email:        "admin@example.com",
					PasswordHash: panelHash,
					Status:       "active",
					MfaEnabled:   true,
					MfaSecret:    pgtype.Text{String: staleAdminKey.Secret(), Valid: true},
				},
			},
		}
		adminStore := &stubUnifiedAdminStore{
			byUser: map[int64]*middleware.AdminAccess{
				5: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
			byMailbox: map[int64]*middleware.AdminAccess{
				20: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		sessions := &stubUnifiedMailboxSessions{}
		authHandler := &AuthHandler{Store: authStore, AdminStore: adminStore}
		h := &UnifiedAuthHandler{
			Auth: authHandler,
			Mailbox: &MailboxNativeHandler{
				Auth: &stubUnifiedMailboxAuth{
					tenantID:   1,
					mailboxID:  20,
					address:    "admin@example.com",
					hash:       mboxHash,
					mfaEnabled: true,
					mfaSecret:  pgtype.Text{String: mboxKey.Secret(), Valid: true},
				},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: adminStore,
		}
		authHandler.Mailbox = h.Mailbox

		r := gin.New()
		h.RegisterRoutes(r)
		r.POST("/auth/mfa/verify", authHandler.MFAVerify)

		// 1. Password-only returns BOTH mfa_required and mfa_challenge_required plus mfa_token & telegram_push_available
		body1, _ := json.Marshal(map[string]string{
			"email":    "admin@example.com",
			"password": "correct-horse-battery",
		})
		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body1))
		req1.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
		}
		var resp1 map[string]any
		_ = json.Unmarshal(w1.Body.Bytes(), &resp1)
		if resp1["mfa_required"] != true || resp1["mfa_challenge_required"] != true {
			t.Fatalf("expected both mfa_required and mfa_challenge_required=true, got %v", resp1)
		}
		mfaToken, _ := resp1["mfa_token"].(string)
		if mfaToken == "" {
			t.Fatalf("expected non-empty mfa_token, got %v", resp1)
		}
		if _, hasPush := resp1["telegram_push_available"]; !hasPush {
			t.Fatalf("expected telegram_push_available in challenge response, got %v", resp1)
		}

		// 2. Second leg via /auth/mfa/verify with mailbox TOTP code issues BOTH mailbox & admin sessions
		code, err := totp.GenerateCode(mboxKey.Secret(), time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}
		verifyBody, _ := json.Marshal(map[string]string{
			"mfa_token": mfaToken,
			"code":      code,
		})
		reqVerify := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/mfa/verify", bytes.NewReader(verifyBody))
		reqVerify.Header.Set("Content-Type", "application/json")
		wVerify := httptest.NewRecorder()
		r.ServeHTTP(wVerify, reqVerify)
		if wVerify.Code != http.StatusOK {
			t.Fatalf("expected 200 from MFAVerify, got %d: %s", wVerify.Code, wVerify.Body.String())
		}
		var verifyResp map[string]any
		_ = json.Unmarshal(wVerify.Body.Bytes(), &verifyResp)
		if verifyResp["admin_token"] == "" || verifyResp["mailbox_token"] == "" || verifyResp["console_allowed"] != true {
			t.Fatalf("expected admin_token, mailbox_token, and console_allowed=true, got %v", verifyResp)
		}
		if sessions.created != 1 {
			t.Fatalf("expected 1 companion workspace session created, got %d", sessions.created)
		}

		// 3. Direct UnifiedLogin with totp_code matching mailbox TOTP also succeeds without checking stale users.mfa_secret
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
			t.Fatalf("expected 200 on direct TOTP login, got %d: %s", w2.Code, w2.Body.String())
		}
		var resp2 map[string]any
		_ = json.Unmarshal(w2.Body.Bytes(), &resp2)
		if resp2["console_allowed"] != true || resp2["mailbox_token"] == "" {
			t.Fatalf("expected console_allowed=true and mailbox_token, got %v", resp2)
		}
	})

	t.Run("mailbox-only MFA returns mfa_token and MFAVerify issues workspace session", func(t *testing.T) {
		sessions := &stubUnifiedMailboxSessions{}
		authHandler := &AuthHandler{}
		h := &UnifiedAuthHandler{
			Auth: authHandler,
			Mailbox: &MailboxNativeHandler{
				Auth: &stubUnifiedMailboxAuth{
					tenantID:   1,
					mailboxID:  30,
					address:    "member-mfa@example.com",
					hash:       mboxHash,
					mfaEnabled: true,
					mfaSecret:  pgtype.Text{String: mboxKey.Secret(), Valid: true},
				},
				Sessions: sessions,
				Vault:    webmail.NewMemoryVault(),
			},
			AdminStore: &stubUnifiedAdminStore{},
		}
		authHandler.Mailbox = h.Mailbox

		r := gin.New()
		h.RegisterRoutes(r)
		r.POST("/auth/mfa/verify", authHandler.MFAVerify)

		body1, _ := json.Marshal(map[string]string{
			"email":    "member-mfa@example.com",
			"password": "correct-horse-battery",
		})
		req1 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/unified-login", bytes.NewReader(body1))
		req1.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, req1)
		if w1.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
		}
		var resp1 map[string]any
		_ = json.Unmarshal(w1.Body.Bytes(), &resp1)
		if resp1["mfa_required"] != true || resp1["mfa_challenge_required"] != true {
			t.Fatalf("expected both mfa_required and mfa_challenge_required=true, got %v", resp1)
		}
		mfaToken, _ := resp1["mfa_token"].(string)
		if mfaToken == "" {
			t.Fatalf("expected mfa_token for mailbox-only MFA, got %v", resp1)
		}

		code, err := totp.GenerateCode(mboxKey.Secret(), time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}
		verifyBody, _ := json.Marshal(map[string]string{
			"mfa_token": mfaToken,
			"code":      code,
		})
		reqVerify := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/mfa/verify", bytes.NewReader(verifyBody))
		reqVerify.Header.Set("Content-Type", "application/json")
		wVerify := httptest.NewRecorder()
		r.ServeHTTP(wVerify, reqVerify)
		if wVerify.Code != http.StatusOK {
			t.Fatalf("expected 200 from MFAVerify, got %d: %s", wVerify.Code, wVerify.Body.String())
		}
		var verifyResp map[string]any
		_ = json.Unmarshal(wVerify.Body.Bytes(), &verifyResp)
		if verifyResp["is_admin"] != false || verifyResp["console_allowed"] != false || verifyResp["mailbox_token"] == "" {
			t.Fatalf("expected non-admin workspace session response, got %v", verifyResp)
		}
		if sessions.created != 1 {
			t.Fatalf("expected 1 mailbox session created, got %d", sessions.created)
		}
	})
}

func TestUnifiedAuth_BindMailboxValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &UnifiedAuthHandler{}
	r := gin.New()
	r.POST("/auth/bind-mailbox", h.BindMailbox)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/bind-mailbox", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when unauthenticated, got %d", w.Code)
	}
}
