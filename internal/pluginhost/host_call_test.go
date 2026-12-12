package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// --- 测试用处理器 -----------------------------------------------------------

type fakeHostCallHandler struct {
	ops    map[string]HostCallOpMeta
	mu     sync.Mutex
	calls  []HostCallRequest
	ctxs   []HostCallContext
	handle func(ctx context.Context, req HostCallRequest) (json.RawMessage, error)
}

func (h *fakeHostCallHandler) Op(op string) (HostCallOpMeta, bool) {
	m, ok := h.ops[op]
	return m, ok
}

func (h *fakeHostCallHandler) Handle(ctx context.Context, call HostCallContext, req HostCallRequest) (json.RawMessage, error) {
	h.mu.Lock()
	h.calls = append(h.calls, req)
	h.ctxs = append(h.ctxs, call)
	h.mu.Unlock()
	if h.handle != nil {
		return h.handle(ctx, req)
	}
	return json.RawMessage(`{"echo":true}`), nil
}

func (h *fakeHostCallHandler) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

func newHostCallTestEnv(approved ...string) (*HostEnv, *HostCapabilityRegistry) {
	reg := NewHostCapabilityRegistry()
	return &HostEnv{
		PluginID:                 "hc-test",
		ApprovedHostCapabilities: approved,
		HostCalls:                reg,
		Logger:                   quietLogger(),
	}, reg
}

func hostCallRaw(t *testing.T, capability, op, requestID string, payload any) []byte {
	t.Helper()
	req := map[string]any{"capability": capability, "op": op}
	if requestID != "" {
		req["request_id"] = requestID
	}
	if payload != nil {
		req["payload"] = payload
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func requireHostCallCode(t *testing.T, resp HostCallResponse, code string) {
	t.Helper()
	if resp.OK || resp.Error != code {
		t.Fatalf("want error %s, got %+v", code, resp)
	}
	if resp.MessageKey == "" {
		t.Fatalf("error response must carry message_key: %+v", resp)
	}
}

// --- 放行规则 ---------------------------------------------------------------

func TestHostCallSuccessEchoesRequestIDAndPassesPayload(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"read": {ReadOnly: true}, "write": {}}}
	reg.Register("test:cap@1", h)

	resp := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "write", "rid-123", map[string]int{"n": 1}))
	if !resp.OK || resp.RequestID != "rid-123" || string(resp.Data) != `{"echo":true}` {
		t.Fatalf("resp = %+v", resp)
	}
	if h.callCount() != 1 || h.calls[0].RequestID != "rid-123" || string(h.calls[0].Payload) != `{"n":1}` ||
		h.ctxs[0].PluginID != "hc-test" || h.ctxs[0].SyncHook {
		t.Fatalf("handler saw %+v / %+v", h.calls, h.ctxs)
	}
	// 只读 op 不要求 request_id。
	if r := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "read", "", nil)); !r.OK {
		t.Fatalf("read without request_id: %+v", r)
	}
}

func TestHostCallDeniedWhenNotApproved(t *testing.T) {
	env, reg := newHostCallTestEnv("test:other@1")
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"read": {ReadOnly: true}}}
	reg.Register("test:cap@1", h)

	resp := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "read", "", nil))
	requireHostCallCode(t, resp, HostCallCodeCapabilityDenied)
	if !strings.Contains(resp.Message, ErrHostCapabilityDenied.Error()) {
		t.Fatalf("message must carry ErrHostCapabilityDenied text: %q", resp.Message)
	}
	if err := resp.Err(); !errors.Is(err, ErrHostCapabilityDenied) {
		t.Fatalf("Err() must satisfy errors.Is(ErrHostCapabilityDenied): %v", err)
	}
	if h.callCount() != 0 {
		t.Fatal("handler must not run for an unapproved capability")
	}
	// 同步钩子阶段同样先判定批准（未批准优先于其它错误）。
	requireHostCallCode(t,
		env.handleHostCall(WithSyncHookContext(context.Background()), hostCallRaw(t, HostCapJobs, "enqueue", "r", nil)),
		HostCallCodeCapabilityDenied)
}

func TestHostCallPlaceholderCapabilitiesUnavailable(t *testing.T) {
	caps := []string{HostCapWorkspace, HostCapCollections, HostCapJobs, HostCapBroker}
	env := &HostEnv{PluginID: "p", ApprovedHostCapabilities: caps, HostCalls: NewHostCapabilityRegistry(), Logger: quietLogger()}
	for _, c := range caps {
		resp := env.handleHostCall(context.Background(), hostCallRaw(t, c, "anything", "r1", nil))
		requireHostCallCode(t, resp, HostCallCodeCapabilityUnavailable)
	}
}

