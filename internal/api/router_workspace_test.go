package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWorkspaceAndWebmailRedirects(t *testing.T) {
	engine := New(Options{DevMode: true})

	for _, path := range []string{"/workspace", "/workspace/", "/workspace/mail", "/workspace/calendar"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code == http.StatusMovedPermanently || rec.Code == http.StatusNotFound {
				t.Fatalf("%s %s returned unexpected status %d", method, path, rec.Code)
			}
		}
	}

	cases := []struct {
		path string
		want string
	}{
		{"/webmail/login", "/login"},
		{"/webmail/login?next=/workspace", "/login?next=/workspace"},
		{"/webmail", "/workspace/mail"},
		{"/webmail/", "/workspace/mail"},
		{"/webmail/inbox", "/workspace/mail"},
		{"/webmail/inbox?uid=42", "/workspace/mail?uid=42"},
		{"/webmail/calendar", "/workspace/calendar"},
		{"/webmail/calendar?view=week", "/workspace/calendar?view=week"},
		{"/webmail/contacts", "/workspace/contacts"},
		{"/webmail/folder/INBOX?page=2", "/workspace/mail/folder/INBOX?page=2"},
	}

	for _, tc := range cases {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			req := httptest.NewRequestWithContext(t.Context(), method, tc.path, nil)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusMovedPermanently {
				t.Fatalf("%s %s: status = %d, want %d", method, tc.path, rec.Code, http.StatusMovedPermanently)
			}
			if got := rec.Header().Get("Location"); got != tc.want {
				t.Fatalf("%s %s: Location = %q, want %q", method, tc.path, got, tc.want)
			}
		}
	}
}
