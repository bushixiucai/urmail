package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
)

const hookTestPluginSource = `package main

import (
	"strings"

	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

//go:wasmexport on_hook
func onHook() int32 {
	var req plugingo.HookRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.HookResponse{Action: "allow"})
	}
	if req.EnvelopeFrom == "spin@example.test" {
		for {
		}
	}
	if req.EnvelopeFrom == "reject@example.test" {
		return plugingo.OutputJSON(plugingo.HookResponse{
			Action: "reject",
			Reason: "550 5.7.1 Rejected by wasm hook",
		})
	}
	return plugingo.OutputJSON(plugingo.HookResponse{
		Action:  "allow",
		Headers: [][2]string{{"X-Wasm-Hook", strings.ToLower(req.Stage)}},
		Tags:    []string{"wasm-checked"},
	})
}

//go:wasmexport on_upgrade
func onUpgrade() int32 {
	var req plugingo.UpgradeRequest
	if err := plugingo.InputJSON(&req); err != nil {
		return plugingo.OutputJSON(plugingo.UpgradeResponse{OK: false, Error: err.Error()})
	}
	if req.ToVersion == "9.9.9-bad" {
		return plugingo.OutputJSON(plugingo.UpgradeResponse{OK: false, Error: "refusing bad upgrade"})
	}
	return plugingo.OutputJSON(plugingo.UpgradeResponse{OK: true})
}

func main() {}
`

type stubSafeModeChecker struct {
	stages map[string]string
}

func (s *stubSafeModeChecker) IsStageInSafeMode(_ context.Context, stage string) (bool, string, error) {
	if s == nil {
		return false, "", nil
	}
	reason, ok := s.stages[stage]
	return ok, reason, nil
}

func registerTestRuntime(t *testing.T, m *HostManager, spec PluginSpec) {
	t.Helper()
	if spec.Version == "" {
		spec.Version = "1.0.0"
	}
	rt := &PluginRuntime{
		spec:        spec,
		callTimeout: defaultCallTimeout,
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	m.mu.Lock()
	m.plugins[spec.PluginID] = rt
	m.mu.Unlock()
}

func TestExecuteHookPipelinePriorityAndHeaderMerge(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewHostManager(logger, nil)

	registerTestRuntime(t, m, PluginSpec{
		PluginID: "plugin-b",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 100, TimeoutMS: 500, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "plugin-a",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 100, TimeoutMS: 500, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "plugin-first",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 50, TimeoutMS: 500, FailPolicy: "fail-open", Enabled: true},
		},
	})

	var mu sync.Mutex
	var callOrder []string
	var seenHeadersByB [][2]string

	m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, req plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		mu.Lock()
		callOrder = append(callOrder, rt.spec.PluginID)
		if rt.spec.PluginID == "plugin-b" {
			seenHeadersByB = append([][2]string(nil), req.Headers...)
		}
		mu.Unlock()

		switch rt.spec.PluginID {
		case "plugin-first":
			return plugingo.HookResponse{
				Action:     "allow",
				Headers:    [][2]string{{"X-First", "1"}},
				SetHeaders: [][2]string{{"Subject", "Tagged: Original"}},
				Tags:       []string{"tag1"},
				Folder:     "FolderA",
			}, nil
		case "plugin-a":
			return plugingo.HookResponse{
				Action:  "allow",
				Headers: [][2]string{{"X-Second", "2"}},
				Tags:    []string{"tag1", "tag2"},
				Folder:  "FolderB",
			}, nil
		default:
			return plugingo.HookResponse{Action: "allow"}, nil
		}
	})

	resp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{
		Domain:  "example.com",
		Headers: [][2]string{{"Subject", "Original"}},
	})

	if resp.Action != "allow" {
		t.Fatalf("Action = %q, want allow", resp.Action)
	}
	wantOrder := []string{"plugin-first", "plugin-a", "plugin-b"}
	if len(callOrder) != len(wantOrder) {
		t.Fatalf("callOrder = %v, want %v", callOrder, wantOrder)
	}
	for i := range wantOrder {
		if callOrder[i] != wantOrder[i] {
			t.Fatalf("callOrder[%d] = %q, want %q", i, callOrder[i], wantOrder[i])
		}
	}
	if resp.Folder != "FolderB" {
		t.Fatalf("Folder = %q, want FolderB", resp.Folder)
	}
	if len(resp.Tags) != 2 || resp.Tags[0] != "tag1" || resp.Tags[1] != "tag2" {
		t.Fatalf("Tags = %v, want [tag1 tag2]", resp.Tags)
	}
	if len(resp.AddHeaders) != 2 || len(resp.SetHeaders) != 1 {
		t.Fatalf("unexpected headers: add=%v set=%v", resp.AddHeaders, resp.SetHeaders)
	}
	// Verify plugin-b saw both updated Subject and X-First/X-Second
	hasUpdatedSubject := false
	hasXFirst := false
	hasXSecond := false
	for _, h := range seenHeadersByB {
		if h[0] == "Subject" && h[1] == "Tagged: Original" {
			hasUpdatedSubject = true
		}
		if h[0] == "X-First" && h[1] == "1" {
			hasXFirst = true
		}
		if h[0] == "X-Second" && h[1] == "2" {
			hasXSecond = true
		}
	}
	if !hasUpdatedSubject || !hasXFirst || !hasXSecond {
		t.Fatalf("plugin-b did not receive merged headers: %v", seenHeadersByB)
	}
}

