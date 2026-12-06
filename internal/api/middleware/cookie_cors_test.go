package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/mailboxprincipal"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/timeutil"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestHostCookieAttributesHTTPSAndFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("https sets __Host- cookies without Domain", func(t *testing.T) {
		r := gin.New()
		r.GET("/login", func(c *gin.Context) {
			middleware.SetAdminSessionCookie(c, "admin-tok", 3600)
			middleware.SetMailboxSessionCookie(c, "mail-tok", 1800)
			middleware.SetCSRFCookie(c, "csrf-tok", 3600)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://panel.example.test/login", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		cookies := w.Result().Cookies()
		byName := make(map[string]*http.Cookie, len(cookies))
		for _, ck := range cookies {
			byName[ck.Name] = ck
		}

		for _, name := range []string{middleware.AdminSessionCookieHost, middleware.MailboxSessionCookieHost} {
			ck, ok := byName[name]
			if !ok {
				t.Fatalf("missing cookie %s", name)
			}
			if ck.Domain != "" {
				t.Fatalf("%s must have empty Domain, got %q", name, ck.Domain)
			}
			if ck.Path != "/" {
				t.Fatalf("%s must have Path=/, got %q", name, ck.Path)
			}
			if !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
				t.Fatalf("%s attributes mismatch: secure=%v httponly=%v samesite=%v", name, ck.Secure, ck.HttpOnly, ck.SameSite)
			}
		}

		csrf, ok := byName[middleware.CSRFCookieName]
		if !ok {
			t.Fatalf("missing cookie %s", middleware.CSRFCookieName)
		}
		if csrf.HttpOnly || !csrf.Secure || csrf.Domain != "" || csrf.Path != "/" || csrf.SameSite != http.SameSiteLaxMode {
			t.Fatalf("csrf cookie attributes mismatch: %+v", csrf)
		}
	})

	t.Run("http local dev falls back to unprefixed cookies", func(t *testing.T) {
		r := gin.New()
		r.GET("/login", func(c *gin.Context) {
			middleware.SetAdminSessionCookie(c, "admin-tok", 3600)
			middleware.SetMailboxSessionCookie(c, "mail-tok", 1800)
			middleware.SetCSRFCookie(c, "csrf-tok", 3600)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://localhost:8080/login", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		byName := make(map[string]*http.Cookie)
		for _, ck := range w.Result().Cookies() {
			byName[ck.Name] = ck
		}
		if _, ok := byName[middleware.AdminSessionCookieFallback]; !ok {
			t.Fatalf("expected fallback cookie %s", middleware.AdminSessionCookieFallback)
		}
		if _, ok := byName[middleware.MailboxSessionCookieFallback]; !ok {
			t.Fatalf("expected fallback cookie %s", middleware.MailboxSessionCookieFallback)
		}
		if byName[middleware.AdminSessionCookieFallback].Secure {
			t.Fatal("fallback cookie should not require Secure on plain HTTP")
		}
	})
}

func TestCORSAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.CORSAllowlist([]string{"https://app.example.test", "https://mail.example.test:8443"}))
	r.Any("/api/v1/ping", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	t.Run("same-origin passes without CORS headers", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example.test/api/v1/ping", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://api.example.test")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("same-origin should not emit ACAO, got %q", got)
		}
	})

	t.Run("allowlisted cross-origin preflight returns 204 with credentials", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodOptions, "https://api.example.test/api/v1/ping", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://app.example.test")
		req.Header.Set("Access-Control-Request-Method", "POST")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", w.Code)
		}
		if w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.test" {
			t.Fatalf("unexpected ACAO: %q", w.Header().Get("Access-Control-Allow-Origin"))
		}
		if w.Header().Get("Access-Control-Allow-Credentials") != "true" {
			t.Fatal("expected ACAC=true")
		}
		if w.Header().Get("Vary") != "Origin" {
			t.Fatalf("expected Vary=Origin, got %q", w.Header().Get("Vary"))
		}
	})

	t.Run("disallowed cross-origin preflight and request rejected with 403", func(t *testing.T) {
		for _, method := range []string{http.MethodOptions, http.MethodPost} {
			req := httptest.NewRequestWithContext(context.Background(), method, "https://api.example.test/api/v1/ping", nil)
			req.Header.Set("X-Forwarded-Proto", "https")
			req.Header.Set("Origin", "https://evil.example.test")
			if method == http.MethodOptions {
				req.Header.Set("Access-Control-Request-Method", "POST")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s disallowed origin: expected 403, got %d", method, w.Code)
			}
			if w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("disallowed origin must not receive ACAO")
			}
		}
	})
}

