package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/store"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type fakeCorpDirStore struct {
	settingsErr error
	settings    store.TenantDirectorySettings
	contacts    []store.TenantDirectoryContacts
}

func (f fakeCorpDirStore) PlatformGetTenantDirectorySettings(context.Context, int64) (store.TenantDirectorySettings, error) {
	if f.settingsErr != nil {
		return store.TenantDirectorySettings{}, f.settingsErr
	}
	return f.settings, nil
}

func (f fakeCorpDirStore) PlatformListPublishedCorporateContacts(context.Context, int64) ([]store.TenantDirectoryContacts, error) {
	return f.contacts, nil
}

func (f fakeCorpDirStore) PlatformSearchPublishedCorporateContacts(context.Context, store.PlatformSearchPublishedCorporateContactsParams) ([]store.TenantDirectoryContacts, error) {
	return f.contacts, nil
}

func TestCorporateDirectoryMissingSettingsReturnsEmptyDisabledNot503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"pgx_no_rows", pgx.ErrNoRows},
		{"sql_no_rows", sql.ErrNoRows},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &MailboxCorporateDirectoryHandler{Store: fakeCorpDirStore{settingsErr: tc.err}}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 2})
				c.Next()
			})
			RegisterMailboxCorporateDirectoryRoutes(r.Group("/api/v1/mailbox"), h)

			for _, path := range []string{"/api/v1/mailbox/corporate-directory", "/api/v1/mailbox/corporate-directory/search?q=ada"} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
				if w.Code != http.StatusOK {
					t.Fatalf("%s status=%d body=%s", path, w.Code, w.Body.String())
				}
				var payload struct {
					Contacts []corporateContactJSON `json:"contacts"`
					Enabled  bool                   `json:"enabled"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
					t.Fatal(err)
				}
				if payload.Enabled || len(payload.Contacts) != 0 {
					t.Fatalf("%s unexpected payload: %+v", path, payload)
				}
			}
		})
	}
}

func TestValidateDirectoryContactRequest(t *testing.T) {
	req := directoryContactRequest{
		DisplayName: "  Ada Lovelace ",
		Department:  " Engineering ",
		Emails:      json.RawMessage(`[{"address":"ada@example.test"}]`),
	}
	if code, ok := validateDirectoryContactRequest(&req); !ok || code != "" || req.DisplayName != "Ada Lovelace" || req.Department != "Engineering" {
		t.Fatalf("expected valid, got code=%s ok=%v req=%+v", code, ok, req)
	}

	badObjEmails := directoryContactRequest{DisplayName: "Ada", Emails: json.RawMessage(`{"not":"array"}`)}
	if _, ok := validateDirectoryContactRequest(&badObjEmails); ok {
		t.Fatalf("expected non-array emails to be rejected")
	}

	ctrlDept := directoryContactRequest{DisplayName: "Ada", Department: "Eng\nEvil"}
	if _, ok := validateDirectoryContactRequest(&ctrlDept); ok {
		t.Fatalf("expected control char in department to be rejected")
	}

	tooLongDept := directoryContactRequest{DisplayName: "Ada", Department: strings.Repeat("x", 201)}
	if _, ok := validateDirectoryContactRequest(&tooLongDept); ok {
		t.Fatalf("expected >200 char department to be rejected")
	}
}

func TestAdminCorporateDirectoryRBACAndDomainScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &MailboxCorporateDirectoryHandler{}

	// 1. mailboxes:read can reach GET routes (not 403), but gets 403 on write routes
	readOnly := &middleware.AdminAccess{
		UserID:       2,
		IsSuperAdmin: false,
		Permissions:  []string{rbac.PermMailboxesRead},
		DomainScope:  rbac.DomainScopeAll,
	}
	rRead := gin.New()
	rRead.Use(func(c *gin.Context) {
		c.Set(middleware.ContextAdminAccess, readOnly)
		c.Next()
	})
	RegisterAdminCorporateDirectoryRoutes(rRead.Group("/api/v1"), h)

	for _, path := range []string{"/api/v1/directory/settings", "/api/v1/corporate-directory/settings", "/api/v1/directory/contacts", "/api/v1/corporate-directory/contacts"} {
		w := httptest.NewRecorder()
		rRead.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil))
		if w.Code == http.StatusForbidden {
			t.Fatalf("GET %s: expected non-403 for mailboxes:read, got 403 (%s)", path, w.Body.String())
		}
	}
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/v1/directory/settings"},
		{http.MethodPut, "/api/v1/corporate-directory/settings"},
		{http.MethodPost, "/api/v1/directory/contacts"},
		{http.MethodPut, "/api/v1/directory/contacts/1"},
		{http.MethodDelete, "/api/v1/directory/contacts/1"},
		{http.MethodPost, "/api/v1/corporate-directory/contacts"},
		{http.MethodPut, "/api/v1/corporate-directory/contacts/1"},
		{http.MethodDelete, "/api/v1/corporate-directory/contacts/1"},
	} {
		w := httptest.NewRecorder()
		rRead.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s: expected 403 for mailboxes:read-only admin, got %d (%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}

	// 2. DomainScopeSelected admin gets 403 DOMAIN_OUT_OF_SCOPE on all admin handlers
	scoped := &middleware.AdminAccess{
		UserID:           3,
		IsSuperAdmin:     false,
		Permissions:      []string{rbac.PermMailboxesRead, rbac.PermMailboxesWrite},
		DomainScope:      rbac.DomainScopeSelected,
		AllowedDomainIDs: []int64{10},
	}
	rScoped := gin.New()
	rScoped.Use(func(c *gin.Context) {
		c.Set(middleware.ContextAdminAccess, scoped)
		c.Next()
	})
	RegisterAdminCorporateDirectoryRoutes(rScoped.Group("/api/v1"), h)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/directory/settings"},
		{http.MethodPut, "/api/v1/directory/settings"},
		{http.MethodGet, "/api/v1/directory/contacts"},
		{http.MethodPost, "/api/v1/directory/contacts"},
		{http.MethodPut, "/api/v1/directory/contacts/1"},
		{http.MethodDelete, "/api/v1/directory/contacts/1"},
	} {
		w := httptest.NewRecorder()
		rScoped.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, nil))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "DOMAIN_OUT_OF_SCOPE") {
			t.Fatalf("%s %s: expected 403 DOMAIN_OUT_OF_SCOPE, got %d (%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
