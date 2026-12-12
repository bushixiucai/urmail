package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/platform/plugincallctx"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	"github.com/bushixiucai/urmail/internal/services/integration/remote"
)

// fakeRemoteVerifier 复刻 remote.Service.VerifyToken 的数据库外部分：签名 + 有效期 + 可撤销。
type fakeRemoteVerifier struct {
	signer  *remote.TokenSigner
	revoked atomic.Bool
	epoch   int
}

func (f *fakeRemoteVerifier) VerifyToken(_ context.Context, token string) (remote.TokenClaims, error) {
	c, err := f.signer.Parse(token, time.Now())
	if err != nil || f.revoked.Load() || c.Epoch != f.epoch {
		return remote.TokenClaims{}, remote.ErrTokenInvalid
	}
	return c, nil
}

type remoteFx struct {
	t        *testing.T
	h        *callHarness
	verifier *fakeRemoteVerifier
	lookup   *fakePluginLookup
	auth     *oauthPluginAuthenticator
}

func remotePluginRecord() plugin.PluginRecord {
	svc := json.RawMessage(`{"id":"crm","endpoint":"https://crm.example.com/urmail","contracts":["search.provider@1"]}`)
	return plugin.PluginRecord{
		ID: testCallPlugin, Enabled: true, ApprovedByOperator: true, Publisher: plugin.OfficialPublisher,
		ApprovedScopes:           []string{testCallMemberRO, testCallMemberRW, testCallOrgScope, contracts.ScopeRemoteService},
		ApprovedHostCapabilities: []string{testCallCap},
		Manifest: plugin.Manifest{Providers: &contracts.Providers{Ext: map[string][]json.RawMessage{
			"remote.service@1": {svc},
		}}},
	}
}

