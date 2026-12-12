package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const (
	testCallCap      = "core:collections@1"
	testCallPlugin   = "app-x"
	testCallSecret   = "control-secret-for-tests-0123456789"
	testCallMemberRW = "collections:write"
	testCallMemberRO = "collections:read"
	testCallOrgScope = "app:records"
)

// fakeCallHandler 记录调用并按 op 返回预设结果。
type fakeCallHandler struct {
	capability string
	ops        map[string]PluginCallOpMeta
	handle     func(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error)

	mu    sync.Mutex
	calls []PluginCallContext
}

func (f *fakeCallHandler) Capability() string { return f.capability }
func (f *fakeCallHandler) Op(op string) (PluginCallOpMeta, bool) {
	m, ok := f.ops[op]
	return m, ok
}

func (f *fakeCallHandler) Handle(ctx context.Context, call PluginCallContext, op string, payload json.RawMessage) (any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	if f.handle != nil {
		return f.handle(ctx, call, op, payload)
	}
	return map[string]any{"op": op, "principal": string(call.Principal), "mailbox_id": call.MailboxID}, nil
}

func (f *fakeCallHandler) invoked() []PluginCallContext {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]PluginCallContext(nil), f.calls...)
}

// fakeCallAccess 模拟应用启用范围与成员委托 scope。
type fakeCallAccess struct {
	enabled map[int64]bool
	granted map[int64][]string
	err     error
}

func (a *fakeCallAccess) IsEnabled(_ context.Context, kind, id string, tenantID, mailboxID int64) (bool, error) {
	if kind != plugin.AppPlugin || id != testCallPlugin || tenantID != plugin.BuiltinTenantID {
		return false, nil
	}
	return a.enabled[mailboxID], a.err
}

func (a *fakeCallAccess) HasDelegatedScopes(_ context.Context, tenantID, mailboxID int64, pluginID string, required []string) (bool, error) {
	if pluginID != testCallPlugin || tenantID != plugin.BuiltinTenantID || a.err != nil {
		return false, a.err
	}
	for _, s := range required {
		found := false
		for _, g := range a.granted[mailboxID] {
			if g == s {
				found = true
			}
		}
		if !found {
			return false, nil
		}
	}
	return true, nil
}

type callHarness struct {
	t       *testing.T
	router  *gin.Engine
	handler *fakeCallHandler
	access  *fakeCallAccess
	gov     *stubPluginGovernanceStore
	ident   PluginIdentity
}

func newCallHarness(t *testing.T, mutate func(h *callHarness)) *callHarness {
	t.Helper()
	h := &callHarness{
		t: t,
		handler: &fakeCallHandler{capability: testCallCap, ops: map[string]PluginCallOpMeta{
			"read":        {ReadOnly: true, RequiredScopes: []string{testCallMemberRO}},
			"write":       {RequiredScopes: []string{testCallMemberRW}},
			"org_read":    {ReadOnly: true, RequiredScopes: []string{testCallOrgScope}},
			"org_write":   {RequiredScopes: []string{testCallOrgScope}},
			"no_scope":    {ReadOnly: true},
			"svc_no_scp":  {ReadOnly: true, AllowAppService: true},
			"mixed_write": {RequiredScopes: []string{testCallMemberRW, testCallOrgScope}},
		}},
		access: &fakeCallAccess{
			enabled: map[int64]bool{7: true, 8: false},
			granted: map[int64][]string{7: {testCallMemberRO, testCallMemberRW}},
		},
		gov: &stubPluginGovernanceStore{
			visible: map[int64]bool{7: true, 8: true, 9: true},
			grants: map[int64]plugin.MailboxPluginGrant{
				7: {PluginID: testCallPlugin, MailboxID: 7, AddedToWorkspace: true, GrantedScopes: []string{testCallMemberRO, testCallMemberRW}},
				8: {PluginID: testCallPlugin, MailboxID: 8, AddedToWorkspace: true, GrantedScopes: []string{testCallMemberRO, testCallMemberRW}},
			},
			delegatedScopes: []string{testCallMemberRO, testCallMemberRW},
		},
		ident: PluginIdentity{
			PluginID:                 testCallPlugin,
			ApprovedScopes:           []string{testCallMemberRO, testCallMemberRW, testCallOrgScope},
			ApprovedHostCapabilities: []string{testCallCap, capJobs},
		},
	}
	if mutate != nil {
		mutate(h)
	}
	reg := NewPluginCallRegistry()
	reg.Register(h.handler)
	store := newStubPluginHostStore(PluginSelfConfig{PluginID: testCallPlugin, Version: "1.0.0", ApprovedScopes: h.ident.ApprovedScopes})
	h.router = newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator:           &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": h.ident}},
		Store:                   store,
		Governance:              h.gov,
		Calls:                   reg,
		CallAccess:              h.access,
		PluginHostControlSecret: testCallSecret,
	})
	return h
}