func TestHostCallDefaultRegistryUsedWhenEnvHasNone(t *testing.T) {
	// 默认注册表在 M0 不含任何占位能力的处理器：已批准能力返回 CAPABILITY_UNAVAILABLE。
	for _, c := range []string{HostCapWorkspace, HostCapCollections, HostCapJobs, HostCapBroker} {
		if _, ok := DefaultHostCapabilityRegistry().Lookup(c); ok {
			t.Skipf("%s already has a handler (M1)", c)
		}
	}
	env := &HostEnv{PluginID: "p", ApprovedHostCapabilities: []string{HostCapWorkspace}, Logger: quietLogger()}
	requireHostCallCode(t, env.handleHostCall(context.Background(), hostCallRaw(t, HostCapWorkspace, "tasks.list", "", nil)),
		HostCallCodeCapabilityUnavailable)
}

func TestHostCallInvalidRequests(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	reg.Register("test:cap@1", &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"read": {ReadOnly: true}, "write": {}}})
	ctx := context.Background()

	requireHostCallCode(t, env.handleHostCall(ctx, []byte(`not json`)), HostCallCodeInvalidRequest)
	requireHostCallCode(t, env.handleHostCall(ctx, []byte(`{"op":"read"}`)), HostCallCodeInvalidRequest)
	requireHostCallCode(t, env.handleHostCall(ctx, []byte(`{"capability":"test:cap@1"}`)), HostCallCodeInvalidRequest)
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, "test:cap@1", "read", strings.Repeat("x", 129), nil)), HostCallCodeInvalidRequest)
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, "test:cap@1", "read", "bad\nid", nil)), HostCallCodeInvalidRequest)
	// 写 op 必须带 request_id。
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, "test:cap@1", "write", "", nil)), HostCallCodeInvalidRequest)
	// 未知 op。
	requireHostCallCode(t, env.handleHostCall(ctx, hostCallRaw(t, "test:cap@1", "nope", "r", nil)), HostCallCodeOpUnknown)
	// 超大请求体。
	big := make([]byte, maxHostRequestBodyBytes+1)
	requireHostCallCode(t, env.handleHostCall(ctx, big), HostCallCodeInvalidRequest)
}

// --- EX-32 同步钩子限制 -----------------------------------------------------

func TestHostCallSyncHookAllowsReadOnlyOps(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"read": {ReadOnly: true}}}
	reg.Register("test:cap@1", h)

	resp := env.handleHostCall(WithSyncHookContext(context.Background()), hostCallRaw(t, "test:cap@1", "read", "", nil))
	if !resp.OK {
		t.Fatalf("read-only op must be allowed in a sync hook: %+v", resp)
	}
	if !h.ctxs[0].SyncHook {
		t.Fatal("handler must be told it runs inside a sync hook")
	}
}

func TestHostCallSyncHookRejectsWriteOps(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"read": {ReadOnly: true}, "write": {}}}
	reg.Register("test:cap@1", h)
	syncCtx := WithSyncHookContext(context.Background())

	requireHostCallCode(t, env.handleHostCall(syncCtx, hostCallRaw(t, "test:cap@1", "write", "r1", nil)), HostCallCodeSyncHookForbidden)
	if h.callCount() != 0 {
		t.Fatal("write op must not reach the handler inside a sync hook")
	}
	// 同一个写 op 在非同步上下文放行（对照）。
	if r := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "write", "r1", nil)); !r.OK {
		t.Fatalf("write op outside a sync hook: %+v", r)
	}
}