func newRemoteFx(t *testing.T) *remoteFx {
	t.Helper()
	signer, err := remote.NewTokenSigner([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	fx := &remoteFx{t: t, verifier: &fakeRemoteVerifier{signer: signer, epoch: 1}}
	fx.lookup = &fakePluginLookup{byID: map[string]plugin.PluginRecord{testCallPlugin: remotePluginRecord()}}
	fx.auth = &oauthPluginAuthenticator{plugins: fx.lookup, remote: fx.verifier}
	fx.h = newCallHarness(t, func(h *callHarness) {
		h.ident.ApprovedHostCapabilities = []string{testCallCap}
	})
	// 复用 callHarness 的处理器 / 访问复核，但认证换成真实的 oauthPluginAuthenticator。
	reg := NewPluginCallRegistry()
	reg.Register(fx.h.handler)
	fx.h.router = newTestPluginHostRouterRaw(PluginHostDeps{
		Authenticator:           fx.auth,
		Store:                   newStubPluginHostStore(PluginSelfConfig{PluginID: testCallPlugin, Version: "1.0.0"}),
		Governance:              fx.h.gov,
		Calls:                   reg,
		CallAccess:              fx.h.access,
		PluginHostControlSecret: testCallSecret,
		RemoteTokens:            fakeExchanger{signer: signer},
	})
	return fx
}

type fakeExchanger struct {
	signer *remote.TokenSigner
}

func (f fakeExchanger) ExchangeCredential(_ context.Context, credID, secret string) (string, time.Duration, error) {
	switch {
	case credID == "rc_good" && secret == "rs_good":
		tok, err := f.signer.Sign(remote.TokenClaims{PluginID: testCallPlugin, ServiceID: "crm", Kind: remote.TokenKindCred, CredID: credID, Epoch: 1}, time.Now())
		return tok, remote.MaxCredTokenTTL, err
	case credID == "rc_limited":
		return "", 0, remote.ErrRateLimited
	case credID == "rc_boom":
		return "", 0, errors.New("db down: secret=hunter2")
	}
	return "", 0, remote.ErrTokenInvalid
}

func (fx *remoteFx) sign(c remote.TokenClaims) string {
	fx.t.Helper()
	if c.PluginID == "" {
		c.PluginID = testCallPlugin
	}
	if c.ServiceID == "" {
		c.ServiceID = "crm"
	}
	if c.Epoch == 0 {
		c.Epoch = 1
	}
	tok, err := fx.verifier.signer.Sign(c, time.Now())
	if err != nil {
		fx.t.Fatal(err)
	}
	return tok
}

func TestAuthenticateRemoteRechecksApplicationState(t *testing.T) {
	fx := newRemoteFx(t)
	call := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 7, RequestID: "r1", Depth: 1})
	ident, err := fx.auth.Authenticate(t.Context(), call)
	if err != nil || ident.Remote == nil || ident.Remote.MailboxID != 7 || ident.Remote.Kind != remote.TokenKindCall || ident.PluginID != testCallPlugin {
		t.Fatalf("ident=%+v err=%v", ident, err)
	}
	mutations := map[string]func(*plugin.PluginRecord){
		"disabled":              func(r *plugin.PluginRecord) { r.Enabled = false },
		"operator not approved": func(r *plugin.PluginRecord) { r.ApprovedByOperator = false },
		"non-official":          func(r *plugin.PluginRecord) { r.Publisher = "someone-else" },
		"empty publisher":       func(r *plugin.PluginRecord) { r.Publisher = "" },
		"remote scope revoked": func(r *plugin.PluginRecord) {
			r.ApprovedScopes = slices.DeleteFunc(slices.Clone(r.ApprovedScopes), func(s string) bool { return s == contracts.ScopeRemoteService })
		},
		"service no longer declared": func(r *plugin.PluginRecord) { r.Manifest.Providers = &contracts.Providers{} },
		"no providers":               func(r *plugin.PluginRecord) { r.Manifest.Providers = nil },
	}
	for name, mutate := range mutations {
		rec := remotePluginRecord()
		mutate(&rec)
		fx.lookup.byID[testCallPlugin] = rec
		if _, err := fx.auth.Authenticate(t.Context(), call); !errors.Is(err, ErrPluginUnauthorized) {
			t.Errorf("%s: err = %v, want unauthorized", name, err)
		}
	}
	fx.lookup.byID[testCallPlugin] = remotePluginRecord()
	// 令牌指向另一个服务 / 未知应用。
	for name, tok := range map[string]string{
		"other service": fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, ServiceID: "other"}),
		"other plugin":  fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, PluginID: "ghost"}),
	} {
		if _, err := fx.auth.Authenticate(t.Context(), tok); !errors.Is(err, ErrPluginUnauthorized) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// 已撤销 / 篡改 / 无验证器 / 非本应用签发。
	fx.verifier.revoked.Store(true)
	if _, err := fx.auth.Authenticate(t.Context(), call); !errors.Is(err, ErrPluginUnauthorized) {
		t.Errorf("revoked: %v", err)
	}
	fx.verifier.revoked.Store(false)
	if _, err := fx.auth.Authenticate(t.Context(), call[:len(call)-2]+"00"); !errors.Is(err, ErrPluginUnauthorized) {
		t.Errorf("tampered: %v", err)
	}
	other, _ := remote.NewTokenSigner([]byte("another-secret-another-secret-00"))
	foreign, _ := other.Sign(remote.TokenClaims{PluginID: testCallPlugin, ServiceID: "crm", Kind: remote.TokenKindCall, Epoch: 1}, time.Now())
	if _, err := fx.auth.Authenticate(t.Context(), foreign); !errors.Is(err, ErrPluginUnauthorized) {
		t.Errorf("foreign signer: %v", err)
	}
	noRemote := &oauthPluginAuthenticator{plugins: fx.lookup}
	if _, err := noRemote.Authenticate(t.Context(), call); !errors.Is(err, ErrPluginUnauthorized) {
		t.Errorf("no verifier configured: %v", err)
	}
}

func TestRemoteTokenScopesOnlyNarrow(t *testing.T) {
	fx := newRemoteFx(t)
	narrow := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, Scopes: []string{testCallMemberRO, "admin:everything", "mail:send"}})
	ident, err := fx.auth.Authenticate(t.Context(), narrow)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ident.ApprovedScopes, []string{testCallMemberRO}) {
		t.Fatalf("scopes = %v (token scopes must intersect with approved, never widen)", ident.ApprovedScopes)
	}
	all, _ := fx.auth.Authenticate(t.Context(), fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall}))
	if len(all.ApprovedScopes) != 4 {
		t.Fatalf("unrestricted token scopes = %v", all.ApprovedScopes)
	}
	// 窄令牌无法执行需要其它 scope 的 op。
	res := fx.h.call(callBody("write", nil), callOpts{token: fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 7, Scopes: []string{testCallMemberRO}})})
	fx.h.wantErr(res, http.StatusForbidden, "FORBIDDEN")
}