type callOpts struct {
	token     string
	ctxHeader string
	// signClaims 非 nil 时按最终请求体签名上下文并设置头。
	signClaims *plugincallctx.Claims
	secret     string
	tamper     bool
}

type callResult struct {
	Code    int
	OK      bool
	Data    map[string]any
	ErrCode string
	MsgKey  string
	Raw     string
}

func (h *callHarness) call(body map[string]any, o callOpts) callResult {
	h.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.callRaw(raw, o)
}

func (h *callHarness) callRaw(raw []byte, o callOpts) callResult {
	h.t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/call", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	tok := o.token
	if tok == "" {
		tok = "tok"
	}
	if tok != "none" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if o.signClaims != nil {
		cl := *o.signClaims
		if cl.PluginID == "" {
			cl.PluginID = testCallPlugin
		}
		if cl.BodySHA256 == "" {
			cl.BodySHA256 = plugincallctx.BodyHash(raw)
		}
		if cl.MailboxID > 0 && cl.Principal == "" {
			cl.Principal = plugincallctx.PrincipalDelegated
		}
		secret := o.secret
		if secret == "" {
			secret = testCallSecret
		}
		now := time.Now()
		if cl.IssuedAt != 0 { // 测试用：显式设置过去的签发时间以构造过期
			now = time.Unix(cl.IssuedAt, 0)
			cl.IssuedAt, cl.ExpiresAt = 0, 0
		}
		token, err := plugincallctx.Sign([]byte(secret), cl, now)
		if err != nil {
			h.t.Fatal(err)
		}
		if o.tamper {
			token = token[:len(token)-2] + "00"
		}
		req.Header.Set(plugincallctx.Header, token)
	} else if o.ctxHeader != "" {
		req.Header.Set(plugincallctx.Header, o.ctxHeader)
	}
	w := httptest.NewRecorder()
	h.router.ServeHTTP(w, req)

	res := callResult{Code: w.Code, Raw: w.Body.String()}
	var env struct {
		OK    bool           `json:"ok"`
		Data  map[string]any `json:"data"`
		Error *struct {
			Code       string `json:"code"`
			MessageKey string `json:"message_key"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err == nil {
		res.OK, res.Data = env.OK, env.Data
		if env.Error != nil {
			res.ErrCode, res.MsgKey = env.Error.Code, env.Error.MessageKey
		}
	}
	return res
}

func (h *callHarness) wantErr(res callResult, status int, code string) {
	h.t.Helper()
	if res.OK || res.ErrCode != code || res.Code != status {
		h.t.Fatalf("want %d/%s, got status=%d ok=%v code=%q body=%s", status, code, res.Code, res.OK, res.ErrCode, res.Raw)
	}
}

func (h *callHarness) wantOK(res callResult) {
	h.t.Helper()
	if !res.OK || res.Code != http.StatusOK {
		h.t.Fatalf("want ok, got status=%d code=%q body=%s", res.Code, res.ErrCode, res.Raw)
	}
}

func callBody(op string, extra map[string]any) map[string]any {
	m := map[string]any{"capability": testCallCap, "op": op, "request_id": "req-1", "payload": map[string]any{"k": "v"}}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

var delegatedClaims = plugincallctx.Claims{MailboxID: 7}

// ---------------------------------------------------------------------------

func TestPluginCallRegistry(t *testing.T) {
	reg := NewPluginCallRegistry()
	if _, ok := reg.Lookup(testCallCap); ok {
		t.Fatal("empty registry must not resolve")
	}
	var nilReg *PluginCallRegistry
	if _, ok := nilReg.Lookup(testCallCap); ok || nilReg.Capabilities() != nil {
		t.Fatal("nil registry must be safe")
	}
	h := &fakeCallHandler{capability: testCallCap}
	reg.Register(h)
	if got, ok := reg.Lookup(testCallCap); !ok || got != PluginCallHandler(h) {
		t.Fatal("registered handler must resolve")
	}
	if caps := reg.Capabilities(); len(caps) != 1 || caps[0] != testCallCap {
		t.Fatalf("capabilities = %v", caps)
	}
	mustPanic := func(name string, fn func()) {
		defer func() {
			if recover() == nil {
				t.Fatalf("%s must panic", name)
			}
		}()
		fn()
	}
	mustPanic("duplicate", func() { reg.Register(h) })
	mustPanic("nil handler", func() { reg.Register(nil) })
	mustPanic("empty capability", func() { reg.Register(&fakeCallHandler{}) })
}

func TestPluginCallFactoriesBuildRegistry(t *testing.T) {
	pluginCallFactoriesMu.Lock()
	saved := pluginCallFactories
	pluginCallFactories = nil
	pluginCallFactoriesMu.Unlock()
	defer func() {
		pluginCallFactoriesMu.Lock()
		pluginCallFactories = saved
		pluginCallFactoriesMu.Unlock()
	}()
	RegisterPluginCallFactory(func(PluginCallBuildEnv) (PluginCallHandler, error) {
		return &fakeCallHandler{capability: "core:workspace@1"}, nil
	})
	RegisterPluginCallFactory(func(PluginCallBuildEnv) (PluginCallHandler, error) {
		return nil, ErrPluginCallHandlerUnavailable
	})
	RegisterPluginCallFactory(func(PluginCallBuildEnv) (PluginCallHandler, error) { return nil, errors.New("boom") })
	reg := BuildPluginCallRegistry(PluginCallBuildEnv{})
	if caps := reg.Capabilities(); len(caps) != 1 || caps[0] != "core:workspace@1" {
		t.Fatalf("capabilities = %v", caps)
	}
}

func TestIsOrgScopeDefaultsAndHook(t *testing.T) {
	for scope, want := range map[string]bool{"app:records": true, "app:": false, "collections:read": false, "": false, "xapp:a": false} {
		if got := IsOrgScope(scope); got != want {
			t.Fatalf("IsOrgScope(%q) = %v, want %v", scope, got, want)
		}
	}
	saved := IsOrgScope
	defer func() { IsOrgScope = saved }()
	IsOrgScope = func(s string) bool { return strings.HasPrefix(s, "org:") }
	if !IsOrgScope("org:x") || IsOrgScope("app:records") {
		t.Fatal("IsOrgScope hook must be replaceable")
	}
}

func TestPluginCallRequestValidationAndErrors(t *testing.T) {
	h := newCallHarness(t, nil)

	// 未认证：认证中间件先于分发器。
	if res := h.call(callBody("read", nil), callOpts{token: "none"}); res.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d %s", res.Code, res.Raw)
	}
	if res := h.call(callBody("read", nil), callOpts{token: "bogus"}); res.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d %s", res.Code, res.Raw)
	}

	h.wantErr(h.callRaw([]byte(`{not json`), callOpts{}), 400, PluginCallCodeInvalidRequest)
	h.wantErr(h.call(map[string]any{"op": "read"}, callOpts{}), 400, PluginCallCodeInvalidRequest)
	h.wantErr(h.call(map[string]any{"capability": testCallCap}, callOpts{}), 400, PluginCallCodeInvalidRequest)
	h.wantErr(h.call(callBody("read", map[string]any{"request_id": strings.Repeat("x", 129)}), callOpts{}), 400, PluginCallCodeInvalidRequest)
	h.wantErr(h.call(callBody("read", map[string]any{"request_id": "a\nb"}), callOpts{}), 400, PluginCallCodeInvalidRequest)
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": -1}), callOpts{}), 400, PluginCallCodeInvalidRequest)

	if n := len(h.handler.invoked()); n != 0 {
		t.Fatalf("handler invoked %d times on invalid requests", n)
	}
}

func TestPluginCallHostCapabilityDeniedUnavailableUnknownOp(t *testing.T) {
	h := newCallHarness(t, nil)

	// 能力未获批准（即使网关有处理器）。
	h.wantErr(h.call(map[string]any{"capability": "core:workspace@1", "op": "x", "request_id": "r"}, callOpts{}), 403, PluginCallCodeHostCapabilityDenied)

	// 已批准但没有处理器：core:jobs@1 已在 ApprovedHostCapabilities，却无处理器。
	h.wantErr(h.call(map[string]any{"capability": capJobs, "op": "enqueue", "request_id": "r"}, callOpts{}), 501, PluginCallCodeCapabilityUnavail)

	// 未知 op。
	h.wantErr(h.call(callBody("nope", nil), callOpts{}), 404, PluginCallCodeOpUnknown)

	// Calls 注册表整体缺失时同样是 CAPABILITY_UNAVAILABLE。
	h2 := newCallHarness(t, nil)
	r := newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": h2.ident}},
		Store:         newStubPluginHostStore(PluginSelfConfig{PluginID: testCallPlugin}),
	})
	raw, _ := json.Marshal(callBody("read", nil))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/call", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotImplemented || !strings.Contains(w.Body.String(), PluginCallCodeCapabilityUnavail) {
		t.Fatalf("nil registry: %d %s", w.Code, w.Body.String())
	}
}

func TestPluginCallWriteOpRequiresRequestID(t *testing.T) {
	h := newCallHarness(t, nil)
	body := callBody("org_write", nil)
	delete(body, "request_id")
	h.wantErr(h.call(body, callOpts{}), 400, PluginCallCodeInvalidRequest)
	// 只读 op 不要求。
	body = callBody("org_read", nil)
	delete(body, "request_id")
	h.wantOK(h.call(body, callOpts{}))
}

func TestPluginCallDelegatedPrincipal(t *testing.T) {
	h := newCallHarness(t, nil)
	claims := delegatedClaims

	// 成功：邮箱来自核心签名上下文，请求体不带 mailbox_id。
	res := h.call(callBody("write", nil), callOpts{signClaims: &claims})
	h.wantOK(res)
	got := h.handler.invoked()
	if len(got) != 1 {
		t.Fatalf("invoked = %d", len(got))
	}
	c := got[0]
	if c.Principal != PrincipalDelegated || c.MailboxID != 7 || c.PluginID != testCallPlugin || c.RequestID != "req-1" ||
		c.SyncHook || c.Depth != 0 || len(c.DelegatedScopes) != 1 || c.DelegatedScopes[0] != testCallMemberRW {
		t.Fatalf("call context = %+v", c)
	}
	if len(c.ApprovedScopes) != 3 || len(c.ApprovedHostCapabilities) != 2 {
		t.Fatalf("approved lists = %+v", c)
	}

	// 请求体 mailbox_id 与上下文一致可以通过；不一致拒绝。
	h.wantOK(h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{signClaims: &claims}))
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 9}), callOpts{signClaims: &claims}), 403, PluginCallCodeForbidden)

	// 深度由上下文带给处理器。
	deep := plugincallctx.Claims{MailboxID: 7, Depth: 2}
	h.wantOK(h.call(callBody("read", nil), callOpts{signClaims: &deep}))
	if last := h.handler.invoked(); last[len(last)-1].Depth != 2 {
		t.Fatalf("depth = %d", last[len(last)-1].Depth)
	}

	// 组织级 scope 对 delegated 主体只需管理员批准（无需成员授予）。
	h.wantOK(h.call(callBody("org_read", nil), callOpts{signClaims: &claims}))
	// 混合：成员 scope 与组织 scope 都满足。
	h.wantOK(h.call(callBody("mixed_write", nil), callOpts{signClaims: &claims}))
}

func TestPluginCallDelegatedDenied(t *testing.T) {
	h := newCallHarness(t, nil)

	// 应用对该邮箱未启用（后台调用同样复核）。
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &plugincallctx.Claims{MailboxID: 8}}), 403, PluginCallCodeForbidden)
	// 未知邮箱：未启用。
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &plugincallctx.Claims{MailboxID: 99}}), 403, PluginCallCodeForbidden)

	// 成员未授予 scope。
	h.access.granted[7] = []string{testCallMemberRO}
	h.wantErr(h.call(callBody("write", nil), callOpts{signClaims: &delegatedClaims}), 403, PluginCallCodeForbidden)
	h.wantOK(h.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims}))
	h.access.granted[7] = nil
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims}), 403, PluginCallCodeForbidden)

	// 管理员未批准 scope：即使成员授予也拒绝。
	h2 := newCallHarness(t, func(x *callHarness) { x.ident.ApprovedScopes = []string{testCallMemberRO} })
	h2.wantErr(h2.call(callBody("write", nil), callOpts{signClaims: &delegatedClaims}), 403, PluginCallCodeForbidden)
	h2.wantErr(h2.call(callBody("org_read", nil), callOpts{signClaims: &delegatedClaims}), 403, PluginCallCodeForbidden)

	// 访问存储故障：fail-closed，不泄露细节。
	h3 := newCallHarness(t, func(x *callHarness) { x.access.err = errors.New("db down") })
	res := h3.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims})
	h3.wantErr(res, 500, PluginCallCodeInternal)
	if strings.Contains(res.Raw, "db down") {
		t.Fatalf("internal error leaked: %s", res.Raw)
	}

	if n := len(h.handler.invoked()); n != 1 { // 仅「只读 + 已授予」那一次放行
		t.Fatalf("handler must only run for allowed calls: %d", n)
	}

	// 缺少访问依赖：fail-closed。
	h4 := newCallHarness(t, nil)
	r := newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator:           &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": h4.ident}},
		Store:                   newStubPluginHostStore(PluginSelfConfig{PluginID: testCallPlugin}),
		Governance:              h4.gov,
		Calls:                   func() *PluginCallRegistry { reg := NewPluginCallRegistry(); reg.Register(h4.handler); return reg }(),
		PluginHostControlSecret: testCallSecret,
	})
	h4.router = r
	h4.wantErr(h4.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims}), 500, PluginCallCodeInternal)
	if n := len(h4.handler.invoked()); n != 0 {
		t.Fatalf("handler invoked without access dependency: %d", n)
	}
}

func TestPluginCallContextVerification(t *testing.T) {
	h := newCallHarness(t, nil)

	// 篡改签名。
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims, tamper: true}), 403, PluginCallCodeForbidden)
	// 错误密钥。
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims, secret: "another-secret-another-secret-xx"}), 403, PluginCallCodeForbidden)
	// 绑定到其它应用。
	other := plugincallctx.Claims{PluginID: "other-app", MailboxID: 7}
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &other}), 403, PluginCallCodeForbidden)
	// 过期。
	expired := plugincallctx.Claims{MailboxID: 7, IssuedAt: time.Now().Add(-2 * time.Minute).Unix()}
	h.wantErr(h.call(callBody("read", nil), callOpts{signClaims: &expired}), 403, PluginCallCodeForbidden)
	// 垃圾头与空签名。
	h.wantErr(h.call(callBody("read", nil), callOpts{ctxHeader: "garbage"}), 403, PluginCallCodeForbidden)
	h.wantErr(h.call(callBody("read", nil), callOpts{ctxHeader: "v1.e30.00"}), 403, PluginCallCodeForbidden)
	// 请求体被替换（哈希不符）：把签给 read 的上下文挪到另一个请求体。
	rawRead, _ := json.Marshal(callBody("read", nil))
	cl := delegatedClaims
	cl.PluginID, cl.Principal, cl.BodySHA256 = testCallPlugin, plugincallctx.PrincipalDelegated, plugincallctx.BodyHash(rawRead)
	token, err := plugincallctx.Sign([]byte(testCallSecret), cl, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h.wantErr(h.call(callBody("write", nil), callOpts{ctxHeader: token}), 403, PluginCallCodeForbidden)
	h.wantOK(h.callRaw(rawRead, callOpts{ctxHeader: token}))

	// 网关未配置控制密钥：无法验签，fail-closed。
	h2 := newCallHarness(t, nil)
	r := newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": h2.ident}},
		Store:         newStubPluginHostStore(PluginSelfConfig{PluginID: testCallPlugin}),
		Governance:    h2.gov,
		Calls:         func() *PluginCallRegistry { reg := NewPluginCallRegistry(); reg.Register(h2.handler); return reg }(),
		CallAccess:    h2.access,
	})
	h2.router = r
	h2.wantErr(h2.call(callBody("read", nil), callOpts{signClaims: &delegatedClaims}), 403, PluginCallCodeForbidden)
	if n := len(h2.handler.invoked()); n != 0 {
		t.Fatalf("handler invoked with unverifiable context: %d", n)
	}
	if n := len(h.handler.invoked()); n != 1 {
		t.Fatalf("only the matching signed request may reach the handler, got %d", n)
	}
}

func TestPluginCallAppInitiatedPrincipal(t *testing.T) {
	h := newCallHarness(t, nil)

	// 通过：无核心上下文 + mailbox_id，授权 / 同意 / 启用全部满足。
	res := h.call(callBody("write", map[string]any{"mailbox_id": 7}), callOpts{})
	h.wantOK(res)
	c := h.handler.invoked()[0]
	if c.Principal != PrincipalAppInitiated || c.MailboxID != 7 || len(c.DelegatedScopes) != 1 {
		t.Fatalf("call = %+v", c)
	}

	// 应用未对该邮箱启用（IsEnabled=false）。
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 8}), callOpts{}), 403, PluginCallCodeForbidden)
	// 没有授权记录的邮箱（同意缺失）。
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 9}), callOpts{}), 403, PluginCallCodeForbidden)
	// 域名范围不允许。
	h.gov.domainDenied = map[int64]bool{7: true}
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)
	h.gov.domainDenied = nil
	// 不可见。
	h.gov.visible[7] = false
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)
	h.gov.visible[7] = true
	// 同意已撤销。
	revoked := h.gov.grants[7]
	now := time.Now()
	revoked.RevokedAt = &now
	h.gov.grants[7] = revoked
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)
	revoked.RevokedAt = nil
	h.gov.grants[7] = revoked
	// 成员只授予只读：写被拒。
	h.gov.grants[7] = plugin.MailboxPluginGrant{PluginID: testCallPlugin, MailboxID: 7, AddedToWorkspace: true, GrantedScopes: []string{testCallMemberRO}}
	h.wantErr(h.call(callBody("write", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)
	h.wantOK(h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{}))
	// 只含组织级 scope（或无 scope）的 op 不接受邮箱主体。
	h.wantErr(h.call(callBody("org_read", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)
	h.wantErr(h.call(callBody("no_scope", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)

	// 管理员未批准 scope。
	h2 := newCallHarness(t, func(x *callHarness) { x.ident.ApprovedScopes = []string{testCallMemberRO} })
	h2.wantErr(h2.call(callBody("write", map[string]any{"mailbox_id": 7}), callOpts{}), 403, PluginCallCodeForbidden)

	// 无治理存储：fail-closed（授权无法复核）。
	h3 := newCallHarness(t, nil)
	r := newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{"tok": h3.ident}},
		Store:         newStubPluginHostStore(PluginSelfConfig{PluginID: testCallPlugin}),
		Calls:         func() *PluginCallRegistry { reg := NewPluginCallRegistry(); reg.Register(h3.handler); return reg }(),
		CallAccess:    h3.access,
	})
	h3.router = r
	h3.wantErr(h3.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{}), 500, PluginCallCodeInternal)
	if n := len(h3.handler.invoked()); n != 0 {
		t.Fatalf("handler invoked without governance: %d", n)
	}
}

func TestPluginCallAppInitiatedFallbackWhenContextHasNoMailbox(t *testing.T) {
	// 核心上下文存在但无邮箱（如应用级 job），应用自带 mailbox_id → 仍按 app_initiated 完整校验。
	h := newCallHarness(t, nil)
	claims := plugincallctx.Claims{}
	h.wantOK(h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{signClaims: &claims}))
	h.wantErr(h.call(callBody("read", map[string]any{"mailbox_id": 9}), callOpts{signClaims: &claims}), 403, PluginCallCodeForbidden)
	if c := h.handler.invoked()[0]; c.Principal != PrincipalAppInitiated {
		t.Fatalf("principal = %s", c.Principal)
	}
}

func TestPluginCallAppServicePrincipal(t *testing.T) {
	h := newCallHarness(t, nil)

	// 通过：无邮箱 + 已批准的组织级 scope。
	h.wantOK(h.call(callBody("org_write", nil), callOpts{}))
	c := h.handler.invoked()[0]
	if c.Principal != PrincipalAppService || c.MailboxID != 0 || len(c.DelegatedScopes) != 0 {
		t.Fatalf("call = %+v", c)
	}
	// 显式声明允许、且无 scope 的 op。
	h.wantOK(h.call(callBody("svc_no_scp", nil), callOpts{}))
	// 未声明且无 scope：拒绝。
	h.wantErr(h.call(callBody("no_scope", nil), callOpts{}), 403, PluginCallCodeForbidden)
	// 成员级 scope 不能用于服务主体。
	h.wantErr(h.call(callBody("read", nil), callOpts{}), 403, PluginCallCodeForbidden)
	h.wantErr(h.call(callBody("mixed_write", nil), callOpts{}), 403, PluginCallCodeForbidden)

	// 组织级 scope 未获管理员批准。
	h2 := newCallHarness(t, func(x *callHarness) { x.ident.ApprovedScopes = []string{testCallMemberRO, testCallMemberRW} })
	h2.wantErr(h2.call(callBody("org_read", nil), callOpts{}), 403, PluginCallCodeForbidden)
	if n := len(h2.handler.invoked()); n != 0 {
		t.Fatalf("handler invoked for unapproved org scope: %d", n)
	}

	// IsOrgScope 钩子被扩充后，原先的成员 scope 才可作为组织级 scope。
	saved := IsOrgScope
	defer func() { IsOrgScope = saved }()
	IsOrgScope = func(s string) bool { return s == testCallOrgScope || s == testCallMemberRO }
	h.wantOK(h.call(callBody("read", nil), callOpts{}))
}

func TestPluginCallSyncHookRules(t *testing.T) {
	h := newCallHarness(t, nil)
	sync := plugincallctx.Claims{SyncHook: true}

	// 只读 op 放行；写 op 与 jobs/broker 整体拒绝。
	h.wantOK(h.call(callBody("org_read", nil), callOpts{signClaims: &sync}))
	if c := h.handler.invoked()[0]; !c.SyncHook {
		t.Fatal("SyncHook flag must reach the handler")
	}
	h.wantErr(h.call(callBody("org_write", nil), callOpts{signClaims: &sync}), 403, PluginCallCodeSyncHookForbidden)
	h.wantErr(h.call(map[string]any{"capability": capJobs, "op": "enqueue", "request_id": "r"}, callOpts{signClaims: &sync}), 403, PluginCallCodeSyncHookForbidden)

	// 同步钩子 + 成员委托。
	syncMember := plugincallctx.Claims{SyncHook: true, MailboxID: 7}
	h.wantOK(h.call(callBody("read", nil), callOpts{signClaims: &syncMember}))
	h.wantErr(h.call(callBody("write", nil), callOpts{signClaims: &syncMember}), 403, PluginCallCodeSyncHookForbidden)
}

func TestPluginCallHandlerErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		data   any
		status int
		code   string
		key    string
	}{
		{"business error default status", &PluginCallError{Code: "NOT_FOUND", MessageKey: "k.nf", Message: "no such record"}, nil, 404, "NOT_FOUND", "k.nf"},
		{"business error explicit status", &PluginCallError{Code: "QUOTA_EXCEEDED", Status: 413}, nil, 413, "QUOTA_EXCEEDED", ""},
		{"rate limited", &PluginCallError{Code: PluginCallCodeRateLimited}, nil, 429, PluginCallCodeRateLimited, ""},
		{"wrapped business error", errors.Join(errors.New("ctx"), &PluginCallError{Code: "CONFLICT"}), nil, 409, "CONFLICT", ""},
		{"unclassified error", errors.New("secret internals: password=hunter2"), nil, 500, PluginCallCodeInternal, "plugin.host_call.internal"},
		{"unserializable data", nil, make(chan int), 500, PluginCallCodeInternal, "plugin.host_call.internal"},
		{"response too large", nil, strings.Repeat("x", maxPluginCallResponseBytes), 507, PluginCallCodeResponseTooLarge, "plugin.host_call.response_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newCallHarness(t, func(x *callHarness) {
				x.handler.handle = func(context.Context, PluginCallContext, string, json.RawMessage) (any, error) {
					return tc.data, tc.err
				}
			})
			res := h.call(callBody("org_read", nil), callOpts{})
			h.wantErr(res, tc.status, tc.code)
			if tc.key != "" && res.MsgKey != tc.key {
				t.Fatalf("message_key = %q, want %q", res.MsgKey, tc.key)
			}
			if strings.Contains(res.Raw, "hunter2") {
				t.Fatalf("unclassified error detail leaked: %s", res.Raw)
			}
		})
	}

	t.Run("handler panic", func(t *testing.T) {
		h := newCallHarness(t, func(x *callHarness) {
			x.handler.handle = func(context.Context, PluginCallContext, string, json.RawMessage) (any, error) { panic("boom") }
		})
		h.wantErr(h.call(callBody("org_read", nil), callOpts{}), 500, PluginCallCodeInternal)
	})

	t.Run("payload and request id are passed through", func(t *testing.T) {
		var gotPayload string
		h := newCallHarness(t, func(x *callHarness) {
			x.handler.handle = func(_ context.Context, call PluginCallContext, _ string, p json.RawMessage) (any, error) {
				gotPayload = string(p)
				return map[string]any{"rid": call.RequestID}, nil
			}
		})
		res := h.call(callBody("org_write", map[string]any{"request_id": "idem-42"}), callOpts{})
		h.wantOK(res)
		if gotPayload != `{"k":"v"}` || res.Data["rid"] != "idem-42" || !strings.Contains(res.Raw, `"request_id":"idem-42"`) {
			t.Fatalf("payload=%q res=%s", gotPayload, res.Raw)
		}
	})

	t.Run("nil data is a successful empty response", func(t *testing.T) {
		h := newCallHarness(t, func(x *callHarness) {
			x.handler.handle = func(context.Context, PluginCallContext, string, json.RawMessage) (any, error) {
				var empty any
				return empty, nil
			}
		})
		h.wantOK(h.call(callBody("org_read", nil), callOpts{}))
	})
}

func TestPluginCallErrorHTTPStatus(t *testing.T) {
	var nilErr *PluginCallError
	if nilErr.HTTPStatus() != http.StatusInternalServerError || nilErr.Error() != "<nil>" {
		t.Fatal("nil error must be safe")
	}
	if (&PluginCallError{Code: "X", Message: "m"}).Error() != "X: m" || (&PluginCallError{Code: "X"}).Error() != "X" {
		t.Fatal("Error() format")
	}
	if (&PluginCallError{Code: "X", Status: 99}).HTTPStatus() != http.StatusInternalServerError {
		t.Fatal("out-of-range status must fall back to code mapping")
	}
}
