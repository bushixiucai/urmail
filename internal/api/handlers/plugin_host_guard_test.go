package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// hostGuardClock is a controllable clock shared by the breaker and policy cache.
type hostGuardClock struct {
	mu  sync.Mutex
	now time.Time
}

func newHostGuardClock() *hostGuardClock {
	return &hostGuardClock{now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
}

func (c *hostGuardClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *hostGuardClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *hostGuardClock) guard() *breaker.HostGuard {
	return breaker.NewHostGuard(breaker.Config{Now: c.Now})
}

func jsonHTTPResponse(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewReader(raw)),
		Header:     make(http.Header),
	}
}

type stubSuperAdmins map[string]bool

func (s stubSuperAdmins) IsSuperAdminMailbox(_ context.Context, address string) bool {
	return s[strings.ToLower(strings.TrimSpace(address))]
}

func authLoginInput() AuthBeforeLoginInput {
	return AuthBeforeLoginInput{Login: "alice@example.com", Service: "imap", Protocol: "imap"}
}

func TestAuthPolicyBreakerOpensAndRecovers(t *testing.T) {
	clk := newHostGuardClock()
	var calls atomic.Int32
	var failing atomic.Bool
	failing.Store(true)

	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			if failing.Load() {
				return nil, errors.New("connection refused")
			}
			return jsonHTTPResponse(http.StatusOK, plugingo.HookPipelineResponse{Action: "deny", Reason: "no"}), nil
		})},
	}

	for i := 0; i < 5; i++ {
		if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "allow" {
			t.Fatalf("auth must fail open on host failure, got %+v", v)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("expected 5 host calls before the breaker opens, got %d", got)
	}
	// Open: answered immediately (fail-open) without touching the host.
	for i := 0; i < 3; i++ {
		if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "allow" {
			t.Fatalf("open breaker must fail open, got %+v", v)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("open breaker must not call the host, calls=%d", got)
	}

	// Half-open probe fails -> open again for another window.
	clk.Advance(31 * time.Second)
	_ = h.EvaluateBeforeLogin(context.Background(), authLoginInput())
	if got := calls.Load(); got != 6 {
		t.Fatalf("expected exactly one half-open probe, calls=%d", got)
	}
	_ = h.EvaluateBeforeLogin(context.Background(), authLoginInput())
	if got := calls.Load(); got != 6 {
		t.Fatalf("failed probe must reopen the breaker, calls=%d", got)
	}

	// Host recovers: probe succeeds and the real verdict applies again.
	failing.Store(false)
	clk.Advance(31 * time.Second)
	if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "deny" {
		t.Fatalf("recovered host verdict must apply, got %+v", v)
	}
	if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "deny" {
		t.Fatalf("breaker must be closed after a successful probe, got %+v", v)
	}
}

func TestAuthPolicyBreakerCountsNon2xxAndBadJSON(t *testing.T) {
	clk := newHostGuardClock()
	var calls atomic.Int32
	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			if n%2 == 0 {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("not-json")), Header: make(http.Header)}, nil
			}
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		})},
	}
	for i := 0; i < 8; i++ {
		if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "allow" {
			t.Fatalf("expected fail-open, got %+v", v)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("5 non-2xx/parse failures must open the breaker, host calls=%d", got)
	}
}

func TestAuthPolicyAntiLockoutForSuperAdminOnDovecotPath(t *testing.T) {
	var hostCalls atomic.Int32
	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "sec-auth",
		SuperAdmins:       stubSuperAdmins{"root@example.com": true},
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			hostCalls.Add(1)
			return jsonHTTPResponse(http.StatusOK, plugingo.HookPipelineResponse{Action: "deny", Reason: "blocked"}), nil
		})},
	}
	r := setupAuthPolicyRouter(h)
	post := func(login string) string {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/internal/auth-policy",
			strings.NewReader(`{"login":"`+login+`","service":"imap","protocol":"imap"}`))
		req.Header.Set("X-Urmail-Internal-Secret", "sec-auth")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Body.String()
	}

	if body := post("Root@Example.com"); !strings.Contains(body, `"status":0`) {
		t.Fatalf("super-admin mailbox must never be rejected by a plugin, got %s", body)
	}
	if hostCalls.Load() != 0 {
		t.Fatalf("super-admin login must not reach the plugin host")
	}
	if body := post("bob@example.com"); !strings.Contains(body, `"status":-1`) {
		t.Fatalf("ordinary mailbox must still be evaluated, got %s", body)
	}
	if hostCalls.Load() != 1 {
		t.Fatalf("ordinary login must reach the plugin host once, calls=%d", hostCalls.Load())
	}
}

