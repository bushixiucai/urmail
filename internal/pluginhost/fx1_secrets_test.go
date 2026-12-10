package pluginhost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

// H1: the plugin-host /_internal/* surface is split into a HOOK secret (shared
// with the milters: hooks, filters, hook-actions, stage-policy) and a CONTROL
// secret (urmaild only: call, actions, events fallback, lifecycle). The two
// never accept each other's secret.

const (
	fx1HookSecret    = "hook-secret-aaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fx1ControlSecret = "control-secret-bbbbbbbbbbbbbbbbbbbbbbbbb"
)

func fx1Server(t *testing.T, cfg ServerConfig) *Server {
	t.Helper()
	cfg.Logger = quietLogger()
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{PluginID: "plug-one"})
	return NewServer(m, cfg)
}

func fx1Do(srv *Server, method, path, secret, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	if secret != "" {
		req.Header.Set("X-Internal-Secret", secret)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// hookEndpoints are guarded by the HOOK secret; controlEndpoints by CONTROL.
var (
	fx1HookEndpoints = []struct{ method, path, body string }{
		{http.MethodPost, "/_internal/hooks/smtp.inbound@1", `{}`},
		{http.MethodGet, "/_internal/stage-policy", ``},
	}
	fx1ControlEndpoints = []struct{ method, path, body string }{
		{http.MethodPost, "/_internal/call/plug-one", `{}`},
		{http.MethodPost, "/_internal/actions/plug-one/test_conn", `{}`},
		{http.MethodPost, "/_internal/lifecycle/plug-one/on_activate", `{}`},
	}
)

func TestHookSecretIsRejectedOnControlEndpoints(t *testing.T) {
	srv := fx1Server(t, ServerConfig{HookSecret: []byte(fx1HookSecret), ControlSecret: []byte(fx1ControlSecret)})
	for _, ep := range fx1ControlEndpoints {
		if rec := fx1Do(srv, ep.method, ep.path, fx1HookSecret, ep.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s with the HOOK secret = %d, want 401 (a milter secret must not drive plugin code)", ep.path, rec.Code)
		}
		if rec := fx1Do(srv, ep.method, ep.path, "", ep.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a secret = %d, want 401", ep.path, rec.Code)
		}
		// The right secret gets past authentication (the stub runtime may then
		// fail for unrelated reasons, but never with 401).
		if rec := fx1Do(srv, ep.method, ep.path, fx1ControlSecret, ep.body); rec.Code == http.StatusUnauthorized {
			t.Fatalf("%s with the CONTROL secret = 401, want it to authenticate", ep.path)
		}
	}
}

func TestControlSecretIsRejectedOnHookEndpoints(t *testing.T) {
	srv := fx1Server(t, ServerConfig{HookSecret: []byte(fx1HookSecret), ControlSecret: []byte(fx1ControlSecret)})
	for _, ep := range fx1HookEndpoints {
		if rec := fx1Do(srv, ep.method, ep.path, fx1ControlSecret, ep.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s with the CONTROL secret = %d, want 401", ep.path, rec.Code)
		}
		if rec := fx1Do(srv, ep.method, ep.path, fx1HookSecret, ep.body); rec.Code != http.StatusOK {
			t.Fatalf("%s with the HOOK secret = %d, want 200 (%s)", ep.path, rec.Code, rec.Body.String())
		}
	}
}

// TestInternalOnlyFallsBackEverywhere mirrors cmd/urmail-plugin-host wiring: a
// deployment that only sets URMAIL_PLUGIN_INTERNAL_SECRET resolves both scoped
// secrets to it, so every endpoint keeps working until the split is completed.
func TestInternalOnlyFallsBackEverywhere(t *testing.T) {
	env := map[string]string{pluginsecret.EnvInternal: "legacy-internal-secret-cccccccccccccc"}
	getenv := func(k string) string { return env[k] }
	hook := pluginsecret.Hook(getenv, quietLogger())
	control := pluginsecret.HostControl(getenv, quietLogger())
	if hook != env[pluginsecret.EnvInternal] || control != env[pluginsecret.EnvInternal] {
		t.Fatalf("fallback not applied: hook=%q control=%q", hook, control)
	}
	srv := fx1Server(t, ServerConfig{HookSecret: []byte(hook), ControlSecret: []byte(control)})
	for _, ep := range append(append([]struct{ method, path, body string }{}, fx1HookEndpoints...), fx1ControlEndpoints...) {
		if rec := fx1Do(srv, ep.method, ep.path, hook, ep.body); rec.Code == http.StatusUnauthorized {
			t.Fatalf("%s must authenticate with the INTERNAL fallback", ep.path)
		}
	}

	// The legacy single-secret ServerConfig field behaves the same way.
	legacy := fx1Server(t, ServerConfig{InternalSecret: []byte("one-secret-for-all-dddddddddddddddddd")})
	for _, ep := range append(append([]struct{ method, path, body string }{}, fx1HookEndpoints...), fx1ControlEndpoints...) {
		if rec := fx1Do(legacy, ep.method, ep.path, "one-secret-for-all-dddddddddddddddddd", ep.body); rec.Code == http.StatusUnauthorized {
			t.Fatalf("%s must authenticate in legacy single-secret mode", ep.path)
		}
	}
}

func TestUnconfiguredSecretsRejectEverything(t *testing.T) {
	srv := fx1Server(t, ServerConfig{})
	for _, ep := range append(append([]struct{ method, path, body string }{}, fx1HookEndpoints...), fx1ControlEndpoints...) {
		for _, secret := range []string{"", "anything"} {
			if rec := fx1Do(srv, ep.method, ep.path, secret, ep.body); rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s with secret %q on an unconfigured host = %d, want 401", ep.path, secret, rec.Code)
			}
		}
	}
}

func fx1SignedEvent(t *testing.T, srv *Server, secret string) *httptest.ResponseRecorder {
	t.Helper()
	body := []byte(`not json`)
	now := time.Now()
	sig, err := webhooks.Sign([]byte(secret), "msg-1", now, body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/events/plug-one", strings.NewReader(string(body)))
	req.Header.Set("webhook-id", "msg-1")
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", sig)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// handleEvent without a per-plugin EventSecret must verify the signature with
// the CONTROL secret, never the HOOK secret the milters hold.
func TestEventFallbackSecretIsControlNotHook(t *testing.T) {
	srv := fx1Server(t, ServerConfig{HookSecret: []byte(fx1HookSecret), ControlSecret: []byte(fx1ControlSecret)})

	if rec := fx1SignedEvent(t, srv, fx1HookSecret); rec.Code != http.StatusUnauthorized {
		t.Fatalf("event signed with the HOOK secret = %d, want 401", rec.Code)
	}
	// A valid CONTROL signature passes verification; the junk body is then
	// rejected with 400 (not 401), which proves the signature was accepted.
	if rec := fx1SignedEvent(t, srv, fx1ControlSecret); rec.Code != http.StatusBadRequest {
		t.Fatalf("event signed with the CONTROL secret = %d, want 400 (signature accepted, body invalid): %s", rec.Code, rec.Body.String())
	}

	// A host with only a HOOK secret has no event fallback at all.
	hookOnly := fx1Server(t, ServerConfig{HookSecret: []byte(fx1HookSecret)})
	if rec := fx1SignedEvent(t, hookOnly, fx1HookSecret); rec.Code != http.StatusUnauthorized {
		t.Fatalf("hook-only host accepted an event signed with the HOOK secret: %d", rec.Code)
	}
}

// B2: the milters have no database, so they learn the fail-closed stages from
// GET /_internal/stage-policy.
func TestStagePolicyEndpointListsFailClosedStages(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "guard",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.submission@1", SecurityCritical: true, FailPolicy: "fail-closed", Enabled: true},
			{Approved: true, Stage: "smtp.inbound@1", SecurityCritical: true, FailPolicy: "fail_closed", Enabled: true},
			// None of the following protects a stage.
			{Approved: true, Stage: "auth.before_login@1", SecurityCritical: false, FailPolicy: "fail-closed", Enabled: true},
			{Approved: false, Stage: "message.before_store@1", SecurityCritical: true, FailPolicy: "fail-closed", Enabled: true},
			{Approved: true, Stage: "mail.compose.before_send@1", SecurityCritical: true, FailPolicy: "fail-closed", Enabled: false},
			{Approved: true, Stage: "mail.message.render_meta@1", SecurityCritical: true, FailPolicy: "fail-open", Enabled: true},
		},
	})
	srv := NewServer(m, ServerConfig{HookSecret: []byte(fx1HookSecret), ControlSecret: []byte(fx1ControlSecret), Logger: quietLogger()})

	rec := fx1Do(srv, http.MethodGet, "/_internal/stage-policy", fx1HookSecret, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		FailClosedStages []string `json:"fail_closed_stages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out.FailClosedStages, ","); got != "smtp.inbound@1,smtp.submission@1" {
		t.Fatalf("fail_closed_stages = %q", got)
	}

	// With no fail-closed hook the member is still present (an empty array,
	// not absent) so the milter can tell "none" from "host too old to say".
	empty := NewServer(NewHostManager(quietLogger(), nil), ServerConfig{HookSecret: []byte(fx1HookSecret), Logger: quietLogger()})
	rec = fx1Do(empty, http.MethodGet, "/_internal/stage-policy", fx1HookSecret, "")
	if !strings.Contains(rec.Body.String(), `"fail_closed_stages":[]`) {
		t.Fatalf("empty policy body = %s, want an explicit empty array", rec.Body.String())
	}
}

func TestRetiredHookEndpointsUnavailable(t *testing.T) {
	const secret = "hook-secret"
	srv := fx1Server(t, ServerConfig{HookSecret: []byte(secret)})
	for _, path := range []string{
		"/_internal/filters/mail.message.render_meta",
		"/_internal/hook-actions/mail.after_send",
		"/_internal/hooks/mail.message.render_meta@1",
	} {
		if rec := fx1Do(srv, http.MethodPost, path, secret, "{}"); rec.Code != http.StatusNotFound {
			t.Fatalf("POST %s = %d, want 404", path, rec.Code)
		}
	}
}
