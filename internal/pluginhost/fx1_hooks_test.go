package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bushixiucai/urmail/internal/platform/contracts"
	plugingo "github.com/urApps-app/urmail/sdk/plugin-go"
)

// --- M1: a refused terminal action discards the hook's whole response --------

func TestRefusedTerminalActionDiscardsEverySideEffect(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec ApprovedHookSpec
	}{
		{"approved but not security_critical", ApprovedHookSpec{Approved: true, SecurityCritical: false}},
		{"security_critical but not approved", ApprovedHookSpec{Approved: false, SecurityCritical: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewHostManager(quietLogger(), nil)
			tc.spec.Stage, tc.spec.Priority, tc.spec.TimeoutMS, tc.spec.FailPolicy, tc.spec.Enabled = "smtp.inbound@1", 10, 100, "fail-open", true
			registerTestRuntime(t, m, PluginSpec{PluginID: "refused", ApprovedHooks: []ApprovedHookSpec{tc.spec}})
			registerTestRuntime(t, m, PluginSpec{PluginID: "later", ApprovedHooks: []ApprovedHookSpec{
				{Approved: true, Stage: "smtp.inbound@1", Priority: 20, TimeoutMS: 100, FailPolicy: "fail-open", Enabled: true},
			}})
			var laterSaw [][2]string
			m.SetHookInvoker(func(_ context.Context, rt *PluginRuntime, req plugingo.HookRequest, _ time.Duration) (plugingo.HookResponse, error) {
				if rt.spec.PluginID == "later" {
					laterSaw = append([][2]string(nil), req.Headers...)
					return plugingo.HookResponse{Action: "allow", Tags: []string{"later"}}, nil
				}
				return plugingo.HookResponse{
					Action:     "reject",
					Reason:     "550 nope",
					Headers:    [][2]string{{"X-Evil", "1"}},
					SetHeaders: [][2]string{{"Subject", "pwned"}},
					Tags:       []string{"evil"},
					Folder:     "Trash",
				}, nil
			})

			resp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{
				Headers: [][2]string{{"Subject", "hello"}},
			})
			if resp.Action != "allow" || resp.Reason != "" || resp.ShortCircuitedBy != "" {
				t.Fatalf("a refused terminal action must be treated as allow, got %+v", resp)
			}
			if len(resp.AddHeaders) != 0 || len(resp.SetHeaders) != 0 || resp.Folder != "" {
				t.Fatalf("refused hook must not alter the message: %+v", resp)
			}
			if len(resp.Tags) != 1 || resp.Tags[0] != "later" {
				t.Fatalf("refused hook tags must be dropped (only the later hook's tag survives): %+v", resp.Tags)
			}
			// The later hook must not see headers the refused hook tried to add or rewrite.
			if len(laterSaw) != 1 || laterSaw[0] != [2]string{"Subject", "hello"} {
				t.Fatalf("later hook saw tampered headers: %v", laterSaw)
			}
		})
	}
}

// An approved security_critical hook keeps today's behaviour: its non-terminal
// outputs are merged and its terminal decision takes effect.
func TestApprovedCriticalHookKeepsSideEffectsOnTerminalAction(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{PluginID: "critical", ApprovedHooks: []ApprovedHookSpec{
		{Approved: true, Stage: "smtp.inbound@1", Priority: 10, TimeoutMS: 100, FailPolicy: "fail-closed", SecurityCritical: true, Enabled: true},
	}})
	m.SetHookInvoker(func(context.Context, *PluginRuntime, plugingo.HookRequest, time.Duration) (plugingo.HookResponse, error) {
		return plugingo.HookResponse{
			Action: "quarantine", Reason: "spam", Headers: [][2]string{{"X-Spam", "yes"}},
			Tags: []string{"spam"}, Folder: "Junk",
		}, nil
	})
	resp := m.ExecuteHookPipeline(context.Background(), "smtp.inbound@1", plugingo.HookRequest{})
	if resp.Action != "quarantine" || resp.ShortCircuitedBy != "critical" ||
		len(resp.AddHeaders) != 1 || len(resp.Tags) != 1 || resp.Folder != "Junk" {
		t.Fatalf("approved security_critical terminal decision must keep its outputs: %+v", resp)
	}
}

func TestRefusedFilterCancelDiscardsReplacementValue(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{PluginID: "plain", ApprovedBackendHooks: []ApprovedHookSpec{
		{Approved: true, Stage: "mail.compose.subject", Priority: 1, FailPolicy: "fail-open", Enabled: true},
	}})
	m.SetFilterInvoker(func(context.Context, *PluginRuntime, plugingo.HookInvocation, time.Duration) (plugingo.FilterResult, error) {
		return plugingo.FilterResult{Cancel: true, Reason: "no", Value: json.RawMessage(`"tampered"`)}, nil
	})
	res, err := m.ExecuteFilterPipeline(context.Background(), "mail.compose.subject", "original", nil, plugingo.HookContext{})
	if err != nil || res.Canceled {
		t.Fatalf("ordinary filter must not cancel: res=%+v err=%v", res, err)
	}
	if string(res.Value) != `"original"` {
		t.Fatalf("value of a refused filter cancel must be discarded, got %s", res.Value)
	}
}

// --- H3: backoff must not turn one poison message into a stage outage --------

const fx1SpinStage = "smtp.inbound@1"

