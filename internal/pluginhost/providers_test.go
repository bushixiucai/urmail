package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

func TestProviderRPCChecksControlSecretAndDeclaredExport(t *testing.T) {
	wasm := buildTestWasm(t, `package main
import p "github.com/urApps-app/urmail/sdk/plugin-go"
//go:wasmexport on_search
func onSearch() int32 {
	var req p.ProviderRequest
	if p.InputJSON(&req) != nil {
		return p.OutputJSON(p.ProviderResponse{Error:"INVALID_INPUT"})
	}
	return p.OutputJSON(p.ProviderResponse{OK:true,Data:req.Payload})
}
func main() {}
`)
	raw := buildTestURPlug(t, ManifestV2{
		SchemaVersion: contracts.AppPlatformManifestVersion,
		ID:            "search-demo", Version: "1.0.0",
		Providers: &contracts.Providers{Search: []contracts.SearchProvider{{ID: "notes"}}},
	}, wasm, nil)
	manager := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer manager.Close(context.Background())
	if err := manager.LoadOrUpdate(context.Background(), PluginSpec{
		PluginID: "search-demo", Enabled: true, PackageBytes: raw,
	}); err != nil {
		t.Fatal(err)
	}
	server := NewServer(manager, ServerConfig{ControlSecret: []byte("control-secret"), HookSecret: []byte("hook-secret")})
	for _, tc := range []struct {
		name, secret, id string
		forwarded        bool
		status           int
	}{
		{"control", "control-secret", "notes", false, http.StatusOK},
		{"mail hook denied", "hook-secret", "notes", false, http.StatusUnauthorized},
		{"undeclared provider denied", "control-secret", "mail", false, http.StatusNotFound},
		{"proxy denied", "control-secret", "notes", true, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(plugingo.ProviderRequest{
				Contract: plugingo.ProviderSearch, ID: tc.id, MailboxID: 17, Payload: json.RawMessage(`{"items":[]}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/_internal/providers/search-demo", bytes.NewReader(raw))
			req.Header.Set("X-Internal-Secret", tc.secret)
			if tc.forwarded {
				req.Header.Set("X-Forwarded-For", "127.0.0.1")
			}
			response := httptest.NewRecorder()
			server.ServeHTTP(response, req)
			if response.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
			if tc.status == http.StatusOK {
				var result plugingo.ProviderResponse
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || !result.OK ||
					string(result.Data) != `{"items":[]}` {
					t.Fatalf("unexpected result %+v, err %v", result, err)
				}
			}
		})
	}
}

func TestProviderCallTimeout(t *testing.T) {
	cases := []struct {
		name     string
		rt       *PluginRuntime
		contract string
		want     time.Duration
	}{
		{
			name:     "ai task with default call timeout gets 60s",
			rt:       &PluginRuntime{callTimeout: defaultCallTimeout},
			contract: plugingo.ProviderAITask,
			want:     60 * time.Second,
		},
		{
			name:     "search with default call timeout gets 800ms",
			rt:       &PluginRuntime{callTimeout: defaultCallTimeout},
			contract: plugingo.ProviderSearch,
			want:     800 * time.Millisecond,
		},
		{
			name: "ai task with explicit lower manifest timeout is capped",
			rt: &PluginRuntime{
				manifest:    ManifestV2{Wasm: WasmConfig{CallTimeoutMS: 5000}},
				callTimeout: 5 * time.Second,
			},
			contract: plugingo.ProviderAITask,
			want:     5 * time.Second,
		},
		{
			name: "ai task with explicit 60s manifest timeout gets 60s",
			rt: &PluginRuntime{
				manifest:    ManifestV2{Wasm: WasmConfig{CallTimeoutMS: 60000}},
				callTimeout: 60 * time.Second,
			},
			contract: plugingo.ProviderAITask,
			want:     60 * time.Second,
		},
		{
			name: "search with explicit 60s manifest timeout is capped at 800ms",
			rt: &PluginRuntime{
				manifest:    ManifestV2{Wasm: WasmConfig{CallTimeoutMS: 60000}},
				callTimeout: 60 * time.Second,
			},
			contract: plugingo.ProviderSearch,
			want:     800 * time.Millisecond,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerCallTimeout(tc.rt, tc.contract); got != tc.want {
				t.Fatalf("providerCallTimeout = %v, want %v", got, tc.want)
			}
		})
	}
}