func TestAuthPolicyLearnsFailClosedButStaysFailOpen(t *testing.T) {
	clk := newHostGuardClock()
	guard := clk.guard()
	var failing atomic.Bool
	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             guard,
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			if failing.Load() {
				return nil, errors.New("down")
			}
			return jsonHTTPResponse(http.StatusOK, map[string]any{"action": "allow", "fail_closed": true}), nil
		})},
	}
	if guard.FailClosed(authBeforeLoginStage) {
		t.Fatal("never-seen stage must default to fail-open")
	}
	_ = h.EvaluateBeforeLogin(context.Background(), authLoginInput())
	if !guard.FailClosed(authBeforeLoginStage) {
		t.Fatal("fail_closed flag from the host must be cached")
	}
	failing.Store(true)
	if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "allow" {
		t.Fatalf("auth stage must stay fail-open even when the host marks it fail-closed, got %+v", v)
	}
	// B2: the cached policy never expires. A TTL used to relax a stage back to
	// fail-open once nothing refreshed it, which is exactly the cold-start hole.
	clk.Advance(24 * time.Hour)
	if !guard.FailClosed(authBeforeLoginStage) {
		t.Fatal("a learned fail_closed value must never expire")
	}
}

func TestComposeHookFailureSemantics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	session := webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"}
	run := func(h *MailboxNativeHandler) (bool, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/send", nil)
		out := webmail.Outgoing{From: "alice@example.com", To: []string{"bob@example.com"}, Subject: "Hi"}
		return h.evaluateComposeBeforeSend(c, session, &out), rec
	}

	t.Run("never learned policy fails open and breaker opens", func(t *testing.T) {
		clk := newHostGuardClock()
		var calls atomic.Int32
		inv := &HTTPPluginHookInvoker{
			PluginHostBaseURL: "http://plugin-host.invalid",
			Guard:             clk.guard(),
			HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, errors.New("refused")
			})},
		}
		h := &MailboxNativeHandler{HookInvoker: inv}
		for i := 0; i < 8; i++ {
			if ok, _ := run(h); !ok {
				t.Fatal("compose must fail open when the stage was never learned fail-closed")
			}
		}
		if got := calls.Load(); got != 5 {
			t.Fatalf("breaker must stop host calls after 5 failures, calls=%d", got)
		}
	})

	t.Run("learned fail-closed refuses send with 503 even when the breaker is open", func(t *testing.T) {
		clk := newHostGuardClock()
		var calls atomic.Int32
		var down atomic.Bool
		inv := &HTTPPluginHookInvoker{
			PluginHostBaseURL: "http://plugin-host.invalid",
			Guard:             clk.guard(),
			HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				calls.Add(1)
				if down.Load() {
					return nil, errors.New("refused")
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"action": "allow", "fail_closed": true}), nil
			})},
		}
		h := &MailboxNativeHandler{HookInvoker: inv}
		if ok, _ := run(h); !ok {
			t.Fatal("healthy host allow must pass")
		}
		down.Store(true)
		for i := 0; i < 7; i++ {
			ok, rec := run(h)
			if ok || rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "COMPOSE_HOOK_REJECTED") {
				t.Fatalf("fail-closed stage must refuse the send with 503, ok=%v code=%d body=%s", ok, rec.Code, rec.Body.String())
			}
		}
		if got := calls.Load(); got != 1+5 {
			t.Fatalf("breaker must short-circuit later calls, host calls=%d", got)
		}
	})

	t.Run("fail_closed false relaxes a previously learned policy", func(t *testing.T) {
		clk := newHostGuardClock()
		guard := clk.guard()
		guard.Learn(composeBeforeSendStage, ptrBool(true))
		var down atomic.Bool
		inv := &HTTPPluginHookInvoker{
			PluginHostBaseURL: "http://plugin-host.invalid",
			Guard:             guard,
			HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
				if down.Load() {
					return nil, errors.New("refused")
				}
				return jsonHTTPResponse(http.StatusOK, map[string]any{"action": "allow", "fail_closed": false}), nil
			})},
		}
		h := &MailboxNativeHandler{HookInvoker: inv}
		if ok, _ := run(h); !ok {
			t.Fatal("allow expected")
		}
		down.Store(true)
		if ok, _ := run(h); !ok {
			t.Fatal("policy relaxed by the host must fail open again")
		}
	})
}