func TestExecuteHookPipelineShortCircuit(t *testing.T) {
	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)

	registerTestRuntime(t, m, PluginSpec{
		PluginID: "p1",
		ApprovedHooks: []ApprovedHookSpec{
			// Terminal actions are only honored for approved security_critical hooks.
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 500, FailPolicy: "fail-open", SecurityCritical: true, Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "p2",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 20, TimeoutMS: 500, FailPolicy: "fail-open", Enabled: true},
		},
	})

	p2Called := false
	m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		if rt.spec.PluginID == "p1" {
			return plugingo.HookResponse{
				Action:      "require_challenge",
				ChallengeID: "chal-123",
				Reason:      "MFA required",
			}, nil
		}
		p2Called = true
		return plugingo.HookResponse{Action: "allow"}, nil
	})

	resp := m.ExecuteHookPipeline(context.Background(), "auth.before_login@1", plugingo.HookRequest{})
	if resp.Action != "allow" {
		t.Fatalf("unrelated stage Action = %q, want allow", resp.Action)
	}

	resp = m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if resp.Action != "require_challenge" || resp.ShortCircuitedBy != "p1" || resp.ChallengeID != "chal-123" {
		t.Fatalf("unexpected short-circuit resp: %+v", resp)
	}
	if p2Called {
		t.Fatalf("expected p2 not to be called after short-circuit")
	}
}

