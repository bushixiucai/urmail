package pluginhost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	extism "github.com/extism/go-sdk"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/platform/webhooks"
)

const testPluginSource = `package main

import (
	"encoding/base64"
	"encoding/json"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

//go:wasmexport handle_http
func handleHTTP() int32 {
	var req plugingo.HTTPRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 400})
	}

	switch req.Path {
	case "/p/api/ping":
		plugingo.Log("info", "ping called", map[string]any{"method": req.Method})
		rnd := plugingo.RandomBytes(8)
		now := plugingo.NowUnix()
		body, _ := json.Marshal(map[string]any{
			"ok":      true,
			"version": "1.0.0",
			"now":     now,
			"rnd_len": len(rnd),
		})
		return plugingo.OutputJSON(plugingo.HTTPResponse{
			Status:  200,
			Headers: map[string]string{"Content-Type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString(body),
		})

	case "/p/api/host-call":
		apiResp, err := plugingo.HostAPICall(plugingo.HostAPICallRequest{
			Method: "GET",
			Path:   "/api/plugin/v1/self/config",
		})
		if err != nil {
			return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 500})
		}
		return plugingo.OutputJSON(plugingo.HTTPResponse{
			Status:  apiResp.Status,
			Headers: map[string]string{"Content-Type": "application/json"},
			BodyB64: apiResp.BodyB64,
		})

	case "/p/api/kv":
		_, _ = plugingo.KVPut(plugingo.KVPutRequest{
			Key:      "greeting",
			ValueB64: base64.StdEncoding.EncodeToString([]byte("hello-kv")),
		})
		got, _ := plugingo.KVGet("greeting")
		list, _ := plugingo.KVList(plugingo.KVListRequest{Prefix: "greet"})
		_, _ = plugingo.KVDelete("greeting")
		body, _ := json.Marshal(map[string]any{
			"found":     got.Found,
			"value_b64": got.ValueB64,
			"keys":      list.Keys,
		})
		return plugingo.OutputJSON(plugingo.HTTPResponse{
			Status:  200,
			Headers: map[string]string{"Content-Type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString(body),
		})

	case "/p/api/outbound":
		var target struct {
			URL string ` + "`json:\"url\"`" + `
		}
		rawBody, _ := base64.StdEncoding.DecodeString(req.BodyB64)
		_ = json.Unmarshal(rawBody, &target)
		resp, err := plugingo.DoHTTPRequest(plugingo.OutboundHTTPRequest{
			Method: "GET",
			URL:    target.URL,
		})
		if err != nil {
			return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 500})
		}
		out, _ := json.Marshal(resp)
		status := 200
		if resp.Error != "" {
			status = 403
		}
		return plugingo.OutputJSON(plugingo.HTTPResponse{
			Status:  status,
			Headers: map[string]string{"Content-Type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString(out),
		})

	case "/p/api/spin":
		for {
		}

	case "/p/api/trap":
		panic("intentional test trap")

	case "/p/api/oom":
		// Exceed 16MB memory cap
		_ = make([]byte, 32<<20)
		return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 200})
	}

	return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 404})
}

//go:wasmexport on_event
func onEvent() int32 {
	var env plugingo.EventEnvelope
	if err := plugingo.InputJSON(&env); err != nil {
		return plugingo.OutputJSON(plugingo.EventResponse{OK: false, Error: err.Error()})
	}
	if env.EventType == "" {
		return plugingo.OutputJSON(plugingo.EventResponse{OK: false, Error: "missing event_type"})
	}
	return plugingo.OutputJSON(plugingo.EventResponse{OK: true})
}

//go:wasmexport on_action
func onAction() int32 {
	var req plugingo.ActionRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.ActionResponse{OK: false, Error: err.Error()})
	}
	data, _ := json.Marshal(map[string]string{"action": req.ActionID})
	return plugingo.OutputJSON(plugingo.ActionResponse{
		OK:         true,
		MessageKey: "plugin.test.ok",
		Data:       data,
	})
}

//go:wasmexport on_tick
func onTick() int32 {
	var req plugingo.TickRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.TickResponse{OK: false, Error: err.Error()})
	}
	if req.TickName == "slow" {
		// Burn CPU briefly or call host outbound
		_, _ = plugingo.DoHTTPRequest(plugingo.OutboundHTTPRequest{
			Method:    "GET",
			URL:       "http://tick.example.test/slow",
			TimeoutMS: 500,
		})
	}
	return plugingo.OutputJSON(plugingo.TickResponse{OK: true})
}

//go:wasmexport on_config_changed
func onConfigChanged() int32 {
	return plugingo.OutputJSON(plugingo.StatusResponse{OK: true})
}

func main() {}
`

