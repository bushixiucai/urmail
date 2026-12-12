package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
	"github.com/bushixiucai/urmail/internal/webmail"
)

type bridgeFakeAccess struct {
	enabled bool
	granted map[string]bool
}

func (a *bridgeFakeAccess) IsEnabled(context.Context, string, string, int64, int64) (bool, error) {
	return a.enabled, nil
}

func (a *bridgeFakeAccess) HasDelegatedScopes(_ context.Context, _, _ int64, _ string, scopes []string) (bool, error) {
	for _, s := range scopes {
		if !a.granted[s] {
			return false, nil
		}
	}
	return true, nil
}

type bridgeFakeWorkspace struct {
	mu    sync.Mutex
	calls []bridgeWorkspaceCall
}

type bridgeWorkspaceCall struct {
	caller pluginapi.Caller
	op     string
	req    pluginapi.Request
}

func (w *bridgeFakeWorkspace) Execute(_ context.Context, c pluginapi.Caller, op string, req pluginapi.Request) (pluginapi.Result, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, bridgeWorkspaceCall{c, op, req})
	return pluginapi.Result{Data: json.RawMessage(`{"ok":true}`)}, nil
}

type bridgeFakeCollections struct {
	mu    sync.Mutex
	calls []string
}

func (f *bridgeFakeCollections) Call(_ context.Context, _ collectionsvc.Caller, op, _ string, _ json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op)
	return map[string]any{"op": op}, nil
}

type bridgeFixture struct {
	t      *testing.T
	router *gin.Engine
	h      *WorkspaceBridgeHandler
	access *bridgeFakeAccess
	ws     *bridgeFakeWorkspace
	coll   *bridgeFakeCollections
	rec    plugin.PluginRecord
	apps   map[string]plugin.PluginRecord
}

func newBridgeFixture(t *testing.T) *bridgeFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &bridgeFixture{t: t, access: &bridgeFakeAccess{enabled: true, granted: map[string]bool{
		"workspace.contacts:read": true, "workspace.contacts:delete": true, "workspace.tasks:write": true,
		"collections:read": true, "collections:write": true,
	}}, ws: &bridgeFakeWorkspace{}, coll: &bridgeFakeCollections{}}
	approved := []string{"workspace.contacts:read", "workspace.contacts:delete", "workspace.tasks:write", "collections:read", "collections:write"}
	f.rec = plugin.PluginRecord{
		ID: "crm", Enabled: true, Status: plugin.StatusRunning, ApprovedByOperator: true, ApprovedScopes: approved,
		Manifest: plugin.Manifest{ID: "crm", DelegatedScopes: approved},
	}
	f.apps = map[string]plugin.PluginRecord{"crm": f.rec}
	f.h = &WorkspaceBridgeHandler{
		Plugins:     &stubPluginResolver{plugins: f.apps},
		Access:      f.access,
		Workspace:   f.ws,
		Collections: f.coll,
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 42, Address: "alice@example.com"})
		c.Next()
	})
	f.h.RegisterRoutes(r.Group("/api/v1/mailbox"))
	f.router = r
	return f
}

func (f *bridgeFixture) post(route, plug string, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(f.t.Context(), http.MethodPost, "/api/v1/mailbox/plugins/"+plug+"/bridge/"+route, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	f.router.ServeHTTP(w, req)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("not an error body: %s", w.Body)
	}
	return body.Error.Code
}

func TestWorkspaceBridgeQueryUsesSessionIdentity(t *testing.T) {
	f := newBridgeFixture(t)
	// 与会话一致的 mailbox_id 被接受但不透传；主体邮箱只来自会话。
	res := f.post("data.query", "crm", `{"target":"workspace","op":"contacts.list","payload":{"mailbox_id":42,"limit":5}}`)
	if res.Code != 200 {
		t.Fatalf("query: %d %s", res.Code, res.Body)
	}
	if len(f.ws.calls) != 1 {
		t.Fatalf("calls %d", len(f.ws.calls))
	}
	call := f.ws.calls[0]
	if call.caller.Kind != pluginapi.PrincipalDelegated || call.caller.MailboxID != 42 || call.caller.TenantID != 1 || call.caller.AppID != "crm" {
		t.Fatalf("caller %#v", call.caller)
	}
	if strings.Contains(string(call.req.Payload), "mailbox_id") {
		t.Fatalf("mailbox_id leaked into payload: %s", call.req.Payload)
	}
	// 集合读取同样可用。
	if res := f.post("data.query", "crm", `{"target":"collections","op":"query","payload":{"collection":"deals"}}`); res.Code != 200 || len(f.coll.calls) != 1 {
		t.Fatalf("collections query: %d %s", res.Code, res.Body)
	}
}

