package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