func buildTestWasm(t *testing.T, source string) []byte {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	dir := t.TempDir()
	sdkDir := filepath.Join(repoRoot, "sdk", "plugin-go")
	goMod := fmt.Sprintf("module testplugin\n\ngo 1.24\n\nrequire github.com/urApps-app/urmail/sdk/plugin-go v0.0.0\n\nreplace github.com/urApps-app/urmail/sdk/plugin-go => %s\n", sdkDir)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(source), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	outWasm := filepath.Join(dir, "plugin.wasm")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-mod=mod", "-buildmode=c-shared", "-o", outWasm, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile wasip1 plugin: %v\n%s", err, string(out))
	}

	wasmBytes, err := os.ReadFile(outWasm)
	if err != nil {
		t.Fatalf("read plugin.wasm: %v", err)
	}
	return wasmBytes
}

// withV4Defaults fills in the fields every schema_version 4 manifest must carry
// (compatibility.core_sdk) plus the three baseline host capabilities the test
// plugins rely on, so individual tests only spell out what they exercise.
func withV4Defaults(manifest ManifestV2) ManifestV2 {
	if manifest.SchemaVersion == 0 {
		manifest.SchemaVersion = 4
	}
	if manifest.Compatibility == nil {
		manifest.Compatibility = &contracts.PluginCompatInput{UrmailVersion: ">=1.0.0"}
	} else {
		c := *manifest.Compatibility
		manifest.Compatibility = &c
	}
	if manifest.Compatibility.CoreSDK == "" {
		manifest.Compatibility.CoreSDK = "^2.0.0"
	}
	if len(manifest.HostCapabilities) == 0 {
		manifest.HostCapabilities = []string{"core:api@1", "core:kv@1", "net:http@1"}
	}
	return manifest
}

func buildTestURPlug(t *testing.T, manifest ManifestV2, wasmBytes []byte, staticFiles map[string][]byte) []byte {
	t.Helper()
	manifest = withV4Defaults(manifest)
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	writeEntry := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(data)),
		}); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}

	writeEntry("manifest.json", manifestBytes)
	writeEntry("plugin.wasm", wasmBytes)
	writeEntry("signature", []byte("test-sig"))
	for rel, data := range staticFiles {
		writeEntry("static/"+rel, data)
	}

	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

type memKVStore struct {
	mu   sync.Mutex
	data map[string]map[string][]byte
}

func newMemKVStore() *memKVStore {
	return &memKVStore{data: make(map[string]map[string][]byte)}
}

func (m *memKVStore) Get(_ context.Context, pluginID, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[pluginID][key]
	return v, ok, nil
}

func (m *memKVStore) Put(_ context.Context, pluginID, key string, val []byte, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data[pluginID] == nil {
		m.data[pluginID] = make(map[string][]byte)
	}
	m.data[pluginID][key] = append([]byte(nil), val...)
	return nil
}

func (m *memKVStore) Delete(_ context.Context, pluginID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data[pluginID], key)
	return nil
}

