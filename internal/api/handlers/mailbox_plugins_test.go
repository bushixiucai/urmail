package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestMailboxPluginsListActiveRequiresSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &MailboxPluginsHandler{}
	r.GET("/plugins/active", h.ListActive)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/plugins/active", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without mailbox session, got %d", rec.Code)
	}
}

func TestMailboxPluginsListActiveNilPoolReturnsEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &MailboxPluginsHandler{}
	r.GET("/plugins/active", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 7})
		h.ListActive(c)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/plugins/active", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Plugins []ActiveMailboxPlugin `json:"plugins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Plugins) != 0 {
		t.Fatalf("expected empty plugins slice, got %+v", body.Plugins)
	}
}
