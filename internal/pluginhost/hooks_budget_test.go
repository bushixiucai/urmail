package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

func newBudgetTestRuntime(t *testing.T) *PluginRuntime {
	t.Helper()
	wasmBytes := buildTestWasm(t, testPluginSource)
	pkgBytes := buildTestURPlug(t, ManifestV2{
		ID:      "budget-test",
		Version: "1.0.0",
		Wasm:    WasmConfig{MaxInstances: 4, CallTimeoutMS: 5000},
	}, wasmBytes, nil)
	rt, err := NewPluginRuntime(context.Background(), PluginSpec{
		PluginID:     "budget-test",
		Version:      "1.0.0",
		Enabled:      true,
		PackageBytes: pkgBytes,
	}, quietLogger(), nil)
	if err != nil {
		t.Fatalf("NewPluginRuntime: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close(context.Background()) })
	return rt
}

func spinRequest(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(plugingo.HTTPRequest{Method: "GET", Path: "/p/api/spin"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

// A call that fails because the caller's budget (for example the shared hook
// pipeline deadline consumed by a slower plugin) ended must not be charged to
// the plugin that happened to be running.
func TestCallerBudgetExpiryIsNotChargedToPlugin(t *testing.T) {
	rt := newBudgetTestRuntime(t)

	ctx, cancel := context.WithTimeout(WithFailureScope(context.Background(), "hook:smtp.inbound@1"), 80*time.Millisecond)
	defer cancel()
	_, err := rt.Call(ctx, "handle_http", spinRequest(t), 5*time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the caller's deadline error, got %v", err)
	}
	st := rt.Status()
	if st.ConsecutiveFailures != 0 || st.Status != StatusRunning || st.LastError != "" {
		t.Fatalf("caller budget expiry must not count as a plugin failure: %+v", st)
	}
	rt.mu.Lock()
	scopes := len(rt.scopes)
	rt.mu.Unlock()
	if scopes != 0 {
		t.Fatalf("caller budget expiry must not create a failing scope, got %d", scopes)
	}
}

// A plugin that blows its own per-call timeout inside a hook scope is charged
// to that hook only, so one poisoned hook never backs off the whole plugin.
func TestOwnTimeoutInHookScopeBacksOffOnlyThatHook(t *testing.T) {
	rt := newBudgetTestRuntime(t)
	scope := "hook:smtp.inbound@1"

	_, err := rt.Call(WithFailureScope(context.Background(), scope), "handle_http", spinRequest(t), 100*time.Millisecond)
	if err == nil {
		t.Fatal("expected the spinning call to time out")
	}
	st := rt.Status()
	if st.ConsecutiveFailures != 0 || st.Status != StatusRunning {
		t.Fatalf("scoped failure must not touch plugin-level counters: %+v", st)
	}
	if rt.IsInBackoff() {
		t.Fatal("plugin as a whole must not be in backoff")
	}

	// The poisoned hook is in its own backoff...
	if _, err := rt.Call(WithFailureScope(context.Background(), scope), "handle_http", spinRequest(t), 100*time.Millisecond); !errors.Is(err, ErrPluginDegraded) {
		t.Fatalf("poisoned hook must be in backoff, got %v", err)
	}
	// ...while other hooks and plain calls still work.
	ping, _ := json.Marshal(plugingo.HTTPRequest{Method: "GET", Path: "/p/api/ping"})
	for _, otherScope := range []string{"hook:message.before_store@1", ""} {
		out, err := rt.Call(WithFailureScope(context.Background(), otherScope), "handle_http", ping, 2*time.Second)
		if err != nil {
			t.Fatalf("scope %q must stay healthy, got %v", otherScope, err)
		}
		var resp plugingo.HTTPResponse
		if err := json.Unmarshal(out, &resp); err != nil || resp.Status != 200 {
			t.Fatalf("scope %q: bad ping response %v %+v", otherScope, err, resp)
		}
	}
}
