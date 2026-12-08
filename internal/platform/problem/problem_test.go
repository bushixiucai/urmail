package problem

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestConstructorsAndWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name       string
		fn         func(code, title, detail string) Problem
		wantStatus int
	}{
		{"BadRequest", BadRequest, http.StatusBadRequest},
		{"Unauthorized", Unauthorized, http.StatusUnauthorized},
		{"Forbidden", Forbidden, http.StatusForbidden},
		{"NotFound", NotFound, http.StatusNotFound},
		{"Conflict", Conflict, http.StatusConflict},
		{"TooManyRequests", TooManyRequests, http.StatusTooManyRequests},
		{"InternalError", InternalError, http.StatusInternalServerError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("request_id", "req-123")

			p := tc.fn("ERR_CODE", "Title", "Detail text").
				WithI18n("errors.test", map[string]any{"field": "email"}).
				WithInstance("/api/open/v1/mailboxes")

			Write(c, p)

			if w.Code != tc.wantStatus {
				t.Fatalf("expected status %d, got %d", tc.wantStatus, w.Code)
			}
			if ct := w.Header().Get("Content-Type"); ct != ContentType {
				t.Fatalf("expected Content-Type %q, got %q", ContentType, ct)
			}

			var decoded Problem
			if err := json.Unmarshal(w.Body.Bytes(), &decoded); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if decoded.Type != "about:blank" {
				t.Fatalf("expected type about:blank, got %q", decoded.Type)
			}
			if decoded.Status != tc.wantStatus {
				t.Fatalf("expected body status %d, got %d", tc.wantStatus, decoded.Status)
			}
			if decoded.Code != "ERR_CODE" || decoded.Title != "Title" || decoded.Detail != "Detail text" {
				t.Fatalf("unexpected problem fields: %+v", decoded)
			}
			if decoded.I18nKey != "errors.test" || decoded.I18nParams["field"] != "email" {
				t.Fatalf("unexpected i18n fields: %+v", decoded)
			}
			if decoded.Instance != "/api/open/v1/mailboxes" {
				t.Fatalf("unexpected instance: %q", decoded.Instance)
			}
			if decoded.RequestID != "req-123" {
				t.Fatalf("expected request_id req-123, got %q", decoded.RequestID)
			}
		})
	}
}

func TestProblemErrorAndCustomFields(t *testing.T) {
	p := BadRequest("INVALID_INPUT", "Bad Request", "missing name").
		WithType("https://example.com/errors/invalid-input").
		WithRequestID("custom-req")

	if p.Error() != "400 Bad Request: missing name" {
		t.Fatalf("unexpected Error(): %q", p.Error())
	}
	if p.Type != "https://example.com/errors/invalid-input" || p.RequestID != "custom-req" {
		t.Fatalf("unexpected custom fields: %+v", p)
	}
}