func TestWorkspaceBridgeRejectsUnauthorizedApps(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(f *bridgeFixture)
		plugin string
		status int
		code   string
	}{
		{"unknown app", func(*bridgeFixture) {}, "ghost", 403, "APP_DISABLED"},
		{"app disabled", func(f *bridgeFixture) {
			f.rec.Enabled = false
			f.apps["crm"] = f.rec
		}, "crm", 403, "APP_DISABLED"},
		{"not approved by operator", func(f *bridgeFixture) {
			f.rec.ApprovedByOperator = false
			f.apps["crm"] = f.rec
		}, "crm", 403, "APP_DISABLED"},
		{"not enabled for mailbox", func(f *bridgeFixture) { f.access.enabled = false }, "crm", 403, "APP_DISABLED"},
		{"scope not approved by admin", func(f *bridgeFixture) {
			f.rec.ApprovedScopes = []string{"collections:read"}
			f.apps["crm"] = f.rec
		}, "crm", 403, "SCOPE_DENIED"},
		{"scope not declared", func(f *bridgeFixture) {
			f.rec.Manifest.DelegatedScopes = []string{"collections:read"}
			f.apps["crm"] = f.rec
		}, "crm", 403, "SCOPE_DENIED"},
		{"scope not granted by member", func(f *bridgeFixture) { f.access.granted["workspace.contacts:read"] = false }, "crm", 403, "DELEGATED_SCOPE_DENIED"},
		{"invalid plugin id", func(*bridgeFixture) {}, "Bad_ID", 400, "INVALID_PLUGIN_ID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newBridgeFixture(t)
			tc.mutate(f)
			res := f.post("data.query", tc.plugin, `{"target":"workspace","op":"contacts.list"}`)
			if res.Code != tc.status || errorCode(t, res) != tc.code {
				t.Fatalf("got %d %s", res.Code, res.Body)
			}
			if len(f.ws.calls) != 0 {
				t.Fatal("backend was called for a denied request")
			}
		})
	}
}

// M2 渗透：声明式应用（local.*）不得经通用桥接口绕开它的操作白名单 / DSL 约束。
func TestWorkspaceBridgeRejectsDeclarativeApps(t *testing.T) {
	scopes := []string{"collections:read", "collections:write", "workspace.tasks:write"}
	for name, rec := range map[string]plugin.PluginRecord{
		"by id": {ID: "local.crm", Enabled: true, Status: plugin.StatusRunning, ApprovedByOperator: true, ApprovedScopes: scopes,
			Manifest: plugin.Manifest{ID: "local.crm", Runtime: plugin.RuntimeDeclarative, DelegatedScopes: scopes}},
		"by runtime": {ID: "crm", Enabled: true, Status: plugin.StatusRunning, ApprovedByOperator: true, ApprovedScopes: scopes,
			Manifest: plugin.Manifest{ID: "crm", Runtime: plugin.RuntimeDeclarative, DelegatedScopes: scopes}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBridgeFixture(t)
			f.apps[rec.ID] = rec
			for route, body := range map[string]string{
				"data.query": `{"target":"collections","op":"query","payload":{"collection":"customers"}}`,
				"data.write": `{"target":"collections","op":"delete","payload":{"collection":"customers","id":"x"},"request_id":"r1","user_activation":true,"confirmed":true}`,
			} {
				res := f.post(route, rec.ID, body)
				// local.* 的 ID 在入口处就因格式被拒（400）；只靠 runtime 字段识别的声明式应用由授权复核拒绝（403）。
				if got := errorCode(t, res); (res.Code != http.StatusForbidden || got != "DECLARATIVE_USE_RUNTIME") && (res.Code != http.StatusBadRequest || got != "INVALID_PLUGIN_ID") {
					t.Fatalf("%s: got %d %s", route, res.Code, res.Body)
				}
			}
			if len(f.coll.calls) != 0 || len(f.ws.calls) != 0 {
				t.Fatal("a declarative app reached a generic data backend through the bridge")
			}
		})
	}
}

