package gateway

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/pluginsecret"
	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

const (
	wiringInternal = "wiring-internal-secret-aaaaaaaaaaaaaaaa"
	wiringControl  = "wiring-control-secret-bbbbbbbbbbbbbbbbb"
	wiringHook     = "wiring-hook-secret-cccccccccccccccccc"
)

func setWiringEnv(t *testing.T, internal, control, hook string) {
	t.Helper()
	t.Setenv(pluginsecret.EnvInternal, internal)
	t.Setenv(pluginsecret.EnvHostControl, control)
	t.Setenv(pluginsecret.EnvHook, hook)
}

// hostProbe is one plugin-host /_internal/* endpoint, tagged with the secret
// family that is supposed to guard it.
type hostProbe struct {
	name   string
	method string
	path   string
	body   string
	// control is true for the CONTROL-guarded endpoints (call, actions).
	control bool
}

var hostProbes = []hostProbe{
	{name: "call", method: http.MethodPost, path: "/_internal/call/no-such-plugin", body: `{}`, control: true},
	{name: "actions", method: http.MethodPost, path: "/_internal/actions/no-such-plugin/act", body: `{}`, control: true},
	{name: "hooks", method: http.MethodPost, path: "/_internal/hooks/smtp.inbound@1", body: `{}`},
	{name: "filters", method: http.MethodPost, path: "/_internal/filters/mail.message.render_meta", body: `{}`},
	{name: "hook-actions", method: http.MethodPost, path: "/_internal/hook-actions/mail.message.render_meta", body: `{}`},
	{name: "stage-policy", method: http.MethodGet, path: "/_internal/stage-policy"},
}

// probeStatus sends the probe with the given secret and returns the status. 401
// means the secret was rejected; anything else means authentication passed (the
// plugin / stage itself does not exist).
func probeStatus(t *testing.T, base string, p hostProbe, secret string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), p.method, base+p.path, strings.NewReader(p.body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("X-Internal-Secret", secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// newWiringHost builds the plugin host exactly like cmd/urmail-plugin-host does:
// both scoped secrets resolve through pluginsecret.
func newWiringHost(t *testing.T) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := pluginhost.NewHostManager(logger, nil)
	srv := pluginhost.NewServer(mgr, pluginhost.ServerConfig{
		HookSecret:    []byte(pluginsecret.Hook(nil, logger)),
		ControlSecret: []byte(pluginsecret.HostControl(nil, logger)),
		Logger:        logger,
	})
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts
}

func controlListOK(t *testing.T, gatewayURL, secret string) bool {
	t.Helper()
	src := &pluginhost.HTTPPluginSource{GatewayURL: gatewayURL, InternalSecret: secret, CoreVersion: "2.0.0"}
	_, err := src.ListEnabledPlugins(context.Background())
	return err == nil
}

// recordingTransport wraps the default transport and remembers, for each
// request path, the secret the gateway presented and the host's status.
type recordingTransport struct {
	mu      sync.Mutex
	secrets []string
	status  []int
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.secrets = append(r.secrets, req.Header.Get("X-Internal-Secret"))
	if err == nil {
		r.status = append(r.status, resp.StatusCode)
	}
	return resp, err
}

func (r *recordingTransport) last() (secret string, status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.secrets) == 0 || len(r.status) == 0 {
		return "", 0
	}
	return r.secrets[len(r.secrets)-1], r.status[len(r.status)-1]
}