func TestHostCallSyncHookRejectsJobsAndBrokerEvenReadOnly(t *testing.T) {
	env, reg := newHostCallTestEnv(HostCapJobs, HostCapBroker, HostCapWorkspace)
	jobs := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"status": {ReadOnly: true}}}
	broker := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"list": {ReadOnly: true}}}
	ws := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"tasks.list": {ReadOnly: true}}}
	reg.Register(HostCapJobs, jobs)
	reg.Register(HostCapBroker, broker)
	reg.Register(HostCapWorkspace, ws)
	syncCtx := WithSyncHookContext(context.Background())

	requireHostCallCode(t, env.handleHostCall(syncCtx, hostCallRaw(t, HostCapJobs, "status", "", nil)), HostCallCodeSyncHookForbidden)
	requireHostCallCode(t, env.handleHostCall(syncCtx, hostCallRaw(t, HostCapBroker, "list", "", nil)), HostCallCodeSyncHookForbidden)
	if jobs.callCount()+broker.callCount() != 0 {
		t.Fatal("jobs / broker handlers must never run inside a sync hook")
	}
	// 非同步上下文放行；workspace 只读在同步钩子内放行。
	if r := env.handleHostCall(context.Background(), hostCallRaw(t, HostCapJobs, "status", "", nil)); !r.OK {
		t.Fatalf("jobs outside sync hook: %+v", r)
	}
	if r := env.handleHostCall(syncCtx, hostCallRaw(t, HostCapWorkspace, "tasks.list", "", nil)); !r.OK {
		t.Fatalf("workspace read in sync hook: %+v", r)
	}
}

func TestHostCallSyncHookJobsBrokerForbiddenWithoutHandler(t *testing.T) {
	// M0：jobs / broker 尚无处理器，同步钩子内也必须是 SYNC_HOOK_FORBIDDEN 而不是 UNAVAILABLE。
	env := &HostEnv{PluginID: "p", ApprovedHostCapabilities: []string{HostCapJobs, HostCapBroker}, HostCalls: NewHostCapabilityRegistry(), Logger: quietLogger()}
	syncCtx := WithSyncHookContext(context.Background())
	requireHostCallCode(t, env.handleHostCall(syncCtx, hostCallRaw(t, HostCapJobs, "enqueue", "r", nil)), HostCallCodeSyncHookForbidden)
	requireHostCallCode(t, env.handleHostCall(syncCtx, hostCallRaw(t, HostCapBroker, "call", "r", nil)), HostCallCodeSyncHookForbidden)
}

// --- 处理器错误 / 响应上限 ---------------------------------------------------

func TestHostCallHandlerErrorsAndPanicsAreContained(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"typed": {ReadOnly: true}, "plain": {ReadOnly: true}, "panic": {ReadOnly: true}, "badjson": {ReadOnly: true}}}
	h.handle = func(_ context.Context, req HostCallRequest) (json.RawMessage, error) {
		switch req.Op {
		case "typed":
			return nil, &HostCallError{Code: "QUOTA_EXCEEDED", MessageKey: "plugin.quota"}
		case "panic":
			panic("boom")
		case "badjson":
			return json.RawMessage(`{not json`), nil
		}
		return nil, errors.New("secret internal detail")
	}
	reg.Register("test:cap@1", h)
	ctx := context.Background()

	r := env.handleHostCall(ctx, hostCallRaw(t, "test:cap@1", "typed", "", nil))
	if r.OK || r.Error != "QUOTA_EXCEEDED" || r.MessageKey != "plugin.quota" {
		t.Fatalf("typed error must pass through: %+v", r)
	}
	for _, op := range []string{"plain", "panic", "badjson"} {
		r = env.handleHostCall(ctx, hostCallRaw(t, "test:cap@1", op, "", nil))
		requireHostCallCode(t, r, HostCallCodeInternal)
		if strings.Contains(r.Message, "secret") || strings.Contains(r.Message, "boom") {
			t.Fatalf("internal detail leaked: %+v", r)
		}
	}
}

func TestHostCallResponseCap(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	size := 0
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"big": {ReadOnly: true}}}
	h.handle = func(context.Context, HostCallRequest) (json.RawMessage, error) {
		return json.RawMessage(`"` + strings.Repeat("a", size) + `"`), nil
	}
	reg.Register("test:cap@1", h)

	size = 1 << 20
	if r := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "big", "", nil)); !r.OK {
		t.Fatalf("1 MiB response must pass: %+v", r)
	}
	size = maxHostCallResponseBytes
	r := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "big", "", nil))
	requireHostCallCode(t, r, HostCallCodeResponseTooLarge)
	if len(r.Data) != 0 {
		t.Fatal("oversized data must be dropped")
	}
}

func TestHostCapabilityRegistryRegister(t *testing.T) {
	reg := NewHostCapabilityRegistry()
	h := &fakeHostCallHandler{}
	reg.Register("b:cap@1", h)
	reg.Register("a:cap@1", h)
	if got := strings.Join(reg.Capabilities(), ","); got != "a:cap@1,b:cap@1" {
		t.Fatalf("capabilities = %s", got)
	}
	if _, ok := reg.Lookup("nope@1"); ok {
		t.Fatal("unexpected handler")
	}
	mustPanic := func(name string, fn func()) {
		defer func() {
			if recover() == nil {
				t.Fatalf("%s must panic", name)
			}
		}()
		fn()
	}
	mustPanic("duplicate", func() { reg.Register("a:cap@1", h) })
	mustPanic("empty capability", func() { reg.Register("", h) })
	mustPanic("nil handler", func() { reg.Register("c:cap@1", nil) })
}

