package handlers

import (
	"context"
	"encoding/json"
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

type workspaceActionProvider struct {
	last  plugingo.ProviderRequest
	calls int
}

func (p *workspaceActionProvider) Call(_ context.Context, _ string, req plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	p.last = req
	p.calls++
	return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"title":"Pending","count":0,"items":[{"title":"Notes","link":"/workspace/notes"},{"title":"Other","link":"https://outside.test/"}]}`)}, nil
}

func TestWorkspaceWidgetAndActionReauthorizePG(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 214)
	pool, err := db.OpenPlatform(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,approved_by_operator,approved_scopes,status)
 VALUES('actions','1.0.0','test','{"schema_version":5,"delegated_scopes":["search:query"],"providers":{"dashboard_widgets":[{"id":"totals","size":"1x1","refresh_seconds":300}],"ui_actions":[{"point":"command.actions","id":"organize","label_key":"organize"},{"point":"settings.tabs","id":"prefs","page":"ui/prefs.html","label_key":"preferences"}]}}',true,true,ARRAY['search:query'],'running')`)
	if err != nil {
		t.Fatal(err)
	}
	access := &workspaceSearchAccess{}
	provider := &workspaceActionProvider{}
	h := WorkspacePlatformHandler{PlatformPool: pool, Access: access, Provider: provider}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 9, Address: "member@example.test"})
		c.Next()
	})
	h.RegisterMemberRoutes(r)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	if res := request("GET", "/workspace/widgets", ""); res.Code != 200 || strings.Contains(res.Body.String(), "totals") {
		t.Fatalf("unapproved widget: %d %s", res.Code, res.Body)
	}
	access.consent = true
	if res := request("GET", "/workspace/widgets", ""); res.Code != 200 || !strings.Contains(res.Body.String(), "totals") {
		t.Fatalf("widget catalog: %d %s", res.Code, res.Body)
	}
	if res := request("GET", "/workspace/widgets/actions/totals", ""); res.Code != 200 || !strings.Contains(res.Body.String(), "/workspace/notes") || strings.Contains(res.Body.String(), "outside.test") || provider.last.MailboxID != 9 {
		t.Fatalf("widget data: %d %s, request %#v", res.Code, res.Body, provider.last)
	}
	if res := request("POST", "/workspace/ui-actions/actions/organize", `{"mailbox_id":88,"task_id":7,"body":"unneeded"}`); res.Code != 204 || provider.last.MailboxID != 9 || string(provider.last.Payload) != `{"task_id":7}` {
		t.Fatalf("action: %d %s request %#v", res.Code, res.Body, provider.last)
	}
	if res := request("POST", "/workspace/ui-actions/actions/prefs", "{}"); res.Code != 403 {
		t.Fatalf("iframe action export: %d", res.Code)
	}
	access.consent = false
	if res := request("GET", "/workspace/widgets/actions/totals", ""); res.Code != 403 {
		t.Fatalf("revoked widget: %d", res.Code)
	}
	if res := request("POST", "/workspace/ui-actions/actions/organize", "{}"); res.Code != 403 || provider.calls != 2 {
		t.Fatalf("revoked action: %d calls %d", res.Code, provider.calls)
	}
	access.consent = true
	if res := request("GET", "/workspace/ui-actions?safe_mode=1", ""); res.Code != 200 || strings.Contains(res.Body.String(), "organize") {
		t.Fatalf("safe mode action: %d %s", res.Code, res.Body)
	}
}