func TestExecuteHookPipelineFailOpenAndFailClosed(t *testing.T) {
	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)

	registerTestRuntime(t, m, PluginSpec{
		PluginID: "open-broken",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 50, FailPolicy: "fail-open", SecurityCritical: false, Enabled: true},
			{Approved: true, Stage: "auth.before_login@1", Priority: 10, TimeoutMS: 50, FailPolicy: "fail-open", SecurityCritical: false, Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "closed-critical",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 20, TimeoutMS: 50, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
			{Approved: true, Stage: "auth.before_login@1", Priority: 20, TimeoutMS: 50, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
		},
	})

	// 1. Both fail -> fail-open records degraded, then fail-closed aborts with 451 / deny.
	m.SetHookInvoker(func(ctx context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		<-ctx.Done()
		return plugingo.HookResponse{}, ctx.Err()
	})

	smtpResp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if smtpResp.Action != "defer" || !strings.Contains(smtpResp.Reason, "451") {
		t.Fatalf("smtp fail-closed resp = %+v, want defer 451", smtpResp)
	}
	if len(smtpResp.DegradedPlugins) != 1 || smtpResp.DegradedPlugins[0] != "open-broken" {
		t.Fatalf("DegradedPlugins = %v, want [open-broken]", smtpResp.DegradedPlugins)
	}

	authResp := m.ExecuteHookPipeline(context.Background(), "auth.before_login@1", plugingo.HookRequest{})
	if authResp.Action != "deny" || authResp.Reason != "security hook unavailable" {
		t.Fatalf("auth fail-closed resp = %+v, want deny", authResp)
	}

	// 2. If only fail-open fails and fail-closed succeeds, pipeline returns allow with degraded_plugins.
	m.SetHookInvoker(func(ctx context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		if rt.spec.PluginID == "open-broken" {
			return plugingo.HookResponse{}, context.DeadlineExceeded
		}
		return plugingo.HookResponse{Action: "allow"}, nil
	})

	smtpResp2 := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if smtpResp2.Action != "allow" || len(smtpResp2.DegradedPlugins) != 1 || smtpResp2.DegradedPlugins[0] != "open-broken" {
		t.Fatalf("fail-open continue resp = %+v", smtpResp2)
	}
}

func TestExecuteHookPipelineSafeMode(t *testing.T) {
	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	m.SetSafeModeChecker(&stubSafeModeChecker{
		stages: map[string]string{
			"smtp.inbound@1":      "timeout spike",
			"auth.before_login@1": "timeout spike",
		},
	})

	invoked := false
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "p1",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, Enabled: true},
			{Approved: true, Stage: "auth.before_login@1", Priority: 10, Enabled: true},
		},
	})
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		invoked = true
		return plugingo.HookResponse{Action: "reject"}, nil
	})

	smtpResp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if smtpResp.Action != "defer" || !strings.Contains(smtpResp.Reason, "safe mode") {
		t.Fatalf("smtp safe mode resp = %+v", smtpResp)
	}

	authResp := m.ExecuteHookPipeline(context.Background(), "auth.before_login@1", plugingo.HookRequest{})
	if authResp.Action != "allow" {
		t.Fatalf("auth safe mode resp = %+v, want allow", authResp)
	}
	if invoked {
		t.Fatalf("expected plugins not to be invoked while stage is in safe mode")
	}
}

func TestExecuteHookPipelineDomainScopeFiltering(t *testing.T) {
	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)

	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "all-domains",
		DomainScope: "all",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID:       "selected-domain",
		DomainScope:    "selected",
		AllowedDomains: []string{"Allowed.Example"},
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 20, Enabled: true},
		},
	})

	var called []string
	m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, _ plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		called = append(called, rt.spec.PluginID)
		return plugingo.HookResponse{Action: "allow"}, nil
	})

	// Matching domain (case-insensitive)
	m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{Domain: "allowed.example"})
	if len(called) != 2 || called[0] != "all-domains" || called[1] != "selected-domain" {
		t.Fatalf("called for allowed.example = %v, want [all-domains selected-domain]", called)
	}

	// Non-matching domain
	called = nil
	m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{Domain: "other.example"})
	if len(called) != 1 || called[0] != "all-domains" {
		t.Fatalf("called for other.example = %v, want [all-domains]", called)
	}
}

func TestServerInternalHooksEndpoint(t *testing.T) {
	m := NewHostManager(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID: "hdr-plugin",
		ApprovedHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, Enabled: true},
		},
	})
	m.SetHookInvoker(func(_ context.Context, _ *PluginRuntime, req plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
		return plugingo.HookResponse{
			Action:  "allow",
			Headers: [][2]string{{"X-Domain", req.Domain}},
		}, nil
	})

	secret := []byte("hook-secret-123")
	srv := NewServer(m, ServerConfig{InternalSecret: secret})

	// 1. Unauthorized without secret
	unauthReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/hooks/smtp.inbound@1", strings.NewReader(`{"domain":"example.com"}`))
	unauthRec := httptest.NewRecorder()
	srv.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthRec.Code)
	}

	// 2. Authorized request returns 200 JSON HookPipelineResponse
	authReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/hooks/smtp.inbound@1", strings.NewReader(`{"domain":"example.com"}`))
	authReq.Header.Set("X-Internal-Secret", string(secret))
	authRec := httptest.NewRecorder()
	srv.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("auth status = %d, want 200 (%s)", authRec.Code, authRec.Body.String())
	}
	var resp plugingo.HookPipelineResponse
	if err := json.Unmarshal(authRec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Action != "allow" || len(resp.AddHeaders) != 1 || resp.AddHeaders[0][1] != "example.com" {
		t.Fatalf("unexpected hook endpoint resp: %+v", resp)
	}
}