// gatewayCallStatus drives the two gateway -> host control forwarders against a
// real plugin host and returns the host's status for each.
func gatewayCallStatus(t *testing.T, hostURL string) (callSecret string, callStatus int, actionSecret string, actionStatus int) {
	t.Helper()

	// /api/plugin/v1/capabilities/:capability/*path -> host /_internal/call.
	rec := &recordingTransport{}
	r := newTestPluginHostRouter(PluginHostDeps{
		Authenticator: &stubPluginAuth{tokens: map[string]PluginIdentity{
			"tok": {PluginID: "caller-plug", ApprovedScopes: []string{"capability:ai.summarize"}},
		}},
		Store:                   newStubPluginHostStore(PluginSelfConfig{}),
		PluginHostBaseURL:       hostURL,
		PluginHostControlSecret: pluginsecret.HostControl(nil, nil),
		Capabilities: &stubCapResolver{
			providers: []plugin.CapabilityProviderRecord{{PluginID: "no-such-plugin", Enabled: true}},
		},
		HTTPClient: &http.Client{Transport: rec},
	})
	doPluginReq(r, http.MethodGet, "/capabilities/ai.summarize/run", "tok", nil)
	callSecret, callStatus = rec.last()

	// /_internal/actions: open API forwarder.
	arec := &recordingTransport{}
	_, _, err := forwardPluginActionToHost(context.Background(), &OpenAPIDeps{
		PluginHostBaseURL:    hostURL,
		PluginHostHTTPClient: &http.Client{Transport: arec},
	}, "no-such-plugin", "act", []byte(`{}`))
	if err != nil {
		t.Fatalf("forwardPluginActionToHost: %v", err)
	}
	actionSecret, actionStatus = arec.last()
	return callSecret, callStatus, actionSecret, actionStatus
}

// TestPluginSecretWiring_StrictSeparation proves each chain uses its own secret
// and the three are not interchangeable: HOOK opens only the hook endpoints,
// CONTROL opens only call/actions, INTERNAL opens neither once the scoped
// secrets exist.
func TestPluginSecretWiring_StrictSeparation(t *testing.T) {
	setWiringEnv(t, wiringInternal, wiringControl, wiringHook)
	host := newWiringHost(t)

	for _, p := range hostProbes {
		allowed, denied := wiringHook, wiringControl
		if p.control {
			allowed, denied = wiringControl, wiringHook
		}
		if got := probeStatus(t, host.URL, p, allowed); got == http.StatusUnauthorized {
			t.Errorf("%s: its own secret must authenticate, got %d", p.name, got)
		}
		if got := probeStatus(t, host.URL, p, denied); got != http.StatusUnauthorized {
			t.Errorf("%s: the other scoped secret must be rejected, got %d", p.name, got)
		}
		if got := probeStatus(t, host.URL, p, wiringInternal); got != http.StatusUnauthorized {
			t.Errorf("%s: INTERNAL must be rejected when scoped secrets exist, got %d", p.name, got)
		}
		if got := probeStatus(t, host.URL, p, ""); got != http.StatusUnauthorized {
			t.Errorf("%s: missing secret must be rejected, got %d", p.name, got)
		}
	}

	// The gateway's own forwarders must present the CONTROL secret (not HOOK)
	// and the host must accept them.
	callSecret, callStatus, actionSecret, actionStatus := gatewayCallStatus(t, host.URL)
	if callSecret != wiringControl || actionSecret != wiringControl {
		t.Fatalf("gateway must present the CONTROL secret to call/actions, got call=%q actions=%q", callSecret, actionSecret)
	}
	if callStatus == http.StatusUnauthorized || actionStatus == http.StatusUnauthorized {
		t.Fatalf("host rejected the gateway's CONTROL secret: call=%d actions=%d", callStatus, actionStatus)
	}

	// Control chain: plugin host -> gateway control plane (/_host/*).
	gw := httptest.NewServer(newTestHostControlEngine(&stubHostControlStore{}, pluginHostControlSecret(nil)))
	t.Cleanup(gw.Close)
	if !controlListOK(t, gw.URL, pluginsecret.HostControl(nil, nil)) {
		t.Fatal("control secret must authenticate the control plane")
	}
	if controlListOK(t, gw.URL, wiringInternal) {
		t.Fatal("INTERNAL secret must NOT authenticate the control plane")
	}
	if controlListOK(t, gw.URL, wiringHook) {
		t.Fatal("HOOK secret must NOT authenticate the control plane")
	}
}

// TestPluginSecretWiring_HookOnlyCannotDriveControl: a deployment that only has
// the (milter-shared) HOOK secret must not be able to reach call/actions, and the
// gateway must not paper over the gap by sending HOOK there.
func TestPluginSecretWiring_HookOnlyCannotDriveControl(t *testing.T) {
	setWiringEnv(t, "", wiringControl, wiringHook)
	host := newWiringHost(t)
	// Gateway process misconfigured with only HOOK: nothing to present on call/actions.
	t.Setenv(pluginsecret.EnvHostControl, "")
	t.Setenv(pluginsecret.EnvInternal, "")
	_, callStatus, _, actionStatus := gatewayCallStatus(t, host.URL)
	if callStatus != http.StatusUnauthorized || actionStatus != http.StatusUnauthorized {
		t.Fatalf("without a CONTROL secret the gateway must be refused by the host, got call=%d actions=%d", callStatus, actionStatus)
	}
}

