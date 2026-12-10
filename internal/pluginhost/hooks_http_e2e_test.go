package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// loadSpecsViaControlPlane runs the production load path (HTTPPluginSource
// against a gateway-style control plane) and registers the decoded specs.
func loadSpecsViaControlPlane(t *testing.T, m *HostManager, plugins []map[string]any) {
	t.Helper()
	pkg, digest := packControlPlaneArchive(t, "e2e")
	for _, p := range plugins {
		p["active_version"] = "1.0.0"
		p["digest"] = digest
		p["schema_version"] = 4
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin/v1/_host/plugins":
			_ = json.NewEncoder(w).Encode(map[string]any{"plugins": plugins})
		default:
			_, _ = w.Write(pkg)
		}
	}))
	defer srv.Close()

	src := &HTTPPluginSource{GatewayURL: srv.URL, CoreVersion: "1.0.0"}
	specs, err := src.ListEnabledPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListEnabledPlugins: %v", err)
	}
	if len(specs) != len(plugins) {
		t.Fatalf("loaded %d specs, want %d", len(specs), len(plugins))
	}
	for _, spec := range specs {
		registerTestRuntime(t, m, spec)
	}
}

func hookItem(stage string, critical, approved bool) map[string]any {
	return map[string]any{
		"stage": stage, "priority": 10, "timeout_ms": 200, "fail_policy": "fail-closed",
		"security_critical": critical, "approved": approved, "enabled": true,
	}
}

func postHook(t *testing.T, srv *Server, secret, stage string) map[string]any {
	t.Helper()
	body, _ := json.Marshal(plugingo.HookRequest{Stage: stage, Domain: "example.com"})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/_internal/hooks/"+stage, bytes.NewReader(body))
	req.Header.Set("X-Internal-Secret", secret)
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("hook %s: status %d: %s", stage, w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

// TestHTTPSourceApprovalFlagsReachThePipeline checks the production load path
// end to end: approved / security_critical sent by the gateway control plane
// are honored by the host, so an ordinary hook's deny is downgraded while an
// approved security_critical hook's decision takes effect.
func TestHTTPSourceApprovalFlagsReachThePipeline(t *testing.T) {
	const stage = "auth.before_login@1"
	run := func(t *testing.T, plugins []map[string]any, reply func(pluginID string) plugingo.HookResponse) map[string]any {
		m := NewHostManager(quietLogger(), nil)
		loadSpecsViaControlPlane(t, m, plugins)
		var invoked []string
		m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
			invoked = append(invoked, rt.spec.PluginID)
			return reply(rt.spec.PluginID), nil
		})
		srv := NewServer(m, ServerConfig{InternalSecret: []byte("hook-secret"), Logger: quietLogger()})
		out := postHook(t, srv, "hook-secret", stage)
		out["_invoked"] = invoked
		return out
	}
	deny := func(string) plugingo.HookResponse { return plugingo.HookResponse{Action: "deny", Reason: "no"} }

	t.Run("approved but not security_critical is downgraded", func(t *testing.T) {
		out := run(t, []map[string]any{
			{"id": "ordinary", "approved_hooks": []map[string]any{hookItem(stage, false, true)}},
		}, deny)
		if out["action"] != "allow" {
			t.Fatalf("ordinary deny must be downgraded to allow, got %v", out)
		}
	})

	t.Run("security_critical but unapproved is never loaded", func(t *testing.T) {
		out := run(t, []map[string]any{
			{"id": "sneaky", "approved_hooks": []map[string]any{hookItem(stage, true, false)}},
		}, deny)
		if out["action"] != "allow" {
			t.Fatalf("unapproved hook must not take effect, got %v", out)
		}
		if inv, _ := out["_invoked"].([]string); len(inv) != 0 {
			t.Fatalf("unapproved hook must not run, invoked=%v", inv)
		}
		if out["fail_closed"] != false {
			t.Fatalf("unapproved hook must not make the stage fail-closed: %v", out)
		}
	})

	t.Run("approved security_critical takes effect", func(t *testing.T) {
		out := run(t, []map[string]any{
			{"id": "guard", "approved_hooks": []map[string]any{hookItem(stage, true, true)}},
			{"id": "ordinary", "approved_hooks": []map[string]any{hookItem(stage, false, true)}},
		}, func(id string) plugingo.HookResponse {
			if id == "guard" {
				return plugingo.HookResponse{Action: "deny", Reason: "policy"}
			}
			return plugingo.HookResponse{Action: "allow"}
		})
		if out["action"] != "deny" || out["short_circuited_by"] != "guard" || out["fail_closed"] != true {
			t.Fatalf("approved security_critical deny must take effect, got %v", out)
		}
	})

	// M10: a payload without the approved member is NOT approved. The control
	// plane always sends the field, so an absent one means a stale or foreign
	// payload that must never hand out a terminal right.
	t.Run("payload without approved is treated as unapproved", func(t *testing.T) {
		item := hookItem(stage, true, true)
		delete(item, "approved")
		out := run(t, []map[string]any{{"id": "legacy", "approved_hooks": []map[string]any{item}}}, deny)
		if out["action"] != "allow" {
			t.Fatalf("a hook without an approved flag must not take effect, got %v", out)
		}
		if inv, _ := out["_invoked"].([]string); len(inv) != 0 {
			t.Fatalf("a hook without an approved flag must not run, invoked=%v", inv)
		}
		if out["fail_closed"] != false {
			t.Fatalf("a hook without an approved flag must not make the stage fail-closed: %v", out)
		}
	})
}