func TestWasmOnHookAndOnUpgradeEndToEnd(t *testing.T) {
	wasmBytes := buildTestWasm(t, hookTestPluginSource)
	sum := sha256.Sum256(wasmBytes)
	digest := hex.EncodeToString(sum[:])

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewHostManager(logger, nil)
	defer m.Close(context.Background())

	manifest1 := ManifestV2{
		SchemaVersion: 4,
		ID:            "wasm-hook",
		Version:       "1.0.0",
		Compatibility: &contracts.PluginCompatInput{
			HostABI:       ">=2.0.0",
			HostAPI:       ">=1.0.0",
			UrmailVersion: ">=1.0.0",
		},
		Hooks: []contracts.HookCompatSpec{
			{Stage: "smtp.inbound@1", TimeoutMS: 500, FailPolicy: "fail-open"},
		},
		Wasm: WasmConfig{MemoryMaxMB: 32, CallTimeoutMS: 500},
	}
	spec1 := PluginSpec{
		PluginID:     "wasm-hook",
		Version:      "1.0.0",
		Digest:       digest,
		Enabled:      true,
		PackageBytes: buildTestURPlug(t, manifest1, wasmBytes, nil),
		ApprovedHooks: []ApprovedHookSpec{
			// Terminal actions (reject) are only honored for security_critical hooks (D5).
			{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 200, FailPolicy: "fail-open", Enabled: true, SecurityCritical: true},
		},
	}
	if err := m.LoadOrUpdate(context.Background(), spec1); err != nil {
		t.Fatalf("LoadOrUpdate v1: %v", err)
	}

	// Execute real WASM on_hook
	resp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{
		EnvelopeFrom: "ok@example.test",
	})
	if resp.Action != "allow" || len(resp.AddHeaders) != 1 || resp.AddHeaders[0][0] != "X-Wasm-Hook" {
		t.Fatalf("wasm on_hook allow resp = %+v", resp)
	}

	// Short-circuit from real WASM
	rejResp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{
		EnvelopeFrom: "reject@example.test",
	})
	if rejResp.Action != "reject" || rejResp.ShortCircuitedBy != "wasm-hook" {
		t.Fatalf("wasm on_hook reject resp = %+v", rejResp)
	}

	// Valid upgrade 1.0.0 -> 1.1.0 succeeds via on_upgrade
	manifest2 := manifest1
	manifest2.Version = "1.1.0"
	spec2 := spec1
	spec2.Version = "1.1.0"
	spec2.PackageBytes = buildTestURPlug(t, manifest2, wasmBytes, nil)
	if err := m.LoadOrUpdate(context.Background(), spec2); err != nil {
		t.Fatalf("LoadOrUpdate v1.1.0: %v", err)
	}

	// Rejected upgrade 1.1.0 -> 9.9.9-bad returns error and preserves v1.1.0
	manifestBad := manifest1
	manifestBad.Version = "9.9.9-bad"
	specBad := spec1
	specBad.Version = "9.9.9-bad"
	specBad.PackageBytes = buildTestURPlug(t, manifestBad, wasmBytes, nil)
	if err := m.LoadOrUpdate(context.Background(), specBad); err == nil {
		t.Fatalf("expected on_upgrade rejection error")
	}
	rt, ok := m.Get("wasm-hook")
	if !ok || rt.Status().Version != "1.1.0" {
		t.Fatalf("expected version to remain 1.1.0 after failed upgrade, got %+v", rt.Status())
	}
}