func TestWorkspaceBridgeRejectsCrossMailboxParameters(t *testing.T) {
	f := newBridgeFixture(t)
	for _, payload := range []string{
		`{"mailbox_id":43}`, `{"mailbox_id":"42"}`, `{"tenant_id":1}`, `{"mailbox_email":"bob@example.com"}`, `{"on_behalf_of":"bob@example.com"}`,
	} {
		res := f.post("data.query", "crm", `{"target":"workspace","op":"contacts.list","payload":`+payload+`}`)
		if res.Code != 403 || errorCode(t, res) != "CROSS_MAILBOX_DENIED" {
			t.Fatalf("%s: %d %s", payload, res.Code, res.Body)
		}
	}
	if len(f.ws.calls) != 0 {
		t.Fatal("backend was called")
	}
}

func TestWorkspaceBridgeWriteRequiresUserActivation(t *testing.T) {
	f := newBridgeFixture(t)
	body := func(extra string) string {
		return `{"target":"workspace","op":"tasks.create","request_id":"r-1","payload":{"title":"x"}` + extra + `}`
	}
	res := f.post("data.write", "crm", body(""))
	if res.Code != 403 || errorCode(t, res) != "USER_ACTIVATION_REQUIRED" {
		t.Fatalf("no activation: %d %s", res.Code, res.Body)
	}
	if res := f.post("data.write", "crm", body(`,"user_activation":false`)); res.Code != 403 {
		t.Fatalf("explicit false: %d", res.Code)
	}
	if len(f.ws.calls) != 0 {
		t.Fatal("write executed without user activation")
	}
	if res := f.post("data.write", "crm", body(`,"user_activation":true`)); res.Code != 200 || len(f.ws.calls) != 1 {
		t.Fatalf("activated write: %d %s", res.Code, res.Body)
	}
	if f.ws.calls[0].req.RequestID != "r-1" {
		t.Fatalf("request id %q", f.ws.calls[0].req.RequestID)
	}
	// 缺少幂等键。
	res = f.post("data.write", "crm", `{"target":"workspace","op":"tasks.create","user_activation":true,"payload":{}}`)
	if res.Code != 400 || errorCode(t, res) != "REQUEST_ID_REQUIRED" {
		t.Fatalf("no request id: %d %s", res.Code, res.Body)
	}
}

func TestWorkspaceBridgeHighRiskWriteNeedsConfirmation(t *testing.T) {
	f := newBridgeFixture(t)
	base := `{"target":"workspace","op":"contacts.delete","request_id":"r-9","user_activation":true,"payload":{"id":1}`
	res := f.post("data.write", "crm", base+`}`)
	if res.Code != http.StatusPreconditionRequired || errorCode(t, res) != "CONFIRMATION_REQUIRED" {
		t.Fatalf("unconfirmed delete: %d %s", res.Code, res.Body)
	}
	if len(f.ws.calls) != 0 {
		t.Fatal("high-risk write executed without confirmation")
	}
	if res := f.post("data.write", "crm", base+`,"confirmed":true}`); res.Code != 200 || len(f.ws.calls) != 1 {
		t.Fatalf("confirmed delete: %d %s", res.Code, res.Body)
	}
	// 集合删除同样是高风险。
	del := `{"target":"collections","op":"delete","request_id":"r-10","user_activation":true,"payload":{"collection":"deals","id":"x"}`
	if res := f.post("data.write", "crm", del+`}`); res.Code != http.StatusPreconditionRequired || len(f.coll.calls) != 0 {
		t.Fatalf("unconfirmed collection delete: %d %s", res.Code, res.Body)
	}
	if res := f.post("data.write", "crm", del+`,"confirmed":true}`); res.Code != 200 || len(f.coll.calls) != 1 {
		t.Fatalf("confirmed collection delete: %d %s", res.Code, res.Body)
	}
}