// --- 并发在途上限 -----------------------------------------------------------

func TestDefaultInflightLimit(t *testing.T) {
	for in, want := range map[int]int{0: 1, 1: 1, 2: 1, 3: 1, 4: 2, 5: 2, 8: 4, 64: 32} {
		if got := DefaultInflightLimit(in); got != want {
			t.Fatalf("DefaultInflightLimit(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestInflightLimiter(t *testing.T) {
	l := NewInflightLimiter(2)
	r1, ok1 := l.TryAcquire()
	r2, ok2 := l.TryAcquire()
	if !ok1 || !ok2 || l.InUse() != 2 || l.Limit() != 2 {
		t.Fatalf("acquire: %v %v inuse=%d", ok1, ok2, l.InUse())
	}
	if _, ok := l.TryAcquire(); ok {
		t.Fatal("third acquire must fail")
	}
	r1()
	r1() // release 幂等
	if l.InUse() != 1 {
		t.Fatalf("after release inuse=%d", l.InUse())
	}
	if r3, ok := l.TryAcquire(); !ok {
		t.Fatal("slot must be reusable after release")
	} else {
		r3()
	}
	r2()
	if l.InUse() != 0 {
		t.Fatalf("inuse = %d", l.InUse())
	}
	if NewInflightLimiter(0).Limit() != 1 {
		t.Fatal("limit must be at least 1")
	}
	// nil 限流器视为不限制。
	var nl *InflightLimiter
	if rel, ok := nl.TryAcquire(); !ok {
		t.Fatal("nil limiter must allow")
	} else {
		rel()
	}
}

func TestInflightLimiterConcurrentNeverExceedsLimit(t *testing.T) {
	const limit = 3
	l := NewInflightLimiter(limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	cur, peak := 0, 0
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, ok := l.TryAcquire()
			if !ok {
				return
			}
			mu.Lock()
			cur++
			peak = max(peak, cur)
			mu.Unlock()
			time.Sleep(time.Millisecond)
			mu.Lock()
			cur--
			mu.Unlock()
			rel()
		}()
	}
	wg.Wait()
	if peak > limit || l.InUse() != 0 {
		t.Fatalf("peak=%d inuse=%d", peak, l.InUse())
	}
}

func TestHostCallRateLimitedWhenInflightFull(t *testing.T) {
	env, reg := newHostCallTestEnv("test:cap@1")
	env.Inflight = NewInflightLimiter(1)
	entered := make(chan struct{})
	release := make(chan struct{})
	h := &fakeHostCallHandler{ops: map[string]HostCallOpMeta{"slow": {ReadOnly: true}}}
	h.handle = func(context.Context, HostCallRequest) (json.RawMessage, error) {
		close(entered)
		<-release
		return nil, nil
	}
	reg.Register("test:cap@1", h)

	done := make(chan HostCallResponse, 1)
	go func() {
		done <- env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "slow", "", nil))
	}()
	<-entered
	requireHostCallCode(t, env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "slow", "", nil)), HostCallCodeRateLimited)
	close(release)
	if r := <-done; !r.OK {
		t.Fatalf("first call: %+v", r)
	}
	if env.Inflight.InUse() != 0 {
		t.Fatalf("inflight leaked: %d", env.Inflight.InUse())
	}
	// 额度归还后可再次调用（此时 handler 的 channel 已关闭会 panic，改用新处理器）。
	h.handle = nil
	h.ops["slow"] = HostCallOpMeta{ReadOnly: true}
	if r := env.handleHostCall(context.Background(), hostCallRaw(t, "test:cap@1", "slow", "", nil)); !r.OK {
		t.Fatalf("after release: %+v", r)
	}
}

// --- 端到端：真实 wasm 插件经 SDK 调用 host_call ------------------------------

