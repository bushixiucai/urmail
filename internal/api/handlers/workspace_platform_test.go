package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type workspaceSearchAccess struct{ consent bool }

func (a *workspaceSearchAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return true, nil
}
func (a *workspaceSearchAccess) HasDelegatedScopes(_ context.Context, _, _ int64, _ string, scopes []string) (bool, error) {
	return a.consent && len(scopes) == 1 && scopes[0] == "search:query", nil
}

type workspaceSearchProvider struct{ requests []plugingo.ProviderRequest }

func (p *workspaceSearchProvider) Call(_ context.Context, _ string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	p.requests = append(p.requests, req)
	return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"items":[{"id":"7","type":"note","title":"Result","link":"/workspace/notes?note=7"},{"id":"15","type":"undeclared","title":"Hidden","link":"/workspace/notes"}]}`)}, nil
}

func TestWorkspacePlatformSearchConsentAndPrivacyPG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 214)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,approved_by_operator,status)
	VALUES('lookup','1.0.0','test','{"schema_version":5,"providers":{"search":[{"id":"find","types":["note"]}]}}',true,true,'running')`)
	if err != nil {
		t.Fatal(err)
	}
	access := &workspaceSearchAccess{}
	provider := &workspaceSearchProvider{}
	h := WorkspacePlatformHandler{PlatformPool: pool, Access: access, Provider: provider}
	var accessLog, audit bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&audit, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })
	r := gin.New()
	r.Use(gin.LoggerWithWriter(&accessLog))
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 9, Address: "member@example.test"})
		c.Next()
	})
	h.RegisterMemberRoutes(r.Group("/api/v1"))
	term := "privacy-check-714d8c"
	search := func() *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/workspace/search", strings.NewReader(`{"query":"`+term+`","sources":["plugin:lookup/find"]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/x-ndjson")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("search: status %d", w.Code)
		}
		return w
	}
	denied := search()
	if denied.Body.Len() != 0 || len(provider.requests) != 0 {
		t.Fatalf("unconsented plugin observed a request or appeared in results")
	}
	access.consent = true
	granted := search()
	if len(provider.requests) != 1 || !strings.Contains(string(provider.requests[0].Payload), term) || !strings.Contains(granted.Body.String(), "Result") || strings.Contains(granted.Body.String(), "Hidden") {
		t.Fatalf("unexpected authorized result: %s", granted.Body.String())
	}
	if strings.Contains(audit.String(), term) || strings.Contains(accessLog.String(), term) || !strings.Contains(audit.String(), "plugin:lookup/find") {
		t.Fatalf("unexpected query audit or access logging")
	}
}

func TestWorkspacePlatformCapabilitiesETag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := WorkspacePlatformHandler{Access: &workspaceSearchAccess{}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 9, Address: "member@example.test"})
		c.Next()
	})
	h.RegisterMemberRoutes(r.Group("/api/v1"))

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/capabilities?safe_mode=1", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("initial status = %d, want 200", w.Code)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag header")
	}

	cases := []struct {
		name        string
		ifNoneMatch string
		wantStatus  int
	}{
		{"exact", etag, http.StatusNotModified},
		{"weak prefix", "W/" + etag, http.StatusNotModified},
		{"comma separated list", `"other", W/` + etag + `, "another"`, http.StatusNotModified},
		{"wildcard", "*", http.StatusNotModified},
		{"mismatch", `"deadbeef"`, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/capabilities?safe_mode=1", nil)
			req.Header.Set("If-None-Match", tc.ifNoneMatch)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.wantStatus {
				t.Fatalf("If-None-Match=%q: status = %d, want %d", tc.ifNoneMatch, w.Code, tc.wantStatus)
			}
		})
	}
}
