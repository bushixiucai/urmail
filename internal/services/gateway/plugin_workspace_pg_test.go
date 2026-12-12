package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/workspace/pluginapi"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const wsApp = "ws-e2e"

var (
	wsMemberScopes = []string{"workspace.tasks:read", "workspace.tasks:write", "workspace.directory:read"}
	wsOrgScopes    = []string{"app:workspace.tasks.read"}
)

type wsHarness struct {
	t      *testing.T
	router http.Handler
	m1, m2 int64
	d1     int64
	grants *pluginapi.PGGrantStore
	exec   func(q string, args ...any)
}

// 经真实分发器 + 真实 PG 的端到端：主体解析（分发器）→ pluginapi（授权 / 幂等 / 审计）。
func newWSHarness(t *testing.T) *wsHarness {
	t.Helper()
	platform, _ := testdb.OpenMigrated(t)
	ctx := t.Context()
	h := &wsHarness{t: t}
	h.exec = func(q string, args ...any) {
		t.Helper()
		if _, err := platform.Pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := platform.Pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	brand := id("INSERT INTO brands(slug,name) VALUES('e2e','E2E') RETURNING id")
	tenant := id("INSERT INTO tenants(id,brand_id,name,slug,status) OVERRIDING SYSTEM VALUE VALUES($1,$2,'E2E','e2e','active') RETURNING id", plugin.BuiltinTenantID, brand)
	d1 := id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'a.test','active','x',now()) RETURNING id", tenant)
	d2 := id("INSERT INTO domains(tenant_id,fqdn,status,verification_token,verified_at) VALUES($1,'b.test','active','x',now()) RETURNING id", tenant)
	h.m1 = id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'one','one@a.test','x') RETURNING id", tenant, d1)
	h.m2 = id("INSERT INTO mailboxes(tenant_id,domain_id,local_part,address,password_hash) VALUES($1,$2,'two','two@b.test','x') RETURNING id", tenant, d2)
	h.d1 = d1
	approved := append(append([]string{}, wsMemberScopes...), wsOrgScopes...)
	manifest, _ := json.Marshal(map[string]any{"scopes": approved, "delegated_scopes": wsMemberScopes})
	h.exec(`INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities)
		VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',$3,true,ARRAY['core:workspace@1'])`, wsApp, string(manifest), approved)
	access := plugin.NewPGWorkspaceAccessStore(platform.Pool)
	if _, err := access.SetAppPolicy(ctx, plugin.AppPlugin, plugin.VisibilityPolicy{PluginID: wsApp, VisibilityMode: plugin.VisibilityAll}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []int64{h.m1, h.m2} {
		h.exec(`INSERT INTO integration.mailbox_plugin_grants(tenant_id,mailbox_id,plugin_id,granted_scopes) VALUES($1,$2,$3,$4)`, tenant, m, wsApp, wsMemberScopes)
	}
	handler, err := newWorkspaceCallHandler(platform.Pool)
	if err != nil {
		t.Fatal(err)
	}
	h.grants = pluginapi.NewPGGrantStore(platform.Pool)
	reg := NewPluginCallRegistry()
	reg.Register(handler)
	ident := PluginIdentity{PluginID: wsApp, ApprovedScopes: approved, ApprovedHostCapabilities: []string{"core:workspace@1"}}
	gov := &stubPluginGovernanceStore{
		visible: map[int64]bool{h.m1: true},
		grants: map[int64]plugin.MailboxPluginGrant{
			h.m1: {PluginID: wsApp, MailboxID: h.m1, AddedToWorkspace: true, GrantedScopes: wsMemberScopes},
		},
		delegatedScopes: wsMemberScopes,
	}
	h.router = newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator:           &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": ident}},
		Store:                   newStubPluginHostStore(PluginSelfConfig{PluginID: wsApp, Version: "1.0.0", ApprovedScopes: approved}),
		Governance:              gov,
		Calls:                   reg,
		CallAccess:              access,
		PluginHostControlSecret: testCallSecret,
	})
	return h
}

type wsResp struct {
	Code    int
	ErrCode string
	Msg     string
	Data    map[string]any
	Header  http.Header
}