func (m *memKVStore) List(_ context.Context, pluginID, prefix string, _ int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for k := range m.data[pluginID] {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func TestPluginHostEndToEnd(t *testing.T) {
	wasmBytes := buildTestWasm(t, testPluginSource)
	sum := sha256.Sum256(wasmBytes)
	digest := hex.EncodeToString(sum[:])

	manifest := ManifestV2{
		ID:      "test-plugin",
		Name:    "Test Plugin",
		Version: "1.0.0",
		Wasm: WasmConfig{
			MemoryMaxMB:   32,
			CallTimeoutMS: 400,
			TickTimeoutMS: 2000,
			MaxInstances:  2,
		},
		Routes: []RouteSpec{
			{Path: "/p/static", Kind: "static", Auth: "public"},
			{Path: "/p/api", Kind: "http", Auth: "public"},
		},
		AllowedHosts: []string{"api.example.test"},
		Actions:      []ActionSpec{{ID: "test_conn"}},
	}
	pkgBytes := buildTestURPlug(t, manifest, wasmBytes, map[string][]byte{
		"index.html": []byte("<h1>Mini App</h1>"),
		"app.js":     []byte("console.log('ok');"),
	})

	// Mock urmail-gateway via in-memory RoundTripper for host_api_call (avoids TCP port binding in sandbox)
	var gotAuth, gotPluginHeader string
	gwClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotAuth = r.Header.Get("Authorization")
			gotPluginHeader = r.Header.Get("X-Plugin-ID")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"configured":true}`)),
			}, nil
		}),
	}
	_ = gwClient

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var statusEvents []string
	var statusMu sync.Mutex
	manager := NewHostManager(logger, func(pluginID, status, _ string) {
		statusMu.Lock()
		statusEvents = append(statusEvents, pluginID+":"+status)
		statusMu.Unlock()
	})
	defer manager.Close(context.Background())

	eventSecret := []byte("whsec_test_event_secret")
	internalSecret := []byte("internal_action_secret")

	spec := PluginSpec{
		PluginID:      "test-plugin",
		Version:       "1.0.0",
		Digest:        digest,
		Enabled:       true,
		PackageBytes:  pkgBytes,
		ApprovedHosts: []string{"api.example.test", "127.0.0.1"},
		GatewayURL:    "http://gateway.internal",
		GatewayClient: gwClient,
		TokenProvider: StaticTokenProvider{AccessToken: "tok_abc123"},
		AllowHTTP:     true,
		KVStore:       newMemKVStore(),
		EventSecret:   eventSecret,
		ConfigJSON:    []byte(`{"mode":"webhook"}`),
		ConfigDigest:  "cfg1",
	}

	if err := manager.LoadOrUpdate(context.Background(), spec); err != nil {
		t.Fatalf("LoadOrUpdate: %v", err)
	}

	srv := NewServer(manager, ServerConfig{
		InternalSecret: internalSecret,
		Logger:         logger,
	})

	doReq := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Healthz
	rec := doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}

	// 2. Static route serving + ETag 304
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/static/", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "<h1>Mini App</h1>" {
		t.Fatalf("static index = (%d, %q)", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	req304 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/static/", nil)
	req304.Header.Set("If-None-Match", etag)
	rec304 := doReq(req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("ETag 304 status = %d, want 304", rec304.Code)
	}

	// 3. handle_http + log + now_unix + random_bytes
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/api/ping", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rnd_len":8`) {
		t.Fatalf("ping = (%d, %s)", rec.Code, rec.Body.String())
	}

	// 4. host_api_call with OAuth Bearer injection
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/api/host-call", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Fatalf("host-call = (%d, %s)", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer tok_abc123" || gotPluginHeader != "test-plugin" {
		t.Fatalf("gateway headers = (%q, %q)", gotAuth, gotPluginHeader)
	}

	// 5. KV operations
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/api/kv", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"found":true`) {
		t.Fatalf("kv = (%d, %s)", rec.Code, rec.Body.String())
	}

	// 6. SSRF & unapproved host rejection
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_plugin/test-plugin/p/api/outbound", strings.NewReader(`{"url":"http://evil.example.test/steal"}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not in approved_hosts") {
		t.Fatalf("unapproved host = (%d, %s)", rec.Code, rec.Body.String())
	}

	// Even though 127.0.0.1 is in ApprovedHosts, SSRF guard must still block loopback!
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_plugin/test-plugin/p/api/outbound", strings.NewReader(`{"url":"http://127.0.0.1:18080/secret"}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "blocked") {
		t.Fatalf("ssrf loopback = (%d, %s)", rec.Code, rec.Body.String())
	}

	// 7. on_event with valid & invalid HMAC signature
	evPayload, _ := json.Marshal(plugingo.EventEnvelope{
		EventType: "message.received.v1",
		Payload:   json.RawMessage(`{"uid":42}`),
	})
	now := time.Now()
	sig, err := webhooks.Sign(eventSecret, "msg_1", now, evPayload)
	if err != nil {
		t.Fatalf("sign event: %v", err)
	}
	evReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/events/test-plugin", bytes.NewReader(evPayload))
	evReq.Header.Set("webhook-id", "msg_1")
	evReq.Header.Set("webhook-timestamp", fmt.Sprintf("%d", now.Unix()))
	evReq.Header.Set("webhook-signature", sig)
	evRec := doReq(evReq)
	if evRec.Code != http.StatusOK {
		t.Fatalf("event status = %d, want 200", evRec.Code)
	}

	badEvReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/events/test-plugin", bytes.NewReader(evPayload))
	badEvReq.Header.Set("webhook-id", "msg_1")
	badEvReq.Header.Set("webhook-timestamp", fmt.Sprintf("%d", now.Unix()))
	badEvReq.Header.Set("webhook-signature", "v1,bad")
	badEvRec := doReq(badEvReq)
	if badEvRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad event status = %d, want 401", badEvRec.Code)
	}

	// 8. on_action with valid & invalid internal secret
	actReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/actions/test-plugin/test_conn", strings.NewReader(`{}`))
	actReq.Header.Set("X-Internal-Secret", string(internalSecret))
	actRec := doReq(actReq)
	if actRec.Code != http.StatusOK || !strings.Contains(actRec.Body.String(), `"message_key":"plugin.test.ok"`) {
		t.Fatalf("action = (%d, %s)", actRec.Code, actRec.Body.String())
	}

	badActReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/actions/test-plugin/test_conn", strings.NewReader(`{}`))
	badActReq.Header.Set("X-Internal-Secret", "wrong")
	badActRec := doReq(badActReq)
	if badActRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad action status = %d, want 401", badActRec.Code)
	}

	// 9. Timeout cancellation & instance disposal (pool stays healthy afterwards)
	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/api/spin", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("spin timeout status = %d, want 502", rec.Code)
	}
	// Reset backoff for immediate next check
	rt, _ := manager.Get("test-plugin")
	rt.mu.Lock()
	rt.backoffUntil = time.Time{}
	rt.mu.Unlock()

	rec = doReq(httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_plugin/test-plugin/p/api/ping", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ping after spin status = %d, want 200", rec.Code)
	}

	// 10. Trap / OOM disposal & degraded status transition
	for i := 0; i < defaultDegradeThreshold; i++ {
		rt.mu.Lock()
		rt.backoffUntil = time.Time{}
		rt.mu.Unlock()
		path := "/p/api/trap"
		if i == 0 {
			path = "/p/api/oom"
		}
		_, err := manager.CallHTTP(context.Background(), "test-plugin", plugingo.HTTPRequest{
			Method: "GET",
			Path:   path,
		})
		if err == nil {
			t.Fatalf("expected error on %s", path)
		}
	}
	st := rt.Status()
	if st.Status != StatusDegraded {
		t.Fatalf("status = %q, want %q", st.Status, StatusDegraded)
	}
	_, err = manager.CallHTTP(context.Background(), "test-plugin", plugingo.HTTPRequest{Method: "GET", Path: "/p/api/ping"})
	if !errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("expected ErrPluginDegraded during backoff, got %v", err)
	}

	// 11. Hot reload (new version + unload)
	manifestV2 := manifest
	manifestV2.Version = "1.0.1"
	specV2 := spec
	specV2.Version = "1.0.1"
	specV2.PackageBytes = buildTestURPlug(t, manifestV2, wasmBytes, nil)
	if err := manager.LoadOrUpdate(context.Background(), specV2); err != nil {
		t.Fatalf("hot reload v1.0.1: %v", err)
	}
	rt2, ok := manager.Get("test-plugin")
	if !ok || rt2.Status().Version != "1.0.1" || rt2.Status().Status != StatusRunning {
		t.Fatalf("reloaded status = %+v", rt2.Status())
	}

	// Unload via Enabled=false
	specDisabled := specV2
	specDisabled.Enabled = false
	if err := manager.LoadOrUpdate(context.Background(), specDisabled); err != nil {
		t.Fatalf("unload: %v", err)
	}
	if _, ok := manager.Get("test-plugin"); ok {
		t.Fatalf("expected plugin to be unloaded")
	}
}