func TestWorkspaceBridgeRouteMustMatchOpMode(t *testing.T) {
	f := newBridgeFixture(t)
	// data.query 不能执行写 op（借此绕过激活 / 确认）；data.write 不能执行读 op。
	if res := f.post("data.query", "crm", `{"target":"workspace","op":"tasks.create","request_id":"r","payload":{}}`); res.Code != 400 {
		t.Fatalf("write op on query route: %d %s", res.Code, res.Body)
	}
	if res := f.post("data.write", "crm", `{"target":"workspace","op":"contacts.list","user_activation":true,"request_id":"r"}`); res.Code != 400 {
		t.Fatalf("read op on write route: %d %s", res.Code, res.Body)
	}
	if res := f.post("data.query", "crm", `{"target":"workspace","op":"nope"}`); res.Code != 404 || errorCode(t, res) != "UNKNOWN_OP" {
		t.Fatalf("unknown op: %d %s", res.Code, res.Body)
	}
	if res := f.post("data.query", "crm", `{"target":"sql","op":"select"}`); res.Code != 404 {
		t.Fatalf("unknown target: %d", res.Code)
	}
	if res := f.post("data.query", "crm", `{"target":"workspace","op":"contacts.list","extra":1}`); res.Code != 400 {
		t.Fatalf("unknown field: %d", res.Code)
	}
	if len(f.ws.calls)+len(f.coll.calls) != 0 {
		t.Fatal("backend called")
	}
}

func TestWorkspaceBridgePayloadLimitRateLimitAndSafeMode(t *testing.T) {
	f := newBridgeFixture(t)
	huge := `{"target":"workspace","op":"contacts.list","payload":{"q":"` + strings.Repeat("a", bridgeMaxBodyBytes) + `"}}`
	if res := f.post("data.query", "crm", huge); res.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize: %d", res.Code)
	}

	now := time.Unix(1_700_000_000, 0)
	f.h.limiter.now = func() time.Time { return now }
	for i := 0; i < bridgeWritesPerMinute; i++ {
		res := f.post("data.write", "crm", `{"target":"workspace","op":"tasks.create","request_id":"r","user_activation":true,"payload":{}}`)
		if res.Code != 200 {
			t.Fatalf("write %d: %d %s", i, res.Code, res.Body)
		}
	}
	res := f.post("data.write", "crm", `{"target":"workspace","op":"tasks.create","request_id":"r","user_activation":true,"payload":{}}`)
	if res.Code != http.StatusTooManyRequests || errorCode(t, res) != "RATE_LIMITED" {
		t.Fatalf("rate limit: %d %s", res.Code, res.Body)
	}
	// 读限速独立；窗口过后恢复。
	if res := f.post("data.query", "crm", `{"target":"workspace","op":"contacts.list"}`); res.Code != 200 {
		t.Fatalf("read limit shares write budget: %d", res.Code)
	}
	now = now.Add(61 * time.Second)
	if res := f.post("data.write", "crm", `{"target":"workspace","op":"tasks.create","request_id":"r","user_activation":true,"payload":{}}`); res.Code != 200 {
		t.Fatalf("window reset: %d", res.Code)
	}

	// 安全模式停用外部贡献。
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/mailbox/plugins/crm/bridge/data.query?safe_mode=1",
		strings.NewReader(`{"target":"workspace","op":"contacts.list"}`))
	f.router.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("safe mode: %d %s", w.Code, w.Body)
	}
}

func TestCheckBridgePayload(t *testing.T) {
	if out, code := checkBridgePayload(nil, 7); code != "" || string(out) != `{}` {
		t.Fatalf("empty: %s %s", out, code)
	}
	if _, code := checkBridgePayload(json.RawMessage(`[1]`), 7); code != "INVALID_PARAMS" {
		t.Fatalf("array: %s", code)
	}
	if out, code := checkBridgePayload(json.RawMessage(`{"mailbox_id":7,"a":1}`), 7); code != "" || strings.Contains(string(out), "mailbox_id") {
		t.Fatalf("own mailbox: %s %s", out, code)
	}
}