type stubRecoveryChecker struct {
	active bool
	reason string
}

func (s *stubRecoveryChecker) IsRecoveryModeActive(_ context.Context) (bool, string, error) {
	return s.active, s.reason, nil
}

func TestExecuteFilterPipelineOrderingFaultIsolationAndRecovery(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewHostManager(logger, nil)

	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "filter-b",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.compose.subject", Priority: 10, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "filter-a",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.compose.subject", Priority: 10, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "filter-err",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.compose.subject", Priority: 20, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID:       "filter-other-domain",
		DomainScope:    "selected",
		AllowedDomains: []string{"other.example"},
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.compose.subject", Priority: 5, FailPolicy: "fail-open", Enabled: true},
		},
	})

	var order []string
	m.SetFilterInvoker(func(_ context.Context, rt *PluginRuntime, inv plugingo.HookInvocation, timeout time.Duration) (plugingo.FilterResult, error) {
		order = append(order, rt.spec.PluginID)
		if timeout != DefaultSingleHookTimeout {
			return plugingo.FilterResult{}, errors.New("unexpected timeout")
		}
		var val string
		if err := json.Unmarshal(inv.Value, &val); err != nil {
			return plugingo.FilterResult{}, err
		}
		if rt.spec.PluginID == "filter-err" {
			return plugingo.FilterResult{}, errors.New("boom")
		}
		next, _ := json.Marshal(val + "+" + rt.spec.PluginID)
		return plugingo.FilterResult{Value: next}, nil
	})

	res, err := m.ExecuteFilterPipeline(context.Background(), "mail.compose.subject", "Hello", nil, plugingo.HookContext{
		Domain: "team.example",
	})
	if err != nil {
		t.Fatalf("ExecuteFilterPipeline: %v", err)
	}
	if res.Canceled {
		t.Fatalf("expected Canceled=false, got %+v", res)
	}
	wantOrder := []string{"filter-a", "filter-b", "filter-err"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("execution order = %v, want %v", order, wantOrder)
	}
	var finalVal string
	if err := json.Unmarshal(res.Value, &finalVal); err != nil {
		t.Fatalf("unmarshal final value: %v", err)
	}
	if finalVal != "Hello+filter-a+filter-b" {
		t.Fatalf("final value = %q, want %q", finalVal, "Hello+filter-a+filter-b")
	}
	if len(res.DegradedPlugins) != 1 || res.DegradedPlugins[0] != "filter-err" {
		t.Fatalf("DegradedPlugins = %v, want [filter-err]", res.DegradedPlugins)
	}

	// Recovery mode skips non-security-critical hooks, keeps security-critical ones with fail-closed.
	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "filter-sec",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.compose.subject", Priority: 30, TimeoutMS: 1200, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
		},
	})
	m.SetRecoveryModeChecker(&stubRecoveryChecker{active: true, reason: "maintenance"})
	order = nil
	m.SetFilterInvoker(func(_ context.Context, rt *PluginRuntime, inv plugingo.HookInvocation, timeout time.Duration) (plugingo.FilterResult, error) {
		order = append(order, rt.spec.PluginID)
		if timeout != 1200*time.Millisecond {
			return plugingo.FilterResult{}, errors.New("expected 1200ms timeout for security_critical")
		}
		return plugingo.FilterResult{}, errors.New("security failure")
	})

	secRes, err := m.ExecuteFilterPipeline(context.Background(), "mail.compose.subject", "Hello", nil, plugingo.HookContext{
		Domain: "team.example",
	})
	if err != nil {
		t.Fatalf("ExecuteFilterPipeline recovery: %v", err)
	}
	if len(order) != 1 || order[0] != "filter-sec" {
		t.Fatalf("recovery mode order = %v, want [filter-sec]", order)
	}
	if !secRes.Canceled || secRes.CanceledBy != "filter-sec" {
		t.Fatalf("expected fail-closed cancel by filter-sec, got %+v", secRes)
	}
}

