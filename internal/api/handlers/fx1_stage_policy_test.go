package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/api/middleware"
	"github.com/bushixiucai/urmail/internal/platform/breaker"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
	"github.com/bushixiucai/urmail/internal/webmail"
)

// --- B2: the core learns the fail-closed stages out-of-band ------------------

type fakeStagePolicySource struct {
	stages []string
	err    error
	calls  atomic.Int32
}

func (f *fakeStagePolicySource) FailClosedStages(context.Context) ([]string, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	return append([]string{}, f.stages...), nil
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func composeRun(h *MailboxNativeHandler) (bool, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/mailbox/send", nil)
	out := webmail.Outgoing{From: "alice@example.com", To: []string{"bob@example.com"}, Subject: "Hi"}
	session := webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"}
	return h.evaluateComposeBeforeSend(c, session, &out), rec
}

func unreachableComposeInvoker(clk *hostGuardClock, calls *atomic.Int32) *HTTPPluginHookInvoker {
	return &HTTPPluginHookInvoker{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("connection refused")
		})},
	}
}

func TestComposeColdStartFailClosedFromStagePolicySource(t *testing.T) {
	var calls atomic.Int32
	inv := unreachableComposeInvoker(newHostGuardClock(), &calls)
	src := &fakeStagePolicySource{stages: []string{composeBeforeSendStage}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartStagePolicyRefresh(ctx, inv, src)
	waitFor(t, "initial stage policy load", func() bool { return inv.FailClosed(composeBeforeSendStage) })

	// Cold start: no hook call ever succeeded and the host is unreachable, yet
	// the send is refused because the DB says this stage is fail-closed.
	ok, rec := composeRun(&MailboxNativeHandler{HookInvoker: inv})
	if ok || rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "COMPOSE_HOOK_REJECTED") {
		t.Fatalf("cold start with a fail-closed stage must refuse the send with 503, ok=%v code=%d body=%s", ok, rec.Code, rec.Body.String())
	}
}

func TestComposeColdStartWithoutFailClosedStagePasses(t *testing.T) {
	var calls atomic.Int32
	inv := unreachableComposeInvoker(newHostGuardClock(), &calls)
	src := &fakeStagePolicySource{stages: []string{"smtp.inbound@1"}} // not the compose stage
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartStagePolicyRefresh(ctx, inv, src)
	waitFor(t, "stage policy load", func() bool { return src.calls.Load() > 0 })
	time.Sleep(20 * time.Millisecond)

	if ok, rec := composeRun(&MailboxNativeHandler{HookInvoker: inv}); !ok {
		t.Fatalf("a stage that is not fail-closed must fail open, code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestComposeNoPolicySourceDefaultsToFailOpen(t *testing.T) {
	var calls atomic.Int32
	inv := unreachableComposeInvoker(newHostGuardClock(), &calls)
	src := &fakeStagePolicySource{err: errors.New("db down")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartStagePolicyRefresh(ctx, inv, src)
	waitFor(t, "first refresh attempt", func() bool { return src.calls.Load() > 0 })
	if ok, _ := composeRun(&MailboxNativeHandler{HookInvoker: inv}); !ok {
		t.Fatal("with no snapshot ever loaded the stage defaults to fail-open")
	}
}

func TestStagePolicyKeepsLastSnapshotWhenSourceFails(t *testing.T) {
	var calls atomic.Int32
	clk := newHostGuardClock()
	inv := unreachableComposeInvoker(clk, &calls)
	policy := inv.hostGuard().Policy
	policy.Replace([]string{composeBeforeSendStage})
	// A later refresh failure must not clear it, and time must not expire it.
	err := breaker.RefreshStagePolicy(context.Background(), policy, (&fakeStagePolicySource{err: errors.New("db down")}).FailClosedStages)
	if err == nil {
		t.Fatal("expected the refresh error to be reported")
	}
	clk.Advance(48 * time.Hour)
	if !inv.FailClosed(composeBeforeSendStage) {
		t.Fatal("the last good snapshot must survive source failures and time")
	}
}

// --- H3: 4xx neither trips nor heals; breakers are per stage ------------------

func TestComposeFourxxDoesNotOpenTheBreaker(t *testing.T) {
	clk := newHostGuardClock()
	var calls atomic.Int32
	inv := &HTTPPluginHookInvoker{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			return jsonHTTPResponse(http.StatusUnauthorized, map[string]string{"error": "unauthorized"}), nil
		})},
	}
	h := &MailboxNativeHandler{HookInvoker: inv}
	for i := 0; i < 12; i++ {
		if ok, _ := composeRun(h); !ok {
			t.Fatal("a 4xx from the host fails open for an unlearned stage")
		}
	}
	if got := calls.Load(); got != 12 {
		t.Fatalf("4xx responses must never open the breaker, host calls=%d/12", got)
	}
}