func TestRemoteTokenIsConfinedToCallEndpoint(t *testing.T) {
	fx := newRemoteFx(t)
	tok := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 7})
	cred := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCred, CredID: "rc_x"})
	for _, token := range []string{tok, cred} {
		for _, rt := range []struct{ method, path string }{
			{http.MethodGet, "/self/config"}, {http.MethodGet, "/self/site"}, {http.MethodGet, "/kv"}, {http.MethodPut, "/kv/k"},
			{http.MethodGet, "/mailboxes/7/folders"}, {http.MethodGet, "/mailboxes/7/messages"}, {http.MethodPost, "/mailboxes/7/send"},
			{http.MethodPost, "/bind-tokens"}, {http.MethodGet, "/links"}, {http.MethodGet, "/ops/status"}, {http.MethodGet, "/alerts"},
			{http.MethodPost, "/workspace/anything"}, {http.MethodGet, "/capabilities/x/y"}, {http.MethodPost, "/events/1/ack"},
			{http.MethodGet, "/call"}, {http.MethodPut, "/call"},
		} {
			w := doPluginReq(fx.h.router, rt.method, rt.path, token, map[string]any{})
			if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s with remote token: status %d body=%s", rt.method, rt.path, w.Code, w.Body.String())
			}
			if w.Code == http.StatusOK {
				t.Errorf("%s %s must never succeed with a remote token", rt.method, rt.path)
			}
		}
	}
	// 同一路径用核心签发的普通应用令牌不受此限制。
	if w := doPluginReq(fx.h.router, http.MethodGet, "/self/config", "urp_rmt.x.y", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("garbage remote token: %d", w.Code)
	}
}

func TestRemoteCallTokenCarriesCoreContext(t *testing.T) {
	fx := newRemoteFx(t)
	tok := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 7, RequestID: "core-req", Depth: 2})

	res := fx.h.call(callBody("read", nil), callOpts{token: tok})
	fx.h.wantOK(res)
	got := fx.h.handler.invoked()
	if len(got) != 1 || got[0].Principal != PrincipalDelegated || got[0].MailboxID != 7 || got[0].Depth != 2 {
		t.Fatalf("call ctx = %+v", got)
	}
	// body 里的 mailbox_id 必须与令牌一致，否则拒绝（不能借令牌跨邮箱）。
	fx.h.wantErr(fx.h.call(callBody("read", map[string]any{"mailbox_id": 9}), callOpts{token: tok}), http.StatusForbidden, "FORBIDDEN")
	fx.h.wantOK(fx.h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{token: tok}))
	// 令牌所绑定的邮箱仍要经过启用 / 成员授权复核：邮箱 8 未启用应用。
	tok8 := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 8})
	if res := fx.h.call(callBody("read", nil), callOpts{token: tok8}); res.OK {
		t.Fatalf("mailbox without the app enabled must be refused: %s", res.Raw)
	}
	// 成员授权被撤销后同一令牌立刻失效。
	fx.h.access.granted[7] = nil
	if res := fx.h.call(callBody("read", nil), callOpts{token: tok}); res.OK {
		t.Fatalf("revoked delegated scopes still honored: %s", res.Raw)
	}
}

func TestRemoteTokenCannotCarryOrForgeCallContext(t *testing.T) {
	fx := newRemoteFx(t)
	tok := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 7})
	// 即使头是用真密钥签名的合法上下文，远程身份也不得携带。
	claims := plugincallctx.Claims{MailboxID: 8, Principal: plugincallctx.PrincipalDelegated}
	res := fx.h.call(callBody("read", nil), callOpts{token: tok, signClaims: &claims})
	fx.h.wantErr(res, http.StatusForbidden, "FORBIDDEN")
	res = fx.h.call(callBody("read", nil), callOpts{token: tok, ctxHeader: "garbage"})
	fx.h.wantErr(res, http.StatusForbidden, "FORBIDDEN")
	if len(fx.h.handler.invoked()) != 0 {
		t.Fatal("handler ran despite forbidden context header")
	}
}

func TestRemoteTokensWithoutMailboxCannotImpersonateMailboxes(t *testing.T) {
	fx := newRemoteFx(t)
	for name, kind := range map[string]string{"call": remote.TokenKindCall, "cred": remote.TokenKindCred} {
		tc := remote.TokenClaims{Kind: kind}
		if kind == remote.TokenKindCred {
			tc.CredID = "rc_x"
		}
		tok := fx.sign(tc)
		// 无邮箱令牌：只能是应用服务主体，只能调 AllowAppService 的 op。
		res := fx.h.call(callBody("svc_no_scp", nil), callOpts{token: tok})
		if name == "call" {
			fx.h.wantOK(res)
		}
		res = fx.h.call(callBody("read", nil), callOpts{token: tok})
		if res.OK {
			t.Errorf("%s: mailbox-scoped op reachable without a mailbox: %s", name, res.Raw)
		}
		if name == "call" {
			fx.h.wantErr(fx.h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{token: tok}), http.StatusForbidden, "FORBIDDEN")
		}
	}
	// cred 令牌等同应用自身的 client_credentials 令牌：app_initiated 仍逐邮箱复核。
	cred := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCred, CredID: "rc_x"})
	fx.h.wantOK(fx.h.call(callBody("read", map[string]any{"mailbox_id": 7}), callOpts{token: cred}))
	if res := fx.h.call(callBody("read", map[string]any{"mailbox_id": 8}), callOpts{token: cred}); res.OK {
		t.Fatalf("app_initiated call to a mailbox without the app must fail: %s", res.Raw)
	}
}