const hostCallTestPluginSource = `package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func main() {}

//go:wasmexport handle_http
func handleHTTP() int32 {
	var req plugingo.HTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 400})
	}
	raw, _ := base64.StdEncoding.DecodeString(req.BodyB64)
	var in struct {
		Capability string          ` + "`json:\"capability\"`" + `
		Op         string          ` + "`json:\"op\"`" + `
		Payload    json.RawMessage ` + "`json:\"payload\"`" + `
	}
	_ = json.Unmarshal(raw, &in)
	var data json.RawMessage
	err := plugingo.HostCall(in.Capability, in.Op, in.Payload, &data)
	out := map[string]any{"data": data}
	if err != nil {
		var hce *plugingo.HostCallError
		if errors.As(err, &hce) {
			out["code"] = hce.Code
			out["message_key"] = hce.MessageKey
		} else {
			out["other_error"] = err.Error()
		}
	}
	body, _ := json.Marshal(out)
	return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 200, BodyB64: base64.StdEncoding.EncodeToString(body)})
}
`

var (
	hostCallWasmOnce  sync.Once
	hostCallWasmBytes []byte
)

func loadHostCallRuntime(t *testing.T, approved []string) *PluginRuntime {
	t.Helper()
	hostCallWasmOnce.Do(func() { hostCallWasmBytes = buildTestWasm(t, hostCallTestPluginSource) })
	if hostCallWasmBytes == nil {
		t.Fatal("host_call fixture wasm unavailable")
	}
	sum := sha256.Sum256(hostCallWasmBytes)
	manifest := ManifestV2{
		ID:      "hc-e2e",
		Name:    "hc e2e",
		Version: "1.0.0",
		Wasm:    WasmConfig{MemoryMaxMB: 32, CallTimeoutMS: 2000, MaxInstances: 4},
		Routes:  []RouteSpec{{Path: "/p/api", Kind: "http", Auth: "public"}},
	}
	rt, err := NewPluginRuntime(context.Background(), PluginSpec{
		PluginID:                 "hc-e2e",
		Version:                  "1.0.0",
		Digest:                   hex.EncodeToString(sum[:]),
		Enabled:                  true,
		PackageBytes:             buildTestURPlug(t, manifest, hostCallWasmBytes, nil),
		ApprovedHostCapabilities: approved,
	}, quietLogger(), nil)
	if err != nil {
		t.Fatalf("NewPluginRuntime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	return rt
}

type hostCallE2EResult struct {
	Data       json.RawMessage `json:"data"`
	Code       string          `json:"code"`
	MessageKey string          `json:"message_key"`
	OtherError string          `json:"other_error"`
}

func callHostCallFixture(t *testing.T, ctx context.Context, rt *PluginRuntime, capability, op string, payload any) hostCallE2EResult {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"capability": capability, "op": op, "payload": payload})
	reqJSON, _ := json.Marshal(plugingo.HTTPRequest{Method: "POST", Path: "/p/api", BodyB64: base64.StdEncoding.EncodeToString(body)})
	out, err := rt.Call(ctx, "handle_http", reqJSON, 5*time.Second)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var httpResp plugingo.HTTPResponse
	if err := json.Unmarshal(out, &httpResp); err != nil {
		t.Fatalf("decode http response: %v (%s)", err, out)
	}
	raw, _ := base64.StdEncoding.DecodeString(httpResp.BodyB64)
	var res hostCallE2EResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode result: %v (%s)", err, raw)
	}
	return res
}

var registerE2EHandlerOnce sync.Once