func TestAuthPolicyFourxxDoesNotOpenTheBreaker(t *testing.T) {
	clk := newHostGuardClock()
	var calls atomic.Int32
	h := &AuthPolicyHookHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			return jsonHTTPResponse(http.StatusBadRequest, map[string]string{"error": "bad"}), nil
		})},
	}
	for i := 0; i < 12; i++ {
		if v := h.EvaluateBeforeLogin(context.Background(), authLoginInput()); v.Action != "allow" {
			t.Fatalf("auth stays fail-open, got %+v", v)
		}
	}
	if got := calls.Load(); got != 12 {
		t.Fatalf("4xx responses must never open the breaker, host calls=%d/12", got)
	}
}

func TestComposeAndAuthBreakersAreIndependentStages(t *testing.T) {
	clk := newHostGuardClock()
	guard := clk.guard()
	var composeCalls, authCalls atomic.Int32
	transport := proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "mail.compose.before_send") {
			composeCalls.Add(1)
			return nil, errors.New("refused")
		}
		authCalls.Add(1)
		return jsonHTTPResponse(http.StatusOK, map[string]any{"action": "allow"}), nil
	})
	inv := &HTTPPluginHookInvoker{PluginHostBaseURL: "http://plugin-host.invalid", Guard: guard, HTTPClient: &http.Client{Transport: transport}}
	auth := &AuthPolicyHookHandler{PluginHostBaseURL: "http://plugin-host.invalid", Guard: guard, HTTPClient: &http.Client{Transport: transport}}

	for i := 0; i < 8; i++ {
		_, _ = composeRun(&MailboxNativeHandler{HookInvoker: inv})
	}
	if got := composeCalls.Load(); got != 5 {
		t.Fatalf("compose breaker must open after 5 failures, calls=%d", got)
	}
	// With one shared breaker this call would be rejected without reaching the host.
	_ = auth.EvaluateBeforeLogin(context.Background(), authLoginInput())
	if authCalls.Load() != 1 {
		t.Fatalf("an open compose breaker must not block the auth stage, auth calls=%d", authCalls.Load())
	}
}

func TestBridgeRPCFourxxDoesNotOpenTheBreaker(t *testing.T) {
	clk := newHostGuardClock()
	var calls atomic.Int32
	h := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		PluginResolver: &stubPluginResolver{
			plugins:         map[string]plugin.PluginRecord{"p": {ID: "p", Enabled: true, Status: plugin.StatusRunning}},
			domainAllowed:   map[string]map[int64]bool{"p": {10: true}},
			mailboxDomainID: 10,
			mailboxDomain:   "example.com",
		},
		RPCBreakers: breaker.NewGroup(breaker.Config{Now: clk.Now}, 0),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		})},
	}
	r := setupBridgeRouter(h)
	for i := 0; i < 12; i++ {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/p/rpc/ping", nil)
		r.ServeHTTP(httptest.NewRecorder(), req)
	}
	if got := calls.Load(); got != 12 {
		t.Fatalf("4xx responses must never open the RPC breaker, host calls=%d/12", got)
	}
}

func TestRenderMetaFourxxDoesNotOpenTheBreaker(t *testing.T) {
	gin.SetMode(gin.TestMode)
	clk := newHostGuardClock()
	var calls atomic.Int32
	bridge := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		Guard:             clk.guard(),
		HTTPClient: &http.Client{Transport: proxyRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
		})},
	}
	r := gin.New()
	r.GET("/render-meta", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"})
		bridge.HandleRenderMeta(c)
	})
	for i := 0; i < 12; i++ {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/render-meta", nil))
	}
	if got := calls.Load(); got != 12 {
		t.Fatalf("4xx responses must never open the render_meta breaker, host calls=%d/12", got)
	}
}

// --- H1: callers present the right secret --------------------------------------

func TestBridgeHookSecretAndControlSecretAreSeparate(t *testing.T) {
	h := &MailboxPluginBridgeHandler{InternalSecret: "control", HookSecret: "hook"}
	if got := h.hookSecret(); got != "hook" {
		t.Fatalf("render_meta must present the HOOK secret, got %q", got)
	}
	if h.InternalSecret != "control" {
		t.Fatal("RPC calls present InternalSecret (the CONTROL secret)")
	}

	// A bridge wired the legacy way (InternalSecret only) keeps working.
	legacy := &MailboxPluginBridgeHandler{InternalSecret: "only"}
	if got := legacy.hookSecret(); got != "only" {
		t.Fatalf("legacy single-secret bridge must fall back to InternalSecret, got %q", got)
	}
}

