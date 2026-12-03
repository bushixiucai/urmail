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
	"github.com/bushixiucai/urmail/internal/webmail"
)

func TestValidateLabelInput(t *testing.T) {
	cases := []struct {
		name string
		req  mailboxLabelReq
		ok   bool
	}{
		{"valid", mailboxLabelReq{Name: "Finance", ColorIdx: 3}, true},
		{"empty", mailboxLabelReq{Name: "   ", ColorIdx: 0}, false},
		{"bad_color_neg", mailboxLabelReq{Name: "Work", ColorIdx: -1}, false},
		{"bad_color_hi", mailboxLabelReq{Name: "Work", ColorIdx: 8}, false},
		{"newline", mailboxLabelReq{Name: "Work\nInjected", ColorIdx: 1}, false},
	}
	for _, tc := range cases {
		if got := validateLabelInput(&tc.req); got != tc.ok {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.ok)
		}
	}
}

func TestUnsubscribeBlocksPrivateAndInvalidURLs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &MailboxNativeHandler{
		Enabled:  true,
		Auth:     &fakeMailboxAuth{},
		Sessions: &fakeMailboxSessions{},
	}

	for _, raw := range []string{
		"",
		"ftp://example.com/unsub",
		"http://127.0.0.1/unsub",
		"https://10.0.0.5/unsub",
		"https://192.168.1.1/unsub",
		"https://169.254.169.254/latest/meta-data",
	} {
		body, _ := json.Marshal(unsubscribeRequest{URL: raw})
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/messages/unsubscribe", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 1, Address: "a@example.com"})

		h.UnsubscribeMessage(c)
		if w.Code != http.StatusBadRequest {
			t.Errorf("url %q: expected 400, got %d (%s)", raw, w.Code, w.Body.String())
		}
	}
}
