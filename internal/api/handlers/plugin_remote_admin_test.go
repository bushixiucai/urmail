package handlers

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/domain/rbac"
	"github.com/bushixiucai/urmail/internal/platform/remotehttp"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/integration/mcptools"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

const remoteAdminManifest = `{
	"schema_version": 5, "id": "crm", "version": "1.0.0",
	"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "urmail_version": ">=2.7.0 <3.0.0"},
	"config_schema": {},
	"scopes": ["remote.service:use","mcp.tool:expose"],
	"delegated_scopes": ["search:query","mcp.tool:expose"],
	"providers": {
		"search":[{"id":"s","label_key":"crm.search","types":["contact"]}],
		"ext":{"remote.service@1":[{"id":"crm","contracts":["search.provider@1"]}]}
	},
	"host_capabilities": []
}`

type remoteAdminHarness struct {
	t      *testing.T
	router *gin.Engine
	audits []string
	svc    *remote.Service
	srv    *httptest.Server
}

func newRemoteAdminHarness(t *testing.T) *remoteAdminHarness {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	if _, err := platform.Pool.Exec(t.Context(), `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities,publisher)
		VALUES('crm','1.0.0','sha256:' || repeat('a',64),$1,true,'running','all',ARRAY['remote.service:use','mcp.tool:expose','search:query'],true,ARRAY[]::text[],$2)`,
		remoteAdminManifest, plugin.OfficialPublisher); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := remote.NewTokenSigner([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	h := &remoteAdminHarness{t: t}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(h.srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(h.srv.Certificate())
	store := remote.NewStore(platform.Pool)
	h.svc = remote.New(remote.Config{
		Store: store, Keys: remote.NewKeyManager(store, box), Plugins: plugin.NewPGStore(platform.Pool), Tokens: tokens,
		Client:      &remotehttp.Client{TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
		CallbackURL: "https://core.example.com/api/plugin/v1/call",
		Audit: func(_ context.Context, _ int64, action, _ string, _ map[string]any) {
			h.audits = append(h.audits, action)
		},
	})
	handler := &PluginRemoteHandler{
		Remote: h.svc, PlatformPool: platform,
		StepUpVerifier: func(_ context.Context, _ *http.Request, tok string) (string, error) {
			if tok != "good" {
				return "", errors.New("bad token")
			}
			return "password", nil
		},
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextUserID, int64(1))
		switch c.GetHeader("X-Test-Role") {
		case "super":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 1, IsSuperAdmin: true, DomainScope: rbac.DomainScopeAll})
		case "write":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 2, Permissions: []string{rbac.PermPluginsWrite}, DomainScope: rbac.DomainScopeAll})
		case "write_selected":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 5, Permissions: []string{rbac.PermPluginsWrite}, DomainScope: rbac.DomainScopeSelected})
		case "read":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 3, Permissions: []string{rbac.PermPluginsRead}, DomainScope: rbac.DomainScopeAll})
		case "nobody":
			c.Set(middleware.ContextAdminAccess, &middleware.AdminAccess{UserID: 4, DomainScope: rbac.DomainScopeAll})
		}
		c.Next()
	})
	handler.RegisterConsoleRoutes(r)
	h.router = r
	return h
}

