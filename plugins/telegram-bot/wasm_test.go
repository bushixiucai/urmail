package main_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/bushixiucai/urmail/internal/platform/ssrf"
	"github.com/bushixiucai/urmail/internal/pluginhost"
	"github.com/bushixiucai/urmail/internal/services/integration/plugin"
	plugingo "github.com/bushixiucai/urmail/sdk/plugin-go"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type testKVStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (s *testKVStore) Get(_ context.Context, _, key string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	return v, ok, nil
}

func (s *testKVStore) Put(_ context.Context, _, key string, val []byte, _ int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[key] = append([]byte(nil), val...)
	return nil
}

func (s *testKVStore) Delete(_ context.Context, _, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

func (s *testKVStore) List(_ context.Context, _, prefix string, _ int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.data {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func TestManifestV2Valid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	m, err := plugin.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.SchemaVersion != 3 || m.ID != "telegram-bot" || m.Publisher != "urmail-official" || m.Compatibility == nil {
		t.Fatalf("unexpected manifest identity: %+v", m)
	}
	if m.Wasm == nil || m.Wasm.MemoryMaxMB != 64 || m.Wasm.TickTimeoutMS != 35000 || m.Wasm.MaxInstances != 8 {
		t.Fatalf("unexpected wasm config: %+v", m.Wasm)
	}
	var hasWebhook, hasStatic, hasAPI bool
	for _, r := range m.Routes {
		switch r.PathPrefix {
		case "/hooks/telegram/webhook":
			hasWebhook = r.Kind == "http" && r.Auth == "public"
		case "/tg-app":
			hasStatic = r.Kind == "static" && r.Auth == "public"
		case "/tg-app/api":
			hasAPI = r.Kind == "http" && r.Auth == "plugin_session"
		}
	}
	if !hasWebhook || !hasStatic || !hasAPI {
		t.Fatalf("missing expected routes in manifest: %+v", m.Routes)
	}
}

func TestWASMCompileAndHostLoad(t *testing.T) {
	outWasm := filepath.Join(t.TempDir(), "telegram-bot.wasm")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", outWasm, ".")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile wasip1 plugin: %v\n%s", err, string(out))
	}
	wasmBytes, err := os.ReadFile(outWasm)
	if err != nil {
		t.Fatalf("read compiled wasm: %v", err)
	}

	outboundClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body := `{"ok":true,"result":true}`
			if strings.HasSuffix(r.URL.Path, "/getMe") {
				body = `{"ok":true,"result":{"id":123,"is_bot":true,"username":"urmail_wasm_bot"}}`
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"links":[]}`))
	}))
	defer gwSrv.Close()

	manifestRaw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatalf("read manifest.json: %v", err)
	}
	var mv2 pluginhost.ManifestV2
	if err := json.Unmarshal(manifestRaw, &mv2); err != nil {
		t.Fatalf("unmarshal ManifestV2: %v", err)
	}

	cfgJSON, _ := json.Marshal(map[string]any{
		"bot_token":    "123456:WASM_TEST",
		"mode":         "polling",
		"api_base_url": "https://api.telegram.org",
	})

	manager := pluginhost.NewHostManager(nil, nil)
	defer manager.Close(context.Background())

	err = manager.LoadOrUpdate(context.Background(), pluginhost.PluginSpec{
		PluginID:                 "telegram-bot",
		Version:                  mv2.Version,
		Digest:                   "wasm-test-digest",
		Enabled:                  true,
		Contents:                 &pluginhost.URPlugContents{Manifest: mv2, WasmBytes: wasmBytes},
		ApprovedHostCapabilities: []string{"core:api@1", "core:kv@1", "net:http@1"},
		ApprovedHosts:            []string{"api.telegram.org"},
		GatewayURL:     gwSrv.URL,
		OutboundClient: outboundClient,
		SSRFGuard: &ssrf.Guard{
			AllowHTTP: true,
			LookupIP: func(_ context.Context, _, _ string) ([]net.IP, error) {
				return []net.IP{net.ParseIP("93.184.216.34")}, nil
			},
		},
		AllowHTTP:    true,
		KVStore:      &testKVStore{},
		ConfigJSON:   cfgJSON,
		ConfigDigest: "cfg-wasm-test",
	})
	if err != nil {
		t.Fatalf("HostManager.LoadOrUpdate: %v", err)
	}

	// Call handle_http /healthz
	httpResp, err := manager.CallHTTP(context.Background(), "telegram-bot", plugingo.HTTPRequest{
		Method: "GET",
		Path:   "/healthz",
	})
	if err != nil {
		t.Fatalf("CallHTTP(/healthz): %v", err)
	}
	if httpResp.Status != 200 {
		t.Fatalf("expected 200 from /healthz, got %d", httpResp.Status)
	}

	// Call on_action "test"
	actResp, err := manager.CallAction(context.Background(), "telegram-bot", plugingo.ActionRequest{
		ActionID: "test",
	})
	if err != nil {
		t.Fatalf("CallAction(test): %v", err)
	}
	if !actResp.OK {
		t.Fatalf("expected on_action(test) OK, got error=%q", actResp.Error)
	}
}