func (h *wsHarness) call(op, requestID string, mailbox int64, payload map[string]any, delegatedAs int64) wsResp {
	h.t.Helper()
	body := map[string]any{"capability": "core:workspace@1", "op": op, "payload": payload}
	if requestID != "" {
		body["request_id"] = requestID
	}
	if mailbox > 0 {
		body["mailbox_id"] = mailbox
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/call", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer tok")
	if delegatedAs > 0 {
		token, err := plugincallctx.Sign([]byte(testCallSecret), plugincallctx.Claims{
			Version: 1, PluginID: wsApp, MailboxID: delegatedAs, Principal: plugincallctx.PrincipalDelegated,
			BodySHA256: plugincallctx.BodyHash(raw),
		}, time.Now())
		if err != nil {
			h.t.Fatal(err)
		}
		req.Header.Set(plugincallctx.Header, token)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return decodeWS(h.t, w)
}

func (h *wsHarness) rest(op, query, idemKey string, payload map[string]any, token string) wsResp {
	h.t.Helper()
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/workspace/"+op+query, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)
	return decodeWS(h.t, w)
}

func decodeWS(t *testing.T, w *httptest.ResponseRecorder) wsResp {
	t.Helper()
	res := wsResp{Code: w.Code, Header: w.Header()}
	var env struct {
		OK    bool           `json:"ok"`
		Data  map[string]any `json:"data"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		// REST problem 形式
		ProblemCode string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	res.Data = env.Data
	if env.Error != nil {
		res.ErrCode, res.Msg = env.Error.Code, env.Error.Message
	} else if env.ProblemCode != "" {
		res.ErrCode = env.ProblemCode
	}
	if res.Data == nil && w.Code == http.StatusOK {
		_ = json.Unmarshal(w.Body.Bytes(), &res.Data) // REST 成功体即数据本身
	}
	return res
}

func TestWorkspaceCallEndToEnd(t *testing.T) {
	h := newWSHarness(t)

	t.Run("delegated write and read", func(t *testing.T) {
		res := h.call("tasks.create", "r1", 0, map[string]any{"title": "from app", "scope_type": "personal"}, h.m1)
		if res.Code != 200 || res.Data["title"] != "from app" {
			t.Fatalf("%+v", res)
		}
		list := h.call("tasks.list", "", 0, nil, h.m1)
		if items, _ := list.Data["items"].([]any); list.Code != 200 || len(items) != 1 {
			t.Fatalf("%+v", list)
		}
	})
	t.Run("write needs request_id", func(t *testing.T) {
		res := h.call("tasks.create", "", 0, map[string]any{"title": "x"}, h.m1)
		if res.Code != 400 || res.ErrCode != PluginCallCodeInvalidRequest {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("delegated payload cannot name another mailbox", func(t *testing.T) {
		res := h.call("tasks.list", "", 0, map[string]any{"mailbox_id": h.m2}, h.m1)
		if res.Code != 403 || res.ErrCode != PluginCallCodeForbidden || res.Msg != "CROSS_MAILBOX_DENIED" {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("app principal cannot use member op", func(t *testing.T) {
		res := h.call("tasks.list", "", 0, nil, 0)
		if res.Code != 403 || res.ErrCode != PluginCallCodeForbidden {
			t.Fatalf("%+v", res)
		}
	})
	t.Run("service principal needs an admin grant then respects range", func(t *testing.T) {
		res := h.call("service.tasks.list", "", 0, map[string]any{"mailbox_id": h.m1}, 0)
		if res.Code != 403 || res.Msg != "SERVICE_GRANT_REQUIRED" {
			t.Fatalf("%+v", res)
		}
		if _, err := h.grants.UpsertGrant(t.Context(), pluginapi.Grant{
			TenantID: plugin.BuiltinTenantID, AppID: wsApp, RangeKind: pluginapi.RangeDomains,
			DomainIDs: []int64{h.d1}, AllowedScopes: wsOrgScopes,
		}); err != nil {
			t.Fatal(err)
		}
		in := h.call("service.tasks.list", "", 0, map[string]any{"mailbox_id": h.m1}, 0)
		if in.Code != 200 {
			t.Fatalf("in range: %+v", in)
		}
		out := h.call("service.tasks.list", "", 0, map[string]any{"mailbox_id": h.m2}, 0)
		if out.Code != 403 || out.Msg != "OUT_OF_RANGE" {
			t.Fatalf("out of range: %+v", out)
		}
	})
	t.Run("service write op does not exist", func(t *testing.T) {
		res := h.call("service.tasks.create", "w1", 0, map[string]any{"mailbox_id": h.m1, "title": "x"}, 0)
		if res.Code != 404 || res.ErrCode != PluginCallCodeOpUnknown {
			t.Fatalf("%+v", res)
		}
	})
}

func TestWorkspaceRESTEndToEnd(t *testing.T) {
	h := newWSHarness(t)
	q := func(m int64) string { return "?mailbox_id=" + itoa(m) }

	res := h.rest("tasks.create", q(h.m1), "k1", map[string]any{"title": "rest", "scope_type": "personal"}, "tok")
	if res.Code != 200 || res.Data["title"] != "rest" {
		t.Fatalf("create: %+v", res)
	}
	again := h.rest("tasks.create", q(h.m1), "k1", map[string]any{"title": "rest", "scope_type": "personal"}, "tok")
	if again.Code != 200 || again.Header.Get("Idempotent-Replayed") != "true" || again.Data["id"] != res.Data["id"] {
		t.Fatalf("replay: %+v", again)
	}
	if r := h.rest("tasks.create", q(h.m1), "", map[string]any{"title": "x"}, "tok"); r.Code != 400 || r.ErrCode != "REQUEST_ID_REQUIRED" {
		t.Fatalf("missing key: %+v", r)
	}
	// 应用声称另一个邮箱：核心校验（可见性 / 授权）拒绝，且不会有任何数据返回。
	if r := h.rest("tasks.list", q(h.m2), "", nil, "tok"); r.Code != 403 {
		t.Fatalf("other mailbox: %+v", r)
	}
	if r := h.rest("tasks.list", "", "", nil, "tok"); r.Code != 400 || r.ErrCode != "MAILBOX_ID_REQUIRED" {
		t.Fatalf("no mailbox: %+v", r)
	}
	if r := h.rest("nope.list", q(h.m1), "", nil, "tok"); r.Code != 404 {
		t.Fatalf("unknown op: %+v", r)
	}
	if r := h.rest("tasks.list", "?principal=bogus", "", nil, "tok"); r.Code != 400 {
		t.Fatalf("bad principal: %+v", r)
	}
	// 服务主体不能同时带邮箱。
	if r := h.rest("tasks.list", "?principal=app_service&mailbox_id=1", "", nil, "tok"); r.Code != 403 {
		t.Fatalf("service with mailbox: %+v", r)
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