func TestSchedulerSingleFlightAndWatcherReconcile(t *testing.T) {
	wasmBytes := buildTestWasm(t, testPluginSource)
	sum := sha256.Sum256(wasmBytes)
	digest := hex.EncodeToString(sum[:])

	var hitCount atomic.Int32
	slowClient := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			hitCount.Add(1)
			time.Sleep(120 * time.Millisecond)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}

	manifest := ManifestV2{
		ID:      "tick-plugin",
		Version: "1.0.0",
		Wasm: WasmConfig{
			MemoryMaxMB:   32,
			CallTimeoutMS: 1000,
			TickTimeoutMS: 2000,
			MaxInstances:  2,
		},
		Ticks: []TickSpec{
			{Name: "slow", Interval: "20ms"},
		},
	}
	pkgBytes := buildTestURPlug(t, manifest, wasmBytes, nil)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager := NewHostManager(logger, nil)
	defer manager.Close(context.Background())

	scheduler := NewScheduler(manager, logger)
	scheduler.minInterval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	scheduler.Start(ctx)
	defer scheduler.Stop()

	src := &stubPluginSource{
		specs: []PluginSpec{
			{
				PluginID:       "tick-plugin",
				Version:        "1.0.0",
				Digest:         digest,
				Enabled:        true,
				PackageBytes:   pkgBytes,
				ApprovedHosts:  []string{"tick.example.test"},
				AllowHTTP:      true,
				OutboundClient: slowClient,
				SSRFGuard: &ssrf.Guard{
					AllowHTTP: true,
					LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
						return []net.IP{net.ParseIP("93.184.216.34")}, nil
					},
				},
			},
		},
	}

	watcher := NewWatcher(src, nil, manager, scheduler, time.Minute, logger)
	if err := watcher.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	// Wait ~150ms while interval is 20ms and each tick takes 120ms.
	// Single-flight guard must prevent overlapping ticks (1-2 hits, never 6-7).
	time.Sleep(150 * time.Millisecond)
	hits := hitCount.Load()
	if hits < 1 || hits > 2 {
		t.Fatalf("expected 1-2 single-flight tick hits in 150ms, got %d", hits)
	}

	// Verify Watcher unloads plugin when removed from source
	src.specs = nil
	if err := watcher.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile unload: %v", err)
	}
	if len(manager.ListIDs()) != 0 {
		t.Fatalf("expected 0 loaded plugins after unload, got %v", manager.ListIDs())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type stubPluginSource struct {
	specs []PluginSpec
}

func (s *stubPluginSource) ListEnabledPlugins(context.Context) ([]PluginSpec, error) {
	return append([]PluginSpec(nil), s.specs...), nil
}

func TestHostEnvHTTPKVGetAndList(t *testing.T) {
	env := &HostEnv{
		PluginID:                 "test-plugin",
		ApprovedHostCapabilities: []string{"core:kv@1", "core:api@1"},
		GatewayURL:               "http://gateway.local",
		TokenProvider:            StaticTokenProvider{AccessToken: "tok"},
		GatewayClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/plugin/v1/kv/secret" {
					body := `{"key":"secret","value_b64":"` + base64.StdEncoding.EncodeToString([]byte("abc123")) + `"}`
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				}
				if r.URL.Path == "/api/plugin/v1/kv" {
					body := `{"entries":[{"key":"k1"},{"key":"k2"}]}`
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
			}),
		},
	}

	getResp := env.handleKVGet(context.Background(), []byte(`{"key":"secret"}`))
	if getResp.Error != "" || !getResp.Found || getResp.ValueB64 != base64.StdEncoding.EncodeToString([]byte("abc123")) {
		t.Fatalf("unexpected KVGet response: %+v", getResp)
	}

	listResp := env.handleKVList(context.Background(), []byte(`{}`))
	if listResp.Error != "" || len(listResp.Keys) != 2 || listResp.Keys[0] != "k1" || listResp.Keys[1] != "k2" {
		t.Fatalf("unexpected KVList response: %+v", listResp)
	}
}