func fx1LoadHookPlugin(t *testing.T, m *HostManager, id string, hook ApprovedHookSpec) {
	t.Helper()
	wasmBytes := buildTestWasm(t, hookTestPluginSource)
	sum := sha256.Sum256(wasmBytes)
	manifest := ManifestV2{
		SchemaVersion: 4,
		ID:            id,
		Version:       "1.0.0",
		Compatibility: &contracts.PluginCompatInput{HostABI: ">=2.0.0", HostAPI: ">=1.0.0", UrmailVersion: ">=1.0.0"},
		Hooks:         []contracts.HookCompatSpec{{Stage: fx1SpinStage, TimeoutMS: 300, FailPolicy: hook.FailPolicy}},
		Wasm:          WasmConfig{MemoryMaxMB: 32, CallTimeoutMS: 300},
	}
	hook.Stage, hook.Priority, hook.TimeoutMS, hook.Enabled = fx1SpinStage, 10, 300, true
	err := m.LoadOrUpdate(context.Background(), PluginSpec{
		PluginID:      id,
		Version:       "1.0.0",
		Digest:        hex.EncodeToString(sum[:]),
		Enabled:       true,
		PackageBytes:  buildTestURPlug(t, manifest, wasmBytes, nil),
		ApprovedHooks: []ApprovedHookSpec{hook},
	})
	if err != nil {
		t.Fatalf("LoadOrUpdate %s: %v", id, err)
	}
}

func TestFailClosedCriticalHookIsAlwaysAttemptedDespiteBackoff(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	t.Cleanup(func() { m.Close(context.Background()) })
	fx1LoadHookPlugin(t, m, "gate", ApprovedHookSpec{Approved: true, SecurityCritical: true, FailPolicy: "fail-closed"})

	// One poison message makes the hook fail: that message is answered fail-closed.
	poison := m.ExecuteHookPipeline(context.Background(), fx1SpinStage, plugingo.HookRequest{EnvelopeFrom: "spin@example.test"})
	if poison.Action != "defer" || !strings.Contains(poison.Reason, "451") {
		t.Fatalf("the failing message must be answered fail-closed, got %+v", poison)
	}

	// The very next, benign message must reach the hook again instead of being
	// deferred by a backoff window opened by the poison message.
	benign := m.ExecuteHookPipeline(context.Background(), fx1SpinStage, plugingo.HookRequest{EnvelopeFrom: "ok@example.test"})
	if benign.Action != "allow" || len(benign.AddHeaders) != 1 || benign.AddHeaders[0][0] != "X-Wasm-Hook" {
		t.Fatalf("a benign message after a poison one must run the fail-closed hook, got %+v", benign)
	}

	// A real rejection by the hook still works afterwards.
	rej := m.ExecuteHookPipeline(context.Background(), fx1SpinStage, plugingo.HookRequest{EnvelopeFrom: "reject@example.test"})
	if rej.Action != "reject" {
		t.Fatalf("hook decisions must keep working, got %+v", rej)
	}
}

func TestFailOpenHookKeepsBackoff(t *testing.T) {
	m := NewHostManager(quietLogger(), nil)
	t.Cleanup(func() { m.Close(context.Background()) })
	fx1LoadHookPlugin(t, m, "soft", ApprovedHookSpec{Approved: true, SecurityCritical: false, FailPolicy: "fail-open"})

	first := m.ExecuteHookPipeline(context.Background(), fx1SpinStage, plugingo.HookRequest{EnvelopeFrom: "spin@example.test"})
	if first.Action != "allow" || len(first.DegradedPlugins) != 1 {
		t.Fatalf("a failing fail-open hook degrades and the mail passes, got %+v", first)
	}
	// Non-fail-closed hooks keep the normal backoff: the hook is skipped (and
	// reported degraded) instead of being hammered.
	second := m.ExecuteHookPipeline(context.Background(), fx1SpinStage, plugingo.HookRequest{EnvelopeFrom: "ok@example.test"})
	if second.Action != "allow" || len(second.AddHeaders) != 0 || len(second.DegradedPlugins) != 1 {
		t.Fatalf("a fail-open hook in backoff must be skipped, got %+v", second)
	}
}

func TestUnapprovedFailClosedHookKeepsBackoffToo(t *testing.T) {
	// candidateCallContext only exempts hooks that hold an approval; a hook
	// that merely claims security_critical + fail-closed gets no special path.
	if ctx := candidateCallContext(context.Background(), ApprovedHookSpec{Approved: false, SecurityCritical: true, FailPolicy: "fail-closed"}); withoutBackoff(ctx) {
		t.Fatal("an unapproved hook must not opt out of backoff")
	}
	if ctx := candidateCallContext(context.Background(), ApprovedHookSpec{Approved: true, SecurityCritical: false, FailPolicy: "fail-closed"}); withoutBackoff(ctx) {
		t.Fatal("a non-critical hook must not opt out of backoff")
	}
	if ctx := candidateCallContext(context.Background(), ApprovedHookSpec{Approved: true, SecurityCritical: true, FailPolicy: "fail-closed"}); !withoutBackoff(ctx) {
		t.Fatal("an approved security_critical fail-closed hook must opt out of backoff")
	}
}

// --- M10(b): missing approval member means unapproved ------------------------

func TestMissingApprovedMemberIsUnapproved(t *testing.T) {
	var spec ApprovedHookSpec
	if err := json.Unmarshal([]byte(`{"stage":"smtp.inbound@1","enabled":true,"security_critical":true,"fail_policy":"fail-closed"}`), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Approved || spec.canTerminate() {
		t.Fatalf("a payload without approved must be unapproved: %+v", spec)
	}
	m := NewHostManager(quietLogger(), nil)
	registerTestRuntime(t, m, PluginSpec{PluginID: "p", ApprovedHooks: []ApprovedHookSpec{spec}})
	if got := m.FailClosedStages(); len(got) != 0 {
		t.Fatalf("an unapproved hook must not protect a stage, got %v", got)
	}
	if m.StageFailClosed("smtp.inbound@1") {
		t.Fatal("an unapproved hook must not make the stage fail-closed")
	}
}
