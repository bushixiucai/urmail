package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
)

type stubHostControlStore struct {
	plugins        []HostControlPluginItem
	safeModeStages map[string]string
	packages       map[string][]byte
	eventCh        chan string
	lastStatusID   string
	lastStatus     string
	lastError      string
	incompatID     string
	incompatReport *contracts.CompatibilityReport
}

func (s *stubHostControlStore) ListEnabledHostPlugins(_ context.Context) (HostControlPluginsResponse, error) {
	return HostControlPluginsResponse{
		Plugins:        s.plugins,
		SafeModeStages: s.safeModeStages,
	}, nil
}

func (s *stubHostControlStore) GetPluginPackageBytes(_ context.Context, pluginID, version string) ([]byte, error) {
	b, ok := s.packages[pluginID+"@"+version]
	if !ok {
		return nil, plugin.ErrPackageNotFound
	}
	return b, nil
}

func (s *stubHostControlStore) SubscribePluginEvents(_ context.Context) (<-chan string, error) {
	return s.eventCh, nil
}

func (s *stubHostControlStore) ReportPluginStatus(_ context.Context, pluginID, status, lastError string) error {
	s.lastStatusID = pluginID
	s.lastStatus = status
	s.lastError = lastError
	return nil
}

func (s *stubHostControlStore) ReportPluginIncompatible(_ context.Context, pluginID string, report contracts.CompatibilityReport) error {
	s.incompatID = pluginID
	s.incompatReport = &report
	return nil
}

func newTestHostControlEngine(store PluginHostControlStore, secret string) http.Handler {
	return NewPluginSocketHandler(newTestHostControlMainListener(store, secret))
}

// newTestHostControlMainListener is the engine as served on the main (network) listener,
// i.e. without the plugin-socket marker.
func newTestHostControlMainListener(store PluginHostControlStore, secret string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPluginHostControlRoutes(r.Group("/api/plugin/v1/_host"), PluginHostControlDeps{
		InternalSecret: secret,
		Store:          store,
	})
	return r
}

func TestPluginHostControlIs404OnMainListener(t *testing.T) {
	r := newTestHostControlMainListener(&stubHostControlStore{}, "top-secret")
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/plugins", nil)
	// Even a correct secret must not reach the control plane off the plugin socket.
	req.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for _host on the main listener, got %d: %s", w.Code, w.Body.String())
	}
}

func TestPluginHostControlSecretPrefersDedicatedEnv(t *testing.T) {
	t.Setenv("URMAIL_PLUGIN_INTERNAL_SECRET", "internal")
	t.Setenv("URMAIL_PLUGIN_HOST_CONTROL_SECRET", "")
	if got := pluginHostControlSecret(nil); got != "internal" {
		t.Fatalf("expected fallback to internal secret, got %q", got)
	}
	t.Setenv("URMAIL_PLUGIN_HOST_CONTROL_SECRET", "control")
	if got := pluginHostControlSecret(nil); got != "control" {
		t.Fatalf("expected dedicated control secret, got %q", got)
	}
}

func TestPluginHostControlAuth(t *testing.T) {
	store := &stubHostControlStore{}
	r := newTestHostControlEngine(store, "top-secret")

	// Missing secret -> 401
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/plugins", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", w.Code)
	}

	// Wrong secret -> 401
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/plugins", nil)
	req2.Header.Set("X-Urmail-Internal-Secret", "wrong")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong secret, got %d", w2.Code)
	}

	// Valid secret -> 200
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/plugins", nil)
	req3.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid secret, got %d: %s", w3.Code, w3.Body.String())
	}
}

func TestPluginHostControlEndpoints(t *testing.T) {
	store := &stubHostControlStore{
		plugins: []HostControlPluginItem{
			{
				ID:                "external-mail",
				ActiveVersion:     "1.2.0",
				Digest:            "sha256:abc",
				OAuthClientID:     "urc_ext",
				OAuthClientSecret: "urs_ext",
				ConfigJSON:        json.RawMessage(`{"allow_private_endpoints":true}`),
				EventSecret:       "top-secret",
			},
		},
		safeModeStages: map[string]string{
			"auth_login": `{"plugin_id":"broken"}`,
		},
		packages: map[string][]byte{
			"external-mail@1.2.0": []byte("urplug-binary-bytes"),
		},
		eventCh: make(chan string, 1),
	}
	r := newTestHostControlEngine(store, "top-secret")

	// 1. GET /plugins
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/plugins", nil)
	req.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /plugins failed: %d %s", w.Code, w.Body.String())
	}
	var listResp HostControlPluginsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode /plugins: %v", err)
	}
	if len(listResp.Plugins) != 1 || listResp.Plugins[0].OAuthClientSecret != "urs_ext" {
		t.Fatalf("unexpected /plugins payload: %+v", listResp)
	}
	if listResp.SafeModeStages["auth_login"] == "" {
		t.Fatalf("expected safe_mode_stages in /plugins response")
	}

	// 2. GET /plugins/:id/package/:version
	wPkg := httptest.NewRecorder()
	reqPkg := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/plugins/external-mail/package/1.2.0", nil)
	reqPkg.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	r.ServeHTTP(wPkg, reqPkg)
	if wPkg.Code != http.StatusOK || wPkg.Body.String() != "urplug-binary-bytes" {
		t.Fatalf("GET /package failed: %d %q", wPkg.Code, wPkg.Body.String())
	}

	// 3. POST /plugins/:id/status
	wSt := httptest.NewRecorder()
	reqSt := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/plugin/v1/_host/plugins/external-mail/status", bytes.NewBufferString(`{"status":"degraded","last_error":"boom"}`))
	reqSt.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	reqSt.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wSt, reqSt)
	if wSt.Code != http.StatusOK || store.lastStatusID != "external-mail" || store.lastStatus != "degraded" || store.lastError != "boom" {
		t.Fatalf("POST /status failed: code=%d store=%+v", wSt.Code, store)
	}

	// 4. POST /plugins/:id/incompatible
	wInc := httptest.NewRecorder()
	reqInc := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/plugin/v1/_host/plugins/external-mail/incompatible", bytes.NewBufferString(`{"compatible":false,"checked_core_ver":"1.0.0"}`))
	reqInc.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	reqInc.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wInc, reqInc)
	if wInc.Code != http.StatusOK || store.incompatID != "external-mail" || store.incompatReport == nil {
		t.Fatalf("POST /incompatible failed: code=%d store=%+v", wInc.Code, store)
	}

	// 5. GET /events SSE
	store.eventCh <- "external-mail"
	close(store.eventCh)
	wSSE := httptest.NewRecorder()
	reqSSE := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/plugin/v1/_host/events", nil)
	reqSSE.Header.Set("X-Urmail-Internal-Secret", "top-secret")
	r.ServeHTTP(wSSE, reqSSE)
	if wSSE.Code != http.StatusOK {
		t.Fatalf("GET /events failed: %d", wSSE.Code)
	}
	if ct := wSSE.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}
	sc := bufio.NewScanner(wSSE.Body)
	var sawEvent, sawData bool
	for sc.Scan() {
		line := sc.Text()
		if line == "event: plugin_changed" {
			sawEvent = true
		}
		if strings.Contains(line, `"plugin_id":"external-mail"`) {
			sawData = true
		}
	}
	if !sawEvent || !sawData {
		t.Fatalf("expected SSE plugin_changed event & data, got body:\n%s", wSSE.Body.String())
	}
}