func ptrBool(v bool) *bool { return &v }

func TestBridgeRPCBreakerIsPerPlugin(t *testing.T) {
	clk := newHostGuardClock()
	var badCalls, goodCalls atomic.Int32
	okBody := plugingo.HTTPResponse{Status: http.StatusOK, BodyB64: base64.StdEncoding.EncodeToString([]byte(`{}`))}

	h := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		PluginResolver: &stubPluginResolver{
			plugins: map[string]plugin.PluginRecord{
				"bad":  {ID: "bad", Enabled: true, Status: plugin.StatusRunning},
				"good": {ID: "good", Enabled: true, Status: plugin.StatusRunning},
			},
			domainAllowed:   map[string]map[int64]bool{"bad": {10: true}, "good": {10: true}},
			mailboxDomainID: 10,
			mailboxDomain:   "example.com",
		},
		RPCBreakers: breaker.NewGroup(breaker.Config{Now: clk.Now}, 0),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/bad") {
				badCalls.Add(1)
				return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			}
			goodCalls.Add(1)
			return jsonHTTPResponse(http.StatusOK, okBody), nil
		})},
	}
	r := setupBridgeRouter(h)
	get := func(id string) int {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/"+id+"/rpc/ping", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	for i := 0; i < 8; i++ {
		if code := get("bad"); code != http.StatusServiceUnavailable {
			t.Fatalf("failing plugin must answer 503, got %d", code)
		}
	}
	if got := badCalls.Load(); got != 5 {
		t.Fatalf("breaker must open after 5 failures, host calls=%d", got)
	}
	// One plugin's open breaker does not affect another plugin.
	if code := get("good"); code != http.StatusOK {
		t.Fatalf("healthy plugin must be unaffected, got %d", code)
	}
	// After the open window one probe goes through again.
	clk.Advance(31 * time.Second)
	_ = get("bad")
	if got := badCalls.Load(); got != 6 {
		t.Fatalf("expected a single half-open probe, host calls=%d", got)
	}
	_ = get("bad")
	if got := badCalls.Load(); got != 6 {
		t.Fatalf("failed probe must reopen the breaker, host calls=%d", got)
	}
	if goodCalls.Load() != 1 {
		t.Fatalf("unexpected healthy plugin calls: %d", goodCalls.Load())
	}
}

func TestRenderMetaBreakerReturnsEmptyWithoutCallingHost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clk := newHostGuardClock()
	var calls atomic.Int32
	var down atomic.Bool
	down.Store(true)
	bridge := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			if down.Load() {
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			}
			return jsonHTTPResponse(http.StatusOK, map[string]any{
				"action": "allow",
				"badges": []RenderMetaBadge{{PluginID: "crm", Label: "VIP"}},
			}), nil
		})},
	}
	r := gin.New()
	r.GET("/render-meta", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"})
		bridge.HandleRenderMeta(c)
	})
	get := func() string {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/render-meta", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("render_meta must always answer 200, got %d", rec.Code)
		}
		return rec.Body.String()
	}

	for i := 0; i < 8; i++ {
		if body := get(); !strings.Contains(body, `"badges":[]`) || !strings.Contains(body, `"banners":[]`) {
			t.Fatalf("expected empty decoration, got %s", body)
		}
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("breaker must stop host calls after 5 failures, calls=%d", got)
	}

	down.Store(false)
	clk.Advance(31 * time.Second)
	if body := get(); !strings.Contains(body, "VIP") {
		t.Fatalf("recovered host must serve badges again, got %s", body)
	}
}
