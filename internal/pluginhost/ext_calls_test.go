package pluginhost

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/services/integration/appext"
)

// 宿主与核心之间的线上约定由两侧各自声明（appext 不能依赖 pluginhost，否则网关会链接 WASM 运行时），
// 这里固定它们必须一致。
func TestExtensionWireConstantsMatchAppext(t *testing.T) {
	pairs := map[string][2]string{
		"capability":   {HeaderCapability, appext.HostHeaderCapability},
		"call depth":   {HeaderCallDepth, appext.HostHeaderCallDepth},
		"call timeout": {HeaderCallTimeoutMS, appext.HostHeaderCallTimeoutMS},
		"mailbox":      {HeaderMailboxID, appext.HostHeaderMailboxID},
		"tenant":       {HeaderTenantID, appext.HostHeaderTenantID},
		"caller":       {HeaderCallerPlugin, appext.HostHeaderCallerPlugin},
	}
	for name, p := range pairs {
		if p[0] != p[1] {
			t.Errorf("%s header: pluginhost=%q appext=%q", name, p[0], p[1])
		}
	}
	if HostCallCodeExportMissing != "EXPORT_MISSING" || ErrCodePluginNotFound != "PLUGIN_NOT_FOUND" ||
		ErrCodeJobTimeout != "JOB_TIMEOUT" || ErrCodeJobFailed != "JOB_FAILED" {
		t.Error("host error codes drifted from the values appext classifies on")
	}
}

func extServer(t *testing.T, limit int) (*Server, *PluginRuntime) {
	t.Helper()
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{PluginID: "plug-one"})
	rt, _ := m.Get("plug-one")
	rt.inflight = NewInflightLimiter(limit)
	return NewServer(m, ServerConfig{Logger: quietLogger(), ControlSecret: []byte(fx1ControlSecret), HookSecret: []byte(fx1HookSecret)}), rt
}

func TestJobRunEndpointGuards(t *testing.T) {
	srv, rt := extServer(t, 1)
	const job = `{"job_id":5,"export":"sync","attempt":1,"mailbox_id":7}`

	if rec := fx1Do(srv, http.MethodPost, "/_internal/jobs/plug-one", "", job); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no secret: %d", rec.Code)
	}
	// 钩子密钥不能触发任务执行。
	if rec := fx1Do(srv, http.MethodPost, "/_internal/jobs/plug-one", fx1HookSecret, job); rec.Code != http.StatusUnauthorized {
		t.Fatalf("hook secret must not run jobs: %d", rec.Code)
	}
	if rec := fx1Do(srv, http.MethodPost, "/_internal/jobs/ghost", fx1ControlSecret, job); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin: %d", rec.Code)
	}
	if rec := fx1Do(srv, http.MethodPost, "/_internal/jobs/plug-one", fx1ControlSecret, `{"export":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing job_id: %d", rec.Code)
	}
	// 在途额度耗尽 → 429 RATE_LIMITED（核心据此顺延，不消耗重试次数）。
	release, ok := rt.Inflight().TryAcquire()
	if !ok {
		t.Fatal("limiter should have a free slot")
	}
	rec := fx1Do(srv, http.MethodPost, "/_internal/jobs/plug-one", fx1ControlSecret, job)
	release()
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), ErrCodeRateLimited) {
		t.Fatalf("saturated: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCapabilityCallEndpointGuards(t *testing.T) {
	srv, rt := extServer(t, 1)
	do := func(secret string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/call/plug-one", strings.NewReader(`{"method":"POST","path":"/q"}`))
		if secret != "" {
			req.Header.Set("X-Internal-Secret", secret)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("", map[string]string{HeaderCapability: "cap:plug-one.q@1"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no secret: %d", rec.Code)
	}
	if rec := do(fx1HookSecret, map[string]string{HeaderCapability: "cap:plug-one.q@1"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("hook secret: %d", rec.Code)
	}
	// 能力头必须是自定义能力 ID；核心能力 / 乱写一律拒绝。
	for _, c := range []string{"core:workspace@1", "ai.complete", "cap:bad"} {
		if rec := do(fx1ControlSecret, map[string]string{HeaderCapability: c}); rec.Code != http.StatusBadRequest {
			t.Errorf("capability %q: %d", c, rec.Code)
		}
	}
	release, _ := rt.Inflight().TryAcquire()
	rec := do(fx1ControlSecret, map[string]string{HeaderCapability: "cap:plug-one.q@1"})
	release()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("saturated: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCapabilityHeadersAndTimeout(t *testing.T) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	req.Header.Set(HeaderCapability, " cap:a.b@1 ")
	req.Header.Set(HeaderMailboxID, "7")
	req.Header.Set(HeaderTenantID, "1")
	req.Header.Set(HeaderCallDepth, "-4")
	req.Header.Set(HeaderCallerPlugin, "crm")
	pc := propagatedFromHeaders(req)
	if pc.Capability != "cap:a.b@1" || pc.MailboxID != 7 || pc.TenantID != 1 || pc.Depth != 0 || pc.CallerPlugin != "crm" {
		t.Fatalf("meta = %+v", pc)
	}
	for in, want := range map[string]time.Duration{"": 5 * time.Second, "abc": 5 * time.Second, "0": 5 * time.Second, "10": minCapabilityTimeout, "1500": 1500 * time.Millisecond, "999999": maxCapabilityTimeout} {
		r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
		if in != "" {
			r.Header.Set(HeaderCallTimeoutMS, in)
		}
		if got := capabilityTimeoutFromHeader(r); got != want {
			t.Errorf("timeout %q = %s, want %s", in, got, want)
		}
	}
}

func TestBeginExtensionEventGate(t *testing.T) {
	srv, rt := extServer(t, 1)
	ctx := context.Background()
	custom := plugingo.EventEnvelope{EventType: "plugin.crm.deal.won.v1", Payload: []byte(`{"depth":2,"subject":{"kind":"mailbox","mailbox_id":7}}`)}
	builtin := plugingo.EventEnvelope{EventType: "mail.received", Payload: []byte(`{}`)}

	c, release, ok := srv.beginExtensionEvent(ctx, rt, custom)
	if !ok {
		t.Fatal("first custom event must get a slot")
	}
	if cc, _ := CoreCallContextFrom(c); cc.MailboxID != 7 || cc.Depth != 2 {
		t.Fatalf("propagated context = %+v", cc)
	}
	// 额度被占满：第二个自定义事件被拒（核心退避重试）；内建事件不受影响。
	if _, _, ok := srv.beginExtensionEvent(ctx, rt, custom); ok {
		t.Fatal("custom events share the per-app in-flight limiter")
	}
	if _, rel, ok := srv.beginExtensionEvent(ctx, rt, builtin); !ok {
		t.Fatal("built-in events must keep their existing behavior")
	} else {
		rel()
	}
	release()
	if _, rel, ok := srv.beginExtensionEvent(ctx, rt, custom); !ok {
		t.Fatal("slot must be returned on release")
	} else {
		rel()
	}
}