func TestCSRFSecFetchSiteAndDoubleSubmit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("Sec-Fetch-Site cross-site rejected without CORS allowlist", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(middleware.ContextSession, store.Sessions{CsrfToken: "tok"})
			c.Next()
		})
		r.Use(middleware.RequireCSRF())
		r.POST("/action", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://panel.example.test/action", nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Origin", "https://panel.example.test")
		req.Header.Set(middleware.CSRFHeader, "tok")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("Sec-Fetch-Site cross-site allowed when CORS allowlisted with valid CSRF token", func(t *testing.T) {
		r := gin.New()
		r.Use(middleware.CORSAllowlist([]string{"https://app.example.test"}))
		r.Use(func(c *gin.Context) {
			c.Set(middleware.ContextSession, store.Sessions{CsrfToken: "tok"})
			c.Next()
		})
		r.Use(middleware.RequireCSRF())
		r.POST("/action", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example.test/action", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://app.example.test")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set(middleware.CSRFHeader, "tok")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	})
}

type fakeAdminStore struct{ session store.Sessions }

func (f fakeAdminStore) GetSessionByID(_ context.Context, id string) (store.Sessions, error) {
	if id == f.session.ID {
		return f.session, nil
	}
	return store.Sessions{}, context.DeadlineExceeded
}

type fakeMailStore struct{ session webmail.Session }

func (f fakeMailStore) GetMailboxSession(_ context.Context, hash string) (webmail.Session, error) {
	if hash == f.session.TokenHash {
		return f.session, nil
	}
	return webmail.Session{}, webmail.ErrRevoked
}

func TestCookieAuthAndCORSOriginAllowsDualSubdomain(t *testing.T) {
	gin.SetMode(gin.TestMode)

	adminToken := "admin-cookie-secret"
	adminSess := store.Sessions{
		ID:         middleware.HashSessionToken(adminToken),
		UserID:     42,
		OriginHost: "admin.example.test",
		CsrfToken:  "admin-csrf",
		ExpiresAt:  timeutil.Micro(time.Now().Add(time.Hour)),
	}

	mailToken := "mail-cookie-secret"
	mailSess := webmail.Session{
		TokenHash:  mailboxprincipal.HashToken(mailToken),
		TenantID:   1,
		MailboxID:  9,
		Address:    "user@example.test",
		OriginHost: "mail.example.test",
		ExpiresAt:  time.Now().Add(time.Hour),
	}

	r := gin.New()
	r.Use(middleware.CORSAllowlist([]string{"https://admin.example.test", "https://mail.example.test"}))
	r.POST("/admin/check", middleware.RequireAuth(fakeAdminStore{session: adminSess}), middleware.RequireCSRF(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	r.POST("/mail/check", middleware.RequireMailboxAuth(fakeMailStore{session: mailSess}), middleware.RequireCSRF(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	t.Run("admin cookie auth succeeds across allowlisted dual-subdomain CORS", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example.test/admin/check", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Origin", "https://admin.example.test")
		req.Header.Set("Sec-Fetch-Site", "same-site")
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieHost, Value: adminToken})
		req.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: "admin-csrf"})
		req.Header.Set(middleware.CSRFHeader, "admin-csrf")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("mailbox cookie auth requires CSRF double-submit and succeeds on allowlisted CORS", func(t *testing.T) {
		reqNoCSRF := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example.test/mail/check", nil)
		reqNoCSRF.Header.Set("X-Forwarded-Proto", "https")
		reqNoCSRF.Header.Set("Origin", "https://mail.example.test")
		reqNoCSRF.AddCookie(&http.Cookie{Name: middleware.MailboxSessionCookieHost, Value: mailToken})
		reqNoCSRF.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: "mail-csrf"})
		wNoCSRF := httptest.NewRecorder()
		r.ServeHTTP(wNoCSRF, reqNoCSRF)
		if wNoCSRF.Code != http.StatusForbidden {
			t.Fatalf("missing CSRF header expected 403, got %d", wNoCSRF.Code)
		}

		reqOK := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.example.test/mail/check", nil)
		reqOK.Header.Set("X-Forwarded-Proto", "https")
		reqOK.Header.Set("Origin", "https://mail.example.test")
		reqOK.AddCookie(&http.Cookie{Name: middleware.MailboxSessionCookieHost, Value: mailToken})
		reqOK.AddCookie(&http.Cookie{Name: middleware.CSRFCookieName, Value: "mail-csrf"})
		reqOK.Header.Set(middleware.CSRFHeader, "mail-csrf")
		wOK := httptest.NewRecorder()
		r.ServeHTTP(wOK, reqOK)
		if wOK.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", wOK.Code, wOK.Body.String())
		}
	})

	t.Run("HTTPS rejects unprefixed fallback cookie", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "https://admin.example.test/admin/check", nil)
		req.Header.Set("X-Forwarded-Proto", "https")
		req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieFallback, Value: adminToken})
		req.Header.Set(middleware.CSRFHeader, "admin-csrf")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unprefixed cookie over HTTPS, got %d", w.Code)
		}
	})
}
