package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
	"github.com/urApps-app/urmail/sdk/plugin-go/remotesig"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bushixiucai/urmail/internal/platform/remotehttp"
	"github.com/bushixiucai/urmail/internal/secrets"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/testdb"
)

const testPluginID = "crm"

// 需要 PostgreSQL：未设置 URMAIL_TEST_DATABASE_URL 时 testdb 自动跳过。

func testManifest(t *testing.T) string {
	t.Helper()
	raw := `{
		"schema_version": 5, "id": "crm", "version": "1.0.0",
		"compatibility": {"core_sdk": "^3.0.0", "host_abi": "^3.0.0", "urmail_version": ">=2.7.0 <3.0.0"},
		"config_schema": {},
		"scopes": ["remote.service:use","mcp.tool:expose"],
		"delegated_scopes": ["search:query","mcp.tool:expose"],
		"providers": {
			"search":[{"id":"s","label_key":"crm.search","types":["contact"]}],
			"ext":{
				"remote.service@1":[{"id":"crm","contracts":["search.provider@1"],"max_concurrency":1}],
				"mcp.tool@1":[
					{"id":"find","description":"Find a contact","input_schema":{"type":"object","properties":{"q":{"type":"string"}}},"risk":"read","service":"crm"}
				]
			}
		},
		"host_capabilities": []
	}`
	if _, err := plugin.ParseManifest([]byte(raw)); err != nil {
		t.Fatalf("test manifest invalid: %v", err)
	}
	return raw
}

type clock struct{ offset atomic.Int64 }

func (c *clock) Now() time.Time          { return time.Now().Add(time.Duration(c.offset.Load())) }
func (c *clock) Advance(d time.Duration) { c.offset.Add(int64(d)) }

type harness struct {
	t       *testing.T
	ctx     context.Context
	svc     *Service
	store   *Store
	keys    *KeyManager
	tok     *TokenSigner
	srv     *httptest.Server
	port    int
	clk     *clock
	appPool *pgxpool.Pool

	mu       sync.Mutex
	requests []*capturedRequest
	handler  func(w http.ResponseWriter, r *http.Request, body []byte)
	verifier *remotesig.Verifier
	audits   []string
}

type capturedRequest struct {
	Path   string
	Header http.Header
	Body   []byte
	Err    error
}