func TestBridgeRPCAndRenderMetaSendDifferentSecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var rpcSecret, hookSecret atomic.Value
	transport := proxyRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/_internal/call/") {
			rpcSecret.Store(r.Header.Get("X-Internal-Secret"))
			return jsonHTTPResponse(http.StatusOK, plugingo.HTTPResponse{Status: http.StatusOK}), nil
		}
		hookSecret.Store(r.Header.Get("X-Internal-Secret"))
		return jsonHTTPResponse(http.StatusOK, map[string]any{"action": "allow"}), nil
	})
	h := &MailboxPluginBridgeHandler{
		PluginHostBaseURL: "http://plugin-host.invalid",
		InternalSecret:    "control-secret",
		HookSecret:        "hook-secret",
		PluginResolver: &stubPluginResolver{
			plugins:         map[string]plugin.PluginRecord{"p": {ID: "p", Enabled: true, Status: plugin.StatusRunning}},
			domainAllowed:   map[string]map[int64]bool{"p": {10: true}},
			mailboxDomainID: 10,
			mailboxDomain:   "example.com",
		},
		HTTPClient: &http.Client{Transport: transport},
	}
	r := setupBridgeRouter(h)
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/mailbox/plugins/p/rpc/ping", nil))
	if got, _ := rpcSecret.Load().(string); got != "control-secret" {
		t.Fatalf("plugin RPC must present the CONTROL secret, got %q", got)
	}

	rm := gin.New()
	rm.GET("/render-meta", func(c *gin.Context) {
		c.Set(middleware.ContextMailboxSession, webmail.Session{TenantID: 1, MailboxID: 10, Address: "alice@example.com"})
		h.HandleRenderMeta(c)
	})
	rm.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/render-meta", nil))
	if got, _ := hookSecret.Load().(string); got != "hook-secret" {
		t.Fatalf("render_meta must present the HOOK secret, got %q", got)
	}
}

// --- B2: PGStagePolicySource reads the shared approval SQL ---------------------

func TestPGStagePolicySourceReadsApprovedFailClosedStages(t *testing.T) {
	ensureRetiredRoundcubeRole(t)
	platform, _ := testdb.OpenMigrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	src := &PGStagePolicySource{Pool: platform}
	if got, err := src.FailClosedStages(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty database: stages=%v err=%v, want an empty non-nil list", got, err)
	}

	insert := func(id, stage, failPolicy string, critical, approved bool) {
		t.Helper()
		approvedJSON := `[]`
		if approved {
			approvedJSON = `[{"stage":"` + stage + `","security_critical":` + boolStr(critical) + `,"fail_policy":"` + failPolicy + `"}]`
		}
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO integration.plugins (id, version, image_digest, manifest, enabled, active_version, approved_hooks)
			  VALUES ($1,'1.0.0','d','{}'::jsonb,true,'1.0.0',$2::jsonb)`, []any{id, approvedJSON}},
			{`INSERT INTO integration.plugin_packages (plugin_id, version, digest, package_bytes, signature, publisher, manifest)
			  VALUES ($1,'1.0.0','d','\x00','s','p','{}'::jsonb)`, []any{id}},
			{`INSERT INTO integration.plugin_hooks (plugin_id, stage, fail_policy, security_critical, enabled)
			  VALUES ($1,$2,$3,$4,true)`, []any{id, stage, failPolicy, critical}},
		} {
			if _, err := platform.Exec(ctx, q.sql, q.args...); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
		}
	}
	insert("p-protect", "smtp.inbound@1", "fail-closed", true, true)
	insert("p-unapproved", "smtp.submission@1", "fail-closed", true, false)
	insert("p-open", "message.before_store@1", "fail-open", true, true)
	insert("p-noncritical", "auth.before_login@1", "fail-closed", false, true)

	got, err := src.FailClosedStages(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "smtp.inbound@1" {
		t.Fatalf("stages = %v, want only the approved security_critical fail-closed stage", got)
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// ensureRetiredRoundcubeRole keeps the inert retired role alive for the whole
// test so migration 0179 (which still names it) applies on a fresh cluster.
func ensureRetiredRoundcubeRole(t *testing.T) {
	t.Helper()
	cfg, err := pgx.ParseConfig(testdb.RequireDatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = "postgres"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect maintenance db: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(ctx, `
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_roundcube') THEN
  CREATE ROLE urmail_roundcube NOLOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
 END IF;
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'urmail_migrate')
    AND NOT pg_has_role('urmail_migrate', 'urmail_roundcube', 'MEMBER') THEN
  GRANT urmail_roundcube TO urmail_migrate;
 END IF;
END $$`); err != nil {
		t.Fatal(err)
	}
	// An owned object in the maintenance database keeps migration 0075's DROP ROLE
	// from succeeding while this test runs.
	if _, err := conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS fx1_handlers_roundcube_hold AUTHORIZATION urmail_roundcube`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer ccancel()
		_, _ = conn.Exec(cctx, `DROP SCHEMA IF EXISTS fx1_handlers_roundcube_hold CASCADE`)
	})
}