func TestExecuteHookActionOrderingAndFailClosed(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewHostManager(logger, nil)

	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "act-open",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "auth.login.audit", Priority: 1, FailPolicy: "fail-open", Enabled: true},
		},
	})
	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "act-closed",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "auth.login.audit", Priority: 2, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
		},
	})

	m.SetHookActionInvoker(func(_ context.Context, rt *PluginRuntime, inv plugingo.HookInvocation, _ time.Duration) (plugingo.HookActionResult, error) {
		if rt.spec.PluginID == "act-open" {
			return plugingo.HookActionResult{OK: false, Error: "non-fatal"}, nil
		}
		return plugingo.HookActionResult{OK: false, Reason: "blocked by policy"}, nil
	})

	res, err := m.ExecuteHookAction(context.Background(), "auth.login.audit", map[string]string{"user": "a@b.c"}, plugingo.HookContext{})
	if err != nil {
		t.Fatalf("ExecuteHookAction: %v", err)
	}
	if !res.Blocked || res.BlockedBy != "act-closed" || res.Reason != "blocked by policy" {
		t.Fatalf("unexpected HookActionPipelineResult: %+v", res)
	}
	if len(res.DegradedPlugins) != 1 || res.DegradedPlugins[0] != "act-open" {
		t.Fatalf("DegradedPlugins = %v, want [act-open]", res.DegradedPlugins)
	}
}

func TestInternalFilterAndRenderMetaHookEndpoint(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewHostManager(logger, nil)
	registerTestRuntime(t, m, PluginSpec{
		PluginID:    "urmail-ai",
		DomainScope: "all",
		ApprovedBackendHooks: []ApprovedHookSpec{
			{Approved: true, Stage: "mail.message.render_meta", Priority: 10, FailPolicy: "fail-open", Enabled: true},
		},
	})
	m.SetFilterInvoker(func(_ context.Context, _ *PluginRuntime, inv plugingo.HookInvocation, _ time.Duration) (plugingo.FilterResult, error) {
		val := json.RawMessage(`{"badges":[{"plugin_id":"urmail-ai","label":"AI Safe","tone":"info"}],"banners":[],"tags":["ai-checked"]}`)
		return plugingo.FilterResult{Value: val}, nil
	})

	srv := NewServer(m, ServerConfig{InternalSecret: []byte("secret-123"), Logger: logger})

	// 1. Direct POST /_internal/filters/mail.message.render_meta
	fReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/filters/mail.message.render_meta", strings.NewReader(`{"initial_value":{},"context":{"domain":"example.com"}}`))
	fReq.Header.Set("X-Internal-Secret", "secret-123")
	fRec := httptest.NewRecorder()
	srv.ServeHTTP(fRec, fReq)
	if fRec.Code != http.StatusOK {
		t.Fatalf("POST /_internal/filters status = %d, body=%s", fRec.Code, fRec.Body.String())
	}
	if !strings.Contains(fRec.Body.String(), "AI Safe") {
		t.Fatalf("expected AI Safe in filter response, got %s", fRec.Body.String())
	}

	// 2. Fallback via POST /_internal/hooks/mail.message.render_meta@1
	hReq := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/_internal/hooks/mail.message.render_meta@1", strings.NewReader(`{"domain":"example.com","metadata":{"uid":"42"}}`))
	hReq.Header.Set("X-Internal-Secret", "secret-123")
	hRec := httptest.NewRecorder()
	srv.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK {
		t.Fatalf("POST /_internal/hooks/mail.message.render_meta@1 status = %d, body=%s", hRec.Code, hRec.Body.String())
	}
	if !strings.Contains(hRec.Body.String(), "AI Safe") || !strings.Contains(hRec.Body.String(), "ai-checked") {
		t.Fatalf("expected merged badges/tags from on_filter, got %s", hRec.Body.String())
	}
}
