package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	storepkg "github.com/bushixiucai/urmail/internal/store"
)

func TestRequireConsoleMFA(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("enforce=false allows unverified session", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(ContextUserID, int64(1))
			c.Next()
		})
		r.Use(RequireConsoleMFA(false, func(_ context.Context, _ int64, _ string) (bool, error) {
			return false, nil
		}))
		r.GET("/api/v1/domains", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/domains", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 when enforce=false, got %d", w.Code)
		}
	})

	t.Run("enforce=true blocks unverified session with MFA_REQUIRED_FOR_CONSOLE", func(t *testing.T) {
		var gotUserID int64
		var gotToken string
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(ContextUserID, int64(42))
			c.Next()
		})
		r.Use(RequireConsoleMFA(true, func(_ context.Context, uid int64, tok string) (bool, error) {
			gotUserID = uid
			gotToken = tok
			return false, nil
		}))
		r.GET("/api/v1/domains", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/domains", nil)
		req.Header.Set("Authorization", "Bearer tok-abc")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", w.Code)
		}
		if gotUserID != 42 || gotToken != "tok-abc" {
			t.Fatalf("unexpected verifier args: uid=%d tok=%q", gotUserID, gotToken)
		}
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal body: %v", err)
		}
		if body.Error.Code != "MFA_REQUIRED_FOR_CONSOLE" {
			t.Fatalf("expected MFA_REQUIRED_FOR_CONSOLE, got %q", body.Error.Code)
		}
	})

	t.Run("enforce=true allows verified session", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(ContextUserID, int64(42))
			c.Next()
		})
		r.Use(RequireConsoleMFA(true, func(_ context.Context, _ int64, _ string) (bool, error) {
			return true, nil
		}))
		r.GET("/api/v1/domains", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/domains", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})

	t.Run("enforce=true fails closed on verifier error", func(t *testing.T) {
		r := gin.New()
		r.Use(RequireConsoleMFA(true, func(_ context.Context, _ int64, _ string) (bool, error) {
			return false, errors.New("db down")
		}))
		r.GET("/api/v1/domains", func(c *gin.Context) { c.Status(http.StatusOK) })

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/domains", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", w.Code)
		}
	})

	t.Run("enforce=true exempts auth self-service paths", func(t *testing.T) {
		r := gin.New()
		r.Use(RequireConsoleMFA(true, func(_ context.Context, _ int64, _ string) (bool, error) {
			return false, nil
		}))
		r.GET("/api/v1/auth/me", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.POST("/api/v1/auth/mfa/setup", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.POST("/api/v1/auth/mfa/verify", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.POST("/api/v1/auth/logout", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.POST("/api/v1/auth/step-up", func(c *gin.Context) { c.Status(http.StatusOK) })
		r.GET("/auth/me", func(c *gin.Context) { c.Status(http.StatusOK) })

		cases := []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/api/v1/auth/me"},
			{http.MethodPost, "/api/v1/auth/mfa/setup"},
			{http.MethodPost, "/api/v1/auth/mfa/verify"},
			{http.MethodPost, "/api/v1/auth/logout"},
			{http.MethodPost, "/api/v1/auth/step-up"},
			{http.MethodGet, "/auth/me"},
		}
		for _, tc := range cases {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200 for exempt path %s %s, got %d", tc.method, tc.path, w.Code)
			}
		}
	})

	t.Run("nil verifier falls back to ContextSession MfaVerifiedAt", func(t *testing.T) {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			if c.GetHeader("X-Verified") == "1" {
				c.Set(ContextSession, storepkg.Sessions{ID: "s1", MfaVerifiedAt: 123456})
			} else {
				c.Set(ContextSession, storepkg.Sessions{ID: "s2", MfaVerifiedAt: 0})
			}
			c.Next()
		})
		r.Use(RequireConsoleMFA(true, nil))
		r.GET("/api/v1/domains", func(c *gin.Context) { c.Status(http.StatusOK) })

		reqUnverified := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/domains", nil)
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, reqUnverified)
		if w1.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for unverified ContextSession, got %d", w1.Code)
		}

		reqVerified := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/domains", nil)
		reqVerified.Header.Set("X-Verified", "1")
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, reqVerified)
		if w2.Code != http.StatusOK {
			t.Fatalf("expected 200 for verified ContextSession, got %d", w2.Code)
		}
	})
}