// TestRejectBreakerScopeSMTPVersusAuth covers the decision that approved
// security_critical hooks on SMTP ingestion stages are exempt from the
// reject-rate breaker (a spam flood must not bypass an anti-spam filter),
// while auth.* / console.* / login.* stages stay protected.
func TestRejectBreakerScopeSMTPVersusAuth(t *testing.T) {
	flood := func(t *testing.T, stage string, hook ApprovedHookSpec) (calls int, lastAction string) {
		clk := newHookTestClock()
		m := NewHostManager(quietLogger(), nil)
		m.SetHookGuardClock(clk.Now)
		hook.Stage = stage
		hook.Enabled = true
		hook.Priority = 10
		hook.TimeoutMS = 100
		registerTestRuntime(t, m, PluginSpec{PluginID: "p", ApprovedHooks: []ApprovedHookSpec{hook}})
		m.SetHookInvoker(func(context.Context, *PluginRuntime, plugingo.HookRequest, time.Duration) (plugingo.HookResponse, error) {
			calls++
			return plugingo.HookResponse{Action: "reject", Reason: "spam"}, nil
		})
		// Well past the trip threshold (20 terminal decisions at 100% within 60s).
		for i := 0; i < rateMinTerminal*3; i++ {
			lastAction = m.ExecuteHookPipeline(context.Background(), stage, plugingo.HookRequest{}).Action
			clk.Advance(50 * time.Millisecond)
		}
		return calls, lastAction
	}
	critical := ApprovedHookSpec{Approved: true, SecurityCritical: true, FailPolicy: "fail-closed"}
	total := rateMinTerminal * 3

	for _, stage := range []string{"smtp.inbound@1", "smtp.submission@1", "message.before_store@1"} {
		t.Run("exempt "+stage, func(t *testing.T) {
			calls, last := flood(t, stage, critical)
			if calls != total || last != "reject" {
				t.Fatalf("approved security_critical hook must never be bypassed: calls=%d/%d last=%q", calls, total, last)
			}
		})
	}

	t.Run("unapproved security_critical on smtp is not exempt", func(t *testing.T) {
		// Unapproved hooks are never loaded, so nothing is invoked at all.
		calls, last := flood(t, "smtp.inbound@1", ApprovedHookSpec{SecurityCritical: true})
		if calls != 0 || last != "allow" {
			t.Fatalf("calls=%d last=%q", calls, last)
		}
	})

	t.Run("non-critical hook on smtp stays under the breaker", func(t *testing.T) {
		calls, _ := flood(t, "smtp.inbound@1", ApprovedHookSpec{Approved: true, FailPolicy: "fail-open"})
		if calls >= total {
			t.Fatalf("non-critical hook should have been bypassed by the breaker, calls=%d", calls)
		}
	})

	for _, stage := range []string{"auth.before_login@1", "console.before_action@1", "login.challenge@1"} {
		t.Run("protected "+stage, func(t *testing.T) {
			calls, last := flood(t, stage, critical)
			if calls >= total || last != "allow" {
				t.Fatalf("auth/console/login hooks must stay under the breaker: calls=%d/%d last=%q", calls, total, last)
			}
		})
	}
}
