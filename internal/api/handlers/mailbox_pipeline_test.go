package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/services/integration/pipeline"
)

func TestMailboxPipelineRoutesRequireMailboxSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	(&MailboxPipelineHandler{}).RegisterMailboxRoutes(r.Group("/api/v1/mailbox"))
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/mailbox/pipeline/rule-extensions", ""},
		{http.MethodGet, "/api/v1/mailbox/pipeline/rules", ""},
		{http.MethodPost, "/api/v1/mailbox/pipeline/rules", `{"name":"x"}`},
		{http.MethodPut, "/api/v1/mailbox/pipeline/rules/1", `{"name":"x"}`},
		{http.MethodDelete, "/api/v1/mailbox/pipeline/rules/1", ""},
		{http.MethodGet, "/api/v1/mailbox/pipeline/compose-templates", ""},
		{http.MethodPost, "/api/v1/mailbox/pipeline/compose-templates/render", `{}`},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without a mailbox session = %d, want 401", tc.method, tc.path, w.Code)
		}
	}
}

func TestPipelineErrorEnvelopeAndStatusMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := map[error]int{
		pipeline.ErrNotAuthorized: http.StatusForbidden,
		pipeline.ErrNotFound:      http.StatusNotFound,
		pipeline.ErrQuota:         http.StatusTooManyRequests,
		pipeline.ErrInvalid:       http.StatusBadRequest,
	}
	for err, want := range cases {
		status, msg := pipelineStatus(err)
		if status != want || msg == "" {
			t.Fatalf("pipelineStatus(%v) = %d %q, want %d", err, status, msg, want)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		pipelineAbort(c, status, msg)
		var body struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Error.Code == "" || body.Error.Message == "" || w.Code != want {
			t.Fatalf("envelope for %v = %d %s", err, w.Code, w.Body.String())
		}
	}
	// 未知错误不泄露内部细节。
	if status, msg := pipelineStatus(http.ErrAbortHandler); status != http.StatusInternalServerError || strings.Contains(msg, "abort") {
		t.Fatalf("unknown error = %d %q", status, msg)
	}
}
