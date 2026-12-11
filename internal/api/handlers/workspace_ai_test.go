package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type aiAPIFixture struct {
	enabled, grant bool
	executed       int
	payload        json.RawMessage
}

func (a *aiAPIFixture) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return a.enabled, nil
}
func (a *aiAPIFixture) HasDelegatedScopes(_ context.Context, _, _ int64, _ string, scopes []string) (bool, error) {
	return a.grant && len(scopes) == 1 && scopes[0] == "mail:read", nil
}
func (a *aiAPIFixture) Call(_ context.Context, _ string, r plugingo.ProviderRequest) (plugingo.ProviderResponse, error) {
	switch r.Operation {
	case "resolve":
		if strings.Contains(string(r.Payload), "member content") {
			return plugingo.ProviderResponse{}, fmt.Errorf("preflight contained source data")
		}
		return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"locality":"cloud","payer":"personal","config_revision":"rev","max_tokens":50,"cost_known":false}`)}, nil
	case "execute":
		a.executed++
		a.payload = r.Payload
		return plugingo.ProviderResponse{OK: true, Data: json.RawMessage(`{"status":"completed","result":{"bullets":["Meeting"]},"tokens":5}`)}, nil
	default:
		return plugingo.ProviderResponse{}, fmt.Errorf("unexpected phase %s", r.Operation)
	}
}

func TestWorkspaceAISummaryAPIPG(t *testing.T) {
	ctx := context.Background()
	dsn := testdb.New(t)
	testdb.MigrateTo(t, dsn, 178)
	testdb.MigrateTo(t, dsn, 215)
	pool, e := db.OpenPlatform(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	_, e = pool.Exec(ctx, `INSERT INTO brands(slug,name) VALUES('fixture','Fixture'); INSERT INTO tenants(brand_id,name,slug,status) VALUES(1,'Fixture','fixture','active');
	INSERT INTO domains(tenant_id,fqdn,mode,status,verification_token,verified_at) VALUES (1,'fixture.test','delegated','active','fixture',now());
	INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) SELECT 1,id,'member','member@fixture.test','x' FROM domains;
	INSERT INTO workspace.ai_task_defaults(task_type,app_id) VALUES('summary@1','provider');`)
	if e != nil {
		t.Fatal(e)
	}
	var id int64
	if e = pool.QueryRow(ctx, "SELECT id FROM mailboxes LIMIT 1").Scan(&id); e != nil {
		t.Fatal(e)
	}
	f := &aiAPIFixture{enabled: true}
	vault := webmail.NewMemoryVault()
	if e = vault.PutSession(webmail.Session{TenantID: 1, MailboxID: id, TokenHash: "fixture-session", ExpiresAt: time.Now().Add(time.Hour)}, "fixture-password"); e != nil {
		t.Fatal(e)
	}
	source := &fakeIMAPClient{message: &webmail.Message{MessageSummary: webmail.MessageSummary{UID: 7, Subject: "Test subject"}, UIDValidity: 9, Text: "member content"}}
	dial := &fakeDialer{wantAddress: "member@fixture.test", client: source}
	h := WorkspaceAIHandler{Platform: &WorkspacePlatformHandler{PlatformPool: pool, Access: f, Provider: f, Native: &MailboxNativeHandler{Enabled: true, Auth: fakeMailboxAuth{}, Sessions: &fakeMailboxSessions{}, Vault: vault, Dialer: dial}}}
	r := gin.New()
	session := webmail.Session{TenantID: 1, MailboxID: id, Address: dial.wantAddress, TokenHash: "fixture-session"}
	access := &middleware.AdminAccess{DomainScope: rbac.DomainScopeAll}
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, session)
		c.Set(middleware.ContextTenantID, int64(1))
		c.Set(middleware.ContextAdminAccess, access)
		c.Next()
	})
	h.RegisterMemberRoutes(r)
	h.RegisterAdminRoutes(r)
	do := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, "/workspace/ai/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	msg := `{"folder":"INBOX","uid":7,"uid_validity":9}`
	body := `{"message":` + msg + `,"body":"forged input","mailbox_id":999}`
	avail := do("GET", "tasks", "", 200)
	if !strings.Contains(avail, `"delegated":false`) {
		t.Fatal(avail)
	}
	do("POST", "tasks/summary@1", body, 403)
	f.grant = true
	do("POST", "tasks/summary@1", body, 403)
	do("PUT", "consents/provider", `{"granted":true}`, 204)
	do("POST", "tasks/summary@1", body, 200)
	if f.executed != 1 || !strings.Contains(string(f.payload), "member content") || strings.Contains(string(f.payload), "forged input") {
		t.Fatalf("wrong source or repeat: %s", f.payload)
	}
	do("PUT", "consents/provider", `{"granted":false}`, 204)
	do("POST", "tasks/summary@1", body, 200)
	results := do("POST", "summaries", msg, 200)
	if f.executed != 1 || !strings.Contains(results, "Meeting") {
		t.Fatal(results)
	}
	var list struct {
		Summaries []struct {
			ID string `json:"operation_id"`
		} `json:"summaries"`
	}
	if e = json.Unmarshal([]byte(results), &list); e != nil || len(list.Summaries) != 1 {
		t.Fatal(e)
	}
	do("DELETE", "summaries/"+list.Summaries[0].ID, msg, 204)
	do("POST", "tasks/summary@1", body, 409)
	do("POST", "tasks/summary@1", `{"message":{"folder":"INBOX","uid":7,"uid_validity":8}}`, 404)
	session.MailboxID = 0
	do("GET", "tasks", "", 401)
	budgetPath := fmt.Sprintf("budgets/%d", id)
	const limits = `{"calls":2,"tokens":50,"cost_micros":0}`
	do("PUT", budgetPath, limits, 403)
	access.Permissions = []string{rbac.PermPluginsWrite}
	access.DomainScope = rbac.DomainScopeSelected
	do("PUT", budgetPath, limits, 403)
	access.DomainScope = rbac.DomainScopeAll
	do("PUT", budgetPath, limits, 204)
	do("PUT", budgetPath, `{"calls":0}`, 400)
	if got := do("GET", budgetPath, "", 200); !strings.Contains(got, `"tokens":50`) {
		t.Fatal(got)
	}
	do("PUT", "budgets/999999", limits, 404)
	do("PUT", "budgets/0", `{"calls":0,"tokens":0,"cost_micros":0}`, 204)
}

func TestWorkspaceAISafeMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := &aiAPIFixture{enabled: true, grant: true}
	h := WorkspaceAIHandler{Platform: &WorkspacePlatformHandler{Access: f, Provider: f}}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "member@fixture.test"})
		c.Next()
	})
	h.RegisterMemberRoutes(r)

	reqAvail := httptest.NewRequestWithContext(context.Background(), "GET", "/workspace/ai/tasks?safe_mode=1", nil)
	wAvail := httptest.NewRecorder()
	r.ServeHTTP(wAvail, reqAvail)
	if wAvail.Code != 200 || strings.TrimSpace(wAvail.Body.String()) != `{"tasks":[]}` {
		t.Fatalf("safe mode Available = %d %s, want 200 {\"tasks\":[]}", wAvail.Code, wAvail.Body.String())
	}

	reqRun := httptest.NewRequestWithContext(context.Background(), "POST", "/workspace/ai/tasks/summary@1?safe_mode=1", strings.NewReader(`{"draft":"hello"}`))
	reqRun.Header.Set("Content-Type", "application/json")
	wRun := httptest.NewRecorder()
	r.ServeHTTP(wRun, reqRun)
	if wRun.Code != 403 || !strings.Contains(wRun.Body.String(), "APP_DISABLED") {
		t.Fatalf("safe mode Run = %d %s, want 403 APP_DISABLED", wRun.Code, wRun.Body.String())
	}
	if f.executed != 0 {
		t.Fatalf("safe mode executed provider %d times", f.executed)
	}
}
