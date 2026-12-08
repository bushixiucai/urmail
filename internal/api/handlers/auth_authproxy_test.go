package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
)

// authProxySession inserts a live session for userID and returns its raw
// token (the fake store indexes sessions by the raw id, mirroring how the
// login flow hands the raw token to the browser while the middleware hashes
// it; CheckAuthProxy hashes before lookup, so these tests index by hash).
func authProxySession(t *testing.T, f *fakeAuthStore, userID int64) (string, store.Sessions) {
	t.Helper()
	token := fmt.Sprintf("%d-%s", userID, strings.Repeat("t", 40))
	session := store.Sessions{
		ID:        middleware.HashSessionToken(token),
		UserID:    userID,
		ExpiresAt: timeutil.NowMicro() + int64(time.Hour),
	}
	f.sessions[session.ID] = session
	return token, session
}

func authProxyRouter(h *AuthHandler) *gin.Engine {
	router := gin.New()
	router.GET("/api/v1/auth/check", h.CheckAuthProxy)
	return router
}

// TestCheckAuthProxyPlatformAdminOnly is the GRAFANA-DESIGN §4 fail-closed
// contract: only a live platform-admin session earns the mailbox and role
// headers; every other credential state is a bare 403.
func TestCheckAuthProxyPlatformAdminOnly(t *testing.T) {
	f := newFakeAuthStore()
	adminID := f.addUser(t, "root@example.test", false, "", nil)
	plainID := f.addUser(t, "user@example.test", false, "", nil)
	f.admins = map[int64]bool{adminID: true}

	adminToken, _ := authProxySession(t, f, adminID)
	plainToken, _ := authProxySession(t, f, plainID)
	expiredToken := "expired-" + strings.Repeat("t", 40)
	f.sessions[middleware.HashSessionToken(expiredToken)] = store.Sessions{
		ID:        middleware.HashSessionToken(expiredToken),
		UserID:    adminID,
		ExpiresAt: timeutil.NowMicro() - 1,
	}

	h := NewAuthHandler(f)
	h.PanelDomain = "example.test"
	router := authProxyRouter(h)

	for _, tc := range []struct {
		name   string
		cookie string
		bearer string
		status int
	}{
		{"admin cookie", adminToken, "", http.StatusOK},
		{"admin bearer passthrough", "", "Bearer " + adminToken, http.StatusOK},
		{"non-admin", plainToken, "", http.StatusForbidden},
		{"expired session", expiredToken, "", http.StatusForbidden},
		{"no credential", "", "", http.StatusForbidden},
		{"garbage token", "not-a-session", "", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), "GET", "/api/v1/auth/check", nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: authProxyCookie, Value: tc.cookie})
			}
			if tc.bearer != "" {
				req.Header.Set("Authorization", tc.bearer)
			}
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != tc.status {
				t.Fatalf("status=%d want %d", resp.Code, tc.status)
			}
			if tc.status != http.StatusOK {
				return
			}
			if got := resp.Header().Get("X-URMAIL-Mailbox"); got != "root@example.test" {
				t.Fatalf("mailbox header %q", got)
			}
			if got := resp.Header().Get("X-WEBAUTH-ROLE"); got != "Admin" {
				t.Fatalf("role header %q", got)
			}
			if got := resp.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
				t.Fatalf("cache-control %q", got)
			}
		})
	}
}