func TestHostEnvWildcardAndExplicitPrivateOrigins(t *testing.T) {
	// 1. Wildcard "*" allows public HTTPS host via OutboundClient/SSRFGuard.
	envWildcard := &HostEnv{
		PluginID:                 "urmail-ai",
		ApprovedHosts:            []string{"*"},
		ApprovedHostCapabilities: []string{"net:http@1"},
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
				if host == "api.deepseek.com" {
					return []net.IP{net.ParseIP("93.184.216.34")}, nil
				}
				return []net.IP{net.ParseIP("192.168.1.50")}, nil
			},
		},
		OutboundClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
			}),
		},
	}

	okReq, _ := json.Marshal(plugingo.OutboundHTTPRequest{Method: "GET", URL: "https://api.deepseek.com/v1/models"})
	okResp := envWildcard.handleOutboundHTTP(context.Background(), okReq)
	if okResp.Error != "" || okResp.Status != 200 {
		t.Fatalf("expected wildcard HTTPS host to succeed, got %+v", okResp)
	}

	// Private IP blocked by default even with "*" in ApprovedHosts.
	privReq, _ := json.Marshal(plugingo.OutboundHTTPRequest{Method: "GET", URL: "https://192.168.1.50:11434/api/tags"})
	privResp := envWildcard.handleOutboundHTTP(context.Background(), privReq)
	if privResp.Error == "" {
		t.Fatalf("expected private IP to be blocked without explicit origin, got %+v", privResp)
	}

	// 2. ExplicitAllowedOrigins allows local HTTP Ollama server, while hard deny list blocks metadata and core ports.
	cfgJSON := []byte(`{
		"allow_private_endpoint": true,
		"endpoint": "http://127.0.0.1:11434",
		"allowed_private_endpoints": ["http://169.254.169.254/latest", "http://127.0.0.1:5432", "http://127.0.0.1:8080"]
	}`)
	origins := extractExplicitAllowedOrigins(cfgJSON)

	envPrivate := &HostEnv{
		PluginID:                 "urmail-ai",
		ApprovedHosts:            []string{"*"},
		ApprovedHostCapabilities: []string{"net:http@1"},
		ExplicitAllowedOrigins:   origins,
		OutboundClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"models":[]}`)), Header: make(http.Header)}, nil
			}),
		},
	}

	localReq, _ := json.Marshal(plugingo.OutboundHTTPRequest{Method: "GET", URL: "http://127.0.0.1:11434/api/tags"})
	localResp := envPrivate.handleOutboundHTTP(context.Background(), localReq)
	if localResp.Error != "" || localResp.Status != 200 {
		t.Fatalf("expected explicit local HTTP origin to succeed, got %+v", localResp)
	}

	// Verify explicitOriginClient dialer also enforces hard-deny list without OutboundClient override.
	explicitClient, err := (&HostEnv{}).explicitOriginClient(2 * time.Second)
	if err != nil {
		t.Fatalf("explicitOriginClient: %v", err)
	}
	explicitTransport := explicitClient.Transport.(*http.Transport)
	for _, forbiddenAddr := range []string{"169.254.169.254:80", "127.0.0.1:5432", "pg:5432"} {
		if _, dialErr := explicitTransport.DialContext(context.Background(), "tcp", forbiddenAddr); dialErr == nil {
			t.Fatalf("expected explicitOriginClient to reject %s", forbiddenAddr)
		}
	}

	for _, forbidden := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:5432/",
		"http://127.0.0.1:8080/internal",
		"http://pg:5432/",
	} {
		reqBytes, _ := json.Marshal(plugingo.OutboundHTTPRequest{Method: "GET", URL: forbidden})
		resp := envPrivate.handleOutboundHTTP(context.Background(), reqBytes)
		if resp.Error == "" {
			t.Fatalf("expected hard-denied target %s to be rejected, got %+v", forbidden, resp)
		}
	}
}

func TestServerInternalCallAuthAndDispatch(t *testing.T) {
	wasmBytes := buildTestWasm(t, testPluginSource)
	pkgBytes := buildTestURPlug(t, ManifestV2{
		ID:      "test-call",
		Version: "1.0.0",
	}, wasmBytes, nil)

	manager := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer manager.Close(context.Background())

	if err := manager.LoadOrUpdate(context.Background(), PluginSpec{
		PluginID:     "test-call",
		Version:      "1.0.0",
		Enabled:      true,
		PackageBytes: pkgBytes,
	}); err != nil {
		t.Fatalf("LoadOrUpdate: %v", err)
	}

	srv := NewServer(manager, ServerConfig{
		InternalSecret: []byte("top-secret"),
	})

	callBody, _ := json.Marshal(plugingo.HTTPRequest{
		Method: "GET",
		Path:   "/p/api/ping",
	})

	// Unauthorized without secret
	unauthReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/call/test-call", bytes.NewReader(callBody))
	unauthRec := httptest.NewRecorder()
	srv.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", unauthRec.Code)
	}

	// Authorized with X-Internal-Secret
	authReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/call/test-call", bytes.NewReader(callBody))
	authReq.Header.Set("X-Internal-Secret", "top-secret")
	authRec := httptest.NewRecorder()
	srv.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with secret, got %d body=%s", authRec.Code, authRec.Body.String())
	}
	var resp plugingo.HTTPResponse
	if err := json.Unmarshal(authRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode HTTPResponse: %v", err)
	}
	if resp.Status != 200 {
		t.Fatalf("expected plugin status 200, got %+v", resp)
	}
}

func TestHostManagerEmitsStatusOnLoadAndUnload(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wasmBytes := buildTestWasm(t, testPluginSource)
	pkgBytes := buildTestURPlug(t, ManifestV2{
		ID:      "status-test",
		Version: "1.0.0",
	}, wasmBytes, nil)

	var events []string
	mgr := NewHostManager(logger, func(pluginID, status, _ string) {
		events = append(events, pluginID+":"+status)
	})
	defer mgr.Close(ctx)

	if err := mgr.LoadOrUpdate(ctx, PluginSpec{
		PluginID:     "status-test",
		Version:      "1.0.0",
		Digest:       "sha256:1111",
		Enabled:      true,
		PackageBytes: pkgBytes,
	}); err != nil {
		t.Fatalf("LoadOrUpdate: %v", err)
	}
	mgr.Unload(ctx, "status-test")

	if len(events) != 2 || events[0] != "status-test:running" || events[1] != "status-test:stopped" {
		t.Fatalf("unexpected status events: %v", events)
	}
}

func TestClosedRuntimeCallDoesNotRecordFailure(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wasmBytes := buildTestWasm(t, testPluginSource)
	pkgBytes := buildTestURPlug(t, ManifestV2{
		ID:      "close-test",
		Version: "1.0.0",
		Wasm: WasmConfig{
			CallTimeoutMS: 5000,
			TickTimeoutMS: 5000,
		},
	}, wasmBytes, nil)

	var statusChanges int
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	rt, err := NewPluginRuntime(ctx, PluginSpec{
		PluginID:      "close-test",
		Version:       "1.0.0",
		Enabled:       true,
		PackageBytes:  pkgBytes,
		ApprovedHosts: []string{"tick.example.test"},
		AllowHTTP:     true,
		SSRFGuard: &ssrf.Guard{
			AllowHTTP: true,
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		OutboundClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				select {
				case <-release:
					return nil, context.Canceled
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}),
		},
	}, logger, func(_, _, _ string) {
		statusChanges++
	})
	if err != nil {
		t.Fatalf("NewPluginRuntime: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, callErr := rt.Call(ctx, "on_tick", []byte(`{"tick_name":"slow","now_unix":1}`), 5*time.Second)
		errCh <- callErr
	}()

	<-started
	_ = rt.Close(ctx)
	close(release)

	callErr := <-errCh
	if !errors.Is(callErr, ErrPoolClosed) {
		t.Fatalf("expected ErrPoolClosed when runtime closed mid-call, got %v", callErr)
	}
	st := rt.Status()
	if st.ConsecutiveFailures != 0 || statusChanges != 0 {
		t.Fatalf("expected 0 failures and 0 status changes on closed runtime, got failures=%d changes=%d", st.ConsecutiveFailures, statusChanges)
	}
}

func TestCallerCanceledCallDoesNotRecordFailure(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wasmBytes := buildTestWasm(t, testPluginSource)
	pkgBytes := buildTestURPlug(t, ManifestV2{
		ID:      "cancel-test",
		Version: "1.0.0",
		Wasm: WasmConfig{
			MaxInstances:  4,
			CallTimeoutMS: 5000,
			TickTimeoutMS: 5000,
		},
	}, wasmBytes, nil)

	var statusChanges int
	started := make(chan struct{}, 16)
	rt, err := NewPluginRuntime(ctx, PluginSpec{
		PluginID:      "cancel-test",
		Version:       "1.0.0",
		Enabled:       true,
		PackageBytes:  pkgBytes,
		ApprovedHosts: []string{"tick.example.test"},
		AllowHTTP:     true,
		SSRFGuard: &ssrf.Guard{
			AllowHTTP: true,
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		OutboundClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				select {
				case started <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			}),
		},
	}, logger, func(_, _, _ string) {
		statusChanges++
	})
	if err != nil {
		t.Fatalf("NewPluginRuntime: %v", err)
	}
	defer func() { _ = rt.Close(ctx) }()

	for i := 0; i < defaultDegradeThreshold+2; i++ {
		callCtx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, callErr := rt.Call(callCtx, "on_tick", []byte(`{"tick_name":"slow","now_unix":1}`), 5*time.Second)
			errCh <- callErr
		}()

		<-started
		cancel()

		callErr := <-errCh
		if !errors.Is(callErr, context.Canceled) {
			t.Fatalf("call %d: expected context.Canceled, got %v", i, callErr)
		}
	}

	st := rt.Status()
	if st.Status != StatusRunning || st.ConsecutiveFailures != 0 || st.LastError != "" || statusChanges != 0 {
		t.Fatalf("expected running status with 0 failures and 0 status changes after caller cancels, got status=%+v changes=%d", st, statusChanges)
	}

	// Normal call must succeed immediately with no backoff.
	pingReq, _ := json.Marshal(plugingo.HTTPRequest{
		Method: "GET",
		Path:   "/p/api/ping",
	})
	out, pingErr := rt.Call(ctx, "handle_http", pingReq, 2*time.Second)
	if pingErr != nil {
		t.Fatalf("expected ping call to succeed without backoff, got %v", pingErr)
	}
	var pingResp plugingo.HTTPResponse
	if err := json.Unmarshal(out, &pingResp); err != nil || pingResp.Status != 200 {
		t.Fatalf("unexpected ping response: err=%v resp=%+v", err, pingResp)
	}

	// Real plugin timeout must still record a failure.
	spinReq, _ := json.Marshal(plugingo.HTTPRequest{
		Method: "GET",
		Path:   "/p/api/spin",
	})
	_, spinErr := rt.Call(ctx, "handle_http", spinReq, 100*time.Millisecond)
	if spinErr == nil {
		t.Fatal("expected spin call to fail on timeout")
	}
	st = rt.Status()
	if st.ConsecutiveFailures != 1 {
		t.Fatalf("expected 1 consecutive failure after real plugin timeout, got %+v", st)
	}
}

func TestPluginRuntimeConcurrentCloseAndRelease(t *testing.T) {
	wasmBytes := buildTestWasm(t, testPluginSource)
	pkgBytes := buildTestURPlug(t, ManifestV2{
		ID:      "test-close-race",
		Version: "1.0.0",
		Wasm:    WasmConfig{MaxInstances: 4},
	}, wasmBytes, nil)

	for iter := 0; iter < 5; iter++ {
		rt, err := NewPluginRuntime(context.Background(), PluginSpec{
			PluginID:     "test-close-race",
			Version:      "1.0.0",
			Enabled:      true,
			PackageBytes: pkgBytes,
		}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
		if err != nil {
			t.Fatalf("NewPluginRuntime: %v", err)
		}

		// Acquire several instances, then concurrently release them while closing the runtime.
		insts := make([]*extism.Plugin, 0, 4)
		for i := 0; i < 4; i++ {
			inst, acqErr := rt.acquireInstance(context.Background())
			if acqErr != nil {
				t.Fatalf("acquireInstance: %v", acqErr)
			}
			insts = append(insts, inst)
		}

		var wg sync.WaitGroup
		for _, inst := range insts {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rt.releaseInstance(inst)
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = rt.Close(context.Background())
		}()
		wg.Wait()
	}
}

func TestHostEnvEncryptedKV(t *testing.T) {
	ctx := context.Background()
	kv := newMemKVStore()
	env := &HostEnv{
		PluginID:                 "plugin-a",
		ApprovedHostCapabilities: []string{"core:kv@1"},
		KVStore:                  kv,
		KVSecretKey:              []byte("0123456789abcdef0123456789abcdef"),
	}

	// 1. secret: prefix triggers envelope encryption at rest.
	putRaw, _ := json.Marshal(plugingo.KVPutRequest{
		Key:      "secret:api_key",
		ValueB64: base64.StdEncoding.EncodeToString([]byte("sk-super-secret")),
	})
	putResp := env.handleKVPut(ctx, putRaw)
	if !putResp.OK || putResp.Error != "" {
		t.Fatalf("handleKVPut secret failed: %+v", putResp)
	}
	stored, ok, err := kv.Get(ctx, "plugin-a", "secret:api_key")
	if err != nil || !ok {
		t.Fatalf("expected stored entry in KVStore, ok=%v err=%v", ok, err)
	}
	if !bytes.HasPrefix(stored, []byte(secretKVEnvelopePrefix)) {
		t.Fatalf("expected %q prefix in stored value, got %q", secretKVEnvelopePrefix, string(stored))
	}
	if strings.Contains(string(stored), "sk-super-secret") {
		t.Fatal("plaintext secret leaked into KVStore")
	}

	// 2. handleKVGet decrypts transparently.
	getRaw, _ := json.Marshal(plugingo.KVGetRequest{Key: "secret:api_key"})
	getResp := env.handleKVGet(ctx, getRaw)
	if !getResp.Found || getResp.Error != "" {
		t.Fatalf("handleKVGet secret failed: %+v", getResp)
	}
	gotBytes, _ := base64.StdEncoding.DecodeString(getResp.ValueB64)
	if string(gotBytes) != "sk-super-secret" {
		t.Fatalf("expected decrypted secret, got %q", string(gotBytes))
	}

	// 3. Another plugin cannot decrypt plugin-a's ciphertext even with the same master key.
	_ = kv.Put(ctx, "plugin-b", "secret:api_key", stored, 0)
	envB := &HostEnv{
		PluginID:                 "plugin-b",
		ApprovedHostCapabilities: []string{"core:kv@1"},
		KVStore:                  kv,
		KVSecretKey:              []byte("0123456789abcdef0123456789abcdef"),
	}
	if respB := envB.handleKVGet(ctx, getRaw); respB.Error == "" {
		t.Fatalf("expected cross-plugin decryption to fail, got %+v", respB)
	}

	// 4. "encrypted": true flag also encrypts non-prefixed keys.
	encPutRaw, _ := json.Marshal(map[string]any{
		"key":       "custom_secret",
		"value_b64": base64.StdEncoding.EncodeToString([]byte("flag-secret")),
		"encrypted": true,
	})
	if resp := env.handleKVPut(ctx, encPutRaw); !resp.OK || resp.Error != "" {
		t.Fatalf("handleKVPut encrypted=true failed: %+v", resp)
	}
	encStored, _, _ := kv.Get(ctx, "plugin-a", "custom_secret")
	if !bytes.HasPrefix(encStored, []byte(secretKVEnvelopePrefix)) {
		t.Fatalf("expected encrypted envelope for encrypted=true, got %q", string(encStored))
	}
	encGetRaw, _ := json.Marshal(plugingo.KVGetRequest{Key: "custom_secret"})
	if resp := env.handleKVGet(ctx, encGetRaw); !resp.Found || resp.Error != "" {
		t.Fatalf("handleKVGet encrypted=true failed: %+v", resp)
	} else if pt, _ := base64.StdEncoding.DecodeString(resp.ValueB64); string(pt) != "flag-secret" {
		t.Fatalf("expected flag-secret, got %q", string(pt))
	}

	// 5. Unencrypted keys remain plaintext and legacy plaintext under secret: is still readable.
	plainPutRaw, _ := json.Marshal(plugingo.KVPutRequest{
		Key:      "public_cfg",
		ValueB64: base64.StdEncoding.EncodeToString([]byte("hello")),
	})
	if resp := env.handleKVPut(ctx, plainPutRaw); !resp.OK {
		t.Fatalf("handleKVPut plain failed: %+v", resp)
	}
	plainStored, _, _ := kv.Get(ctx, "plugin-a", "public_cfg")
	if string(plainStored) != "hello" {
		t.Fatalf("expected plaintext stored for public_cfg, got %q", string(plainStored))
	}
	_ = kv.Put(ctx, "plugin-a", "secret:legacy", []byte("legacy-plain"), 0)
	legGetRaw, _ := json.Marshal(plugingo.KVGetRequest{Key: "secret:legacy"})
	if resp := env.handleKVGet(ctx, legGetRaw); !resp.Found || resp.Error != "" {
		t.Fatalf("handleKVGet legacy failed: %+v", resp)
	} else if pt, _ := base64.StdEncoding.DecodeString(resp.ValueB64); string(pt) != "legacy-plain" {
		t.Fatalf("expected legacy-plain, got %q", string(pt))
	}
}

func TestHostEnvProxySSRFAndTransportReuse(t *testing.T) {
	env := &HostEnv{
		ApprovedHosts:            []string{"*"},
		ApprovedHostCapabilities: []string{"net:http@1"},
		ProxyURL:                 "http://proxy.internal:3128",
		SSRFGuard: &ssrf.Guard{
			LookupIP: func(_ context.Context, _, host string) ([]net.IP, error) {
				if host == "127.0.0.1" || host == "localhost" {
					return []net.IP{net.ParseIP("127.0.0.1")}, nil
				}
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
	}

	// Even with ProxyURL configured, ValidateURL must reject loopback/private targets.
	reqBytes, _ := json.Marshal(plugingo.OutboundHTTPRequest{
		Method: "GET",
		URL:    "https://127.0.0.1/admin",
	})
	resp := env.handleOutboundHTTP(context.Background(), reqBytes)
	if resp.Error == "" {
		t.Fatalf("expected SSRF error when ProxyURL is set for private IP, got %+v", resp)
	}

	// outboundClient and explicitOriginClient must reuse their http.Transport instances.
	c1, err := env.outboundClient(2 * time.Second)
	if err != nil {
		t.Fatalf("outboundClient 1: %v", err)
	}
	c2, err := env.outboundClient(5 * time.Second)
	if err != nil {
		t.Fatalf("outboundClient 2: %v", err)
	}
	if c1.Transport != c2.Transport {
		t.Fatal("expected outboundClient to reuse cached http.Transport")
	}

	e1, err := env.explicitOriginClient(2 * time.Second)
	if err != nil {
		t.Fatalf("explicitOriginClient 1: %v", err)
	}
	e2, err := env.explicitOriginClient(5 * time.Second)
	if err != nil {
		t.Fatalf("explicitOriginClient 2: %v", err)
	}
	if e1.Transport != e2.Transport {
		t.Fatal("expected explicitOriginClient to reuse cached http.Transport")
	}
}
