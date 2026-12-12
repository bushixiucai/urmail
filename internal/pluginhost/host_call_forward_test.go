package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
)

const (
	fwdSecret = "control-secret-for-forward-tests-01"
	fwdPlugin = "hc-test"
	fwdToken  = "fwd-token"
)

// 转发测试用的 op（名字带 fwd. 前缀，避免与其它测试 / 真实 op 冲突）。
func init() {
	addForwardedOps(HostCapCollections, map[string]HostCallOpMeta{
		"fwd.read":  {ReadOnly: true},
		"fwd.write": {},
	})
}

// fakeGateway 记录 POST /api/plugin/v1/call 并按 respond 回复。
type fakeGateway struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []fakeGatewayRequest
	respond  func(w http.ResponseWriter, r *http.Request, body []byte)
}

type fakeGatewayRequest struct {
	Method, Path, Auth, CallContext, PluginID string
	Body                                      []byte
}

func newFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	g := &fakeGateway{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		g.mu.Lock()
		g.requests = append(g.requests, fakeGatewayRequest{
			Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"),
			CallContext: r.Header.Get(plugincallctx.Header), PluginID: r.Header.Get("X-Plugin-ID"), Body: body,
		})
		respond := g.respond
		g.mu.Unlock()
		if respond != nil {
			respond(w, r, body)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"echo":true}}`))
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGateway) seen() []fakeGatewayRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]fakeGatewayRequest(nil), g.requests...)
}

func (g *fakeGateway) replyJSON(status int, body string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.respond = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func newForwardEnv(t *testing.T, g *fakeGateway, secret string, approved ...string) *HostEnv {
	t.Helper()
	reg := NewHostCapabilityRegistry()
	RegisterForwardingHandlers(reg)
	if len(approved) == 0 {
		approved = []string{HostCapCollections, HostCapJobs}
	}
	return &HostEnv{
		PluginID:                 fwdPlugin,
		GatewayURL:               g.srv.URL,
		TokenProvider:            StaticTokenProvider{AccessToken: fwdToken},
		ApprovedHostCapabilities: approved,
		CallContextSecret:        []byte(secret),
		HostCalls:                reg,
		Inflight:                 NewInflightLimiter(4),
		Logger:                   quietLogger(),
	}
}

func verifyFwdContext(t *testing.T, r fakeGatewayRequest) plugincallctx.Claims {
	t.Helper()
	claims, err := plugincallctx.Verify([]byte(fwdSecret), r.CallContext, time.Now())
	if err != nil {
		t.Fatalf("call context does not verify: %v (%q)", err, r.CallContext)
	}
	if claims.PluginID != fwdPlugin || claims.BodySHA256 != plugincallctx.BodyHash(r.Body) {
		t.Fatalf("claims not bound to plugin/body: %+v", claims)
	}
	return claims
}

func TestForwardingHandlerOpTable(t *testing.T) {
	h := NewForwardingHandler(HostCapCollections)
	if m, ok := h.Op("fwd.read"); !ok || !m.ReadOnly {
		t.Fatalf("fwd.read = %+v %v", m, ok)
	}
	if m, ok := h.Op("fwd.write"); !ok || m.ReadOnly {
		t.Fatalf("fwd.write = %+v %v", m, ok)
	}
	if _, ok := h.Op("nope"); ok {
		t.Fatal("unregistered op must be unknown")
	}
	if _, ok := NewForwardingHandler(HostCapBroker).Op("fwd.read"); ok {
		t.Fatal("op tables are per capability")
	}
	if ops := ForwardedOps(HostCapCollections); len(ops) < 2 {
		t.Fatalf("ForwardedOps = %v", ops)
	}

	mustPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s must panic", name)
			}
		}()
		fn()
	}
	mustPanic("non-forwardable capability", func() { RegisterForwardedOps("test:other@1", map[string]HostCallOpMeta{"x": {}}) })
	mustPanic("duplicate op", func() { addForwardedOps(HostCapCollections, map[string]HostCallOpMeta{"fwd.read": {}}) })
	mustPanic("invalid op name", func() { addForwardedOps(HostCapCollections, map[string]HostCallOpMeta{"bad op": {}}) })
}

func TestRegisterForwardedOpsRegistersDefaultHandlerLazily(t *testing.T) {
	// HostCapBroker 在本测试二进制里没有被登记过 op（只有 fwd.* 在 collections 表里）。
	if _, ok := DefaultHostCapabilityRegistry().Lookup(HostCapBroker); ok {
		t.Skip("broker already has a handler (M1)")
	}
	reg := NewHostCapabilityRegistry()
	RegisterForwardingHandlers(reg)
	for _, c := range forwardableCapabilities() {
		if _, ok := reg.Lookup(c); !ok {
			t.Fatalf("RegisterForwardingHandlers must register %s", c)
		}
	}
	// 没有任何 op 登记的能力在默认注册表里保持 CAPABILITY_UNAVAILABLE。
	if _, ok := DefaultHostCapabilityRegistry().Lookup(HostCapBroker); ok {
		t.Fatal("default registry must stay empty for capabilities without ops")
	}
}

func TestForwardSuccessAttachesSignedContext(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret)

	resp := env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.write", "rid-1", map[string]int{"n": 1}))
	if !resp.OK || resp.RequestID != "rid-1" || string(resp.Data) != `{"echo":true}` {
		t.Fatalf("resp = %+v", resp)
	}
	reqs := g.seen()
	if len(reqs) != 1 {
		t.Fatalf("gateway requests = %d", len(reqs))
	}
	r := reqs[0]
	if r.Method != http.MethodPost || r.Path != "/api/plugin/v1/call" || r.Auth != "Bearer "+fwdToken || r.PluginID != fwdPlugin {
		t.Fatalf("request = %+v", r)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	if string(body["capability"]) != `"core:collections@1"` || string(body["op"]) != `"fwd.write"` ||
		string(body["request_id"]) != `"rid-1"` || string(body["payload"]) != `{"n":1}` {
		t.Fatalf("body = %s", r.Body)
	}
	if _, ok := body["mailbox_id"]; ok {
		t.Fatalf("no mailbox must be asserted: %s", r.Body)
	}
	claims := verifyFwdContext(t, r)
	if claims.MailboxID != 0 || claims.Principal != "" || claims.SyncHook || claims.Depth != 0 || claims.RequestID != "rid-1" {
		t.Fatalf("claims = %+v", claims)
	}
}

func TestForwardDelegatedContextFromCore(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret)
	ctx := WithCoreCallContext(context.Background(), CoreCallContext{MailboxID: 7, Depth: 1})

	if resp := env.handleHostCall(ctx, hostCallRaw(t, HostCapCollections, "fwd.write", "rid-2", nil)); !resp.OK {
		t.Fatalf("resp = %+v", resp)
	}
	claims := verifyFwdContext(t, g.seen()[0])
	if claims.MailboxID != 7 || claims.Principal != plugincallctx.PrincipalDelegated || claims.Depth != 1 {
		t.Fatalf("claims = %+v", claims)
	}

	// 应用自己给出的 mailbox_id 与核心上下文一致可以通过，并原样转发（网关再比对）。
	raw, _ := json.Marshal(map[string]any{"capability": HostCapCollections, "op": "fwd.read", "mailbox_id": 7})
	if resp := env.handleHostCall(ctx, raw); !resp.OK {
		t.Fatalf("same mailbox: %+v", resp)
	}
	if !strings.Contains(string(g.seen()[1].Body), `"mailbox_id":7`) {
		t.Fatalf("body = %s", g.seen()[1].Body)
	}

	// 不一致：本地即拒绝，不得联系网关。
	raw, _ = json.Marshal(map[string]any{"capability": HostCapCollections, "op": "fwd.read", "mailbox_id": 8})
	requireHostCallCode(t, env.handleHostCall(ctx, raw), HostCallCodeForbidden)
	if n := len(g.seen()); n != 2 {
		t.Fatalf("mismatching mailbox reached the gateway (%d requests)", n)
	}
}

func TestForwardAppInitiatedCarriesMailboxWithoutCoreContext(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret)
	raw, _ := json.Marshal(map[string]any{"capability": HostCapCollections, "op": "fwd.read", "mailbox_id": 5})
	if resp := env.handleHostCall(context.Background(), raw); !resp.OK {
		t.Fatalf("resp = %+v", resp)
	}
	r := g.seen()[0]
	claims := verifyFwdContext(t, r)
	if claims.MailboxID != 0 || claims.Principal != "" {
		t.Fatalf("the host must never sign an app-asserted mailbox: %+v", claims)
	}
	if !strings.Contains(string(r.Body), `"mailbox_id":5`) {
		t.Fatalf("body = %s", r.Body)
	}

	// 非法 mailbox_id 在宿主侧即被拒绝。
	raw, _ = json.Marshal(map[string]any{"capability": HostCapCollections, "op": "fwd.read", "mailbox_id": -3})
	requireHostCallCode(t, env.handleHostCall(context.Background(), raw), HostCallCodeInvalidRequest)
}

func TestForwardSyncHookFlag(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret)
	ctx := WithSyncHookContext(context.Background())

	if resp := env.handleHostCall(ctx, hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)); !resp.OK {
		t.Fatalf("sync read: %+v", resp)
	}
	if claims := verifyFwdContext(t, g.seen()[0]); !claims.SyncHook {
		t.Fatalf("claims = %+v", claims)
	}
	// 写 op 与 jobs/broker 由 M0 的规则在本地拒绝，不到达网关。
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, HostCapCollections, "fwd.write", "r", nil)), HostCallCodeSyncHookForbidden)
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, HostCapJobs, "enqueue", "r", nil)), HostCallCodeSyncHookForbidden)
	if n := len(g.seen()); n != 1 {
		t.Fatalf("gateway requests = %d", n)
	}
}

func TestForwardFailsClosedWithoutSigningSecret(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, "")

	// 有核心上下文 / 同步钩子却无法签名：拒绝，绝不降级为无上下文调用。
	ctx := WithCoreCallContext(context.Background(), CoreCallContext{MailboxID: 7})
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeInternal)
	requireHostCallCode(t, env.handleHostCall(WithSyncHookContext(context.Background()), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeInternal)
	if n := len(g.seen()); n != 0 {
		t.Fatalf("gateway requests = %d", n)
	}
	// 普通应用调用（无核心上下文）仍可转发，只是不带签名头。
	if resp := env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)); !resp.OK {
		t.Fatalf("plain call: %+v", resp)
	}
	if r := g.seen()[0]; r.CallContext != "" {
		t.Fatalf("unexpected call context header: %q", r.CallContext)
	}
}

func TestForwardErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
		key    string
	}{
		{"forbidden envelope", 403, `{"ok":false,"error":{"code":"FORBIDDEN","message_key":"plugin.call.forbidden","message":"nope"}}`, HostCallCodeForbidden, "plugin.call.forbidden"},
		{"business code passes through", 404, `{"ok":false,"error":{"code":"NOT_FOUND","message_key":"k.nf"}}`, "NOT_FOUND", "k.nf"},
		{"op unknown", 404, `{"ok":false,"error":{"code":"OP_UNKNOWN","message_key":"k"}}`, HostCallCodeOpUnknown, "k"},
		{"capability unavailable", 501, `{"ok":false,"error":{"code":"CAPABILITY_UNAVAILABLE","message_key":"k"}}`, HostCallCodeCapabilityUnavailable, "k"},
		{"rate limited envelope", 429, `{"ok":false,"error":{"code":"RATE_LIMITED","message_key":"k"}}`, HostCallCodeRateLimited, "k"},
		{"capability denied", 403, `{"ok":false,"error":{"code":"HOST_CAPABILITY_DENIED","message_key":"k"}}`, HostCallCodeCapabilityDenied, "k"},
		{"envelope without code", 500, `{"ok":false,"error":{"message_key":"k"}}`, HostCallCodeInternal, "k"},
		{"problem+json 401", 401, `{"type":"about:blank","title":"Unauthorized","status":401}`, HostCallCodeForbidden, ""},
		{"problem+json 403", 403, `{"title":"Forbidden","status":403}`, HostCallCodeForbidden, ""},
		{"bare 429", 429, `slow down`, HostCallCodeRateLimited, ""},
		{"bare 502", 502, `<html>bad gateway</html>`, HostCallCodeInternal, ""},
		{"200 garbage", 200, `not json`, HostCallCodeInternal, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newFakeGateway(t)
			g.replyJSON(tc.status, tc.body)
			env := newForwardEnv(t, g, fwdSecret)
			resp := env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.write", "r", nil))
			if resp.OK || resp.Error != tc.want {
				t.Fatalf("resp = %+v, want %s", resp, tc.want)
			}
			if tc.key != "" && resp.MessageKey != tc.key {
				t.Fatalf("message_key = %q, want %q", resp.MessageKey, tc.key)
			}
			if strings.Contains(resp.Message, "bad gateway") {
				t.Fatalf("gateway body leaked: %+v", resp)
			}
		})
	}
}

func TestForwardGatewayUnreachableAndMisconfigured(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret)
	g.srv.Close()
	resp := env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil))
	requireHostCallCode(t, resp, HostCallCodeInternal)
	if strings.Contains(resp.Message, "127.0.0.1") {
		t.Fatalf("transport details leaked: %+v", resp)
	}

	g2 := newFakeGateway(t)
	env2 := newForwardEnv(t, g2, fwdSecret)
	env2.TokenProvider = nil
	requireHostCallCode(t, env2.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeInternal)
	env3 := newForwardEnv(t, g2, fwdSecret)
	env3.GatewayURL = ""
	requireHostCallCode(t, env3.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeInternal)
	if n := len(g2.seen()); n != 0 {
		t.Fatalf("gateway requests = %d", n)
	}
}

func TestForwardResponseTooLarge(t *testing.T) {
	g := newFakeGateway(t)
	g.respond = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"blob":"` + strings.Repeat("x", maxHostCallResponseBytes+1024) + `"}}`))
	}
	env := newForwardEnv(t, g, fwdSecret)
	requireHostCallCode(t, env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeResponseTooLarge)

	// 刚好在 8 MiB 内的响应放行。
	g.respond = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"blob":"` + strings.Repeat("x", maxHostCallResponseBytes-4096) + `"}}`))
	}
	if resp := env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)); !resp.OK {
		t.Fatalf("near-limit response must pass: %s", resp.Error)
	}
}

func TestForwardUsesSharedInflightLimiter(t *testing.T) {
	g := newFakeGateway(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	g.respond = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
	env := newForwardEnv(t, g, fwdSecret)
	env.Inflight = NewInflightLimiter(1)

	done := make(chan HostCallResponse, 1)
	go func() {
		done <- env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil))
	}()
	<-entered
	requireHostCallCode(t, env.handleHostCall(context.Background(), hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeRateLimited)
	close(release)
	if resp := <-done; !resp.OK {
		t.Fatalf("first call: %+v", resp)
	}
	if env.Inflight.InUse() != 0 {
		t.Fatalf("in-flight slot leaked: %d", env.Inflight.InUse())
	}
}

func TestForwardUnavailableDuringAITask(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret)
	ctx := context.WithValue(context.Background(), aiProviderCallKey{}, aiProviderCall{phase: "execute", locality: "cloud"})
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, HostCapCollections, "fwd.read", "", nil)), HostCallCodeForbidden)
	if n := len(g.seen()); n != 0 {
		t.Fatalf("gateway requests = %d", n)
	}
}

func TestHostAPICallCannotReachCallRoute(t *testing.T) {
	g := newFakeGateway(t)
	env := newForwardEnv(t, g, fwdSecret, "core:api@1")
	for _, path := range []string{
		"/api/plugin/v1/call", "/call", "call", "/api/plugin/v1/call/", "//api/plugin/v1/call", "/api/plugin/v1/call?x=1", "/api/plugin/v1/./call",
		// 百分号编码绕过（渗透测试 M1-E）：网关解码后同样路由到 /call。
		"/api/plugin/v1/%63all", "/api/plugin/v1/%63%61%6c%6c", "/api/plugin/v1/c%61ll?x=1",
	} {
		raw, _ := json.Marshal(plugingo.HostAPICallRequest{Method: "POST", Path: path, BodyB64: "e30="})
		resp := env.handleHostAPICall(context.Background(), raw)
		if !strings.Contains(resp.Error, "use host_call") {
			t.Fatalf("path %q must be refused, got %+v", path, resp)
		}
	}
	if n := len(g.seen()); n != 0 {
		t.Fatalf("host_api_call reached the call route %d times", n)
	}
	// 编码后的 _host 控制面同样不可达。
	for _, p := range []string{"/api/plugin/v1/%5fhost/plugins", "/api/plugin/v1/_h%6fst", "/api/plugin/v1/%2e%2e/call", "/api/plugin/v1/x%00", "/api/plugin/v1/%zz"} {
		raw, _ := json.Marshal(plugingo.HostAPICallRequest{Method: "GET", Path: p})
		if resp := env.handleHostAPICall(context.Background(), raw); resp.Error == "" {
			t.Fatalf("path %q must be refused, got %+v", p, resp)
		}
	}
	if n := len(g.seen()); n != 0 {
		t.Fatalf("host_api_call reached the gateway %d times with hostile paths", n)
	}
	// 其它路径不受影响。
	raw, _ := json.Marshal(plugingo.HostAPICallRequest{Method: "GET", Path: "/self/config"})
	if resp := env.handleHostAPICall(context.Background(), raw); resp.Error != "" || resp.Status != http.StatusOK {
		t.Fatalf("self/config: %+v", resp)
	}
}

func TestMapGatewayCallResponseNilDataIsSuccess(t *testing.T) {
	data, err := mapGatewayCallResponse(200, []byte(`{"ok":true}`))
	if err != nil || len(data) != 0 {
		t.Fatalf("data=%q err=%v", data, err)
	}
}

// --- 端到端：wasm fixture + 假网关 --------------------------------------------

func TestForwardEndToEndThroughWasmWithFakeGateway(t *testing.T) {
	g := newFakeGateway(t)
	g.respond = func(w http.ResponseWriter, _ *http.Request, body []byte) {
		var req struct {
			Op string `json:"op"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "application/json")
		if req.Op == "fwd.write" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"FORBIDDEN","message_key":"plugin.call.forbidden"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"data":{"from":"gateway","op":"` + req.Op + `"}}`))
	}

	hostCallWasmOnce.Do(func() { hostCallWasmBytes = buildTestWasm(t, hostCallTestPluginSource) })
	if hostCallWasmBytes == nil {
		t.Fatal("host_call fixture wasm unavailable")
	}
	sum := sha256.Sum256(hostCallWasmBytes)
	manifest := ManifestV2{
		ID: "hc-e2e", Name: "hc e2e", Version: "1.0.0",
		Wasm:   WasmConfig{MemoryMaxMB: 32, CallTimeoutMS: 2000, MaxInstances: 4},
		Routes: []RouteSpec{{Path: "/p/api", Kind: "http", Auth: "public"}},
	}
	reg := NewHostCapabilityRegistry()
	RegisterForwardingHandlers(reg)
	rt, err := NewPluginRuntime(context.Background(), PluginSpec{
		PluginID:                 "hc-e2e",
		Version:                  "1.0.0",
		Digest:                   hex.EncodeToString(sum[:]),
		Enabled:                  true,
		PackageBytes:             buildTestURPlug(t, manifest, hostCallWasmBytes, nil),
		ApprovedHostCapabilities: []string{HostCapCollections},
		GatewayURL:               g.srv.URL,
		TokenProvider:            StaticTokenProvider{AccessToken: fwdToken},
		CallContextSecret:        []byte(fwdSecret),
		HostCalls:                reg,
	}, quietLogger(), nil)
	if err != nil {
		t.Fatalf("NewPluginRuntime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })

	// 核心发起（邮箱 7）：邮箱来自核心上下文，经签名到达网关；响应原样回到 wasm。
	ctx := WithCoreCallContext(context.Background(), CoreCallContext{MailboxID: 7})
	res := callHostCallFixture(t, ctx, rt, HostCapCollections, "fwd.read", map[string]int{"n": 1})
	if res.Code != "" || res.OtherError != "" || !strings.Contains(string(res.Data), `"from":"gateway"`) {
		t.Fatalf("read: %+v", res)
	}
	reqs := g.seen()
	if len(reqs) != 1 || reqs[0].Auth != "Bearer "+fwdToken {
		t.Fatalf("gateway requests = %+v", reqs)
	}
	claims, err := plugincallctx.Verify([]byte(fwdSecret), reqs[0].CallContext, time.Now())
	if err != nil || claims.PluginID != "hc-e2e" || claims.MailboxID != 7 || claims.Principal != plugincallctx.PrincipalDelegated ||
		claims.BodySHA256 != plugincallctx.BodyHash(reqs[0].Body) {
		t.Fatalf("claims = %+v err=%v", claims, err)
	}

	// 网关拒绝 → 结构化错误码回到 wasm。
	res = callHostCallFixture(t, ctx, rt, HostCapCollections, "fwd.write", nil)
	if res.Code != HostCallCodeForbidden || res.MessageKey != "plugin.call.forbidden" {
		t.Fatalf("write: %+v", res)
	}
	// 同步钩子里的写 op 在宿主本地被拒，不会到达网关。
	syncCtx := WithSyncHookContext(ctx)
	res = callHostCallFixture(t, syncCtx, rt, HostCapCollections, "fwd.write", nil)
	if res.Code != HostCallCodeSyncHookForbidden {
		t.Fatalf("sync write: %+v", res)
	}
	if n := len(g.seen()); n != 2 {
		t.Fatalf("gateway requests = %d", n)
	}
	// 未批准的能力。
	if res = callHostCallFixture(t, ctx, rt, HostCapBroker, "x", nil); res.Code != HostCallCodeCapabilityDenied {
		t.Fatalf("denied: %+v", res)
	}
	// 失败的 host_call 不得计入插件健康度。
	if st := rt.Status(); st.Status != StatusRunning || st.ConsecutiveFailures != 0 {
		t.Fatalf("status = %+v", st)
	}
}