// TestLoginIssuesParentDomainAuthProxyCookie pins the cookie issuance side
// of GRAFANA-DESIGN §4: with PanelDomain set the login response carries the
// parent-domain HttpOnly session cookie; without it the historical
// localStorage-only behavior is unchanged.
func TestLoginIssuesParentDomainAuthProxyCookie(t *testing.T) {
	f := newFakeAuthStore()
	f.addUser(t, "root@example.test", false, "", nil)

	build := func(panelDomain string) (*gin.Engine, *AuthHandler) {
		h := NewAuthHandler(f)
		h.PanelDomain = panelDomain
		router := gin.New()
		router.POST("/api/v1/auth/login", h.Login)
		return router, h
	}

	for _, tc := range []struct {
		name       string
		panel      string
		proto      string
		wantCookie bool
		wantSecure bool
	}{
		{"with domain over https", "example.test", "https", true, true},
		{"with domain over http", "example.test", "http", true, false},
		{"without domain", "", "https", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router, _ := build(tc.panel)
			req := httptest.NewRequestWithContext(context.Background(), "POST", "/api/v1/auth/login",
				strings.NewReader(`{"email":"root@example.test","password":"correct-horse"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "https://panel.example.test")
			req.Header.Set("X-Forwarded-Proto", tc.proto)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("login status=%d body=%s", resp.Code, resp.Body.String())
			}
			cookies := resp.Result().Cookies()
			var found *http.Cookie
			for _, c := range cookies {
				if c.Name == authProxyCookie {
					found = c
				}
			}
			if tc.wantCookie {
				if found == nil {
					t.Fatalf("auth proxy cookie missing; got %v", cookies)
				}
				// RFC6265: a leading dot is optional; Domain=example.test
				// already covers every subdomain (the parent-domain cookie).
				if got := strings.TrimPrefix(found.Domain, "."); got != "example.test" {
					t.Fatalf("cookie domain %q", found.Domain)
				}
				if !found.HttpOnly {
					t.Fatal("cookie must be HttpOnly")
				}
				if found.Secure != tc.wantSecure {
					t.Fatalf("cookie secure=%v want %v", found.Secure, tc.wantSecure)
				}
				if found.MaxAge <= 0 {
					t.Fatalf("cookie max age %d", found.MaxAge)
				}
			} else if found != nil {
				t.Fatalf("unexpected auth proxy cookie %v", found)
			}
		})
	}
	_ = pgtype.Text{}
}

type unavailableRoleStore struct{ *scopedAuthStore }

func (s *unavailableRoleStore) CheckPlatformAdmin(context.Context, int64) (bool, error) {
	return false, context.DeadlineExceeded
}

func TestDashboardAccessSessionAndRole(t *testing.T) {
	f := newFakeAuthStore()
	adminID := f.addUser(t, "admin@example.test", false, "", nil)
	plainID := f.addUser(t, "member@example.test", false, "", nil)
	f.admins = map[int64]bool{adminID: true}
	admin, session := authProxySession(t, f, adminID)
	member, _ := authProxySession(t, f, plainID)
	h := NewAuthHandler(&scopedAuthStore{f})
	router := gin.New()
	router.GET("/api/v1/auth/dashboard", h.DashboardAccess)

	for _, tc := range []struct {
		name, cookie, bearer string
		code                 int
		body                 string
	}{
		{"anonymous", "", "", 401, ""},
		{"expired bearer", admin, "invalid", 401, ""},
		{"admin cookie alone", admin, "", 200, `{"browser_session_ready":true}`},
		{"matching session", admin, admin, 200, `{"browser_session_ready":true}`},
		{"bearer alone", "", admin, 200, `{"browser_session_ready":false}`},
		{"different cookie", member, admin, 200, `{"browser_session_ready":false}`},
		{"unrelated admin cookie", admin, member, 403, ""},
		{"ordinary panel session", member, "", 403, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/auth/dashboard", nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: authProxyCookie, Value: tc.cookie})
			}
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.code || w.Body.String() != tc.body || w.Header().Get("Cache-Control") != "no-store" ||
				w.Header().Get("X-WEBAUTH-ROLE") != "" || w.Header().Get("X-URMAIL-Mailbox") != "" {
				t.Fatalf("unexpected response, status %d body %q", w.Code, w.Body.String())
			}
		})
	}

	for _, tc := range []struct {
		name    string
		status  int
		prepare func(*gin.Context)
	}{
		{"active brand", 403, func(c *gin.Context) { c.Set(middleware.ContextBrandID, int64(1)) }},
		{"foreign origin", 401, func(*gin.Context) { s := session; s.OriginHost = "other.example.test"; f.sessions[s.ID] = s }},
		{"expired cookie", 401, func(*gin.Context) { s := session; s.ExpiresAt = timeutil.NowMicro() - 1; f.sessions[s.ID] = s }},
		{"role lookup unavailable", 503, func(*gin.Context) { h.Store = &unavailableRoleStore{&scopedAuthStore{f}} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.sessions[session.ID] = session
			r := gin.New()
			r.Use(func(c *gin.Context) { tc.prepare(c); c.Next() })
			r.GET("/status", h.DashboardAccess)
			r.GET("/proxy", h.CheckAuthProxy)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/status", nil)
			req.AddCookie(&http.Cookie{Name: authProxyCookie, Value: admin})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status || w.Body.Len() != 0 {
				t.Fatalf("unexpected status %d", w.Code)
			}
			req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/proxy", nil)
			req.AddCookie(&http.Cookie{Name: authProxyCookie, Value: admin})
			w = httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden || w.Body.Len() != 0 ||
				w.Header().Get("X-WEBAUTH-ROLE") != "" || w.Header().Get("X-URMAIL-Mailbox") != "" {
				t.Fatalf("proxy must deny the same session, status %d", w.Code)
			}
		})
	}
}

func TestUnifiedAdminCookieAuthProxy(t *testing.T) {
	const adminEmail = "ops@example.com"
	f := newFakeAuthStore()
	adminID := f.addUser(t, adminEmail, false, "", nil)
	f.admins = map[int64]bool{adminID: true}
	adminTok, _ := authProxySession(t, f, adminID)

	h := NewAuthHandler(f)
	r := gin.New()
	r.GET("/api/v1/auth/check", h.CheckAuthProxy)
	r.GET("/api/v1/auth/dashboard", h.DashboardAccess)

	t.Run("HTTPS __Host-urmail_admin_sid succeeds on check and dashboard", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://box.example.test/api/v1/auth/check", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieHost, Value: adminTok})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("X-URMAIL-Mailbox") != adminEmail || w.Header().Get("X-WEBAUTH-ROLE") != "Admin" {
			t.Fatalf("check failed: status=%d mailbox=%q role=%q", w.Code, w.Header().Get("X-URMAIL-Mailbox"), w.Header().Get("X-WEBAUTH-ROLE"))
		}

		reqDash := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://box.example.test/api/v1/auth/dashboard", nil)
		reqDash.Header.Set("X-Forwarded-Proto", "https")
		reqDash.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieHost, Value: adminTok})
		wDash := httptest.NewRecorder()
		r.ServeHTTP(wDash, reqDash)
		if wDash.Code != http.StatusOK || wDash.Body.String() != `{"browser_session_ready":true}` {
			t.Fatalf("dashboard failed: status=%d body=%s", wDash.Code, wDash.Body.String())
		}
	})

	t.Run("HTTP urmail_admin_sid fallback succeeds on check", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://box.example.test/api/v1/auth/check", nil)
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieFallback, Value: adminTok})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("X-URMAIL-Mailbox") != adminEmail {
			t.Fatalf("http fallback check failed: status=%d mailbox=%q", w.Code, w.Header().Get("X-URMAIL-Mailbox"))
		}
	})

	t.Run("live __Host-urmail_admin_sid takes precedence over stale urmail_panel_session", func(t *testing.T) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://mail.example.com/api/v1/auth/dashboard", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.AddCookie(&http.Cookie{Name: authProxyCookie, Value: "stale-dead-panel-cookie"})
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieHost, Value: adminTok})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Body.String() != `{"browser_session_ready":true}` {
			t.Fatalf("stale panel cookie shadowed live admin cookie: status=%d body=%s", w.Code, w.Body.String())
		}
	})
}