func TestRevokedRemoteTokenStopsWorkingImmediately(t *testing.T) {
	fx := newRemoteFx(t)
	tok := fx.sign(remote.TokenClaims{Kind: remote.TokenKindCall, MailboxID: 7})
	fx.h.wantOK(fx.h.call(callBody("read", nil), callOpts{token: tok}))
	fx.verifier.revoked.Store(true)
	if res := fx.h.call(callBody("read", nil), callOpts{token: tok}); res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d %s", res.Code, res.Raw)
	}
	fx.verifier.revoked.Store(false)
	fx.verifier.epoch = 2 // 管理员 revoke-all / 改端点后 epoch 前进
	if res := fx.h.call(callBody("read", nil), callOpts{token: tok}); res.Code != http.StatusUnauthorized {
		t.Fatalf("stale epoch: %d %s", res.Code, res.Raw)
	}
}

func remoteTokenRequest2(t *testing.T, fx *remoteFx, body any, ip string) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/remote/token", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	fx.h.router.ServeHTTP(w, req)
	return w
}

func TestRemoteTokenExchangeEndpoint(t *testing.T) {
	fx := newRemoteFx(t)
	w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_good", "secret": "rs_good"}, "192.0.2.10")
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("exchange: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if !strings.HasPrefix(out.AccessToken, remote.TokenPrefix) || out.TokenType != "Bearer" || out.ExpiresIn <= 0 || out.ExpiresIn > 900 {
		t.Fatalf("response = %+v", out)
	}
	// 换到的令牌可用于 /call（但别处不行）。
	fx.h.wantOK(fx.h.call(callBody("svc_no_scp", nil), callOpts{token: out.AccessToken}))
	if w := doPluginReq(fx.h.router, http.MethodGet, "/self/config", out.AccessToken, nil); w.Code != http.StatusForbidden {
		t.Fatalf("self/config with cred token: %d", w.Code)
	}
	// 错误凭据：401 + 不回显任何细节；畸形请求：400；未知字段拒绝；GET 不存在。
	if w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_good", "secret": "rs_bad"}, "192.0.2.11"); w.Code != http.StatusUnauthorized || strings.Contains(w.Body.String(), "rs_") {
		t.Fatalf("bad secret: %d %s", w.Code, w.Body.String())
	}
	if w := remoteTokenRequest2(t, fx, map[string]any{"credential_id": "rc_good", "secret": "x", "admin": true}, "192.0.2.12"); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", w.Code)
	}
	if w := remoteTokenRequest2(t, fx, "nope", "192.0.2.12"); w.Code != http.StatusBadRequest {
		t.Fatalf("garbage body: %d", w.Code)
	}
	if w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_limited", "secret": "x"}, "192.0.2.13"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("credential rate limit: %d", w.Code)
	}
	if w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_boom", "secret": "x"}, "192.0.2.14"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("internal error leaked: %d %s", w.Code, w.Body.String())
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/plugin/v1/remote/token", nil)
	rec := httptest.NewRecorder()
	fx.h.router.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("GET must not exchange: %d", rec.Code)
	}
}

func TestRemoteTokenExchangeBlocksBruteForceByIP(t *testing.T) {
	fx := newRemoteFx(t)
	remoteTokenFailures = newRemoteTokenFailures()
	defer func() { remoteTokenFailures = newRemoteTokenFailures() }()
	ip := "198.51.100.7"
	limited := false
	for i := 0; i < 60; i++ {
		w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_nope", "secret": "guess"}, ip)
		if w.Code == http.StatusTooManyRequests {
			limited = true
			break
		}
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if !limited {
		t.Fatal("failed exchanges from one address were never rate limited")
	}
	// 被限速后即便凭据正确也被拒绝（锁定窗口内），其它地址不受影响。
	if w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_good", "secret": "rs_good"}, ip); w.Code != http.StatusTooManyRequests {
		t.Fatalf("locked address with good credential: %d", w.Code)
	}
	if w := remoteTokenRequest2(t, fx, map[string]string{"credential_id": "rc_good", "secret": "rs_good"}, "198.51.100.8"); w.Code != http.StatusOK {
		t.Fatalf("other address: %d", w.Code)
	}
}

func TestRemoteTokenExchangeDisabledWithoutService(t *testing.T) {
	fx := newRemoteFx(t)
	r := newTestPluginHostRouterRaw(PluginHostDeps{Authenticator: fx.auth})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/plugin/v1/remote/token", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("exchange without a configured service: %d", w.Code)
	}
}