func newHarness(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *harness {
	t.Helper()
	platform, app := testdb.OpenMigrated(t)
	ctx := context.Background()
	if _, err := platform.Pool.Exec(ctx, `INSERT INTO integration.plugins(id,version,image_digest,manifest,enabled,status,domain_scope,approved_scopes,approved_by_operator,approved_host_capabilities,publisher)
		VALUES($1,'1.0.0','sha256:' || repeat('a',64),$2,true,'running','all',$3,true,ARRAY['core:workspace@1'],$4)`,
		testPluginID, testManifest(t), []string{"remote.service:use", "mcp.tool:expose", "search:query"}, plugin.OfficialPublisher); err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, ctx: ctx, clk: &clock{}, handler: handler, appPool: app.Pool}
	h.store = NewStore(platform.Pool)
	h.keys = NewKeyManager(h.store, box)
	h.keys.now = h.clk.Now
	h.tok, err = NewTokenSigner([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	h.verifier = &remotesig.Verifier{AppID: testPluginID, Now: h.clk.Now, Keys: h.publicKey}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(h.serve))
	t.Cleanup(h.srv.Close)
	u, _ := url.Parse(h.srv.URL)
	h.port, _ = strconv.Atoi(u.Port())
	roots := x509.NewCertPool()
	roots.AddCert(h.srv.Certificate())
	h.svc = New(Config{
		Store: h.store, Keys: h.keys, Plugins: plugin.NewPGStore(platform.Pool), Tokens: h.tok,
		Client:      &remotehttp.Client{TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
		CallbackURL: "https://core.example.com/api/plugin/v1/call",
		Now:         h.clk.Now,
		Audit: func(_ context.Context, _ int64, action, _ string, _ map[string]any) {
			h.mu.Lock()
			h.audits = append(h.audits, action)
			h.mu.Unlock()
		},
	})
	return h
}

func (h *harness) publicKey(keyID string) (ed25519.PublicKey, bool) {
	infos, err := h.keys.List(h.ctx, testPluginID)
	if err != nil {
		return nil, false
	}
	for _, k := range infos {
		if k.KeyID == keyID && k.State != KeyRevoked {
			pk, err := remotesig.ParsePublicKey(k.PublicKey)
			return pk, err == nil
		}
	}
	return nil, false
}

func (h *harness) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	cr := &capturedRequest{Path: r.URL.RequestURI(), Header: r.Header.Clone(), Body: body}
	_, err := h.verifier.Verify(r.Method, r.URL.RequestURI(), r.Header, body)
	cr.Err = err
	h.mu.Lock()
	h.requests = append(h.requests, cr)
	h.mu.Unlock()
	if h.handler != nil {
		h.handler(w, r, body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true,"data":{"hits":[]}}`))
}

func (h *harness) captured() []*capturedRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*capturedRequest(nil), h.requests...)
}

// configure 设置端点、白名单并启用服务。
func (h *harness) configure() {
	h.t.Helper()
	if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", h.srv.URL+"/urmail", 1); err != nil {
		h.t.Fatalf("SetEndpoint: %v", err)
	}
	if _, err := h.svc.AddAllow(h.ctx, testPluginID, AllowInput{Kind: "cidr", Value: "127.0.0.1/32", Ports: []int{h.port}}, 1); err != nil {
		h.t.Fatalf("AddAllow: %v", err)
	}
	if _, err := h.svc.SetEnabled(h.ctx, testPluginID, "crm", true, 1); err != nil {
		h.t.Fatalf("SetEnabled: %v", err)
	}
}

func (h *harness) epoch() int {
	h.t.Helper()
	st, _, err := h.store.GetService(h.ctx, testPluginID, "crm")
	if err != nil {
		h.t.Fatal(err)
	}
	return st.CredentialEpoch
}

func (h *harness) call() (plugingo.ProviderResponse, bool, error) {
	return h.svc.CallRemote(h.ctx, testPluginID, plugingo.ProviderRequest{
		Contract: "search.provider@1", ID: "s", RequestID: "r1", MailboxID: 5, Payload: json.RawMessage(`{"q":"x"}`),
	})
}

func (h *harness) waitStats(want int) StatSummary {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ov, err := h.svc.Overview(h.ctx, testPluginID)
		if err != nil {
			h.t.Fatal(err)
		}
		if len(ov.Services) == 1 && ov.Services[0].Stats24h.Calls >= want {
			return ov.Services[0].Stats24h
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("stats did not reach %d calls: %+v", want, ov.Services)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRemoteDispatchSignsAndAttachesCallback(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	resp, handled, err := h.call()
	if err != nil || !handled || !resp.OK {
		t.Fatalf("call = %+v handled=%v err=%v", resp, handled, err)
	}
	reqs := h.captured()
	if len(reqs) != 1 || reqs[0].Err != nil {
		t.Fatalf("server saw %d requests, verify err = %v", len(reqs), reqs[0].Err)
	}
	if reqs[0].Path != "/urmail"+plugingo.RemoteProviderPath {
		t.Fatalf("path = %q", reqs[0].Path)
	}
	var body plugingo.RemoteRequest
	if err := json.Unmarshal(reqs[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.AppID != testPluginID || body.ServiceID != "crm" || body.MailboxID != 5 || body.Contract != "search.provider@1" {
		t.Fatalf("envelope = %+v", body)
	}
	if body.Callback == nil || !strings.HasPrefix(body.Callback.Token, TokenPrefix) || body.Callback.URL != "https://core.example.com/api/plugin/v1/call" {
		t.Fatalf("callback = %+v", body.Callback)
	}
	claims, err := h.tok.Parse(body.Callback.Token, h.clk.Now())
	if err != nil || claims.Kind != TokenKindCall || claims.MailboxID != 5 || claims.RequestID != "r1" || claims.PluginID != testPluginID {
		t.Fatalf("callback claims = %+v err=%v", claims, err)
	}
	if ttl := claims.ExpiresAt - claims.IssuedAt; ttl > int64(MaxCallTokenTTL/time.Second) {
		t.Fatalf("call token lives %ds", ttl)
	}
	if st := h.waitStats(1); st.OK != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestRemoteDispatchPreconditions(t *testing.T) {
	h := newHarness(t, nil)
	// 未配置 / 未启用。
	if _, handled, err := h.call(); !handled || !errors.Is(err, ErrDisabled) {
		t.Fatalf("unconfigured: handled=%v err=%v", handled, err)
	}
	if _, err := h.svc.SetEnabled(h.ctx, testPluginID, "crm", true, 1); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("enable without endpoint: %v", err)
	}
	// 非绑定契约不被接管（交给 WASM 宿主）。
	if _, handled, _ := h.svc.CallRemote(h.ctx, testPluginID, plugingo.ProviderRequest{Contract: "notify.provider@1", ID: "n", MailboxID: 5}); handled {
		t.Fatal("unbound contract must not be handled")
	}
	if _, handled, _ := h.svc.CallRemote(h.ctx, "missing", plugingo.ProviderRequest{Contract: "search.provider@1", ID: "s", MailboxID: 5}); handled {
		t.Fatal("unknown app must not be handled")
	}
	// 非官方发布者：即使数据库里启用了也拒绝。
	if _, err := h.store.pool.Exec(h.ctx, `UPDATE integration.plugins SET publisher='third-party' WHERE id=$1`, testPluginID); err != nil {
		t.Fatal(err)
	}
	h.svc.forgetPlugin(testPluginID)
	if _, _, err := h.call(); !errors.Is(err, ErrOfficialOnly) {
		t.Fatalf("non-official publisher: %v", err)
	}
	if len(h.captured()) != 0 {
		t.Fatal("no request may leave the core in any of these cases")
	}
}

func TestRemoteOutboundPolicyBlocksInternalTargets(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", h.srv.URL, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SetEnabled(h.ctx, testPluginID, "crm", true, 1); err != nil {
		t.Fatal(err)
	}
	// 没有白名单：环回地址必须被拒绝，且请求不会发出，也不计入熔断。
	for i := 0; i < breakerThreshold+2; i++ {
		if _, _, err := h.call(); !errors.Is(err, ErrBlocked) {
			t.Fatalf("attempt %d: err = %v, want ErrBlocked", i, err)
		}
	}
	if len(h.captured()) != 0 {
		t.Fatal("blocked destination must not receive any request")
	}
	if st := h.waitStats(1); st.Blocked == 0 {
		t.Fatalf("stats = %+v", st)
	}
	if got := h.svc.breakerState(testPluginID, "crm"); got != "closed" {
		t.Fatalf("policy blocks must not trip the breaker, state = %s", got)
	}
	// 端口不在白名单内。
	if _, err := h.svc.AddAllow(h.ctx, testPluginID, AllowInput{Kind: "cidr", Value: "127.0.0.1/32", Ports: []int{h.port + 1}}, 1); err != nil {
		t.Fatal(err)
	}
	h.svc.forgetPlugin(testPluginID)
	if _, _, err := h.call(); !errors.Is(err, ErrBlocked) {
		t.Fatalf("wrong port: %v", err)
	}
	// 云元数据地址不可被白名单化。
	if _, err := h.svc.AddAllow(h.ctx, testPluginID, AllowInput{Kind: "cidr", Value: "169.254.169.254/32"}, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("metadata allowlist must be rejected: %v", err)
	}
	// 正确的规则放行。
	if _, err := h.svc.AddAllow(h.ctx, testPluginID, AllowInput{Kind: "cidr", Value: "127.0.0.1/32", Ports: []int{h.port}}, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.call(); err != nil {
		t.Fatalf("allowlisted: %v", err)
	}
}

func TestRemoteEndpointValidation(t *testing.T) {
	h := newHarness(t, nil)
	for _, bad := range []string{
		"http://crm.example.com/", "https://user:pw@crm.example.com/", "https://2130706433/", "https://0x7f.1/",
		"https://[::ffff:127.0.0.1]/", "https://crm.example.com/?a=1", "ftp://crm.example.com/",
		"https://crm.example.com:99999/", "https://crm.example.com/%2e%2e/x",
	} {
		if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", bad, 1); !errors.Is(err, ErrInvalid) {
			t.Errorf("SetEndpoint(%q) = %v, want ErrInvalid", bad, err)
		}
	}
	if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "nope", "https://crm.example.com/", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown service: %v", err)
	}
	if _, err := h.svc.SetEndpoint(h.ctx, "missing", "crm", "https://crm.example.com/", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown app: %v", err)
	}
	st, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", "https://CRM.Example.com/urmail", 1)
	if err != nil || st.Endpoint != "https://crm.example.com:443/urmail" {
		t.Fatalf("normalised endpoint = %q err=%v", st.Endpoint, err)
	}
	if st, err = h.svc.SetEndpoint(h.ctx, testPluginID, "crm", "", 1); err != nil || st.Endpoint != "" {
		t.Fatalf("clearing the override: %q %v", st.Endpoint, err)
	}
}

func TestRemoteRedirectsAndOversizedResponses(t *testing.T) {
	mode := atomic.Value{}
	mode.Store("redirect")
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		switch mode.Load().(string) {
		case "redirect":
			http.Redirect(w, r, "https://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "big":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"data":"` + strings.Repeat("a", maxRemoteResponse+10) + `"}`))
		case "garbage":
			_, _ = w.Write([]byte(`not json`))
		}
	})
	h.configure()
	if _, _, err := h.call(); err == nil || !strings.Contains(err.Error(), "redirect") {
		t.Fatalf("redirect: %v", err)
	}
	if n := len(h.captured()); n != 1 {
		t.Fatalf("redirect target must never be contacted (server saw %d)", n)
	}
	mode.Store("big")
	if _, _, err := h.call(); !errors.Is(err, ErrBadResponse) {
		t.Fatalf("oversized: %v", err)
	}
	mode.Store("garbage")
	if _, _, err := h.call(); !errors.Is(err, ErrBadResponse) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestRemoteBreakerOpensAndRecovers(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		if fail.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	h.configure()
	for i := 0; i < breakerThreshold; i++ {
		if _, _, err := h.call(); err == nil || errors.Is(err, ErrBreakerOpen) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	seen := len(h.captured())
	if _, _, err := h.call(); !errors.Is(err, ErrBreakerOpen) {
		t.Fatalf("breaker should be open: %v", err)
	}
	if len(h.captured()) != seen {
		t.Fatal("an open breaker must not contact the remote service")
	}
	if got := h.svc.breakerState(testPluginID, "crm"); got != "open" {
		t.Fatalf("state = %s", got)
	}
	ov, _ := h.svc.Overview(h.ctx, testPluginID)
	if ov.Services[0].Breaker != "open" {
		t.Fatalf("overview breaker = %s", ov.Services[0].Breaker)
	}
	fail.Store(false)
	h.clk.Advance(breakerOpenFor + time.Second)
	if _, _, err := h.call(); err != nil {
		t.Fatalf("half-open probe: %v", err)
	}
	if got := h.svc.breakerState(testPluginID, "crm"); got != "closed" {
		t.Fatalf("state after recovery = %s", got)
	}
}

func TestRemoteConcurrencyCap(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	h := newHarness(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		entered <- struct{}{}
		<-release
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	h.configure() // 清单声明 max_concurrency=1
	done := make(chan error, 1)
	go func() { _, _, err := h.call(); done <- err }()
	<-entered
	if _, _, err := h.call(); !errors.Is(err, ErrBusy) {
		t.Fatalf("second concurrent call: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first call: %v", err)
	}
	if _, _, err := h.call(); err != nil {
		t.Fatalf("after release: %v", err)
	}
}

func TestRemoteKeyRotationAndRevocation(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	if _, _, err := h.call(); err != nil {
		t.Fatal(err)
	}
	first := h.captured()[0].Header.Get(remotesig.HeaderKeyID)
	k, err := h.svc.RotateKey(h.ctx, testPluginID, time.Hour, 1)
	if err != nil || k.State != KeyActive {
		t.Fatalf("rotate: %+v %v", k, err)
	}
	if _, _, err := h.call(); err != nil {
		t.Fatal(err)
	}
	reqs := h.captured()
	second := reqs[len(reqs)-1].Header.Get(remotesig.HeaderKeyID)
	if second != k.KeyID || second == first {
		t.Fatalf("rotated call must use the new key: first=%s second=%s new=%s", first, second, k.KeyID)
	}
	infos, _ := h.keys.List(h.ctx, testPluginID)
	states := map[string]string{}
	for _, i := range infos {
		states[i.KeyID] = i.State
	}
	if states[first] != KeyRetiring || states[k.KeyID] != KeyActive {
		t.Fatalf("states = %v", states)
	}
	// 撤销后旧密钥签名的请求（重放旧请求头）不再被接受。
	if err := h.svc.RevokeKey(h.ctx, testPluginID, first, 1); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.publicKey(first); ok {
		t.Fatal("revoked key must not verify")
	}
	// 撤销当前 active 密钥：下一次调用自动创建新密钥。
	if err := h.svc.RevokeKey(h.ctx, testPluginID, k.KeyID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.call(); err != nil {
		t.Fatalf("call after revoking the active key: %v", err)
	}
	if err := h.svc.RevokeKey(h.ctx, testPluginID, "nope", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke unknown: %v", err)
	}
	// 私钥以密文落库。
	var sealed string
	if err := h.store.pool.QueryRow(h.ctx, `SELECT private_sealed FROM integration.app_remote_keys LIMIT 1`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if sealed == "" || strings.Contains(sealed, "PRIVATE") || len(sealed) < 40 {
		t.Fatalf("private key does not look sealed: %q", sealed)
	}
}

func TestRemoteReplayedAndTamperedRequestsAreRejectedByVerifier(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	if _, _, err := h.call(); err != nil {
		t.Fatal(err)
	}
	cr := h.captured()[0]
	if cr.Err != nil {
		t.Fatal(cr.Err)
	}
	// 重放：同一组头 + 同一 body 被拒绝。
	if _, err := h.verifier.Verify(http.MethodPost, cr.Path, cr.Header, cr.Body); !errors.Is(err, remotesig.ErrReplay) {
		t.Fatalf("replay: %v", err)
	}
	// 篡改 body。
	if _, err := h.verifier.Verify(http.MethodPost, cr.Path, cr.Header, append(append([]byte(nil), cr.Body...), ' ')); !errors.Is(err, remotesig.ErrBodyMismatch) {
		t.Fatalf("tamper: %v", err)
	}
	// 篡改路径。
	h2 := cr.Header.Clone()
	h2.Set(remotesig.HeaderNonce, "AAAAAAAAAAAAAAAAAAAAAA")
	if _, err := h.verifier.Verify(http.MethodPost, "/urmail/v1/other", h2, cr.Body); err == nil {
		t.Fatal("tampered path/nonce must fail")
	}
	// 过期。
	h.clk.Advance(2 * time.Minute)
	if _, err := h.verifier.Verify(http.MethodPost, cr.Path, cr.Header, cr.Body); !errors.Is(err, remotesig.ErrStale) {
		t.Fatalf("stale: %v", err)
	}
}

func TestRemoteTestConnection(t *testing.T) {
	var ok atomic.Bool
	ok.Store(true)
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.URL.Path != "/urmail"+plugingo.RemotePingPath {
			http.NotFound(w, r)
			return
		}
		if ok.Load() {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":false}`))
	})
	// 未启用也可测试（先测通再启用），但仍受白名单约束。
	if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", h.srv.URL+"/urmail", 1); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.TestConnection(h.ctx, testPluginID, "crm", 1)
	if err != nil || res.OK || res.Status != "blocked" {
		t.Fatalf("without allowlist: %+v %v", res, err)
	}
	if _, err := h.svc.AddAllow(h.ctx, testPluginID, AllowInput{Kind: "cidr", Value: "127.0.0.1/32", Ports: []int{h.port}}, 1); err != nil {
		t.Fatal(err)
	}
	h.svc.forgetPlugin(testPluginID)
	if res, err = h.svc.TestConnection(h.ctx, testPluginID, "crm", 1); err != nil || !res.OK || res.Status != "ok" {
		t.Fatalf("with allowlist: %+v %v", res, err)
	}
	if cr := h.captured(); len(cr) != 1 || cr[0].Err != nil {
		t.Fatalf("ping must be signed: %+v", cr)
	}
	ok.Store(false)
	if res, _ = h.svc.TestConnection(h.ctx, testPluginID, "crm", 1); res.OK || res.Status != "bad_response" {
		t.Fatalf("bad ping: %+v", res)
	}
	ov, _ := h.svc.Overview(h.ctx, testPluginID)
	if lt := ov.Services[0].LastTest; lt == nil || lt.OK || lt.Status != "bad_response" {
		t.Fatalf("last test = %+v", lt)
	}
}

func TestRemoteCredentialsLifecycle(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	// scope 必须是已批准 scope 的子集。
	if _, err := h.svc.CreateCredential(h.ctx, testPluginID, "crm", "x", []string{"mail:send"}, 0, 1); !errors.Is(err, ErrInvalid) {
		t.Fatalf("over-scoped credential: %v", err)
	}
	cred, err := h.svc.CreateCredential(h.ctx, testPluginID, "crm", "prod", []string{"search:query"}, time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cred.Secret, "rs_") || !strings.HasPrefix(cred.CredID, "rc_") {
		t.Fatalf("credential = %+v", cred)
	}
	var stored string
	if err := h.store.pool.QueryRow(h.ctx, `SELECT secret_hash FROM integration.app_remote_credentials WHERE cred_id=$1`, cred.CredID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == cred.Secret || strings.Contains(stored, cred.Secret) {
		t.Fatal("secret must be stored hashed")
	}
	listed, _ := h.svc.ListCredentials(h.ctx, testPluginID, "crm")
	if len(listed) != 1 || listed[0].CredID != cred.CredID {
		t.Fatalf("list = %+v", listed)
	}
	if b, _ := json.Marshal(listed); strings.Contains(string(b), cred.Secret) || strings.Contains(string(b), stored) {
		t.Fatal("listing must not expose secrets or hashes")
	}

	tok, ttl, err := h.svc.ExchangeCredential(h.ctx, cred.CredID, cred.Secret)
	if err != nil || ttl <= 0 || ttl > MaxCredTokenTTL {
		t.Fatalf("exchange: ttl=%v err=%v", ttl, err)
	}
	cl, err := h.svc.VerifyToken(h.ctx, tok)
	if err != nil || cl.Kind != TokenKindCred || cl.PluginID != testPluginID || len(cl.Scopes) != 1 || cl.Scopes[0] != "search:query" {
		t.Fatalf("verify: %+v %v", cl, err)
	}
	// 错误 secret：失败且被限速。
	for i := 0; i < credentialTokenFails; i++ {
		if _, _, err := h.svc.ExchangeCredential(h.ctx, cred.CredID, "rs_"+strings.Repeat("0", 64)); !errors.Is(err, ErrTokenInvalid) {
			t.Fatalf("wrong secret #%d: %v", i, err)
		}
	}
	if _, _, err := h.svc.ExchangeCredential(h.ctx, cred.CredID, cred.Secret); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("brute-force protection: %v", err)
	}
	// 撤销单个凭据：已签发令牌立即失效。
	if err := h.svc.RevokeCredential(h.ctx, testPluginID, cred.CredID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyToken(h.ctx, tok); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("token after revoke: %v", err)
	}
	if err := h.svc.RevokeCredential(h.ctx, testPluginID, cred.CredID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double revoke: %v", err)
	}
}

func TestRemoteRevokeAllInvalidatesEveryToken(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	cred, err := h.svc.CreateCredential(h.ctx, testPluginID, "crm", "a", []string{"search:query"}, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	credTok, _, err := h.svc.ExchangeCredential(h.ctx, cred.CredID, cred.Secret)
	if err != nil {
		t.Fatal(err)
	}
	callTok, err := h.tok.Sign(TokenClaims{PluginID: testPluginID, ServiceID: "crm", Kind: TokenKindCall, Epoch: h.epoch(), MailboxID: 5}, h.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []string{credTok, callTok} {
		if _, err := h.svc.VerifyToken(h.ctx, tk); err != nil {
			t.Fatalf("token should be valid before revoke-all: %v", err)
		}
	}
	n, err := h.svc.RevokeAllCredentials(h.ctx, testPluginID, "crm", 1)
	if err != nil || n != 1 {
		t.Fatalf("revoke all: n=%d err=%v", n, err)
	}
	for name, tk := range map[string]string{"cred": credTok, "call": callTok} {
		if _, err := h.svc.VerifyToken(h.ctx, tk); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("%s token after revoke-all: %v", name, err)
		}
	}
	if _, _, err := h.svc.ExchangeCredential(h.ctx, cred.CredID, cred.Secret); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("revoked credential exchange: %v", err)
	}
	// 停用服务同样使在途令牌失效；重新启用后旧令牌仍然无效（代数已递增）。
	cred2, _ := h.svc.CreateCredential(h.ctx, testPluginID, "crm", "b", []string{"search:query"}, 0, 1)
	tok2, _, _ := h.svc.ExchangeCredential(h.ctx, cred2.CredID, cred2.Secret)
	if _, err := h.svc.SetEnabled(h.ctx, testPluginID, "crm", false, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyToken(h.ctx, tok2); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("token while disabled: %v", err)
	}
	if _, err := h.svc.SetEnabled(h.ctx, testPluginID, "crm", true, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyToken(h.ctx, tok2); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("old token after re-enable: %v", err)
	}
}

func TestRemoteEndpointChangeRevokesOutstandingTokens(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	cred, _ := h.svc.CreateCredential(h.ctx, testPluginID, "crm", "a", []string{"search:query"}, 0, 1)
	tok, _, _ := h.svc.ExchangeCredential(h.ctx, cred.CredID, cred.Secret)
	if _, err := h.svc.SetEndpoint(h.ctx, testPluginID, "crm", "https://other.example.com/urmail", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyToken(h.ctx, tok); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("token after endpoint change: %v", err)
	}
}

func TestRemoteTokenRejectsForgeries(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	good, err := h.tok.Sign(TokenClaims{PluginID: testPluginID, ServiceID: "crm", Kind: TokenKindCall, Epoch: h.epoch(), MailboxID: 5}, h.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	other, _ := NewTokenSigner([]byte("ffffffffffffffffffffffffffffffff"))
	forged, _ := other.Sign(TokenClaims{PluginID: testPluginID, ServiceID: "crm", Kind: TokenKindCall, Epoch: h.epoch(), MailboxID: 5}, h.clk.Now())
	parts := strings.Split(good, ".")
	flipped := parts[0] + "." + parts[1] + "." + strings.Repeat("0", len(parts[2]))
	expired, _ := h.tok.Sign(TokenClaims{PluginID: testPluginID, ServiceID: "crm", Kind: TokenKindCall, Epoch: 1, IssuedAt: h.clk.Now().Add(-time.Hour).Unix(), ExpiresAt: h.clk.Now().Add(-59 * time.Minute).Unix()}, h.clk.Now())
	wrongSvc, _ := h.tok.Sign(TokenClaims{PluginID: testPluginID, ServiceID: "ghost", Kind: TokenKindCall, Epoch: 1}, h.clk.Now())
	for name, tk := range map[string]string{
		"foreign signature": forged, "tampered mac": flipped, "expired": expired, "unknown service": wrongSvc,
		"empty": "", "prefix only": TokenPrefix, "garbage": TokenPrefix + "a.b",
	} {
		if _, err := h.svc.VerifyToken(h.ctx, tk); !errors.Is(err, ErrTokenInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := h.svc.VerifyToken(h.ctx, good); err != nil {
		t.Fatalf("good token: %v", err)
	}
	// call 令牌有效期被截断到 120 秒。
	long, _ := h.tok.Sign(TokenClaims{PluginID: testPluginID, ServiceID: "crm", Kind: TokenKindCall, Epoch: 1, ExpiresAt: h.clk.Now().Add(24 * time.Hour).Unix()}, h.clk.Now())
	cl, err := h.tok.Parse(long, h.clk.Now())
	if err != nil || cl.ExpiresAt-cl.IssuedAt > int64(MaxCallTokenTTL/time.Second) {
		t.Fatalf("ttl cap: %+v %v", cl, err)
	}
}

func TestRemoteAdminWritesAreAudited(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	_, _ = h.svc.RotateKey(h.ctx, testPluginID, 0, 1)
	cred, _ := h.svc.CreateCredential(h.ctx, testPluginID, "crm", "a", []string{"search:query"}, 0, 1)
	_ = h.svc.RevokeCredential(h.ctx, testPluginID, cred.CredID, 1)
	h.mu.Lock()
	got := strings.Join(h.audits, ",")
	h.mu.Unlock()
	for _, want := range []string{"plugin.remote.endpoint_set", "plugin.remote.allowlist_add", "plugin.remote.enabled_set", "plugin.remote.key_rotate", "plugin.remote.credential_create", "plugin.remote.credential_revoke"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing audit %q in %s", want, got)
		}
	}
}

func TestRemoteTablesAreTenantIsolated(t *testing.T) {
	h := newHarness(t, nil)
	h.configure()
	if _, _, err := h.call(); err != nil {
		t.Fatal(err)
	}
	h.waitStats(1)
	// 租户角色（urmail_app，受 RLS 约束）不带租户上下文直接读取：什么都看不到；平台角色经 Store 的租户事务读写。
	for _, table := range []string{"app_remote_services", "app_remote_keys", "app_remote_allowlist", "app_remote_stats"} {
		var n int
		if err := h.appPool.QueryRow(h.ctx, fmt.Sprintf(`SELECT count(*) FROM integration.%s`, table)).Scan(&n); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("%s leaks %d rows without a tenant context", table, n)
		}
	}
	// 其他租户上下文同样看不到。
	tx, err := h.appPool.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(h.ctx) }()
	if _, err := tx.Exec(h.ctx, `SELECT set_config('urmail.tenant_id', '999', true)`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM integration.app_remote_services`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("foreign tenant sees %d rows (err=%v)", n, err)
	}
	// 正确的租户上下文可读写（授权到位）。
	tx2, err := h.appPool.Begin(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback(h.ctx) }()
	if _, err := tx2.Exec(h.ctx, `SELECT set_config('urmail.tenant_id', '1', true)`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"app_remote_services", "app_remote_keys", "app_remote_allowlist", "app_remote_stats"} {
		if err := tx2.QueryRow(h.ctx, fmt.Sprintf(`SELECT count(*) FROM integration.%s`, table)).Scan(&n); err != nil || n == 0 {
			t.Errorf("%s not readable by the app role in its own tenant: n=%d err=%v", table, n, err)
		}
	}
}