// TestPluginSecretWiring_InternalOnlyFallback keeps pre-split deployments working:
// with only URMAIL_PLUGIN_INTERNAL_SECRET set, every chain falls back to it.
func TestPluginSecretWiring_InternalOnlyFallback(t *testing.T) {
	setWiringEnv(t, wiringInternal, "", "")
	host := newWiringHost(t)

	for _, p := range hostProbes {
		if got := probeStatus(t, host.URL, p, wiringInternal); got == http.StatusUnauthorized {
			t.Errorf("%s: INTERNAL-only deployment must accept the internal secret, got %d", p.name, got)
		}
		if got := probeStatus(t, host.URL, p, wiringHook); got != http.StatusUnauthorized {
			t.Errorf("%s: an unrelated secret must still be rejected, got %d", p.name, got)
		}
	}

	callSecret, callStatus, actionSecret, actionStatus := gatewayCallStatus(t, host.URL)
	if callSecret != wiringInternal || actionSecret != wiringInternal {
		t.Fatalf("INTERNAL-only gateway must fall back to INTERNAL, got call=%q actions=%q", callSecret, actionSecret)
	}
	if callStatus == http.StatusUnauthorized || actionStatus == http.StatusUnauthorized {
		t.Fatalf("INTERNAL-only: host rejected the fallback secret: call=%d actions=%d", callStatus, actionStatus)
	}

	gw := httptest.NewServer(newTestHostControlEngine(&stubHostControlStore{}, pluginHostControlSecret(nil)))
	t.Cleanup(gw.Close)
	if !controlListOK(t, gw.URL, pluginsecret.HostControl(nil, nil)) {
		t.Fatal("INTERNAL-only deployment: control plane must accept the internal secret")
	}
	if controlListOK(t, gw.URL, wiringControl) {
		t.Fatal("an unrelated secret must be rejected by the control plane")
	}

	// The fallback is reported (so callers log it) ...
	if _, fellBack := pluginsecret.Resolve(nil, pluginsecret.EnvHostControl, pluginsecret.EnvInternal, nil); !fellBack {
		t.Fatal("CONTROL resolution must report that it fell back to INTERNAL")
	}
	if _, fellBack := pluginsecret.Resolve(nil, pluginsecret.EnvHook, pluginsecret.EnvInternal, nil); !fellBack {
		t.Fatal("HOOK resolution must report that it fell back to INTERNAL")
	}
}

// TestPluginSecretWiring_FallbackWarnsOnce: the fallback warning fires once per
// primary variable no matter how often the secret is resolved (the gateway
// resolves it on every action forward).
func TestPluginSecretWiring_FallbackWarnsOnce(t *testing.T) {
	const primary = "URMAIL_TEST_WIRING_UNIQUE_PRIMARY_SECRET"
	env := func(k string) string {
		if k == pluginsecret.EnvInternal {
			return wiringInternal
		}
		return ""
	}
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	for i := 0; i < 5; i++ {
		if v, fellBack := pluginsecret.Resolve(env, primary, pluginsecret.EnvInternal, logger); v != wiringInternal || !fellBack {
			t.Fatalf("fallback resolve = %q, %v", v, fellBack)
		}
	}
	if n := strings.Count(buf.String(), primary); n != 1 {
		t.Fatalf("expected exactly one fallback warning, got %d: %s", n, buf.String())
	}
}

// TestPluginSecretWiring_UnsetFailsClosed: with no secret at all the control
// plane rejects everything instead of accepting an empty credential.
func TestPluginSecretWiring_UnsetFailsClosed(t *testing.T) {
	setWiringEnv(t, "", "", "")
	gw := httptest.NewServer(newTestHostControlEngine(&stubHostControlStore{}, pluginHostControlSecret(nil)))
	t.Cleanup(gw.Close)
	if controlListOK(t, gw.URL, "") {
		t.Fatal("empty secret must not authenticate the control plane")
	}
}