func TestHostCallEndToEndThroughWasm(t *testing.T) {
	const capName = "test:e2e@1"
	registerE2EHandlerOnce.Do(func() {
		RegisterHostCapability(capName, &fakeHostCallHandler{
			ops: map[string]HostCallOpMeta{"read": {ReadOnly: true}, "write": {}},
			handle: func(_ context.Context, req HostCallRequest) (json.RawMessage, error) {
				return json.RawMessage(fmt.Sprintf(`{"op":%q,"rid":%q,"payload":%s}`, req.Op, req.RequestID, string(req.Payload))), nil
			},
		})
	})
	rt := loadHostCallRuntime(t, []string{capName, HostCapWorkspace, HostCapJobs})
	ctx := context.Background()
	syncCtx := WithSyncHookContext(ctx)

	// 成功：SDK 自动生成 32 位十六进制 request_id，payload 原样透传。
	res := callHostCallFixture(t, ctx, rt, capName, "write", map[string]int{"n": 5})
	if res.Code != "" || res.OtherError != "" {
		t.Fatalf("unexpected error: %+v", res)
	}
	var data struct {
		Op      string `json:"op"`
		RID     string `json:"rid"`
		Payload struct {
			N int `json:"n"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(res.Data, &data); err != nil || data.Op != "write" || len(data.RID) != 32 || data.Payload.N != 5 {
		t.Fatalf("data = %s (%v)", res.Data, err)
	}

	// 未批准能力。
	res = callHostCallFixture(t, ctx, rt, "core:collections@1", "x", nil)
	if res.Code != HostCallCodeCapabilityDenied || res.MessageKey == "" {
		t.Fatalf("denied: %+v", res)
	}
	// 已批准的占位能力。
	res = callHostCallFixture(t, ctx, rt, HostCapWorkspace, "tasks.list", nil)
	if res.Code != HostCallCodeCapabilityUnavailable {
		t.Fatalf("unavailable: %+v", res)
	}
	// 同步钩子：写 op 与 jobs 被拒，只读放行。
	if res = callHostCallFixture(t, syncCtx, rt, capName, "write", nil); res.Code != HostCallCodeSyncHookForbidden {
		t.Fatalf("sync write: %+v", res)
	}
	if res = callHostCallFixture(t, syncCtx, rt, HostCapJobs, "enqueue", nil); res.Code != HostCallCodeSyncHookForbidden {
		t.Fatalf("sync jobs: %+v", res)
	}
	if res = callHostCallFixture(t, syncCtx, rt, capName, "read", nil); res.Code != "" || res.OtherError != "" {
		t.Fatalf("sync read: %+v", res)
	}
	// 失败的 host_call 不得被计入插件健康度。
	if st := rt.Status(); st.Status != StatusRunning || st.ConsecutiveFailures != 0 {
		t.Fatalf("status = %+v", st)
	}
}

// --- 可选导出探测 -----------------------------------------------------------

func TestOptionalExportMissingReturnsExportMissing(t *testing.T) {
	rt := loadHostCallRuntime(t, nil)
	ctx := context.Background()

	if ok, err := rt.HasExport(ctx, "handle_http"); err != nil || !ok {
		t.Fatalf("handle_http probe = %v, %v", ok, err)
	}
	for _, export := range OptionalExports() {
		ok, err := rt.HasExport(ctx, export)
		if err != nil || ok {
			t.Fatalf("%s probe = %v, %v (fixture does not export it)", export, ok, err)
		}
		out, err := rt.CallOptionalExport(ctx, export, []byte(`{}`), time.Second)
		var hce *HostCallError
		if !errors.As(err, &hce) || hce.Code != HostCallCodeExportMissing || hce.MessageKey == "" || out != nil {
			t.Fatalf("%s: out=%q err=%v", export, out, err)
		}
		if !errors.Is(err, ErrExportMissing) {
			t.Fatalf("%s: errors.Is(ErrExportMissing) = false", export)
		}
	}
	// 缺少导出不得触发退避 / 失败统计。
	if st := rt.Status(); st.Status != StatusRunning || st.ConsecutiveFailures != 0 || rt.IsInBackoff() {
		t.Fatalf("status = %+v", st)
	}
	// 存在的导出正常返回，其它错误原样透传。
	reqJSON, _ := json.Marshal(plugingo.HTTPRequest{Method: "POST", Path: "/p/api", BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"capability":"x@1","op":"y"}`))})
	if out, err := rt.CallOptionalExport(ctx, "handle_http", reqJSON, 5*time.Second); err != nil || len(out) == 0 {
		t.Fatalf("existing export: %q %v", out, err)
	}
	if err := AsExportMissing("on_job", context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("other errors must pass through: %v", err)
	}
	if AsExportMissing("on_job", nil) != nil {
		t.Fatal("nil must stay nil")
	}
}

func TestRuntimeInflightLimitDefaultsToHalfOfMaxInstances(t *testing.T) {
	rt := loadHostCallRuntime(t, nil) // max_instances = 4
	if got := rt.Inflight().Limit(); got != 2 {
		t.Fatalf("inflight limit = %d, want 2", got)
	}
}

func TestMailSMTPSendForbiddenInSyncHook(t *testing.T) {
	env := &HostEnv{PluginID: "p", ApprovedHostCapabilities: []string{"net:imap_smtp@1"}, Logger: quietLogger()}
	resp := env.handleMailSMTPSend(WithSyncHookContext(context.Background()), []byte(`{"host":"smtp.example.com","username":"u","to":["a@example.com"]}`))
	if resp.Error == "" || !strings.Contains(resp.Error, "SYNC_HOOK_FORBIDDEN") {
		t.Fatalf("expected SYNC_HOOK_FORBIDDEN, got %q", resp.Error)
	}
}
