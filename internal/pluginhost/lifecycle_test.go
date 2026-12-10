package pluginhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

const lifecycleTestPluginSource = `package main

import (
	"encoding/base64"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

//go:wasmexport on_activate
func onActivate() int32 {
	var req plugingo.LifecycleEventRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: false, Error: err.Error()})
	}
	_, _ = plugingo.KVPut(plugingo.KVPutRequest{
		Key:      "lifecycle:last",
		ValueB64: base64.StdEncoding.EncodeToString([]byte(req.Event)),
	})
	return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: true})
}

//go:wasmexport on_deactivate
func onDeactivate() int32 {
	var req plugingo.LifecycleEventRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: false, Error: err.Error()})
	}
	_, _ = plugingo.KVPut(plugingo.KVPutRequest{
		Key:      "lifecycle:deactivated",
		ValueB64: base64.StdEncoding.EncodeToString([]byte("1")),
	})
	return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: true})
}

//go:wasmexport on_uninstall
func onUninstall() int32 {
	var req plugingo.LifecycleEventRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: false, Error: err.Error()})
	}
	if !req.PurgeData {
		return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: false, Error: "purge_data required in test"})
	}
	return plugingo.OutputJSON(plugingo.LifecycleEventResponse{OK: true})
}

func main() {}
`

const minimalNoLifecycleSource = `package main

import plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

//go:wasmexport handle_http
func handleHTTP() int32 {
	return plugingo.OutputJSON(plugingo.HTTPResponse{Status: 200})
}

func main() {}
`

func TestCallLifecycleBackwardCompatibleNoop(t *testing.T) {
	wasmBytes := buildTestWasm(t, minimalNoLifecycleSource)
	manifest := ManifestV2{
		ID:      "no-lifecycle",
		Version: "1.0.0",
	}
	pkg := buildTestURPlug(t, manifest, wasmBytes, nil)
	sum := sha256.Sum256(pkg)

	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer m.Close(context.Background())

	err := m.LoadOrUpdate(context.Background(), PluginSpec{
		PluginID:     "no-lifecycle",
		Version:      "1.0.0",
		Digest:       hex.EncodeToString(sum[:]),
		Enabled:      true,
		PackageBytes: pkg,
	})
	if err != nil {
		t.Fatalf("LoadOrUpdate: %v", err)
	}

	rt, ok := m.Get("no-lifecycle")
	if !ok {
		t.Fatal("expected runtime to be loaded")
	}

	for _, ev := range []string{"on_activate", "on_deactivate", "on_uninstall"} {
		if err := rt.CallLifecycle(context.Background(), ev, plugingo.LifecycleEventRequest{Event: ev}); err != nil {
			t.Fatalf("CallLifecycle(%s) on module without export should be nil no-op, got %v", ev, err)
		}
	}
	if err := rt.CallLifecycle(context.Background(), "on_unknown", plugingo.LifecycleEventRequest{}); err == nil {
		t.Fatal("expected error for unsupported lifecycle export name")
	}

	// Unload must also succeed cleanly when on_deactivate is not exported.
	m.Unload(context.Background(), "no-lifecycle")
}

func TestLifecycleHooksLoadUnloadAndServerEndpoint(t *testing.T) {
	wasmBytes := buildTestWasm(t, lifecycleTestPluginSource)
	manifest := ManifestV2{
		ID:      "lifecycle-plug",
		Version: "1.0.0",
	}
	pkg := buildTestURPlug(t, manifest, wasmBytes, nil)
	sum := sha256.Sum256(pkg)

	kv := newMemKVStore()
	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	defer m.Close(context.Background())

	err := m.LoadOrUpdate(context.Background(), PluginSpec{
		PluginID:     "lifecycle-plug",
		Version:      "1.0.0",
		Digest:       hex.EncodeToString(sum[:]),
		Enabled:      true,
		PackageBytes: pkg,
		KVStore:      kv,
	})
	if err != nil {
		t.Fatalf("LoadOrUpdate: %v", err)
	}

	// Verify on_activate ran during LoadOrUpdate.
	val, found, err := kv.Get(context.Background(), "lifecycle-plug", "lifecycle:last")
	if err != nil || !found || string(val) != "on_activate" {
		t.Fatalf("expected on_activate KV write, got found=%v val=%q err=%v", found, string(val), err)
	}

	// Test HTTP endpoint /_internal/lifecycle/{plugin_id}/{event}.
	srv := NewServer(m, ServerConfig{InternalSecret: []byte("top-secret")})

	// 1. Unauthorized without secret
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/lifecycle/lifecycle-plug/on_uninstall", strings.NewReader(`{"purge_data":true}`))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", rec.Code)
	}

	// 2. Unsupported event -> 400
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/lifecycle/lifecycle-plug/bogus", nil)
	req.Header.Set("X-Internal-Secret", "top-secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bogus event, got %d", rec.Code)
	}

	// 3. Unknown plugin -> 404
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/lifecycle/missing-plug/on_uninstall", nil)
	req.Header.Set("X-Internal-Secret", "top-secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing plugin, got %d", rec.Code)
	}

	// 4. Rejected on_uninstall (purge_data=false) -> 502
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/lifecycle/lifecycle-plug/on_uninstall", bytes.NewBufferString(`{"purge_data":false}`))
	req.Header.Set("X-Internal-Secret", "top-secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 when on_uninstall rejects, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 5. Accepted on_uninstall (purge_data=true) -> 200
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/lifecycle/lifecycle-plug/uninstall", bytes.NewBufferString(`{"purge_data":true}`))
	req.Header.Set("X-Internal-Secret", "top-secret")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid uninstall, got %d (%s)", rec.Code, rec.Body.String())
	}
	var resp plugingo.LifecycleEventResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("unexpected response: %s (err=%v)", rec.Body.String(), err)
	}

	// Verify Unload invokes on_deactivate before closing.
	m.Unload(context.Background(), "lifecycle-plug")
	deactVal, found, err := kv.Get(context.Background(), "lifecycle-plug", "lifecycle:deactivated")
	if err != nil || !found || string(deactVal) != "1" {
		t.Fatalf("expected on_deactivate KV write, got found=%v val=%q err=%v", found, string(deactVal), err)
	}
}
