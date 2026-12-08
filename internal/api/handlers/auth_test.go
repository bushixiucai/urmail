package handlers

import (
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

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type stubMeAuthStore struct {
	AuthStore
	usersByID map[int64]store.GetUserByIDRow
	sessions  map[string]store.Sessions
}

func (s *stubMeAuthStore) GetUserByID(_ context.Context, id int64) (store.GetUserByIDRow, error) {
	u, ok := s.usersByID[id]
	if !ok {
		return store.GetUserByIDRow{}, sql.ErrNoRows
	}
	return u, nil
}

func (s *stubMeAuthStore) GetUserTenants(_ context.Context, _ int64) ([]store.GetUserTenantsRow, error) {
	return []store.GetUserTenantsRow{}, nil
}

func (s *stubMeAuthStore) CheckPlatformAdmin(_ context.Context, _ int64) (bool, error) {
	return true, nil
}

func (s *stubMeAuthStore) GetSessionByID(_ context.Context, id string) (store.Sessions, error) {
	sess, ok := s.sessions[id]
	if !ok {
		return store.Sessions{}, sql.ErrNoRows
	}
	return sess, nil
}

type stubMeMailboxSessions struct {
	byHash  map[string]webmail.Session
	created int
}

func (s *stubMeMailboxSessions) Create(_ context.Context, tokenHash, address, _ string, _ bool) (webmail.Session, error) {
	s.created++
	sess := webmail.Session{
		TokenHash: tokenHash,
		Address:   address,
		TenantID:  1,
		MailboxID: 20,
		ExpiresAt: time.Now().Add(30 * time.Minute),
	}
	if s.byHash == nil {
		s.byHash = make(map[string]webmail.Session)
	}
	s.byHash[tokenHash] = sess
	return sess, nil
}

func (s *stubMeMailboxSessions) Get(_ context.Context, tokenHash string) (webmail.Session, error) {
	if s.byHash == nil {
		return webmail.Session{}, pgx.ErrNoRows
	}
	sess, ok := s.byHash[tokenHash]
	if !ok {
		return webmail.Session{}, pgx.ErrNoRows
	}
	return sess, nil
}

func (s *stubMeMailboxSessions) Revoke(_ context.Context, tokenHash string) error {
	delete(s.byHash, tokenHash)
	return nil
}

func TestAuthMe_UnifiedStates(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h := &AuthHandler{Store: &stubMeAuthStore{}}
		r := gin.New()
		r.GET("/auth/me", h.Me)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/me", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("mailbox-only session cookie returns unified workspace state", func(t *testing.T) {
		rawTok := "mailbox-cookie-secret"
		sessions := &stubMeMailboxSessions{
			byHash: map[string]webmail.Session{
				mailboxprincipal.HashToken(rawTok): {
					TokenHash: mailboxprincipal.HashToken(rawTok),
					TenantID:  1,
					MailboxID: 42,
					Address:   "member@example.com",
					ExpiresAt: time.Now().Add(30 * time.Minute),
				},
			},
		}
		h := &AuthHandler{
			Store: &stubMeAuthStore{},
			Mailbox: &MailboxNativeHandler{
				Sessions: sessions,
			},
		}
		r := gin.New()
		r.GET("/auth/me", h.Me)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/me", nil)
		req.AddCookie(&http.Cookie{Name: middleware.MailboxSessionCookieFallback, Value: rawTok})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["is_admin"] != false || resp["console_allowed"] != false || resp["needs_mailbox_binding"] != false {
			t.Fatalf("unexpected mailbox-only flags: %v", resp)
		}
		mbox, _ := resp["mailbox"].(map[string]any)
		if mbox == nil || mbox["address"] != "member@example.com" || int64(mbox["id"].(float64)) != 42 {
			t.Fatalf("expected mailbox object, got %v", resp["mailbox"])
		}
	})

	t.Run("admin session with bound mailbox transparently issues companion mailbox cookie", func(t *testing.T) {
		adminTok := "admin-cookie-secret"
		authStore := &stubMeAuthStore{
			usersByID: map[int64]store.GetUserByIDRow{
				5: {
					ID:          5,
					Email:       "admin@example.com",
					DisplayName: pgtype.Text{String: "Admin", Valid: true},
					Locale:      "zh-CN",
					MfaEnabled:  true,
				},
			},
			sessions: map[string]store.Sessions{
				middleware.HashSessionToken(adminTok): {
					ID:            middleware.HashSessionToken(adminTok),
					UserID:        5,
					TenantID:      pgtype.Int8{Int64: 1, Valid: true},
					CsrfToken:     "csrf-1",
					ExpiresAt:     time.Now().Add(time.Hour).Unix(),
					MfaVerifiedAt: time.Now().Unix(),
				},
			},
		}
		adminStore := &stubUnifiedAdminStore{
			byUser: map[int64]*middleware.AdminAccess{
				5: {UserID: 5, MailboxID: 20, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		mboxSessions := &stubMeMailboxSessions{}
		h := &AuthHandler{
			Store:      authStore,
			AdminStore: adminStore,
			Mailbox: &MailboxNativeHandler{
				Auth:     &stubUnifiedMailboxAuth{tenantID: 1, mailboxID: 20, address: "admin@example.com"},
				Sessions: mboxSessions,
			},
		}
		r := gin.New()
		r.GET("/auth/me", h.Me)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/me", nil)
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieFallback, Value: adminTok})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["console_allowed"] != true || resp["mfa_setup_required"] != false || resp["needs_mailbox_binding"] != false {
			t.Fatalf("unexpected admin flags: %v", resp)
		}
		if mboxSessions.created != 1 {
			t.Fatalf("expected companion mailbox session created, got %d", mboxSessions.created)
		}
		var sawMailboxCookie bool
		for _, ck := range w.Result().Cookies() {
			if (ck.Name == middleware.MailboxSessionCookieFallback || ck.Name == middleware.MailboxSessionCookieHost) && ck.Value != "" {
				sawMailboxCookie = true
			}
		}
		if !sawMailboxCookie {
			t.Fatalf("expected companion mailbox session cookie in response")
		}
	})

	t.Run("admin without mailbox returns needs_mailbox_binding=true and mailbox=null", func(t *testing.T) {
		adminTok := "admin-no-mbox"
		authStore := &stubMeAuthStore{
			usersByID: map[int64]store.GetUserByIDRow{
				7: {
					ID:         7,
					Email:      "legacy@example.com",
					Locale:     "zh-CN",
					MfaEnabled: false,
				},
			},
			sessions: map[string]store.Sessions{
				middleware.HashSessionToken(adminTok): {
					ID:        middleware.HashSessionToken(adminTok),
					UserID:    7,
					TenantID:  pgtype.Int8{Int64: 1, Valid: true},
					CsrfToken: "csrf-2",
					ExpiresAt: time.Now().Add(time.Hour).Unix(),
				},
			},
		}
		adminStore := &stubUnifiedAdminStore{
			byUser: map[int64]*middleware.AdminAccess{
				7: {UserID: 7, MailboxID: 0, RolePreset: rbac.PresetSuperAdmin, IsSuperAdmin: true, Permissions: rbac.AllPermissions(), DomainScope: rbac.DomainScopeAll},
			},
		}
		h := &AuthHandler{
			Store:      authStore,
			AdminStore: adminStore,
		}
		r := gin.New()
		r.GET("/auth/me", h.Me)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/auth/me", nil)
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieFallback, Value: adminTok})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["needs_mailbox_binding"] != true || resp["mfa_setup_required"] != true || resp["console_allowed"] != false {
			t.Fatalf("unexpected legacy admin flags: %v", resp)
		}
		if resp["mailbox"] != nil {
			t.Fatalf("expected mailbox=null, got %v", resp["mailbox"])
		}
	})
}