func (h *remoteAdminHarness) do(method, path, role, stepUp string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequestWithContext(h.t.Context(), method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	if stepUp != "" {
		req.Header.Set("X-UrMail-Step-Up", stepUp)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return w
}

func TestPluginRemoteAdminPermissionMatrixPG(t *testing.T) {
	h := newRemoteAdminHarness(t)
	const base = "/plugins/crm/remote"
	endpoint := map[string]string{"endpoint": h.srv.URL + "/urmail"}
	allow := map[string]any{"kind": "host", "value": "127.0.0.1", "note": "test"}

	type call struct {
		name, method, path string
		body               any
	}
	loosening := []call{
		{"set endpoint", http.MethodPut, base + "/services/crm/endpoint", endpoint},
		{"enable", http.MethodPut, base + "/services/crm/enabled", map[string]bool{"enabled": true}},
		{"add allowlist", http.MethodPost, base + "/allowlist", allow},
		{"rotate key", http.MethodPost, base + "/keys/rotate", map[string]int{"grace_hours": 1}},
		{"revoke key", http.MethodPost, base + "/keys/key-x/revoke", nil},
		{"create credential", http.MethodPost, base + "/services/crm/credentials", map[string]any{"label": "ci"}},
	}
	for _, c := range loosening {
		// 无角色 / 只读 / 仅 plugins:write（非超管）一律拒绝；超管但无 Step-Up、Step-Up 无效同样拒绝。
		for _, role := range []string{"", "nobody", "read", "write", "write_selected"} {
			w := h.do(c.method, c.path, role, "good", c.body)
			if w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
				t.Errorf("%s as %q: status %d (%s)", c.name, role, w.Code, w.Body.String())
			}
		}
		if w := h.do(c.method, c.path, "super", "", c.body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "STEP_UP_REQUIRED") {
			t.Errorf("%s super without step-up: %d %s", c.name, w.Code, w.Body.String())
		}
		if w := h.do(c.method, c.path, "super", "forged", c.body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "STEP_UP_INVALID") {
			t.Errorf("%s super with bad step-up: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	if n := len(h.audits); n != 0 {
		t.Fatalf("rejected requests produced %d state-changing events: %v", n, h.audits)
	}

	// 超管 + Step-Up：完整配置流程。
	if w := h.do(http.MethodPut, base+"/services/crm/endpoint", "super", "good", endpoint); w.Code != http.StatusOK {
		t.Fatalf("set endpoint: %d %s", w.Code, w.Body.String())
	}
	if w := h.do(http.MethodPut, base+"/services/crm/endpoint", "super", "good", map[string]string{"endpoint": "http://10.0.0.5/x"}); w.Code != http.StatusBadRequest {
		t.Fatalf("plain-http endpoint must be rejected: %d %s", w.Code, w.Body.String())
	}
	w := h.do(http.MethodPost, base+"/allowlist", "super", "good", allow)
	if w.Code != http.StatusCreated {
		t.Fatalf("allowlist add: %d %s", w.Code, w.Body.String())
	}
	var added struct {
		Rule struct {
			ID int64 `json:"id"`
		} `json:"rule"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &added)
	if w := h.do(http.MethodPut, base+"/services/crm/enabled", "super", "good", map[string]bool{"enabled": true}); w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	w = h.do(http.MethodPost, base+"/keys/rotate", "super", "good", map[string]int{"grace_hours": 1})
	if w.Code != http.StatusOK || strings.Contains(strings.ToLower(w.Body.String()), "private") {
		t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
	}
	// 空 scope 会让凭据随后续批准悄悄放大权限：必须显式选择 scope。
	if w := h.do(http.MethodPost, base+"/services/crm/credentials", "super", "good", map[string]any{"label": "ci", "ttl_days": 30}); w.Code != http.StatusBadRequest {
		t.Fatalf("credential without explicit scopes must be rejected: %d %s", w.Code, w.Body.String())
	}
	w = h.do(http.MethodPost, base+"/services/crm/credentials", "super", "good", map[string]any{"label": "ci", "ttl_days": 30, "scopes": []string{"search:query"}})
	if w.Code != http.StatusCreated || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"secret":"rs_`) {
		t.Fatalf("create credential: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	var created struct {
		Credential struct {
			CredID string `json:"cred_id"`
		} `json:"credential"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	credID := created.Credential.CredID
	if !strings.HasPrefix(credID, "rc_") {
		t.Fatalf("credential id = %q", credID)
	}
	// 凭据列表不泄露密钥。
	if w := h.do(http.MethodGet, base+"/services/crm/credentials", "read", "", nil); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "rs_") {
		t.Fatalf("list credentials: %d %s", w.Code, w.Body.String())
	}
	if w := h.do(http.MethodGet, base, "read", "", nil); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "rs_") || strings.Contains(strings.ToLower(w.Body.String()), "private_key") {
		t.Fatalf("overview: %d %s", w.Code, w.Body.String())
	}
	for _, role := range []string{"", "nobody"} {
		if w := h.do(http.MethodGet, base, role, "", nil); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
			t.Errorf("overview as %q: %d", role, w.Code)
		}
	}
	if w := h.do(http.MethodGet, base, "write_selected", "", nil); w.Code != http.StatusForbidden {
		t.Errorf("selected-domain admins must not see platform-wide remote config: %d", w.Code)
	}

	// 收紧类操作：plugins:write 即可，无需 Step-Up；只读角色不行。
	tighten := []call{
		{"test", http.MethodPost, base + "/services/crm/test", nil},
		{"revoke credential", http.MethodDelete, base + "/credentials/" + credID, nil},
		{"revoke all", http.MethodPost, base + "/services/crm/credentials/revoke-all", nil},
		{"delete allowlist", http.MethodDelete, base + "/allowlist/" + remoteTestID(added.Rule.ID), nil},
		{"disable", http.MethodPut, base + "/services/crm/enabled", map[string]bool{"enabled": false}},
	}
	for _, c := range tighten {
		for _, role := range []string{"", "nobody", "read", "write_selected"} {
			if w := h.do(c.method, c.path, role, "", c.body); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
				t.Errorf("%s as %q: %d", c.name, role, w.Code)
			}
		}
	}
	for _, c := range tighten {
		w := h.do(c.method, c.path, "write", "", c.body)
		if w.Code >= 300 {
			t.Errorf("%s as plugins:write: %d %s", c.name, w.Code, w.Body.String())
		}
	}
	for _, want := range []string{"plugin.remote.endpoint_set", "plugin.remote.allowlist_add", "plugin.remote.enabled_set", "plugin.remote.key_rotate",
		"plugin.remote.credential_create", "plugin.remote.credential_revoke", "plugin.remote.credentials_revoke_all", "plugin.remote.allowlist_delete", "plugin.remote.test"} {
		found := false
		for _, a := range h.audits {
			found = found || a == want
		}
		if !found {
			t.Errorf("missing audit action %s in %v", want, h.audits)
		}
	}
	// 不存在的应用 / 服务 → 404，不泄露内部错误。
	if w := h.do(http.MethodGet, "/plugins/ghost/remote", "read", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown plugin: %d %s", w.Code, w.Body.String())
	}
	if w := h.do(http.MethodPost, base+"/allowlist", "super", "good", map[string]any{"kind": "cidr", "value": "169.254.169.254/32"}); w.Code < 400 {
		t.Errorf("metadata address must never be allowlistable: %d %s", w.Code, w.Body.String())
	}
	if w := h.do(http.MethodDelete, base+"/allowlist/abc", "write", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("bad rule id: %d", w.Code)
	}
}

func remoteTestID(n int64) string { b, _ := json.Marshal(n); return string(b) }

// ---- MCP 确认处理器 ----

func TestMCPToolConfirmHandlerRequiresMailboxSessionPG(t *testing.T) {
	platform, app := testdb.OpenMigrated(t)
	ctx := t.Context()
	if _, err := platform.Pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities,publisher)
		VALUES('crm','1.0.0','sha256:' || repeat('a',64),'{}'::jsonb,true,'running','all',ARRAY['mcp.tool:expose'],true,ARRAY[]::text[],$1)`, plugin.OfficialPublisher); err != nil {
		t.Fatal(err)
	}
	store := mcptools.NewConfirmStore(app.Pool)
	var audits []mcptools.Event
	h := &MCPToolConfirmHandler{Store: store, Audit: func(_ context.Context, e mcptools.Event) { audits = append(audits, e) }}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		switch c.GetHeader("X-Test-Mailbox") {
		case "1":
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: plugin.BuiltinTenantID, MailboxID: 1})
		case "2":
			c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: plugin.BuiltinTenantID, MailboxID: 2})
		}
		c.Next()
	})
	h.RegisterMailboxRoutes(r)

	canon, sha, _ := mcptools.CanonicalArgs(json.RawMessage(`{"id":"42"}`))
	mk := func(mailbox int64) mcptools.Confirmation {
		c, err := store.Create(ctx, mcptools.Confirmation{MailboxID: mailbox, PluginID: "crm", ToolID: "purge", Risk: "destructive", ArgsSHA256: sha, Args: canon, Summary: "crm.purge", AuthType: "oauth"}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	mine, theirs := mk(1), mk(2)
	do := func(method, path, mailbox string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(ctx, method, path, nil)
		if mailbox != "" {
			req.Header.Set("X-Test-Mailbox", mailbox)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	// 没有邮箱会话（例如只带 MCP 令牌）：一律 401，既不能列表也不能批准。
	for _, p := range []struct{ m, path string }{
		{http.MethodGet, "/workspace/mcp-confirmations"},
		{http.MethodPost, "/workspace/mcp-confirmations/" + mine.ConfirmID + "/approve"},
		{http.MethodPost, "/workspace/mcp-confirmations/" + mine.ConfirmID + "/deny"},
	} {
		if w := do(p.m, p.path, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without session: %d", p.m, p.path, w.Code)
		}
	}
	if g, _ := store.Get(ctx, 1, mine.ConfirmID, time.Now()); g.Status != mcptools.ConfirmPending {
		t.Fatalf("unauthenticated request changed state: %s", g.Status)
	}
	// 只列出自己的。
	w := do(http.MethodGet, "/workspace/mcp-confirmations", "1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), mine.ConfirmID) || strings.Contains(w.Body.String(), theirs.ConfirmID) {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"auth_type":"oauth"`) {
		t.Fatalf("list must expose the request source: %s", w.Body.String())
	}
	errCode := func(w *httptest.ResponseRecorder) string {
		var body struct {
			Error struct{ Code, Message string }
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body.Error.Message != "error."+body.Error.Code {
			t.Errorf("error body must carry the catalog key: %s", w.Body.String())
		}
		return body.Error.Code
	}
	// 不能决定他人的确认（与不存在不可区分）。
	if w := do(http.MethodPost, "/workspace/mcp-confirmations/"+theirs.ConfirmID+"/approve", "1"); w.Code != http.StatusNotFound || errCode(w) != "NOT_FOUND" {
		t.Fatalf("cross-mailbox approve: %d %s", w.Code, w.Body.String())
	}
	if g, _ := store.Get(ctx, 2, theirs.ConfirmID, time.Now()); g.Status != mcptools.ConfirmPending {
		t.Fatalf("cross-mailbox approve changed state: %s", g.Status)
	}
	if w := do(http.MethodPost, "/workspace/mcp-confirmations/"+mine.ConfirmID+"/approve", "1"); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	// 已决定的不能再翻转。
	if w := do(http.MethodPost, "/workspace/mcp-confirmations/"+mine.ConfirmID+"/deny", "1"); w.Code != http.StatusConflict || errCode(w) != "CONFIRMATION_NOT_PENDING" {
		t.Fatalf("flip decision: %d %s", w.Code, w.Body.String())
	}
	if w := do(http.MethodPost, "/workspace/mcp-confirmations/mc_nope/approve", "1"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", w.Code)
	}
	if len(audits) != 1 || audits[0].Action != "mcp.tool.confirm_approved" || audits[0].MailboxID != 1 {
		t.Fatalf("audits = %+v", audits)
	}
	// 审计与列表响应以外，批准响应不应回显 args 之外的敏感字段（参数本身属于成员应当看到的内容）。
	if (&MCPToolConfirmHandler{}).now().IsZero() {
		t.Fatal("zero Now must fall back to the wall clock")
	}
	if w := func() *httptest.ResponseRecorder {
		rr := gin.New()
		(&MCPToolConfirmHandler{}).RegisterMailboxRoutes(rr)
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/workspace/mcp-confirmations", nil)
		rec := httptest.NewRecorder()
		rr.ServeHTTP(rec, req)
		return rec
	}(); w.Code != http.StatusServiceUnavailable || errCode(w) != "CONFIRMATIONS_UNAVAILABLE" {
		t.Fatalf("handler without store: %d %s", w.Code, w.Body.String())
	}
}
